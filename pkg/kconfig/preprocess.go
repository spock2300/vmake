package kconfig

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	iexec "github.com/spock2300/vmake/internal/exec"
	vlog "github.com/spock2300/vmake/pkg/log"
)

const defaultShellTimeout = 30 * time.Second

type variable struct {
	value     string
	recursive bool
}

func (m *Model) expandText(s string, pos sourcePos) (string, error) {
	return m.expandAt(s, nil, pos, 0)
}

func (m *Model) expandHere(s string) (string, error) {
	return m.expandAt(s, nil, m.curPos, 0)
}

func (m *Model) expandAt(s string, args []string, pos sourcePos, depth int) (string, error) {
	if depth > 100 {
		return "", fmt.Errorf("%s:%d: macro expansion is too deep", pos.file, pos.line)
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		j := strings.Index(s[i:], "$(")
		if j < 0 {
			b.WriteString(s[i:])
			break
		}
		j += i
		b.WriteString(s[i:j])
		end, err := macroEnd(s, j+2)
		if err != nil {
			return "", fmt.Errorf("%s:%d: %w", pos.file, pos.line, err)
		}
		name, rawArgs := splitCall(s[j+2 : end])
		expanded := make([]string, len(rawArgs))
		for k, arg := range rawArgs {
			v, err := m.expandAt(arg, args, pos, depth+1)
			if err != nil {
				return "", err
			}
			expanded[k] = v
		}
		out, err := m.evalMacro(name, expanded, args, pos, depth)
		if err != nil {
			return "", err
		}
		b.WriteString(out)
		i = end + 1
	}
	return b.String(), nil
}

func macroEnd(s string, start int) (int, error) {
	nesting := 1
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '(':
			nesting++
		case ')':
			nesting--
			if nesting == 0 {
				return i, nil
			}
		}
	}
	return 0, fmt.Errorf("missing end parenthesis in macro expansion")
}

func splitCall(inner string) (string, []string) {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, inner[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, inner[start:])
	return strings.TrimSpace(parts[0]), parts[1:]
}

func (m *Model) evalMacro(name string, args, outer []string, pos sourcePos, depth int) (string, error) {
	if n, err := strconv.Atoi(name); err == nil {
		if n >= 0 && n < len(outer) {
			return outer[n], nil
		}
		return "", nil
	}
	if v, ok := m.vars[name]; ok {
		callArgs := append([]string{name}, args...)
		return m.expandAt(v.value, callArgs, pos, depth+1)
	}
	switch name {
	case "shell":
		return m.shell(args, pos)
	case "info":
		if len(args) > 0 {
			vlog.Error("%s", args[0])
		}
		return "", nil
	case "warning-if":
		if len(args) == 2 && args[0] == "y" {
			m.warnf("%s:%d: %s", pos.file, pos.line, args[1])
		}
		return "", nil
	case "error-if":
		if len(args) == 2 && args[0] == "y" {
			return "", fmt.Errorf("%s:%d: %s", pos.file, pos.line, args[1])
		}
		return "", nil
	case "filename":
		return pos.file, nil
	case "lineno":
		return strconv.Itoa(pos.line), nil
	}
	if v, ok := m.in.Env[name]; ok {
		return v, nil
	}
	if v, ok := os.LookupEnv(name); ok {
		return v, nil
	}
	return "", nil
}

func (m *Model) shell(args []string, pos sourcePos) (string, error) {
	if len(args) != 1 {
		return "", fmt.Errorf("%s:%d: shell expects one argument, got %d", pos.file, pos.line, len(args))
	}
	command := args[0]
	if !m.in.AllowShell {
		return "", fmt.Errorf("%s:%d: Kconfig $(shell,...) is disabled by default; enable it with SetAllowShell(true) on the KConfig entry (command: %s)", pos.file, pos.line, command)
	}
	if out, ok := m.shellCache[command]; ok {
		return out, nil
	}
	timeout := m.in.ShellTimeout
	if timeout <= 0 {
		timeout = defaultShellTimeout
	}
	sh, err := resolveShellPath(m.in.Env)
	if err != nil {
		return "", fmt.Errorf("%s:%d: Kconfig $(shell,...) requires a POSIX sh; enable it only on hosts that provide sh (command: %s): %w", pos.file, pos.line, command, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := iexec.CommandContext(ctx, sh, "-c", command)
	if m.in.Repo != "" {
		cmd.Dir = m.in.Repo
	}
	cmd.Env = shellEnvironment(m.in.Env)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("%s:%d: Kconfig shell command timeout after %s (command: %s): %w", pos.file, pos.line, timeout, command, context.DeadlineExceeded)
		}
		if msg := shellStderrSummary(stderr.String()); msg != "" {
			return "", fmt.Errorf("%s:%d: shell command %q failed: %v: stderr: %s", pos.file, pos.line, command, err, msg)
		}
		return "", fmt.Errorf("%s:%d: shell command %q failed: %v", pos.file, pos.line, command, err)
	}
	if msg := stderr.String(); msg != "" {
		m.warnf("%s:%d: %q wrote to stderr: %s", pos.file, pos.line, command, strings.TrimSpace(msg))
	}
	out := strings.ReplaceAll(string(raw), "\r\n", "\n")
	out = strings.ReplaceAll(out, "\r", "\n")
	out = strings.TrimRight(out, "\n")
	out = strings.ReplaceAll(out, "\n", " ")
	m.shellCache[command] = out
	return out, nil
}

