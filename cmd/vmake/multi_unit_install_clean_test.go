package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMultiUnitInstallPackagePrefix(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	project := filepath.Join(root, "project")
	unified := filepath.Join(project, "install")
	other, cli := filepath.Join(root, "other"), filepath.Join(root, "cli")
	writeCLIFiles(t, project, map[string]string{
		"vmake.json":           `{"roots":["//a","//b"]}`,
		"configs/default.json": `{"version":"1","units":{"a":{"root":"//a"},"b":{"root":"//b"}}}`,
		"a/build.go":           installPrefixScript("", "a.txt"),
		"a/data.txt":           "A",
		"b/build.go":           installPrefixScript(other, "b.txt"),
		"b/data.txt":           "B",
		"install/old":          "old",
	})
	runInstallCLI(t, project, state, "", "multi-unit")
	if files, err := os.ReadDir(unified); err != nil || len(files) != 1 || files[0].Name() != "old" {
		t.Errorf("changed previous delivery: %v, %v", files, err)
	}
	if staged, err := filepath.Glob(filepath.Join(project, ".vmake-unit-install-*")); err != nil || len(staged) != 0 {
		t.Errorf("staging after rollback: %v, %v", staged, err)
	}
	for _, tc := range []struct{ pkg, flag, want string }{
		{other, cli, cli},
		{unified, "", unified},
	} {
		writeCLIFiles(t, project, map[string]string{"b/build.go": installPrefixScript(tc.pkg, "b.txt")})
		runInstallCLI(t, project, state, tc.flag, "")
		for name, want := range map[string]string{"a.txt": "A", "b.txt": "B"} {
			if data, err := os.ReadFile(filepath.Join(tc.want, name)); err != nil || string(data) != want {
				t.Errorf("install %s: %q, %v", name, data, err)
			}
		}
		if report := loadBuildReport(t, project); len(report.Artifacts) != 2 {
			t.Errorf("unified install: %+v", report.Artifacts)
		} else {
			for _, artifact := range report.Artifacts {
				if filepath.Dir(artifact.InstallPath) != tc.want {
					t.Errorf("installPath outside unified prefix: %q", artifact.InstallPath)
				}
			}
		}
	}
	if _, err := os.Lstat(other); !os.IsNotExist(err) {
		t.Errorf("unexpected package prefix: %v", err)
	}
}

