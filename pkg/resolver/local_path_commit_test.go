package resolver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/repo"
)

func writePathModuleFiles(t *testing.T, dir string) {
	t.Helper()
	writeProjectFiles(t, dir, map[string]string{
		"vmake.json":    `{"exports": {"core": "//core"}}`,
		"core/build.go": emptyPackageMain,
	})
}

func initPathModuleGit(t *testing.T, dir string) string {
	t.Helper()
	gitCmd(t, dir, "init", "-q", "-b", "main")
	gitCmd(t, dir, "config", "user.email", "test@example.com")
	gitCmd(t, dir, "config", "user.name", "test")
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-q", "-m", "init")
	out := gitCmdOutput(t, dir, "rev-parse", "HEAD")
	return out
}

func gitCmdOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func symlinksAvailable(t *testing.T) bool {
	t.Helper()
	if fs.SymlinksSupported() {
		return true
	}
	t.Skip("symlinks unavailable")
	return false
}

func writeExternalPathModuleProject(t *testing.T, root, modulePath string) string {
	t.Helper()
	project := filepath.Join(root, "app")
	writeProjectFiles(t, project, map[string]string{
		"vmake.json": fmt.Sprintf(`{
			"roots": ["//firmware"],
			"modules": {"example/sdk": {"path": %q}}
		}`, modulePath),
		"firmware/build.go": requirePackageMain("example/sdk/core"),
	})
	return project
}

func resolvePathModuleCommit(t *testing.T, project string) (string, error) {
	t.Helper()
	r := NewResolver(nil, filepath.Join(project, ".vmake_deps"))
	defer r.Close()
	if err := r.ResolveProject(project, nil); err != nil {
		return "", err
	}
	return r.Graph().Containers["example/sdk"].Commit, nil
}