func resolveShellPath(explicit map[string]string) (string, error) {
	if pathEnv, ok := explicitEnvValue(explicit, "PATH"); ok {
		return lookPathIn(pathEnv, "sh")
	}
	return exec.LookPath("sh")
}

func explicitEnvValue(explicit map[string]string, key string) (string, bool) {
	if v, ok := explicit[key]; ok {
		return v, true
	}
	if runtime.GOOS == "windows" {
		for k, v := range explicit {
			if strings.EqualFold(k, key) {
				return v, true
			}
		}
	}
	return "", false
}

func lookPathIn(pathEnv, name string) (string, error) {
	if pathEnv == "" {
		return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = nil
		for _, ext := range strings.Split(os.Getenv("PATHEXT"), ";") {
			if ext != "" {
				exts = append(exts, ext)
			}
		}
		if len(exts) == 0 {
			exts = []string{".com", ".exe", ".bat", ".cmd"}
		}
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			candidate := filepath.Join(dir, name+ext)
			info, err := os.Stat(candidate)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			return candidate, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

func shellEnvironment(explicit map[string]string) []string {
	env := make(map[string]string)
	for _, entry := range os.Environ() {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" || !shellRuntimeKey(k) {
			continue
		}
		setShellEnv(env, k, v)
	}
	for k, v := range explicit {
		if k == "" {
			continue
		}
		setShellEnv(env, k, v)
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

func setShellEnv(env map[string]string, k, v string) {
	if runtime.GOOS == "windows" {
		for existing := range env {
			if strings.EqualFold(existing, k) {
				delete(env, existing)
			}
		}
	}
	env[k] = v
}

func shellRuntimeKey(k string) bool {
	if runtime.GOOS == "windows" {
		switch strings.ToUpper(k) {
		case "PATH", "HOME", "TMPDIR", "TEMP", "TMP", "SYSTEMROOT", "COMSPEC":
			return true
		}
		return false
	}
	switch k {
	case "PATH", "HOME", "TMPDIR", "TEMP", "TMP":
		return true
	}
	return false
}

func shellStderrSummary(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 512 {
		s = s[:512] + "..."
	}
	return s
}

func splitAssignment(line string) (name, op, value string, ok bool) {
	i := 0
	for i < len(line) {
		c := line[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.' {
			i++
			continue
		}
		break
	}
	if i == 0 {
		return "", "", "", false
	}
	rest := strings.TrimLeft(line[i:], " \t")
	switch {
	case strings.HasPrefix(rest, ":="):
		return line[:i], ":=", strings.TrimSpace(rest[2:]), true
	case strings.HasPrefix(rest, "+="):
		return line[:i], "+=", strings.TrimSpace(rest[2:]), true
	case strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "=="):
		return line[:i], "=", strings.TrimSpace(rest[1:]), true
	}
	return "", "", "", false
}

func (p *parser) assign(name, op, value string, pos sourcePos) error {
	v, ok := p.m.vars[name]
	if op == ":=" {
		expanded, err := p.m.expandText(value, pos)
		if err != nil {
			return err
		}
		p.m.vars[name] = variable{value: expanded}
		return nil
	}
	if !ok {
		p.m.vars[name] = variable{value: value, recursive: true}
		return nil
	}
	if op == "+=" {
		if !v.recursive {
			expanded, err := p.m.expandText(value, pos)
			if err != nil {
				return err
			}
			v.value += " " + expanded
		} else {
			v.value += " " + value
		}
		p.m.vars[name] = v
		return nil
	}
	p.m.vars[name] = variable{value: value, recursive: true}
	return nil
}
