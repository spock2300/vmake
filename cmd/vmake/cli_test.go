package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/gitboundary"
)

// newTestApp builds an app of one invocation whose output goes to the returned
// buffers.
func newTestApp(env runEnv) (*cliApp, *bytes.Buffer, *bytes.Buffer) {
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	return NewApp(stdout, stderr, env), stdout, stderr
}

// testApp builds an app that keeps the current storage root, so tests that set
// vmakeDir directly still see their directory.
func testApp(t *testing.T) *cliApp {
	t.Helper()
	override := projectOverride
	app, _, _ := newTestApp(runEnv{VmakeDir: vmakeDir})
	projectOverride = override
	return app
}

func cliTestProject(workDir string, args []string) string {
	for i, arg := range args {
		if arg == "--" {
			break
		}
		path, ok := strings.CutPrefix(arg, "--project=")
		if !ok && (arg == "-C" || arg == "--project") && i+1 < len(args) {
			path, ok = args[i+1], true
		}
		if ok {
			if !filepath.IsAbs(path) {
				path = filepath.Join(workDir, path)
			}
			return canonicalOrSelf(path)
		}
	}
	fixture := canonicalOrSelf(workDir)
	if root, ok := searchProjectDir(fixture); ok {
		return root
	}
	return fixture
}

func cliTestEnv(t *testing.T, workDir, state string, env, args []string) map[string]string {
	t.Helper()
	tmp := canonicalTempDir(t)
	vars := map[string]string{"HOME": tmp, "USERPROFILE": tmp}
	for _, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("malformed env entry %q", kv)
		}
		vars[name] = value
	}
	_, explicitHome := vars["VMAKE_HOME"]
	injectedHome := false
	if !explicitHome {
		if state == "" {
			state = vars["VMAKE_TEST_EXT_DIR"]
		}
		if state == "" {
			state = filepath.Join(tmp, "state")
		}
		vars["VMAKE_HOME"] = state
		injectedHome = true
	}
	if vars["VMAKE_HOME"] != "" {
		if injectedHome && vars["VMAKE_TRUST_ALL"] == "1" {
			if err := os.MkdirAll(vars["VMAKE_HOME"], 0755); err != nil {
				t.Fatal(err)
			}
		}
		if vars["VMAKE_CACHE"] == "" {
			vars["VMAKE_CACHE"] = filepath.Join(vars["VMAKE_HOME"], "cache")
		}
	} else if vars["VMAKE_CACHE"] == "" {
		vars["VMAKE_CACHE"] = filepath.Join(tmp, "cache")
	}
	vars["TMPDIR"], vars["TMP"], vars["TEMP"] = tmp, tmp, tmp
	vars["GOCACHE"] = filepath.Join(tmp, "go-cache")
	if workDir == "" {
		workDir = tmp
	}
	vars["GIT_CEILING_DIRECTORIES"] = filepath.Dir(cliTestProject(workDir, args))
	for _, key := range gitboundary.LocatorEnv() {
		delete(vars, key)
	}
	return vars
}

func runCLI(t *testing.T, workDir, vmakeDir string, env []string, args ...string) (string, string, int) {
	t.Helper()
	vars := cliTestEnv(t, workDir, vmakeDir, env, args)
	set := func(key, value string, unset bool) func() {
		old, exists := os.LookupEnv(key)
		t.Setenv(key, value)
		if unset {
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
		return func() {
			if exists {
				os.Setenv(key, old)
			} else {
				os.Unsetenv(key)
			}
		}
	}
	for key, value := range vars {
		defer set(key, value, false)()
	}
	for _, key := range gitboundary.LocatorEnv() {
		defer set(key, "", true)()
	}
	if workDir == "" {
		workDir = vars["TMPDIR"]
	}
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(previous)
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr, runEnv{})
	return stdout.String(), stderr.String(), code
}

