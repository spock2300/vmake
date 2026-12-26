package build

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestObjectPathForPackageNamespaces(t *testing.T) {
	recipeA := filepath.Join(t.TempDir(), "vmake-home-a", "repos", "official", "zlib")
	recipeB := filepath.Join(t.TempDir(), "deep", "vmake-home-b", "repos", "official", "zlib")
	srcA := filepath.Join(t.TempDir(), "proj-a", ".vmake_deps", "src", "zlib")
	srcB := filepath.Join(t.TempDir(), "other", "proj-b", ".vmake_deps", "src", "zlib")
	buildA := filepath.Join(t.TempDir(), "proj-a", ".vmake_deps", "out", "build")
	buildB := filepath.Join(t.TempDir(), "other", "proj-b", ".vmake_deps", "out", "build")

	legacy, err := objectPath("official/zlib:z", "local/helper.c", recipeA)
	if err != nil {
		t.Fatal(err)
	}
	sameInRecipe, err := objectPathForPackage("official/zlib:z", "local/helper.c", recipeA, srcA, buildA)
	if err != nil {
		t.Fatal(err)
	}
	if sameInRecipe != legacy {
		t.Fatalf("in-recipe object path drifted: %q != %q", sameInRecipe, legacy)
	}

	objSrcA, err := objectPathForPackage("official/zlib:z", filepath.Join(srcA, "src", "adler32.c"), recipeA, srcA, buildA)
	if err != nil {
		t.Fatal(err)
	}
	objSrcB, err := objectPathForPackage("official/zlib:z", filepath.Join(srcB, "src", "adler32.c"), recipeB, srcB, buildB)
	if err != nil {
		t.Fatal(err)
	}
	if objSrcA != objSrcB {
		t.Fatalf("$src namespace hash leaked outer directory path: %q != %q", objSrcA, objSrcB)
	}

	objBuildA, err := objectPathForPackage("official/zlib:z", filepath.Join(buildA, "gen", "table.c"), recipeA, srcA, buildA)
	if err != nil {
		t.Fatal(err)
	}
	objBuildB, err := objectPathForPackage("official/zlib:z", filepath.Join(buildB, "gen", "table.c"), recipeB, srcB, buildB)
	if err != nil {
		t.Fatal(err)
	}
	if objBuildA != objBuildB {
		t.Fatalf("$build namespace hash leaked outer directory path: %q != %q", objBuildA, objBuildB)
	}
}

