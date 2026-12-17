package repo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func initRepoWithTag(t *testing.T, tag string, files map[string]string) string {
	t.Helper()
	requireGit(t)
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test")
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "init")
	if tag != "" {
		runGit(t, dir, "tag", tag)
	}
	return dir
}

func TestSourceStoreInPlaceMaterializeAndWouldMaterialize(t *testing.T) {
	depsDir := t.TempDir()
	cacheDir := t.TempDir()
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "hello.c"), []byte("int x = 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}

	store := NewSourceStore(depsDir, cacheDir)
	spec := SourceSpec{
		Kind:    SourceSpecInPlace,
		Key:     "//app",
		InPlace: localDir,
	}
	if store.WouldMaterialize(spec) {
		t.Fatal("InPlace SourceSpec must not report WouldMaterialize=true")
	}
	handle, err := store.Materialize(spec)
	if err != nil {
		t.Fatalf("Materialize(InPlace): %v", err)
	}
	if handle.Dir != localDir || handle.Materialized {
		t.Fatalf("handle = %+v, want Dir=%q Materialized=false", handle, localDir)
	}
}

func TestSourceStoreGitLayoutAndRelease(t *testing.T) {
	upstream := initRepoWithTag(t, "v1.0.0", map[string]string{"main.c": "int main(){return 0;}\n"})
	depsDir := t.TempDir()
	cacheDir := t.TempDir()
	store := NewSourceStore(depsDir, cacheDir)

	for _, key := range []string{"native/mod", "official/zlib", "native/mod/third/lvgl", "//third/demo"} {
		t.Run(key, func(t *testing.T) {
			spec := SourceSpec{
				Kind:    SourceSpecGit,
				Key:     key,
				URLs:    []string{upstream},
				Version: "1.0.0",
				Ref:     "v1.0.0",
			}
			if !store.WouldMaterialize(spec) {
				t.Fatal("fresh Git spec must report WouldMaterialize=true")
			}
			handle, err := store.Materialize(spec)
			if err != nil {
				t.Fatalf("Materialize(%s): %v", key, err)
			}
			if !handle.Materialized || handle.Commit == "" {
				t.Fatalf("handle = %+v, want Materialized=true and non-empty Commit", handle)
			}

			// Unified layout: <depsDir>/src/<canonical-key>/ and sibling <depsDir>/src/<canonical-key>.state.json (or state.json inside tree dir).
			wantDir := store.SourceDir(key)
			if handle.Dir != wantDir {
				t.Fatalf("handle.Dir = %q, want %q", handle.Dir, wantDir)
			}
			if !strings.HasPrefix(handle.Dir, filepath.Join(depsDir, "src")+string(filepath.Separator)) {
				t.Fatalf("handle.Dir = %q, want under <depsDir>/src/", handle.Dir)
			}
			if _, err := os.Stat(filepath.Join(handle.Dir, "main.c")); err != nil {
				t.Fatalf("materialized file missing: %v", err)
			}
			if store.WouldMaterialize(spec) {
				t.Fatal("reusable Git spec should report WouldMaterialize=false")
			}

			// Second materialize reuses without network.
			second, err := store.Materialize(spec)
			if err != nil {
				t.Fatalf("second Materialize(%s): %v", key, err)
			}
			if second.Materialized || second.Commit != handle.Commit || second.Dir != handle.Dir {
				t.Fatalf("second = %+v, want reused %+v", second, handle)
			}

			// Create an output file under out/ to verify ReleaseSource preserves outputs.
			outDir := store.OutputDir(key)
			outFile := filepath.Join(outDir, "key1", "build", "obj.o")
			if err := os.MkdirAll(filepath.Dir(outFile), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(outFile, []byte("obj"), 0644); err != nil {
				t.Fatal(err)
			}

			if err := store.Release(key, ReleaseSource); err != nil {
				t.Fatalf("Release(ReleaseSource): %v", err)
			}
			if _, err := os.Stat(handle.Dir); !os.IsNotExist(err) {
				t.Fatalf("source dir survived ReleaseSource: %v", err)
			}
			if _, err := os.Stat(outFile); err != nil {
				t.Fatalf("ReleaseSource removed output file: %v", err)
			}

			if err := store.Release(key, ReleaseOutputs); err != nil {
				t.Fatalf("Release(ReleaseOutputs): %v", err)
			}
			if _, err := os.Stat(outFile); !os.IsNotExist(err) {
				t.Fatalf("output file survived ReleaseOutputs: %v", err)
			}
		})
	}
}

func TestSourceStoreSeparatesLocalRootAndRootMember(t *testing.T) {
	store := NewSourceStore(t.TempDir(), t.TempDir())
	for _, key := range []string{"//", "//root"} {
		url := initRepoWithTag(t, "v1.0.0", map[string]string{"owner.txt": key})
		_, err := store.Materialize(SourceSpec{Kind: SourceSpecGit, Key: key, URLs: []string{url}, Ref: "v1.0.0"})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"//", "//root"} {
		got, err := os.ReadFile(filepath.Join(store.SourceDir(key), "owner.txt"))
		if err != nil || string(got) != key {
			t.Errorf("source for %s contains %q, err=%v", key, got, err)
		}
	}
}

func TestSourceStoreOfflineObjectCacheReuse(t *testing.T) {
	upstream := initRepoWithTag(t, "v1.0.0", map[string]string{"a.txt": "v1\n"})
	cacheDir := t.TempDir()

	// Warm the shared object cache in workspace 1.
	store1 := NewSourceStore(t.TempDir(), cacheDir)
	spec := SourceSpec{
		Kind:    SourceSpecGit,
		Key:     "official/demo",
		URLs:    []string{upstream},
		Version: "1.0.0",
		Ref:     "v1.0.0",
	}
	h1, err := store1.Materialize(spec)
	if err != nil {
		t.Fatalf("warm Materialize: %v", err)
	}

	// Materialize offline in workspace 2 using the cached commit.
	store2 := NewSourceStore(t.TempDir(), cacheDir)
	offlineSpec := SourceSpec{
		Kind:    SourceSpecGit,
		Key:     "official/demo",
		URLs:    []string{upstream},
		Version: "1.0.0",
		Ref:     "v1.0.0",
		Commit:  h1.Commit,
		Offline: true,
	}
	h2, err := store2.Materialize(offlineSpec)
	if err != nil {
		t.Fatalf("offline Materialize: %v", err)
	}
	if h2.Commit != h1.Commit {
		t.Fatalf("offline commit = %q, want %q", h2.Commit, h1.Commit)
	}
}

func TestCanonicalSourceKeyIsStableAndEscapesMembers(t *testing.T) {
	for _, tc := range []struct{ key, want string }{
		{"//app", "local/" + canonicalSegment("app")},
		{"native/root", "native/root"},
		{NativeMemberSourceKey("native/root"), "native/root__" + canonicalSegment("")},
		{NativeMemberSourceKey("native/root/root"), "native/root__" + canonicalSegment("root")},
		{"native/root/a/b", "native/root__" + canonicalSegment("a/b")},
		{"local/foo", "local/foo"},
		{"local/foo/bar", "local/foo__" + canonicalSegment("bar")},
		{"..", ".."},
	} {
		if got := CanonicalSourceKey(tc.key); got != tc.want {
			t.Errorf("CanonicalSourceKey(%q) = %q, want %q", tc.key, got, tc.want)
		}
	}
	localKey := CanonicalSourceKey("//app")
	if strings.Contains(localKey, "..") || !strings.HasPrefix(localKey, "local/") {
		t.Fatalf("local package key %q must stay inside local/", localKey)
	}
	if again := CanonicalSourceKey("//app"); again != localKey {
		t.Fatalf("canonical key is not stable: %q vs %q", localKey, again)
	}
}
