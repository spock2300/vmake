//go:build !windows

package gitboundary

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeGitBoundaryFakeGit(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$*" in
*"--show-toplevel"*)
	if [ "$FAKE_GIT_MODE" = "showfail" ]; then
		printf 'fatal: simulated permission denied\n' >&2
		exit 2
	fi
	printf '%s\n%s\n' "$FAKE_GIT_TOP" "$FAKE_GIT_DIR"
	exit 0
	;;
*"HEAD^{commit}"*)
	case "$FAKE_GIT_MODE" in
	head128)
		printf 'fatal: simulated corrupt object\n' >&2
		exit 128
		;;
	headlong)
		i=0
		while [ "$i" -lt 2000 ]; do
			printf 'x'
			i=$((i+1))
		done
		printf 'TAIL_MARKER\n' >&2
		exit 128
		;;
	head1)
		exit 1
		;;
	esac
	;;
esac
exit 3
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GIT_MODE", "")
	return bin
}

func TestGitLocalPathModuleCommitPropagatesNonExpectedFailures(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "sdk")
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(target, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	writeGitBoundaryFakeGit(t)
	t.Setenv("FAKE_GIT_TOP", target)
	t.Setenv("FAKE_GIT_DIR", filepath.Join(target, ".git"))
	t.Setenv("SECRET_TOKEN", "secret-value-should-not-leak")

	t.Run("show-toplevel failure propagates", func(t *testing.T) {
		t.Setenv("FAKE_GIT_MODE", "showfail")
		commit, ok, err := GitLocalPathModuleCommit(context.Background(), target, project)
		if err == nil || ok || commit != "" {
			t.Fatalf("result = %q, %v, %v; want error", commit, ok, err)
		}
		if !strings.Contains(err.Error(), target) || !strings.Contains(err.Error(), "exit 2") || !strings.Contains(err.Error(), "simulated permission denied") {
			t.Fatalf("error = %q, want target path, exit code and stderr summary", err)
		}
	})

	t.Run("head exit 128 propagates", func(t *testing.T) {
		t.Setenv("FAKE_GIT_MODE", "head128")
		commit, ok, err := GitLocalPathModuleCommit(context.Background(), target, project)
		if err == nil || ok || commit != "" {
			t.Fatalf("result = %q, %v, %v; want error", commit, ok, err)
		}
		if !strings.Contains(err.Error(), target) || !strings.Contains(err.Error(), "exit 128") || !strings.Contains(err.Error(), "simulated corrupt object") {
			t.Fatalf("error = %q, want target path, exit code and stderr summary", err)
		}
		if strings.Contains(err.Error(), "secret-value-should-not-leak") {
			t.Fatalf("error leaked unrelated environment: %q", err)
		}
	})

	t.Run("head stderr summary is bounded", func(t *testing.T) {
		t.Setenv("FAKE_GIT_MODE", "headlong")
		_, _, err := GitLocalPathModuleCommit(context.Background(), target, project)
		if err == nil {
			t.Fatal("long head failure was swallowed")
		}
		if strings.Contains(err.Error(), "TAIL_MARKER") || len(err.Error()) > 1024 {
			t.Fatalf("error stderr summary is not bounded (len=%d)", len(err.Error()))
		}
		if !strings.Contains(err.Error(), "...") {
			t.Fatalf("bounded error missing truncation marker: %q", err)
		}
	})

	t.Run("head exit 1 remains no commit", func(t *testing.T) {
		t.Setenv("FAKE_GIT_MODE", "head1")
		commit, ok, err := GitLocalPathModuleCommit(context.Background(), target, project)
		if err != nil || ok || commit != "" {
			t.Fatalf("result = %q, %v, %v; want local-path without error", commit, ok, err)
		}
	})

	t.Run("launch failure propagates", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		commit, ok, err := GitLocalPathModuleCommit(context.Background(), target, project)
		if err == nil || ok || commit != "" {
			t.Fatalf("result = %q, %v, %v; want launch error", commit, ok, err)
		}
		if !strings.Contains(err.Error(), target) {
			t.Fatalf("launch error = %q, want target path", err)
		}
	})
}

func gitBoundaryGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initGitBoundaryRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitBoundaryGit(t, dir, "init", "-q", "-b", "main")
	gitBoundaryGit(t, dir, "config", "user.email", "test@example.invalid")
	gitBoundaryGit(t, dir, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitBoundaryGit(t, dir, "add", "file.txt")
	gitBoundaryGit(t, dir, "commit", "-q", "-m", "init")
	return gitBoundaryGit(t, dir, "rev-parse", "HEAD")
}