func TestLocalPathModuleExternalCommitMatrix(t *testing.T) {
	t.Run("independent external root", func(t *testing.T) {
		root := canonicalTempDir(t)
		sdk := filepath.Join(root, "sdk")
		writePathModuleFiles(t, sdk)
		head := initPathModuleGit(t, sdk)
		project := writeExternalPathModuleProject(t, root, "../sdk")
		got, err := resolvePathModuleCommit(t, project)
		if err != nil {
			t.Fatal(err)
		}
		if got != head {
			t.Fatalf("commit = %q, want %q", got, head)
		}
	})

	t.Run("non-git directory", func(t *testing.T) {
		root := canonicalTempDir(t)
		writePathModuleFiles(t, filepath.Join(root, "sdk"))
		project := writeExternalPathModuleProject(t, root, "../sdk")
		got, err := resolvePathModuleCommit(t, project)
		if err != nil {
			t.Fatal(err)
		}
		if got != "local-path" {
			t.Fatalf("commit = %q, want local-path", got)
		}
	})

	t.Run("nested subdirectory never inherits outer HEAD", func(t *testing.T) {
		root := canonicalTempDir(t)
		outer := filepath.Join(root, "outer")
		writeProjectFiles(t, outer, map[string]string{"note": "outer"})
		initPathModuleGit(t, outer)
		sdk := filepath.Join(outer, "nested", "sdk")
		writePathModuleFiles(t, sdk)
		project := writeExternalPathModuleProject(t, root, "../outer/nested/sdk")
		got, err := resolvePathModuleCommit(t, project)
		if err != nil {
			t.Fatal(err)
		}
		if got != "local-path" {
			t.Fatalf("commit = %q, want local-path", got)
		}
	})

	t.Run("project inside outer repository", func(t *testing.T) {
		root := canonicalTempDir(t)
		outer := filepath.Join(root, "outer")
		writeProjectFiles(t, outer, map[string]string{"note": "outer"})
		initPathModuleGit(t, outer)
		project := filepath.Join(outer, "app")
		writeProjectFiles(t, project, map[string]string{
			"vmake.json":               `{"roots": ["//firmware"], "modules": {"example/sdk": {"path": "vendor/sdk"}}}`,
			"firmware/build.go":        requirePackageMain("example/sdk/core"),
			"vendor/sdk/vmake.json":    `{"exports": {"core": "//core"}}`,
			"vendor/sdk/core/build.go": emptyPackageMain,
		})
		got, err := resolvePathModuleCommit(t, project)
		if err != nil {
			t.Fatal(err)
		}
		if got != "local-path" {
			t.Fatalf("commit = %q, want local-path", got)
		}
	})

	t.Run("unborn HEAD", func(t *testing.T) {
		root := canonicalTempDir(t)
		sdk := filepath.Join(root, "sdk")
		writePathModuleFiles(t, sdk)
		gitCmd(t, sdk, "init", "-q", "-b", "main")
		project := writeExternalPathModuleProject(t, root, "../sdk")
		got, err := resolvePathModuleCommit(t, project)
		if err != nil {
			t.Fatal(err)
		}
		if got != "local-path" {
			t.Fatalf("commit = %q, want local-path", got)
		}
	})

	t.Run("corrupt HEAD", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			corrupt func(t *testing.T, sdk string)
			wantErr bool
		}{
			{
				name: "malformed HEAD",
				corrupt: func(t *testing.T, sdk string) {
					if err := os.WriteFile(filepath.Join(sdk, ".git", "HEAD"), []byte("garbage\n"), 0644); err != nil {
						t.Fatal(err)
					}
				},
				wantErr: true,
			},
			{
				name: "corrupt branch ref",
				corrupt: func(t *testing.T, sdk string) {
					if err := os.WriteFile(filepath.Join(sdk, ".git", "refs", "heads", "main"), []byte("not-a-sha\n"), 0644); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name: "corrupt loose object",
				corrupt: func(t *testing.T, sdk string) {
					head := gitCmdOutput(t, sdk, "rev-parse", "HEAD")
					objectPath := filepath.Join(sdk, ".git", "objects", head[:2], head[2:])
					if err := os.Chmod(objectPath, 0644); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(objectPath, []byte("garbage"), 0644); err != nil {
						t.Fatal(err)
					}
				},
				wantErr: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := canonicalTempDir(t)
				sdk := filepath.Join(root, "sdk")
				writePathModuleFiles(t, sdk)
				initPathModuleGit(t, sdk)
				tc.corrupt(t, sdk)
				project := writeExternalPathModuleProject(t, root, "../sdk")
				got, err := resolvePathModuleCommit(t, project)
				if tc.wantErr {
					if err == nil || strings.Contains(got, "local-path") {
						t.Fatalf("commit = %q, err = %v; want error", got, err)
					}
					if !strings.Contains(err.Error(), sdk) || !strings.Contains(err.Error(), "exit 128") {
						t.Fatalf("error %q does not include target path and exit code", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if got != "local-path" {
					t.Fatalf("commit = %q, want local-path", got)
				}
			})
		}
	})

	t.Run("symlink to independent root", func(t *testing.T) {
		if !symlinksAvailable(t) {
			return
		}
		root := canonicalTempDir(t)
		sdk := filepath.Join(root, "sdk")
		writePathModuleFiles(t, sdk)
		head := initPathModuleGit(t, sdk)
		link := filepath.Join(root, "sdk-link")
		if err := os.Symlink(sdk, link); err != nil {
			t.Fatal(err)
		}
		project := writeExternalPathModuleProject(t, root, "../sdk-link")
		got, err := resolvePathModuleCommit(t, project)
		if err != nil {
			t.Fatal(err)
		}
		if got != head {
			t.Fatalf("commit = %q, want %q", got, head)
		}
	})

	t.Run("symlink to nested external subdirectory", func(t *testing.T) {
		if !symlinksAvailable(t) {
			return
		}
		root := canonicalTempDir(t)
		outer := filepath.Join(root, "outer")
		writeProjectFiles(t, outer, map[string]string{"note": "outer"})
		initPathModuleGit(t, outer)
		sdk := filepath.Join(outer, "nested", "sdk")
		writePathModuleFiles(t, sdk)
		link := filepath.Join(root, "sdk-link")
		if err := os.Symlink(sdk, link); err != nil {
			t.Fatal(err)
		}
		project := writeExternalPathModuleProject(t, root, "../sdk-link")
		got, err := resolvePathModuleCommit(t, project)
		if err != nil {
			t.Fatal(err)
		}
		if got != "local-path" {
			t.Fatalf("commit = %q, want local-path", got)
		}
	})

	t.Run("broken symlink", func(t *testing.T) {
		if !symlinksAvailable(t) {
			return
		}
		root := canonicalTempDir(t)
		link := filepath.Join(root, "sdk-link")
		if err := os.Symlink(filepath.Join(root, "missing"), link); err != nil {
			t.Fatal(err)
		}
		project := writeExternalPathModuleProject(t, root, "../sdk-link")
		if _, err := resolvePathModuleCommit(t, project); err == nil {
			t.Fatal("broken symlink path module should be rejected")
		}
	})

	t.Run("linked worktree", func(t *testing.T) {
		root := canonicalTempDir(t)
		main := filepath.Join(root, "sdk")
		writePathModuleFiles(t, main)
		head := initPathModuleGit(t, main)
		linked := filepath.Join(root, "sdk-linked")
		gitCmd(t, main, "worktree", "add", "--detach", "-q", linked)
		project := writeExternalPathModuleProject(t, root, "../sdk-linked")
		got, err := resolvePathModuleCommit(t, project)
		if err != nil {
			t.Fatal(err)
		}
		if got != head {
			t.Fatalf("commit = %q, want %q", got, head)
		}
	})

	t.Run("unsafe external metadata", func(t *testing.T) {
		root := canonicalTempDir(t)
		other := filepath.Join(root, "other")
		writeProjectFiles(t, other, map[string]string{"note": "other"})
		initPathModuleGit(t, other)
		sdk := filepath.Join(root, "sdk")
		writePathModuleFiles(t, sdk)
		if err := os.WriteFile(filepath.Join(sdk, ".git"), []byte("gitdir: ../other/.git\n"), 0644); err != nil {
			t.Fatal(err)
		}
		project := writeExternalPathModuleProject(t, root, "../sdk")
		if _, err := resolvePathModuleCommit(t, project); err == nil || !strings.Contains(err.Error(), "refusing Git metadata") {
			t.Fatalf("unsafe external metadata error = %v", err)
		}
	})

	t.Run("unsafe linked worktree backlink", func(t *testing.T) {
		root := canonicalTempDir(t)
		main := filepath.Join(root, "sdk")
		writePathModuleFiles(t, main)
		initPathModuleGit(t, main)
		linked := filepath.Join(root, "sdk-linked")
		gitCmd(t, main, "worktree", "add", "--detach", "-q", linked)
		gitDir := gitCmdOutput(t, linked, "rev-parse", "--absolute-git-dir")
		if err := os.WriteFile(filepath.Join(gitDir, "gitdir"), []byte("../wrong\n"), 0644); err != nil {
			t.Fatal(err)
		}
		project := writeExternalPathModuleProject(t, root, "../sdk-linked")
		if _, err := resolvePathModuleCommit(t, project); err == nil || !strings.Contains(err.Error(), "refusing Git metadata") {
			t.Fatalf("unsafe backlink error = %v", err)
		}
	})
}

func TestRemoteContainerRejectsEscapingPathModule(t *testing.T) {
	bare := writeContainerRepo(t, map[string]string{
		"vmake.json": `{"modules": {"example/sdk": {"path": "../escape"}}}`,
		"build.go":   requirePackageMain("example/sdk/core"),
	})
	reposDir, depsDir, cacheDir := canonicalTempDir(t), canonicalTempDir(t), canonicalTempDir(t)
	mgr := repo.NewRepoManager(reposDir)
	if err := mgr.AddNative("testnative", strings.TrimSuffix(bare, "mother.git")+"{name}.git"); err != nil {
		t.Fatal(err)
	}
	writePathModuleFiles(t, filepath.Join(depsDir, "src", "testnative", "mother", "escape"))
	r := newTrustedTestResolver(mgr, depsDir)
	r.SetSourceManager(repo.NewSourceManager(depsDir, cacheDir))
	defer r.Close()
	project := writeLocalProject(t, map[string]string{"testnative/mother": "*"}, nil, "testnative/mother")
	err := r.ResolveProject(project, nil)
	if err == nil || !strings.Contains(err.Error(), "escapes parent container") {
		t.Fatalf("expected remote path module escape rejection, got %v", err)
	}
}
