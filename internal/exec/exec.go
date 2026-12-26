package exec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spock2300/vmake/internal/gitcmd"
	"github.com/spock2300/vmake/internal/urlredact"
	vlog "github.com/spock2300/vmake/pkg/log"
)

var (
	quiet  bool
	stdout io.Writer
	stderr io.Writer
)

// outWriter and errWriter follow os.Stdout/os.Stderr until the command layer
// binds the invocation's writers.
func outWriter() io.Writer {
	if stdout != nil {
		return stdout
	}
	return os.Stdout
}

func errWriter() io.Writer {
	if stderr != nil {
		return stderr
	}
	return os.Stderr
}

func SetQuiet(enabled bool) {
	quiet = enabled
}

// SetOutput redirects the output of commands run through this package. The
// command layer points it at the writer of the running invocation.
func SetOutput(w io.Writer) {
	stdout = w
}

// SetErrorOutput redirects the error output of commands run through this
// package.
func SetErrorOutput(w io.Writer) {
	stderr = w
}

// SilenceStreams discards command output until the returned function is called.
func SilenceStreams() func() {
	previousOut, previousErr := stdout, stderr
	stdout, stderr = io.Discard, io.Discard
	var once sync.Once
	return func() {
		once.Do(func() {
			stdout, stderr = previousOut, previousErr
		})
	}
}

func IsQuiet() bool {
	return quiet
}

const DefaultProgressInterval = 10 * time.Second

type RunOptions struct {
	Dir              string
	Env              map[string]string
	UnsetEnv         []string
	UnsetEnvPrefixes []string
	Context          context.Context
	Timeout          time.Duration
	Quiet            bool
	CaptureStderr    bool
	OnProgress       func(elapsed time.Duration)
	ProgressInterval time.Duration
}

type CommandError struct {
	Command string
	Output  string
	Err     error
}

func (e *CommandError) Error() string {
	output := TrimOutput([]byte(e.Output))
	if output == "" {
		return fmt.Sprintf("%s: %v", e.Command, e.Err)
	}
	return fmt.Sprintf("%s: %v\n%s", e.Command, e.Err, output)
}

func (e *CommandError) Unwrap() error { return e.Err }

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func RunInDir(name, dir string, args ...string) ([]byte, error) {
	return RunWithOptions(name, args, RunOptions{Dir: dir})
}

func TrimOutput(output []byte) string {
	return strings.TrimSpace(string(output))
}

// ExitCode reports the process exit code wrapped by err, if it has one.
func ExitCode(err error) (int, bool) {
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode(), true
	}
	return 0, false
}

func RunWithOptions(name string, args []string, opts RunOptions) ([]byte, error) {
	args = prepareGitArgs(name, args)
	cmdLine := FormatCommandLine(name, args)
	vlog.Debug("%s  %s", opts.Dir, urlredact.RedactText(cmdLine))

	ctx := opts.Context
	if opts.Timeout > 0 {
		if ctx == nil {
			ctx = context.Background()
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	cmd := buildCmd(ctx, name, args, opts.Dir, opts.Env)
	if len(opts.UnsetEnv) > 0 || len(opts.UnsetEnvPrefixes) > 0 {
		cmd.Env = slices.DeleteFunc(cmd.Environ(), func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			if runtime.GOOS == "windows" {
				if slices.ContainsFunc(opts.UnsetEnv, func(k string) bool { return strings.EqualFold(k, key) }) {
					return true
				}
				upper := strings.ToUpper(key)
				return slices.ContainsFunc(opts.UnsetEnvPrefixes, func(p string) bool {
					return strings.HasPrefix(upper, strings.ToUpper(p))
				})
			}
			if slices.Contains(opts.UnsetEnv, key) {
				return true
			}
			return slices.ContainsFunc(opts.UnsetEnvPrefixes, func(p string) bool { return strings.HasPrefix(key, p) })
		})
	}

	var buf lockedBuffer
	errOut := io.Writer(errWriter())
	if opts.CaptureStderr {
		errOut = io.MultiWriter(errWriter(), &buf)
	}
	switch {
	case opts.Quiet:
		cmd.Stdout = &buf
		cmd.Stderr = &buf
	case quiet:
		cmd.Stdout = &buf
		cmd.Stderr = errOut
	default:
		cmd.Stdout = io.MultiWriter(outWriter(), &buf)
		cmd.Stderr = errOut
	}

	var progress sync.WaitGroup
	progressDone := make(chan struct{})
	if opts.OnProgress != nil {
		interval := opts.ProgressInterval
		if interval <= 0 {
			interval = DefaultProgressInterval
		}
		start := time.Now()
		progress.Add(1)
		go func() {
			defer progress.Done()
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-progressDone:
					return
				case <-ticker.C:
					opts.OnProgress(time.Since(start))
				}
			}
		}()
	}

	err := cmd.Run()
	close(progressDone)
	progress.Wait()
	if err != nil && ctx != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	output := buf.String()

	if err != nil {
		return nil, &CommandError{Command: cmdLine, Output: output, Err: err}
	}

	return []byte(output), nil
}

func CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	args = prepareGitArgs(name, args)
	cmd := exec.CommandContext(ctx, name, args...)
	if ctx.Done() != nil {
		configureCancellation(cmd)
	}
	if gitcmd.IsGitCommand(name) && gitcmd.NonInteractive() {
		cmd.Env = gitcmd.NonInteractiveEnv(cmd.Environ())
	}
	return cmd
}

func prepareGitArgs(name string, args []string) []string {
	if !gitcmd.IsGitCommand(name) {
		return args
	}
	return gitcmd.NonInteractiveArgs(args)
}

func buildCmd(ctx context.Context, name string, args []string, dir string, env map[string]string) *exec.Cmd {
	args = prepareGitArgs(name, args)
	var cmd *exec.Cmd
	if ctx != nil {
		cmd = CommandContext(ctx, name, args...)
	} else {
		cmd = exec.Command(name, args...)
	}
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = append(cmd.Environ(), flattenEnv(env)...)
		if filepath.Base(name) == name && (runtime.GOOS != "windows" || !strings.ContainsAny(name, `:\/`)) {
			cmd.Path, cmd.Err = lookPathEnv(name, cmd.Env)
		}
	}
	if gitcmd.IsGitCommand(name) && gitcmd.NonInteractive() {
		if len(cmd.Env) == 0 {
			cmd.Env = cmd.Environ()
		}
		cmd.Env = gitcmd.NonInteractiveEnv(cmd.Env)
	}
	return cmd
}

func RunToStdout(dir, name string, args ...string) error {
	return RunWithEnv(dir, nil, name, args...)
}

func RunWithEnv(dir string, env map[string]string, name string, args ...string) error {
	return RunWithEnvContext(nil, dir, env, name, args...)
}

func RunWithEnvContext(ctx context.Context, dir string, env map[string]string, name string, args ...string) error {
	cmd := buildCmd(ctx, name, args, dir, env)
	var buf bytes.Buffer
	if quiet {
		cmd.Stdout = &buf
	} else {
		cmd.Stdout = outWriter()
	}
	cmd.Stderr = errWriter()
	err := cmd.Run()
	if err != nil && ctx != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		if quiet {
			return fmt.Errorf("%s: %w\n%s", FormatCommandLine(name, args), err, buf.String())
		}
		return fmt.Errorf("%s: %w", FormatCommandLine(name, args), err)
	}
	return nil
}

func RunStdoutWithEnvContext(ctx context.Context, dir string, env map[string]string, name string, args ...string) (string, error) {
	cmd := buildCmd(ctx, name, args, dir, env)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	if quiet {
		cmd.Stderr = &errBuf
	} else {
		cmd.Stderr = io.MultiWriter(errWriter(), &errBuf)
	}
	err := cmd.Run()
	if err != nil && ctx != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		errText := strings.TrimSpace(errBuf.String())
		if errText != "" {
			return "", fmt.Errorf("%s: %w\n%s", FormatCommandLine(name, args), err, errText)
		}
		return "", fmt.Errorf("%s: %w", FormatCommandLine(name, args), err)
	}
	return outBuf.String(), nil
}

func ResolveProgram(dir string, env map[string]string, name string) (string, error) {
	cmd := buildCmd(nil, name, nil, dir, env)
	if cmd.Err != nil {
		return "", cmd.Err
	}
	if !filepath.IsAbs(cmd.Path) && filepath.Base(name) != name {
		return filepath.Join(dir, cmd.Path), nil
	}
	return cmd.Path, nil
}

func LookPath(name string) (string, error) {
	return exec.LookPath(name)
}

func LookPathInEnvPath(file, pathEnv string) (string, error) {
	return lookPathEnv(file, append(os.Environ(), "PATH="+pathEnv, "NoDefaultCurrentDirectoryInExePath=1"))
}

func RunWithEnvCaptured(dir string, env map[string]string, name string, args ...string) ([]byte, error) {
	cmd := buildCmd(nil, name, args, dir, env)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s: %w\n%s", FormatCommandLine(name, args), err, string(output))
	}
	return output, nil
}

func flattenEnv(env map[string]string) []string {
	result := make([]string, 0, len(env))
	for k, v := range env {
		result = append(result, k+"="+v)
	}
	slices.Sort(result)
	return result
}

func envValue(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		name, value, ok := strings.Cut(env[i], "=")
		if ok && (name == key || runtime.GOOS == "windows" && strings.EqualFold(name, key)) {
			return value, true
		}
	}
	return "", false
}

func allowRelativeExecutable() bool {
	settings := strings.Split(os.Getenv("GODEBUG"), ",")
	for i := len(settings) - 1; i >= 0; i-- {
		key, value, ok := strings.Cut(settings[i], "=")
		if ok && key == "execerrdot" {
			return value == "0"
		}
	}
	return false
}

func FormatCommandLine(name string, args []string) string {
	var sb strings.Builder
	sb.WriteString(name)

	for _, arg := range args {
		sb.WriteByte(' ')
		if strings.ContainsAny(arg, " \t\"'\\") {
			sb.WriteString(fmt.Sprintf("%q", arg))
		} else {
			sb.WriteString(arg)
		}
	}

	return sb.String()
}