func TestGitLocalPathModuleCommitRealRepositoryFailuresAndBoundaries(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("non-git and nested directories stay local-path", func(t *testing.T) {
		plain := filepath.Join(root, "plain")
		if err := os.MkdirAll(plain, 0o755); err != nil {
			t.Fatal(err)
		}
		if commit, ok, err := GitLocalPathModuleCommit(context.Background(), plain, project); err != nil || ok || commit != "" {
			t.Fatalf("non-git result = %q, %v, %v", commit, ok, err)
		}
		outer := filepath.Join(root, "outer")
		initGitBoundaryRepo(t, outer)
		nested := filepath.Join(outer, "nested", "sdk")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		if commit, ok, err := GitLocalPathModuleCommit(context.Background(), nested, project); err != nil || ok || commit != "" {
			t.Fatalf("nested result = %q, %v, %v", commit, ok, err)
		}
	})

	t.Run("valid worktree and unborn HEAD", func(t *testing.T) {
		sdk := filepath.Join(root, "sdk")
		head := initGitBoundaryRepo(t, sdk)
		got, ok, err := GitLocalPathModuleCommit(context.Background(), sdk, project)
		if err != nil || !ok || got != head {
			t.Fatalf("valid repo = %q, %v, %v; want %q", got, ok, err, head)
		}
		unborn := filepath.Join(root, "unborn")
		if err := os.MkdirAll(unborn, 0o755); err != nil {
			t.Fatal(err)
		}
		gitBoundaryGit(t, unborn, "init", "-q", "-b", "main")
		if commit, ok, err := GitLocalPathModuleCommit(context.Background(), unborn, project); err != nil || ok || commit != "" {
			t.Fatalf("unborn result = %q, %v, %v", commit, ok, err)
		}
	})

	t.Run("corrupt loose object errors", func(t *testing.T) {
		sdk := filepath.Join(root, "corrupt-object")
		head := initGitBoundaryRepo(t, sdk)
		objectPath := filepath.Join(sdk, ".git", "objects", head[:2], head[2:])
		if err := os.Chmod(objectPath, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(objectPath, []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		commit, ok, err := GitLocalPathModuleCommit(context.Background(), sdk, project)
		if err == nil || ok || commit != "" {
			t.Fatalf("corrupt object result = %q, %v, %v; want error", commit, ok, err)
		}
		if !strings.Contains(err.Error(), sdk) || !strings.Contains(err.Error(), "exit 128") {
			t.Fatalf("corrupt object error = %q, want target path and exit 128", err)
		}
	})

	t.Run("unreadable git objects errors", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("running as root cannot make objects unreadable")
		}
		sdk := filepath.Join(root, "unreadable-objects")
		initGitBoundaryRepo(t, sdk)
		objects := filepath.Join(sdk, ".git", "objects")
		if err := os.Chmod(objects, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(objects, 0o755) })
		commit, ok, err := GitLocalPathModuleCommit(context.Background(), sdk, project)
		if err == nil || ok || commit != "" {
			t.Fatalf("unreadable objects result = %q, %v, %v; want error", commit, ok, err)
		}
		if !strings.Contains(err.Error(), sdk) {
			t.Fatalf("unreadable error = %q, want target path", err)
		}
	})

	t.Run("shared metadata and broken backlink remain rejected", func(t *testing.T) {
		other := filepath.Join(root, "other")
		initGitBoundaryRepo(t, other)
		sdk := filepath.Join(root, "shared-meta")
		if err := os.MkdirAll(sdk, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sdk, ".git"), []byte("gitdir: ../other/.git\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := GitLocalPathModuleCommit(context.Background(), sdk, project); err == nil || !strings.Contains(err.Error(), "refusing Git metadata") {
			t.Fatalf("shared metadata error = %v", err)
		}
		main := filepath.Join(root, "main")
		initGitBoundaryRepo(t, main)
		linked := filepath.Join(root, "linked")
		gitBoundaryGit(t, main, "worktree", "add", "--detach", "-q", linked)
		gitDir := gitBoundaryGit(t, linked, "rev-parse", "--absolute-git-dir")
		if err := os.WriteFile(filepath.Join(gitDir, "gitdir"), []byte("../wrong\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := GitLocalPathModuleCommit(context.Background(), linked, project); err == nil || !strings.Contains(err.Error(), "refusing Git metadata") {
			t.Fatalf("broken backlink error = %v", err)
		}
	})

	t.Run("broken symlink directory is rejected", func(t *testing.T) {
		link := filepath.Join(root, "broken-link")
		if err := os.Symlink(filepath.Join(root, "missing-target"), link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if _, _, err := GitLocalPathModuleCommit(context.Background(), link, project); err == nil {
			t.Fatal("broken symlink module was accepted")
		}
	})
}