func newSubprocess(t *testing.T, child, workDir string, env []string, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, append([]string{"-test.run=^" + child + "$", "--"}, args...)...)
	vars := cliTestEnv(t, workDir, "", env, args)
	if workDir == "" {
		workDir = vars["TMPDIR"]
	}
	cmd.Dir = workDir
	inherited := cmd.Environ()
	omit := map[string]bool{}
	for _, key := range gitboundary.LocatorEnv() {
		omit[key] = true
	}
	for key, value := range vars {
		omit[strings.ToUpper(key)] = true
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	for _, entry := range inherited {
		key, _, _ := strings.Cut(entry, "=")
		if !omit[strings.ToUpper(key)] {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	return cmd
}

func runSubprocess(t *testing.T, workDir, vmakeDir string, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := newSubprocess(t, "TestExtensionBootstrapChild", workDir, append([]string{"VMAKE_TEST_EXT_DIR=" + vmakeDir}, env...), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run %v: %v", args, err)
		}
		code = exitErr.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

func TestCommandProcessBoundaryRefusesTempInsideWorktree(t *testing.T) {
	root := canonicalTempDir(t)
	outer, _, untouched := enclosingRepo(t, root)
	defer untouched()
	dir := filepath.Join(outer, "tmp")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	cmd := newSubprocess(t, "TestExtensionBootstrapChild", root, []string{"VMAKE_TEST_EXT_DIR=" + filepath.Join(root, "state")}, "version")
	cmd.Env = append(cmd.Env, "TMPDIR="+dir, "TMP="+dir, "TEMP="+dir, "GIT_CEILING_DIRECTORIES="+outer)
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "outside any Git worktree") {
		t.Fatalf("unsafe test temporary root accepted: %v, %s", err, out)
	}
}

func TestCommandProcessBoundaryProjectCeiling(t *testing.T) {
	root := canonicalTempDir(t)
	outer, _, untouched := enclosingRepo(t, root)
	defer untouched()
	project := filepath.Join(outer, "project")
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), "{}")
	for _, args := range [][]string{{"-C", project, "version"}, {"version", "--project", filepath.Join("outer", "project")}, {"--project=" + project, "version"}} {
		cmd := newSubprocess(t, "TestExtensionBootstrapChild", root, []string{"LC_ALL=C"}, args...)
		probe := exec.Command("git", "rev-parse", "--show-toplevel")
		probe.Dir, probe.Env = project, cmd.Env
		if out, err := probe.CombinedOutput(); err == nil || !strings.Contains(string(out), "not a git repository") {
			t.Errorf("%v: discovery not confined to project: %s (%v)", args, out, err)
		}
	}
}

func TestCommandProcessBoundaryGitEnvironment(t *testing.T) {
	root := canonicalTempDir(t)
	outer, _, untouched := enclosingRepo(t, root)
	project, state := filepath.Join(outer, "project"), filepath.Join(root, "state")
	head := createDepsTestGitRepo(t, project, map[string]string{"vmake.json": "{}"}, "v1.0.0")
	t.Run("injected", func(t *testing.T) {
		locator := filepath.Join(outer, ".git")
		t.Setenv("GIT_DIR", locator)
		t.Setenv("GIT_WORK_TREE", outer)
		t.Setenv("GIT_COMMON_DIR", locator)
		t.Setenv("GIT_INDEX_FILE", filepath.Join(locator, "index"))
		t.Setenv("GIT_CEILING_DIRECTORIES", root)
		cmd := newSubprocess(t, "TestExtensionBootstrapChild", project, []string{"VMAKE_TEST_EXT_DIR=" + state}, "version")
		vars := map[string]string{}
		for _, kv := range cmd.Env {
			k, v, _ := strings.Cut(kv, "=")
			if _, duplicate := vars[k]; duplicate && k != "" {
				t.Errorf("duplicate env key %q", k)
			}
			vars[k] = v
		}
		for _, k := range gitboundary.LocatorEnv() {
			if _, ok := vars[k]; ok {
				t.Errorf("inherited locator %s", k)
			}
		}
		if vars["GIT_CEILING_DIRECTORIES"] != outer || vars["VMAKE_HOME"] != state || vars["VMAKE_CACHE"] == "" || vars["HOME"] == "" || vars["GOCACHE"] == "" || vars["TMPDIR"] != vars["TMP"] || vars["TMP"] != vars["TEMP"] {
			t.Error("incomplete CLI environment isolation")
		}
		for _, run := range []func(*testing.T, string, string, []string, ...string) (string, string, int){runCLI, runSubprocess} {
			out, stderr, code := run(t, project, state, nil, "git", "tag", "--no-push", "-y")
			if code != 0 || !strings.Contains(out, head[:7]) {
				t.Errorf("isolation: exit %d, %s%s", code, out, stderr)
			}
			if os.Getenv("GIT_DIR") != locator || os.Getenv("GIT_CEILING_DIRECTORIES") != root {
				t.Error("invocation leaked its Git environment")
			}
		}
	})
	untouched()
}

func TestCommandProcessBoundary(t *testing.T) {
	workDir := t.TempDir()
	stdout, stderr, code := runSubprocess(t, workDir, canonicalTempDir(t), nil, "version")
	if code != 0 {
		t.Fatalf("version exit = %d, stderr = %q", code, stderr)
	}
	if stdout == "" {
		t.Fatal("version printed nothing to the real stdout")
	}
	_, stderr, code = runSubprocess(t, workDir, canonicalTempDir(t), nil, "build", "--no-such-flag")
	if code != 2 {
		t.Fatalf("usage error exit = %d, want 2 (stderr %q)", code, stderr)
	}
	if !strings.Contains(stderr, "unknown flag") {
		t.Fatalf("usage error did not reach the real stderr: %q", stderr)
	}
}
