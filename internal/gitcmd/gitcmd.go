// Package gitcmd builds git argument lists carrying the configuration vmake
// requires so that cached checkouts are byte-identical to their repositories
// on every platform.
package gitcmd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spock2300/vmake/internal/fs"
)

const NonInteractiveEnvVar = "VMAKE_GIT_NONINTERACTIVE"

// NonInteractive reports whether vmake's opt-in non-interactive Git contract is
// enabled. Only the literal value "1" enables it.
func NonInteractive() bool {
	return os.Getenv(NonInteractiveEnvVar) == "1"
}

// IsGitCommand reports whether name resolves to a git executable name.
func IsGitCommand(name string) bool {
	base := filepath.Base(name)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(base, "git") || strings.EqualFold(base, "git.exe")
	}
	return base == "git"
}

// Args prepends vmake's git configuration to args.
//
//   - core.autocrlf=false and core.eol=lf keep checkouts byte-identical to the
//     repository. The Git for Windows installer defaults autocrlf to true,
//     which rewrites line endings on checkout and would break content hashes
//     (pkg/build/signature.go) and multi-patch series applied with 'git apply'.
//   - core.longpaths=true allows deep working-tree paths such as
//     <project>/.vmake_deps/<repo>/<pkg>/... on Windows.
//   - core.symlinks=true is passed only when this process can create symbolic
//     links; otherwise git falls back to checking symlinks out as plain files.
//   - When VMAKE_GIT_NONINTERACTIVE=1, credential.helper, core.askPass and
//     credential.interactive=false are reset for every git child process.
func Args(args ...string) []string {
	out := make([]string, 0, len(args)+14)
	out = append(out,
		"-c", "core.autocrlf=false",
		"-c", "core.eol=lf",
		"-c", "core.longpaths=true",
	)
	if NonInteractive() {
		out = append(out,
			"-c", "credential.helper=",
			"-c", "core.askPass=",
			"-c", "credential.interactive=false",
		)
	}
	// Metadata queries never check out files. On Windows probing symlink
	// support itself creates a temporary directory and link.
	if len(args) != 0 {
		switch args[0] {
		case "--exec-path", "config", "rev-parse", "describe":
			return append(out, args...)
		}
	}
	if fs.SymlinksSupported() {
		out = append(out, "-c", "core.symlinks=true")
	}
	return append(out, args...)
}

// NonInteractiveArgs prepends the opt-in non-interactive flags when they are
// not already present in args. Without VMAKE_GIT_NONINTERACTIVE=1 the input is
// returned unchanged.
func NonInteractiveArgs(args []string) []string {
	if !NonInteractive() {
		return args
	}
	var helper, askpass, interactive bool
	for _, arg := range args {
		switch arg {
		case "credential.helper=":
			helper = true
		case "core.askPass=":
			askpass = true
		case "credential.interactive=false":
			interactive = true
		}
	}
	if helper && askpass && interactive {
		return args
	}
	out := make([]string, 0, len(args)+6)
	out = append(out,
		"-c", "credential.helper=",
		"-c", "core.askPass=",
		"-c", "credential.interactive=false",
	)
	return append(out, args...)
}

// NonInteractiveEnv applies the opt-in non-interactive environment contract to
// a process environment. Without VMAKE_GIT_NONINTERACTIVE=1 the input is
// returned unchanged.
func NonInteractiveEnv(env []string) []string {
	return nonInteractiveEnv(env, runtime.GOOS == "windows")
}

func nonInteractiveEnv(env []string, windows bool) []string {
	if !NonInteractive() {
		return env
	}
	out := make([]string, 0, len(env)+2)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if nonInteractiveEnvKey(key, windows) {
			continue
		}
		if envKeyEqual(key, "GIT_TERMINAL_PROMPT", windows) || envKeyEqual(key, "SSH_ASKPASS_REQUIRE", windows) {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never")
	return out
}

func nonInteractiveEnvKey(key string, windows bool) bool {
	for _, name := range []string{"GIT_ASKPASS", "SSH_ASKPASS", "GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS"} {
		if envKeyEqual(key, name, windows) {
			return true
		}
	}
	for _, prefix := range []string{"GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_"} {
		if envKeyHasPrefix(key, prefix, windows) {
			return true
		}
	}
	return false
}

func envKeyEqual(key, want string, windows bool) bool {
	if windows {
		return strings.EqualFold(key, want)
	}
	return key == want
}

func envKeyHasPrefix(key, prefix string, windows bool) bool {
	if windows {
		return strings.HasPrefix(strings.ToUpper(key), prefix)
	}
	return strings.HasPrefix(key, prefix)
}