func TestMultiUnitAtomicInstallReportManifestAndClean(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//boot","//app"]}`,
		"boot/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("boot.bin")
		ctx.Target("boot").
			SetKind(api.TargetVoid).
			AddInputs("build.go").
			AddOutputs(out).
			SetInstall(true).
			SetBuildFunc(func(p *api.Package) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
					return err
				}
				return os.WriteFile(out, []byte("BOOT_IMG"), 0644)
			})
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
		t := ctx.Target("app").
			SetKind(api.TargetVoid).
			AddInputs("build.go").
			AddOutputs(out).
			SetInstall(true).
			SetBuildFunc(func(p *api.Package) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
					return err
				}
				b, err := os.ReadFile(bootBin)
				if err != nil {
					return err
				}
				return os.WriteFile(out, append(b, []byte("+APP")...), 0644)
			})
		t.UseTargetOutput("@boot://boot:boot")
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot": {
      "root": "//boot",
      "install": false
    },
    "app": {
      "root": "//app",
      "install": true
    }
  }
}
`,
		"configs/conflict.json": `{
  "version": "1",
  "units": {
    "u1": { "root": "//c1", "install": true },
    "u2": { "root": "//c2", "install": true }
  }
}
`,
		"configs/shared.json": `{
  "version": "1",
  "units": {
    "boot": { "root": "//boot", "install": false },
    "app": { "root": "//app", "install": true },
    "app2": { "root": "//app", "install": true }
  }
}
`,
		"c1/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("shared.txt")
		ctx.Target("t1").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(out).SetInstall(true).SetInstallDir("share").
			SetBuildFunc(func(p *api.Package) error { return os.WriteFile(out, []byte("ONE"), 0644) })
	})
}
`,
		"c2/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("shared.txt")
		ctx.Target("t2").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(out).SetInstall(true).SetInstallDir("share").
			SetBuildFunc(func(p *api.Package) error { return os.WriteFile(out, []byte("TWO"), 0644) })
	})
}
`,
	})

	// 1. Multi-unit build -i respects install: false on boot, installs app.bin, writes manifest.json + vmake-build.json
	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "build", "-i")
	if code != 0 {
		t.Fatalf("build -i failed (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "install", "boot.bin")); !os.IsNotExist(err) {
		t.Fatalf("boot.bin should NOT be installed when units.boot.install=false")
	}
	appInstalled, err := os.ReadFile(filepath.Join(dir, "install", "app.bin"))
	if err != nil {
		t.Fatalf("read installed app.bin: %v", err)
	}
	if string(appInstalled) != "BOOT_IMG+APP" {
		t.Fatalf("installed app.bin = %q, want BOOT_IMG+APP", string(appInstalled))
	}

	// Verify install/manifest.json has units[] in topological order (boot, app)
	mfBytes, err := os.ReadFile(filepath.Join(dir, "install", "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var mf struct {
		Units []struct {
			Name      string   `json:"name"`
			Install   bool     `json:"install"`
			DependsOn []string `json:"dependsOn"`
		} `json:"units"`
	}
	if err := json.Unmarshal(mfBytes, &mf); err != nil {
		t.Fatalf("parse manifest.json: %v", err)
	}
	if len(mf.Units) != 2 || mf.Units[0].Name != "boot" || mf.Units[1].Name != "app" || mf.Units[0].Install || !mf.Units[1].Install {
		t.Fatalf("unexpected manifest units: %+v", mf.Units)
	}

	var mfPkgs struct {
		Packages []struct {
			Name  string   `json:"name"`
			Units []string `json:"units"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(mfBytes, &mfPkgs); err != nil {
		t.Fatalf("parse manifest packages: %v", err)
	}
	for _, p := range mfPkgs.Packages {
		if p.Name == "//app" {
			if got := strings.Join(p.Units, ","); got != "app" {
				t.Fatalf("manifest //app units = %q, want app", got)
			}
		}
	}

	// Verify build/vmake-build.json has units[] and unit-tagged targets/artifacts
	repBytes, err := os.ReadFile(filepath.Join(dir, "build", "vmake-build.json"))
	if err != nil {
		t.Fatalf("read vmake-build.json: %v", err)
	}
	var rep struct {
		Status    string `json:"status"`
		Toolchain string `json:"toolchain"`
		Units     []struct {
			Name string `json:"name"`
		} `json:"units"`
		Targets []struct {
			Unit string `json:"unit"`
		} `json:"targets"`
		Artifacts []struct {
			Unit string `json:"unit"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(repBytes, &rep); err != nil {
		t.Fatalf("parse vmake-build.json: %v", err)
	}
	if rep.Status != "succeeded" || rep.Toolchain != "" || len(rep.Units) != 2 || len(rep.Targets) != 2 || len(rep.Artifacts) != 1 {
		t.Fatalf("unexpected multi-unit build report: %+v", rep)
	}
	if rep.Artifacts[0].Unit != "app" {
		t.Fatalf("artifact unit = %q, want app", rep.Artifacts[0].Unit)
	}

	// A package installed identically by two units records both units[].
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "build", "-i", "-c", "configs/shared.json")
	if code != 0 {
		t.Fatalf("shared units build failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	mfBytes, err = os.ReadFile(filepath.Join(dir, "install", "manifest.json"))
	if err != nil {
		t.Fatalf("read shared manifest.json: %v", err)
	}
	mfPkgs.Packages = nil
	if err := json.Unmarshal(mfBytes, &mfPkgs); err != nil {
		t.Fatalf("parse shared manifest packages: %v", err)
	}
	for _, p := range mfPkgs.Packages {
		if p.Name == "//app" {
			if got := strings.Join(p.Units, ","); got != "app,app2" {
				t.Fatalf("shared manifest //app units = %q, want app,app2", got)
			}
		}
	}

	// 2. clean --unit app cleans ONLY app, preserving boot's build dir
	bootBuildEntries, _ := os.ReadDir(filepath.Join(dir, "boot", "build"))
	appBuildEntries, _ := os.ReadDir(filepath.Join(dir, "app", "build"))
	if len(bootBuildEntries) == 0 || len(appBuildEntries) == 0 {
		t.Fatalf("expected build dirs before clean: boot=%d app=%d", len(bootBuildEntries), len(appBuildEntries))
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "clean", "--unit", "app")
	if code != 0 {
		t.Fatalf("clean --unit app failed (code=%d): %s %s", code, stdout, stderr)
	}
	bootBuildAfter, _ := os.ReadDir(filepath.Join(dir, "boot", "build"))
	appBuildAfter, _ := os.ReadDir(filepath.Join(dir, "app", "build"))
	if len(bootBuildAfter) == 0 {
		t.Fatalf("clean --unit app should NOT clean upstream boot build dir")
	}
	if len(appBuildAfter) != 0 {
		t.Fatalf("clean --unit app did not clean app build dir: %v", appBuildAfter)
	}

	// 3. Conflicting install content across units fails before committing
	_, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "build", "-c", "conflict", "-i")
	if code == 0 || !strings.Contains(stderr, "install conflict") {
		t.Fatalf("expected install conflict error, code=%d stderr=%s", code, stderr)
	}
}