func TestRemoveFilesSymmetricAcrossRoots(t *testing.T) {
	recipeDir := t.TempDir()
	upstreamDir := t.TempDir()
	buildDir := t.TempDir()

	mustWrite := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("int x;\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(filepath.Join(recipeDir, "glue", "keep.c"))
	mustWrite(filepath.Join(recipeDir, "glue", "drop.c"))
	mustWrite(filepath.Join(upstreamDir, "src", "core.c"))
	mustWrite(filepath.Join(upstreamDir, "src", "port", "win32.c"))
	mustWrite(filepath.Join(buildDir, "gen", "good.c"))
	mustWrite(filepath.Join(buildDir, "gen", "skip.c"))

	tgt := api.NewTargetRegistry().Target("lib").SetKind(api.TargetStatic).
		AddFiles(
			"glue/*.c",
			filepath.Join(upstreamDir, "src", "**", "*.c"),
			api.BindBuildDirToken()+"/gen/*.c",
		).
		RemoveFiles(
			filepath.Join(recipeDir, "glue", "drop.c"),
			filepath.Join(upstreamDir, "src", "port", "*.c"),
			api.BindBuildDirToken()+"/gen/skip.c",
		)

	got, err := matchTargetSourceFiles(tgt, recipeDir, buildDir, false)
	if err != nil {
		t.Fatalf("matchTargetSourceFiles: %v", err)
	}
	var absGot []string
	for _, f := range got {
		absGot = append(absGot, filepath.Clean(resolveWorkPath(recipeDir, f)))
	}
	want := []string{
		filepath.Join(recipeDir, "glue", "keep.c"),
		filepath.Join(upstreamDir, "src", "core.c"),
		filepath.Join(buildDir, "gen", "good.c"),
	}
	if !reflect.DeepEqual(absGot, want) {
		t.Fatalf("matched files = %v, want %v", absGot, want)
	}
}

func TestDirectoryOutputFingerprintingAndExternalVoidVerify(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	outDir := filepath.Join(buildDir, "_install")
	consumedFile := filepath.Join(buildDir, "rootfs.stamp")

	extRuns := 0
	consRuns := 0
	termRuns := 0
	payload := "v1"
	linkDest := "busybox"

	producer := makeTargetWithDeps("busybox").
		SetKind(api.TargetVoid).
		AddOutputs(outDir).
		SetBuildFunc(func(*api.ActionContext) error {
			extRuns++
			binDir := filepath.Join(outDir, "bin")
			if err := os.MkdirAll(binDir, 0755); err != nil {
				return err
			}
			binFile := filepath.Join(binDir, "busybox")
			if prev, err := os.ReadFile(binFile); err != nil || string(prev) != payload {
				if err := os.WriteFile(binFile, []byte(payload), 0755); err != nil {
					return err
				}
			}
			shLink := filepath.Join(binDir, "sh")
			if curLink, err := os.Readlink(shLink); err == nil && curLink == linkDest {
				return nil
			}
			_ = os.Remove(shLink)
			return os.Symlink(linkDest, shLink)
		})

	consumer := makeTargetWithDeps("rootfs", ":busybox").
		SetKind(api.TargetVoid).
		AddInputs(api.BindTargetOutputTokenPrefix() + "//p:busybox#)").
		AddOutputs(consumedFile).
		SetBuildFunc(func(*api.ActionContext) error {
			consRuns++
			data, err := os.ReadFile(filepath.Join(outDir, "bin", "busybox"))
			if err != nil {
				return err
			}
			return os.WriteFile(consumedFile, data, 0644)
		})

	terminal := makeTargetWithDeps("verify", ":rootfs").
		SetKind(api.TargetVoid).
		SetBuildFunc(func(*api.ActionContext) error {
			termRuns++
			_, err := os.Stat(consumedFile)
			return err
		})

	graph, err := NewBuildGraph(makeTargets("//p", producer, consumer, terminal), nil)
	if err != nil {
		t.Fatal(err)
	}
	pkg := api.BindNewTestPackage("//p", dir)
	runAll := func() error {
		s := makeTestScheduler(testSchedulerSpec{
			Graph:     graph,
			Toolchain: &toolchain.Toolchain{},
			Tools:     &ResolvedTools{},
			Packages: map[string]PackageSpec{
				"//p": {Pkg: pkg, Layout: &PackageLayout{Dirs: api.PkgDirs{SourceDir: dir, BuildDir: buildDir}, BuildKey: "k", Ready: true}},
			},
			GlobalFlags: &[4][]string{},
		})
		return s.BuildAll()
	}

	if err := runAll(); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if extRuns != 1 || consRuns != 1 || termRuns != 1 {
		t.Fatalf("counts = (%d,%d,%d), want (1,1,1)", extRuns, consRuns, termRuns)
	}

	if err := runAll(); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if extRuns != 2 || consRuns != 1 || termRuns != 2 {
		t.Fatalf("counts after unchanged dir = (%d,%d,%d), want (2,1,2)", extRuns, consRuns, termRuns)
	}

	linkDest = "busybox-alt"
	if err := runAll(); err != nil {
		t.Fatalf("third run after symlink change: %v", err)
	}
	if consRuns != 2 {
		t.Fatalf("consRuns after symlink target change = %d, want 2", consRuns)
	}

	payload = "v2"
	if err := runAll(); err != nil {
		t.Fatalf("fourth run after file content change: %v", err)
	}
	if consRuns != 3 {
		t.Fatalf("consRuns after nested file change = %d, want 3", consRuns)
	}
}
