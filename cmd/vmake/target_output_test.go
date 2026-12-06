package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTargetOutputEndToEndSameAndCrossPackage(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "proj")
	vmakeDir := canonicalTempDir(t)

	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots": ["//"]}`)
	writeExtensionFile(t, filepath.Join(project, "dep", "build.go"), `package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("core").
			SetKind(api.TargetStatic).
			AddFiles("core.c")

		outA := ctx.BuildPath("gen", "a.txt")
		outB := ctx.BuildPath("gen", "b.txt")
		ctx.Target("multi").
			SetKind(api.TargetVoid).
			AddInputs("seed.txt").
			AddNamedOutput("alpha", outA).
			AddNamedOutput("beta", outB).
			SetBuildFunc(func(p *api.Package) error {
				data, err := os.ReadFile(filepath.Join(ctx.RecipeDir(), "seed.txt"))
				if err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(outA), 0755); err != nil {
					return err
				}
				if err := os.WriteFile(outA, append([]byte("A:"), data...), 0644); err != nil {
					return err
				}
				return os.WriteFile(outB, append([]byte("B:"), data...), 0644)
			})

		singleOut := ctx.BuildPath("gen", "single.txt")
		ctx.Target("single").
			SetKind(api.TargetVoid).
			AddInputs("seed.txt").
			AddNamedOutput("only", singleOut).
			SetBuildFunc(func(p *api.Package) error {
				data, err := os.ReadFile(filepath.Join(ctx.RecipeDir(), "seed.txt"))
				if err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(singleOut), 0755); err != nil {
					return err
				}
				return os.WriteFile(singleOut, append([]byte("S:"), data...), 0644)
			})
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "dep", "core.c"), `int core_val(void); int core_val(void) { return 42; }`+"\n")
	writeExtensionFile(t, filepath.Join(project, "dep", "seed.txt"), `v1`)

	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//dep")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("main.c").
			AddDeps("//dep:core")

		// Same-package single-output void + DepOutput compatibility check
		stagePath := ctx.BuildPath("stage", "mid.txt")
		stage := ctx.Target("stage").
			SetKind(api.TargetVoid).
			AddNamedOutput("mid", stagePath)
		singlePath := stage.UseTargetOutput("//dep:single")
		betaPath := stage.UseTargetOutput("//dep:multi", "beta")
		stage.SetBuildFunc(func(p *api.Package) error {
			sData, err := os.ReadFile(singlePath)
			if err != nil {
				return err
			}
			bData, err := os.ReadFile(betaPath)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(stagePath), 0755); err != nil {
				return err
			}
			return os.WriteFile(stagePath, []byte(string(sData)+"|"+string(bData)), 0644)
		})

		finalPath := ctx.BuildPath("bundle", "summary.txt")
		pack := ctx.Target("pack").
			SetKind(api.TargetVoid).
			AddNamedOutput("summary", finalPath)
		appPath := pack.UseTargetOutput(":app")
		midPath := pack.UseTargetOutput(":stage", "mid")
		sameViaDepOutput := ctx.DepOutput(":stage")
		missingViaDepOutput := ctx.DepOutput("//dep:does_not_exist")

		pack.SetBuildFunc(func(p *api.Package) error {
			if _, err := os.Stat(appPath); err != nil {
				return fmt.Errorf("missing app binary: %w", err)
			}
			midData, err := os.ReadFile(midPath)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(finalPath), 0755); err != nil {
				return err
			}
			summary := fmt.Sprintf("mid=%s;dep_same=%v;dep_missing=%q", string(midData), sameViaDepOutput == midPath, missingViaDepOutput)
			if err := os.WriteFile(finalPath, []byte(summary), 0644); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(ctx.RecipeDir(), "result.txt"), []byte(summary), 0644)
		})
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "main.c"), `int core_val(void); int main(void) { return core_val() == 42 ? 0 : 1; }`+"\n")

	// 1. Inspect dry-run must succeed and show deterministic $target_output(...) tokens in inputs.
	stdout, stderr, code := runInspectCommandWithState(t, project, vmakeDir, "inspect")
	if code != 0 {
		t.Fatalf("inspect failed (code=%d)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	env := decodeInspectEnvelope(t, stdout)
	rootPkg := inspectPackageNamed(t, env.Data, "//")
	stageTgt := inspectTargetNamed(t, rootPkg, "stage")
	for _, want := range []string{"$target_output(//dep:single)", "$target_output(//dep:multi#beta)"} {
		if !slices.Contains(stageTgt.Inputs, want) {
			t.Errorf("stage inputs = %v, want %q", stageTgt.Inputs, want)
		}
	}
	packTgt := inspectTargetNamed(t, rootPkg, "pack")
	for _, want := range []string{"$target_output(//:app)", "$target_output(//:stage#mid)"} {
		if !slices.Contains(packTgt.Inputs, want) {
			t.Errorf("pack inputs = %v, want %q", packTgt.Inputs, want)
		}
	}

	// 2. Real build must resolve real absolute paths and execute cleanly.
	stdout, stderr, code = runInspectCommandWithState(t, project, vmakeDir, "build")
	if code != 0 {
		t.Fatalf("build failed (code=%d)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	got, err := os.ReadFile(filepath.Join(project, "result.txt"))
	if err != nil {
		t.Fatalf("read result.txt: %v", err)
	}
	want := `mid=S:v1|B:v1;dep_same=true;dep_missing=""`
	if string(got) != want {
		t.Fatalf("result.txt = %q, want %q", string(got), want)
	}

	// 3. Updating upstream seed.txt must propagate through UseTargetOutput incremental inputs.
	writeExtensionFile(t, filepath.Join(project, "dep", "seed.txt"), `v2`)
	stdout, stderr, code = runInspectCommandWithState(t, project, vmakeDir, "build")
	if code != 0 {
		t.Fatalf("second build failed (code=%d)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	got, err = os.ReadFile(filepath.Join(project, "result.txt"))
	if err != nil {
		t.Fatalf("read result.txt after edit: %v", err)
	}
	want2 := `mid=S:v2|B:v2;dep_same=true;dep_missing=""`
	if string(got) != want2 {
		t.Fatalf("result.txt after edit = %q, want %q", string(got), want2)
	}
}

func TestTargetOutputErrorBoundaries(t *testing.T) {
	cases := []struct {
		name        string
		buildScript string
		wantErr     string
	}{
		{
			name: "multi output void without name",
			buildScript: `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("multi").SetKind(api.TargetVoid).
			AddNamedOutput("a", ctx.BuildPath("a.txt")).
			AddNamedOutput("b", ctx.BuildPath("b.txt"))
		_ = ctx.TargetOutput(":multi")
	})
}`,
			wantErr: "explicit output name",
		},
		{
			name: "zero output void without name",
			buildScript: `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("empty").SetKind(api.TargetVoid)
		_ = ctx.TargetOutput(":empty")
	})
}`,
			wantErr: "declares no outputs",
		},
		{
			name: "same package target referenced before declaration",
			buildScript: `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		_ = ctx.TargetOutput(":later")
		ctx.Target("later").SetKind(api.TargetVoid).AddNamedOutput("x", ctx.BuildPath("x.txt"))
	})
}`,
			wantErr: "not declared yet",
		},
		{
			name: "missing named output",
			buildScript: `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddPostLinkBin()
		_ = ctx.TargetOutput(":app", "hex")
	})
}`,
			wantErr: "has no named output",
		},
		{
			name: "cross package without AddRequires",
			buildScript: `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		_ = ctx.TargetOutput("//dep:t")
	})
}`,
			wantErr: "not a direct dependency",
		},
		{
			name: "duplicate named output",
			buildScript: `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).
			AddPostLinkBin().
			AddNamedPostLinkOutput("bin", "{output}.bin2")
	})
}`,
			wantErr: "duplicate named output",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := canonicalTempDir(t)
			project := filepath.Join(root, "proj")
			writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots": ["//"]}`)
			writeExtensionFile(t, filepath.Join(project, "build.go"), tc.buildScript)
			stdout, stderr, code := runInspectCommand(t, project, "build")
			if code == 0 {
				t.Fatalf("expected build failure, got exit 0\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
			}
			combined := stdout + "\n" + stderr
			if !strings.Contains(combined, tc.wantErr) {
				t.Fatalf("output missing %q:\n%s", tc.wantErr, combined)
			}
		})
	}
}
