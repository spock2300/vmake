package build

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestVoidAddInputsGlobAndAbsolutePaths(t *testing.T) {
	runVoid := func(t *testing.T, srcDir, buildDir string, target *api.Target) error {
		t.Helper()
		graph, err := NewBuildGraph(makeTargets("//p", target), map[string]PkgBuildMeta{"//p": {Container: "//"}})
		if err != nil {
			t.Fatal(err)
		}
		dirs := map[string]*api.PkgDirs{"//p": {SourceDir: srcDir, BuildDir: buildDir}}
		pkg := api.NewPackage().SetName("//p")
		api.NewConfigContextWithPackage("//p", pkg).SetHostPackage(true)
		tc := &toolchain.Toolchain{Name: "host"}
		env := testBuildEnv(dirs, map[string]*api.Package{"//p": pkg}, map[string]*toolchain.Toolchain{"//p": tc}, NewSession(nil), srcDir)
		env.PackageSrcDirs = map[string]string{"//p": srcDir}
		env.PackagePlatforms = map[string]api.Platform{"//p": {OS: runtime.GOOS}}
		job := testBuildJob(graph, tc, env, api.ResolveBuildAxes(nil), api.Platform{OS: runtime.GOOS}, false)
		_, err = job.Run()
		return err
	}

	t.Run("relative glob matches nested files and detects edits and new files", func(t *testing.T) {
		root := t.TempDir()
		srcDir := filepath.Join(root, "tool")
		buildDir := filepath.Join(root, "build")
		writeAssemblyFixture(t, srcDir, "main.go", "package main\n// v1\n")
		writeAssemblyFixture(t, srcDir, "internal/helper/h.go", "package helper\n// v1\n")

		runs := 0
		outFile := filepath.Join(buildDir, "out.bin")
		tgt := makeTargetWithDeps("gen").
			SetKind(api.TargetVoid).
			AddInputs("**/*.go").
			AddOutputs(outFile).
			SetBuildFunc(func(p *api.Package) error {
				runs++
				if err := os.MkdirAll(filepath.Dir(outFile), 0755); err != nil {
					return err
				}
				return os.WriteFile(outFile, []byte("ok"), 0644)
			})

		if err := runVoid(t, srcDir, buildDir, tgt); err != nil {
			t.Fatalf("first run: %v", err)
		}
		if runs != 1 {
			t.Fatalf("runs = %d, want 1", runs)
		}

		// Second run with unchanged files must be up-to-date.
		if err := runVoid(t, srcDir, buildDir, tgt); err != nil {
			t.Fatalf("second run: %v", err)
		}
		if runs != 1 {
			t.Fatalf("runs after no-op = %d, want 1", runs)
		}

		// Editing matched nested file triggers rebuild.
		writeAssemblyFixture(t, srcDir, "internal/helper/h.go", "package helper\n// v2\n")
		if err := runVoid(t, srcDir, buildDir, tgt); err != nil {
			t.Fatalf("third run: %v", err)
		}
		if runs != 2 {
			t.Fatalf("runs after edit = %d, want 2", runs)
		}

		// Adding a new file matching the glob triggers rebuild.
		writeAssemblyFixture(t, srcDir, "internal/helper/extra.go", "package helper\n// extra\n")
		if err := runVoid(t, srcDir, buildDir, tgt); err != nil {
			t.Fatalf("fourth run: %v", err)
		}
		if runs != 3 {
			t.Fatalf("runs after new matched file = %d, want 3", runs)
		}
	})

	t.Run("glob matching nothing fails", func(t *testing.T) {
		root := t.TempDir()
		srcDir := filepath.Join(root, "tool")
		buildDir := filepath.Join(root, "build")
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatal(err)
		}
		tgt := makeTargetWithDeps("gen").
			SetKind(api.TargetVoid).
			AddInputs("**/*.go").
			AddOutputs(filepath.Join(buildDir, "out.bin")).
			SetBuildFunc(func(p *api.Package) error { return nil })

		err := runVoid(t, srcDir, buildDir, tgt)
		if err == nil || !strings.Contains(err.Error(), "matched no files") {
			t.Fatalf("err = %v, want matched no files error", err)
		}
	})

	t.Run("relative glob with parent escape rejected", func(t *testing.T) {
		root := t.TempDir()
		srcDir := filepath.Join(root, "tool")
		buildDir := filepath.Join(root, "build")
		writeAssemblyFixture(t, root, "outside.go", "package outside\n")
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatal(err)
		}
		tgt := makeTargetWithDeps("gen").
			SetKind(api.TargetVoid).
			AddInputs("../*.go").
			AddOutputs(filepath.Join(buildDir, "out.bin")).
			SetBuildFunc(func(p *api.Package) error { return nil })

		err := runVoid(t, srcDir, buildDir, tgt)
		if err == nil || !strings.Contains(err.Error(), "escape") {
			t.Fatalf("err = %v, want escape error", err)
		}
	})

	t.Run("literal absolute path allowed and tracks changes, wildcard absolute path rejected", func(t *testing.T) {
		root := t.TempDir()
		srcDir := filepath.Join(root, "tool")
		buildDir := filepath.Join(root, "build")
		extFile := filepath.Join(root, "assets", "schema.json")
		writeAssemblyFixture(t, root, "assets/schema.json", `{"v":1}`)
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatal(err)
		}

		runs := 0
		outFile := filepath.Join(buildDir, "out.bin")
		tgt := makeTargetWithDeps("gen").
			SetKind(api.TargetVoid).
			AddInputs(extFile).
			AddOutputs(outFile).
			SetBuildFunc(func(p *api.Package) error {
				runs++
				if err := os.MkdirAll(filepath.Dir(outFile), 0755); err != nil {
					return err
				}
				return os.WriteFile(outFile, []byte("ok"), 0644)
			})

		if err := runVoid(t, srcDir, buildDir, tgt); err != nil {
			t.Fatalf("first run: %v", err)
		}
		if runs != 1 {
			t.Fatalf("runs = %d, want 1", runs)
		}
		if err := runVoid(t, srcDir, buildDir, tgt); err != nil {
			t.Fatalf("second run: %v", err)
		}
		if runs != 1 {
			t.Fatalf("runs after no-op = %d, want 1", runs)
		}
		writeAssemblyFixture(t, root, "assets/schema.json", `{"v":2}`)
		if err := runVoid(t, srcDir, buildDir, tgt); err != nil {
			t.Fatalf("third run: %v", err)
		}
		if runs != 2 {
			t.Fatalf("runs after edit = %d, want 2", runs)
		}

		// Wildcard in absolute path must be rejected.
		badTgt := makeTargetWithDeps("bad").
			SetKind(api.TargetVoid).
			AddInputs(filepath.Join(root, "assets", "*.json")).
			AddOutputs(filepath.Join(buildDir, "bad.bin")).
			SetBuildFunc(func(p *api.Package) error { return nil })
		err := runVoid(t, srcDir, buildDir, badTgt)
		if err == nil || !strings.Contains(err.Error(), "wildcard") {
			t.Fatalf("err = %v, want wildcard absolute path error", err)
		}
	})

	t.Run("build product input uses stat tracking", func(t *testing.T) {
		root := t.TempDir()
		srcDir := filepath.Join(root, "tool")
		buildDir := filepath.Join(root, "build")
		producedIn := filepath.Join(buildDir, "dep_artifact.bin")
		writeAssemblyFixture(t, buildDir, "dep_artifact.bin", "v1")
		if err := os.MkdirAll(srcDir, 0755); err != nil {
			t.Fatal(err)
		}

		outFile := filepath.Join(buildDir, "out.bin")
		runs := 0
		tgt := makeTargetWithDeps("pack").
			SetKind(api.TargetVoid).
			AddInputs(producedIn).
			AddOutputs(outFile).
			SetBuildFunc(func(p *api.Package) error {
				runs++
				return os.WriteFile(outFile, []byte("packed"), 0644)
			})
		if err := runVoid(t, srcDir, buildDir, tgt); err != nil {
			t.Fatalf("first run: %v", err)
		}
		if runs != 1 {
			t.Fatalf("runs = %d, want 1", runs)
		}
		recPath := filepath.Join(buildDir, "state", pathKey("pack")+".void.json")
		data, err := os.ReadFile(recPath)
		if err != nil {
			t.Fatalf("read action record: %v", err)
		}
		if strings.Contains(string(data), `"hash"`) {
			t.Fatalf("expected build product input to be stat-tracked without hash, got:\n%s", data)
		}
	})
}
