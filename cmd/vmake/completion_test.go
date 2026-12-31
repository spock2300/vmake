package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/plugin"
	"github.com/spock2300/vmake/pkg/repo"
)

func TestCompletionGenerateAndErrors(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		stdout, stderr, code := runCLI(t, dir, state, nil, "completion", shell)
		if code != 0 || stderr != "" || len(stdout) < 50 || !strings.Contains(stdout, "vmake") {
			t.Errorf("completion %s exit=%d stderr=%q stdout=%q", shell, code, stderr, stdout)
		}
	}
	stdout, stderr, code := runCLI(t, dir, state, nil, "completion", "tcsh")
	if code == 0 || !strings.Contains(stdout+stderr, "unsupported shell") {
		t.Fatalf("unsupported completion exit=%d out=%q err=%q", code, stdout, stderr)
	}
}

func TestCompletionInstallShells(t *testing.T) {
	cases := []struct {
		name       string
		env        []string
		args       []string
		profile    string
		shell      string
		checkZshrc bool
	}{
		{name: "bash-detected", env: []string{"SHELL=/bin/bash"}, args: []string{"completion", "install"}, profile: filepath.Join(".local", "share", "bash-completion", "completions", "vmake")},
		{name: "fish-override", env: []string{"SHELL=/bin/bash"}, args: []string{"completion", "install", "--shell", "fish"}, profile: filepath.Join(".config", "fish", "completions", "vmake.fish")},
		{name: "zsh-detected", env: []string{"SHELL=/usr/bin/zsh"}, args: []string{"completion", "install"}, profile: filepath.Join(".zsh", "completions", "_vmake"), checkZshrc: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := canonicalTempDir(t)
			state := canonicalTempDir(t)
			if tc.checkZshrc {
				if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("export KEEP=1\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			env := append([]string{"HOME=" + home, "USERPROFILE=" + home}, tc.env...)
			stdout, stderr, code := runCLI(t, canonicalTempDir(t), state, env, tc.args...)
			if code != 0 || !strings.Contains(stdout, "Installed") {
				t.Fatalf("install exit=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
			data, err := os.ReadFile(filepath.Join(home, tc.profile))
			if err != nil || len(data) == 0 {
				t.Fatalf("profile %s: %v", tc.profile, err)
			}
			if tc.checkZshrc {
				zshrc, err := os.ReadFile(filepath.Join(home, ".zshrc"))
				if err != nil {
					t.Fatal(err)
				}
				line := "fpath=(~/.zsh/completions $fpath)"
				if strings.Count(string(zshrc), line) != 1 || !strings.Contains(string(zshrc), "export KEEP=1") {
					t.Fatalf("zshrc = %q", zshrc)
				}
				stdout, stderr, code = runCLI(t, canonicalTempDir(t), state, env, tc.args...)
				if code != 0 || strings.Contains(stdout, "Added fpath entry") {
					t.Fatalf("second zsh install exit=%d stdout=%q stderr=%q", code, stdout, stderr)
				}
				zshrc, _ = os.ReadFile(filepath.Join(home, ".zshrc"))
				if strings.Count(string(zshrc), line) != 1 {
					t.Fatalf("zshrc duplicated line: %q", zshrc)
				}
			}
		})
	}
	home := canonicalTempDir(t)
	state := canonicalTempDir(t)
	_, stderr, code := runCLI(t, canonicalTempDir(t), state, []string{"HOME=" + home, "USERPROFILE=" + home}, "completion", "install", "--shell", "powershell")
	if code == 0 || !strings.Contains(stderr, "unsupported shell") {
		t.Fatalf("powershell install exit=%d stderr=%q", code, stderr)
	}
}

func TestCompletionHelpersAndCandidates(t *testing.T) {
	t.Setenv("SHELL", "/usr/bin/zsh")
	if got := detectShell(""); got != "zsh" {
		t.Fatalf("detectShell = %q", got)
	}
	if got := detectShell("fish"); got != "fish" {
		t.Fatalf("detectShell override = %q", got)
	}

	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	if ensureLineInFile(missing, "line") {
		t.Fatal("ensureLineInFile reported change for missing file")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("ensureLineInFile created missing file: %v", err)
	}
	rc := filepath.Join(dir, "rc")
	if err := os.WriteFile(rc, []byte("keep\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if !ensureLineInFile(rc, "line") {
		t.Fatal("ensureLineInFile did not append")
	}
	if ensureLineInFile(rc, "line") {
		t.Fatal("ensureLineInFile repeated append")
	}
	data, _ := os.ReadFile(rc)
	if !strings.Contains(string(data), "keep") || strings.Count(string(data), "line") != 1 {
		t.Fatalf("rc content = %q", data)
	}
	if ensureLineInFile(dir, "line") {
		t.Fatal("ensureLineInFile accepted a directory")
	}
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	if got := homeDir(); got != dir {
		t.Fatalf("homeDir = %q, want %q", got, dir)
	}

	values, directive := completeStatic("a", "b")(nil, nil, "")
	if len(values) != 2 || directive == 0 {
		t.Fatalf("completeStatic = %v %v", values, directive)
	}
	names, directive := completeSliceField([]string{"one", "two"}, func(s string) string { return s })
	if strings.Join(names, ",") != "one,two" || directive == 0 {
		t.Fatalf("completeSliceField = %v %v", names, directive)
	}

	state := canonicalTempDir(t)
	project := canonicalTempDir(t)
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{}`)
	if err := os.Mkdir(filepath.Join(project, ".vmake"), 0755); err != nil {
		t.Fatal(err)
	}
	writeExtensionFile(t, filepath.Join(project, "build.go"), "package main\n")
	app, _, _ := newTestApp(runEnv{VmakeDir: state})
	t.Cleanup(func() {
		defaultVmakeDir = defaultVmakeHomeDir()
		vmakeDir = defaultVmakeDir
	})
	if app == nil {
		t.Fatal("newTestApp returned nil")
	}
	// Repositories and extension directories back the completion helpers.
	writeExtensionFile(t, filepath.Join(state, "repos", "official", "packages", "f", "foo", "build.go"), "package main\n")
	writeExtensionFile(t, filepath.Join(state, "repos", "native", "repo.json"), `{"type":"native","url":"file:///tmp/{name}.git"}`)
	if err := os.MkdirAll(filepath.Join(state, "extensions", "extrepo"), 0755); err != nil {
		t.Fatal(err)
	}
	repoNames, _ := completeRepoName(nil, nil, "")
	if strings.Join(repoNames, ",") != "native,official" {
		t.Fatalf("completeRepoName = %v", repoNames)
	}
	extNames, _ := completeExtRepoName(nil, nil, "")
	if strings.Join(extNames, ",") != "extrepo" {
		t.Fatalf("completeExtRepoName = %v", extNames)
	}
	if got := plugin.NewManager(vmakeDir).ListRepos(); len(got) != 1 || got[0].Name != "extrepo" {
		t.Fatalf("plugin ListRepos = %+v", got)
	}
	if got := repo.NewRepoManager(getReposDir()).ListInfo(); len(got) != 2 {
		t.Fatalf("repo ListInfo = %+v", got)
	}
	toolchains, directive := app.completeToolchain(nil, nil, "")
	if directive != cobra.ShellCompDirectiveNoFileComp || len(toolchains) == 0 {
		t.Fatalf("completeToolchain = %v, %v", toolchains, directive)
	}

	writeExtensionFile(t, filepath.Join(project, ".vmake_deps", "src", "native", "pkg", "src", "build.go"), "package main\n")
	writeExtensionFile(t, filepath.Join(project, ".vmake_deps", "src", "owner", "dep", "src", "vmake.json"), "{}\n")
	writeExtensionFile(t, filepath.Join(project, ".vmake_deps", "out", filepath.FromSlash(repo.CanonicalSourceKey("cached/lib/member")), "0123456789abcdef", "build", "x.o"), "x")
	writeExtensionFile(t, filepath.Join(project, ".vmake", "local.json"), `{"links":{"native/linked":"/tmp/linked-mod"}}`)
	t.Chdir(project)
	catalogRefs, _ := app.completeCatalogPkgRef(nil, nil, "")
	if !strings.Contains(strings.Join(catalogRefs, ","), "official/foo") || !strings.Contains(strings.Join(catalogRefs, ","), "native/pkg") {
		t.Fatalf("completeCatalogPkgRef = %v", catalogRefs)
	}
	pkgRefs, _ := app.completePkgRef(nil, nil, "")
	for _, want := range []string{"native/pkg", "owner/dep", "cached/lib"} {
		if !strings.Contains(strings.Join(pkgRefs, ","), want) {
			t.Fatalf("completePkgRef = %v, missing %q", pkgRefs, want)
		}
	}
	linkedRefs, _ := app.completeLinkedPkgRef(nil, nil, "")
	if strings.Join(linkedRefs, ",") != "native/linked" {
		t.Fatalf("completeLinkedPkgRef = %v, want [native/linked]", linkedRefs)
	}
	var buf bytes.Buffer
	app.generateCompletion("fish", &buf)
	if buf.Len() == 0 {
		t.Fatal("generateCompletion produced no output")
	}
}
