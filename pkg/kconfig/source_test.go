package kconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeKFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSourceCycles(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		chain string
	}{
		{
			name:  "self",
			files: map[string]string{"Kconfig": "source \"Kconfig\"\n"},
			chain: "Kconfig -> Kconfig",
		},
		{
			name: "two source files",
			files: map[string]string{
				"Kconfig":   "source \"a/Kconfig\"\n",
				"a/Kconfig": "source \"Kconfig\"\n",
			},
			chain: "Kconfig -> a/Kconfig -> Kconfig",
		},
		{
			name: "rsource cycle",
			files: map[string]string{
				"Kconfig":   "rsource \"a/Kconfig\"\n",
				"a/Kconfig": "rsource \"../Kconfig\"\n",
			},
			chain: "Kconfig -> a/Kconfig -> Kconfig",
		},
		{
			name: "osource cycle",
			files: map[string]string{
				"Kconfig":   "osource \"a/Kconfig\"\n",
				"a/Kconfig": "osource \"Kconfig\"\n",
			},
			chain: "Kconfig -> a/Kconfig -> Kconfig",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeKFiles(t, dir, tc.files)
			_, err := Load(Inputs{Repo: dir})
			if err == nil {
				t.Fatal("Load succeeded on a source cycle")
			}
			if !strings.Contains(err.Error(), "cycle") {
				t.Errorf("error = %v, want cycle", err)
			}
			if !strings.Contains(err.Error(), tc.chain) {
				t.Errorf("error = %v, want chain %q", err, tc.chain)
			}
			if !strings.Contains(err.Error(), "Kconfig:1") {
				t.Errorf("error = %v, want source file and line", err)
			}
		})
	}
}

func TestSourceDepthLimit(t *testing.T) {
	dir := t.TempDir()
	writeKFiles(t, dir, map[string]string{"Kconfig": "source \"d1/Kconfig\"\n"})
	for i := 1; i <= 65; i++ {
		body := fmt.Sprintf("source \"d%d/Kconfig\"\n", i+1)
		if i == 65 {
			body = "config DEEP\n\tbool \"deep\"\n"
		}
		writeKFiles(t, dir, map[string]string{fmt.Sprintf("d%d/Kconfig", i): body})
	}
	_, err := Load(Inputs{Repo: dir})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "depth") {
		t.Fatalf("depth error = %v", err)
	}
}

func TestSourceFileLimit(t *testing.T) {
	dir := t.TempDir()
	writeKFiles(t, dir, map[string]string{
		"Kconfig":      strings.Repeat("source \"leaf/Kconfig\"\n", 10001),
		"leaf/Kconfig": "config LEAF\n\tbool \"leaf\"\n",
	})
	_, err := Load(Inputs{Repo: dir})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "limit") {
		t.Fatalf("file limit error = %v", err)
	}
}

func TestSourceRejectsEscapes(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	writeKFiles(t, outsideDir, map[string]string{"Kconfig": "config OUTSIDE\n\tbool \"outside\"\n\tdefault y\n"})
	outside := filepath.Join(outsideDir, "Kconfig")
	cases := []struct {
		name, text, want string
	}{
		{"relative escape", "source \"../outside/Kconfig\"\n", "escapes"},
		{"absolute path", fmt.Sprintf("source %q\n", filepath.ToSlash(outside)), "relative"},
		{"windows path", "source 'C:\\\\outside\\\\Kconfig'\n", "repository"},
		{"nul path", "source \"bad\x00Kconfig\"\n", "control"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeKFiles(t, repo, map[string]string{"Kconfig": tc.text})
			_, err := Load(Inputs{Repo: repo})
			if err == nil {
				t.Fatal("Load accepted an escaping source path")
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), "Kconfig:1") {
				t.Errorf("error = %v, want source file and line", err)
			}
		})
	}

	writeKFiles(t, repo, map[string]string{"Kconfig": "source \"../outside/Kconfig\"\n"})
	if _, err := Load(Inputs{Repo: repo}); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("escaping source error = %v", err)
	}
}

func TestSourceRejectsSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		link := filepath.Join(t.TempDir(), "probe")
		if err := os.Symlink("target", link); err != nil {
			t.Skip("symlinks are unavailable")
		}
	}
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "links"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.Kconfig")
	if err := os.WriteFile(outside, []byte("config OUTSIDE\n\tbool \"outside\"\n\tdefault y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "leak.Kconfig")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "links", "leak.Kconfig")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	missingOutside := filepath.Join(root, "missing-outside.Kconfig")
	if err := os.Symlink(missingOutside, filepath.Join(repo, "dangling.Kconfig")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	for _, text := range []string{"source \"leak.Kconfig\"\n", "source \"links/*.Kconfig\"\n", "source \"dangling.Kconfig\"\n"} {
		writeKFiles(t, repo, map[string]string{"Kconfig": text})
		_, err := Load(Inputs{Repo: repo})
		if err == nil || !strings.Contains(err.Error(), "escapes") || !strings.Contains(err.Error(), "repository") {
			t.Fatalf("symlink escape for %q: err = %v", text, err)
		}
		if !strings.Contains(err.Error(), "Kconfig:1") {
			t.Errorf("error = %v, want source file and line", err)
		}
	}
}

func TestSourceAllowsInternalIncludes(t *testing.T) {
	repo := t.TempDir()
	writeKFiles(t, repo, map[string]string{
		"Kconfig": `source "sub/Kconfig"
osource "missing/Kconfig"
orsource "missing-rs/Kconfig"
source "glob/*/Kconfig"
rsource "rootrel/Kconfig"
`,
		"sub/Kconfig":       "rsource \"child/Kconfig\"\nconfig SUB\n\tbool \"sub\"\n",
		"sub/child/Kconfig": "config CHILD\n\tbool \"child\"\n",
		"glob/a/Kconfig":    "config GLOBA\n\tbool \"a\"\n",
		"glob/b/Kconfig":    "config GLOBB\n\tbool \"b\"\n",
		"rootrel/Kconfig":   "config ROOTREL\n\tbool \"rootrel\"\n",
	})
	m, err := Load(Inputs{Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SUB", "CHILD", "GLOBA", "GLOBB", "ROOTREL"} {
		if _, ok := m.Resolved()[name]; !ok {
			t.Errorf("missing symbol %s from resolved %v", name, m.Resolved())
		}
	}
}

func TestRootKconfigSymlinkEscapeRejected(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside.Kconfig")
	if err := os.WriteFile(outside, []byte("config LEAKED\n\tbool \"leaked\"\n\tdefault y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "Kconfig")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	_, err := Load(Inputs{Repo: repo})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "escape") || !strings.Contains(err.Error(), "repository") {
		t.Fatalf("Load err = %v, want repository escape", err)
	}

	repoChain := filepath.Join(root, "repo-chain")
	if err := os.MkdirAll(repoChain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("link", filepath.Join(repoChain, "Kconfig")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repoChain, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(Inputs{Repo: repoChain}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "escape") {
		t.Fatalf("Load symlink chain err = %v, want repository escape", err)
	}
	repoDangling := filepath.Join(root, "repo-dangling")
	if err := os.MkdirAll(repoDangling, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "missing-outside.Kconfig"), filepath.Join(repoDangling, "Kconfig")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(Inputs{Repo: repoDangling}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "escape") {
		t.Fatalf("Load dangling symlink err = %v, want repository escape", err)
	}

	repoLoop := filepath.Join(root, "repo-loop")
	if err := os.MkdirAll(repoLoop, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("b", filepath.Join(repoLoop, "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a", filepath.Join(repoLoop, "b")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a", filepath.Join(repoLoop, "Kconfig")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(Inputs{Repo: repoLoop}); err == nil {
		t.Fatal("Load accepted a Kconfig symlink loop")
	}

	repoInternal := filepath.Join(root, "repo-internal")
	if err := os.MkdirAll(repoInternal, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoInternal, "entry.Kconfig"), []byte("config INTERNAL\n\tbool \"internal\"\n\tdefault y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("entry.Kconfig", filepath.Join(repoInternal, "Kconfig")); err != nil {
		t.Fatal(err)
	}
	m, err := Load(Inputs{Repo: repoInternal})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Resolved()["INTERNAL"]; got != "y" {
		t.Fatalf("INTERNAL = %q, want y", got)
	}
}
