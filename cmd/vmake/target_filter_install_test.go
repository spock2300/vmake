package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFilteredSingleUnitBuildInstallsOnlySelectedTarget(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"app/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func writeTarget(p *api.Package, file string, data string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil { return err }
	return os.WriteFile(file, []byte(data), 0644)
}
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		one := ctx.BuildPath("one.bin")
		ctx.Target("one").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(one).SetInstall(true).
			SetBuildFunc(func(p *api.Package) error { return writeTarget(p, one, "ONE") })
		two := ctx.BuildPath("two.bin")
		ctx.Target("two").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(two).SetInstall(true).
			SetBuildFunc(func(p *api.Package) error { return writeTarget(p, two, "TWO") })
	})
}
`,
	})
	out, stderr, code := runCLI(t, root, state, []string{"HOME=" + state}, "build", "-i", "--target", "//app:one")
	if code != 0 {
		t.Fatalf("filtered single-unit build failed (code=%d): stdout=%s stderr=%s", code, out, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(root, "install", "one.bin")); err != nil || string(got) != "ONE" {
		t.Fatalf("selected install output = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "install", "two.bin")); !os.IsNotExist(err) {
		t.Fatalf("unselected target was installed: %v", err)
	}
	reportBytes, err := os.ReadFile(filepath.Join(root, "build", "vmake-build.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Targets []struct {
			Target string `json:"target"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(reportBytes, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Targets) != 1 || report.Targets[0].Target != "one" {
		t.Fatalf("filtered build targets = %+v", report.Targets)
	}

	out, stderr, code = runCLI(t, root, state, []string{"HOME=" + state}, "build", "--target", "//app:one", "--target", "//app:missing")
	if code == 0 || !strings.Contains(out+stderr, "matched no active targets") || !strings.Contains(out+stderr, "//app:missing") {
		t.Fatalf("partially unmatched filter accepted: code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}

func TestFilteredMultiUnitBuildRetainsCrossUnitDependencyAndSkipsUnmatchedUnit(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json": `{"roots":["//boot","//app","//other"]}`,
		"boot/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func writeFile(file string, data string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil { return err }
	return os.WriteFile(file, []byte(data), 0644)
}
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		boot := ctx.BuildPath("boot.bin")
		ctx.Target("boot").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(boot).SetInstall(true).
			SetBuildFunc(func(p *api.Package) error { return writeFile(boot, "BOOT") })
		extra := ctx.BuildPath("extra.bin")
		ctx.Target("extra").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(extra).SetInstall(true).
			SetBuildFunc(func(p *api.Package) error { return writeFile(extra, "EXTRA") })
	})
}
`,
		"app/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		bootBin := ctx.TargetOutput("@boot://boot:boot")
		out := ctx.BuildPath("app.bin")
		t := ctx.Target("app").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(out).SetInstall(true)
		t.SetBuildFunc(func(p *api.Package) error {
			data, err := os.ReadFile(bootBin)
			if err != nil { return err }
			if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil { return err }
			return os.WriteFile(out, append(data, []byte("+APP")...), 0644)
		})
		t.UseTargetOutput("@boot://boot:boot")
	})
}
`,
		"other/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("other.bin")
		ctx.Target("other").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(out).SetInstall(true).
			SetBuildFunc(func(p *api.Package) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil { return err }
				return os.WriteFile(out, []byte("OTHER"), 0644)
			})
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot": {"root": "//boot", "install": true},
    "app": {"root": "//app", "install": true},
    "other": {"root": "//other", "install": true}
  }
}
`,
	})
	out, stderr, code := runCLI(t, root, state, []string{"HOME=" + state}, "build", "-i", "--target", "//app:app")
	if code != 0 {
		t.Fatalf("filtered multi-unit build failed (code=%d): stdout=%s stderr=%s", code, out, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(root, "install", "app.bin")); err != nil || string(got) != "BOOT+APP" {
		t.Fatalf("app install output = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "install", "boot.bin")); err != nil || string(got) != "BOOT" {
		t.Fatalf("cross-unit dependency was not retained/installed: %q, %v", got, err)
	}
	for _, name := range []string{"extra.bin", "other.bin"} {
		if _, err := os.Stat(filepath.Join(root, "install", name)); !os.IsNotExist(err) {
			t.Fatalf("unselected %s was installed: %v", name, err)
		}
	}
	if strings.Contains(out, "Building unit other") {
		t.Fatalf("unmatched unit other was built:\n%s", out)
	}
	if !strings.Contains(out, "Building unit boot") || !strings.Contains(out, "Building unit app") {
		t.Fatalf("required units were not built:\n%s", out)
	}

	out, stderr, code = runCLI(t, root, state, []string{"HOME=" + state}, "build", "--target", "//app:app", "--target", "//other:missing")
	if code == 0 || !strings.Contains(out+stderr, "matched no active targets") || !strings.Contains(out+stderr, "//other:missing") {
		t.Fatalf("partially unmatched multi-unit filter accepted: code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}
