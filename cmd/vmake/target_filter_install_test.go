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
		"app/two.txt":  "old",
		"app/data.txt": "static",
		"vmake.json":   `{"roots":["//app"]}`,
		"app/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func writeTarget(file string, data string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil { return err }
	return os.WriteFile(file, []byte(data), 0644)
}
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		one := ctx.BuildPath("outputs", "one.bin")
		ctx.Target("one").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(one).SetInstall(true).
			SetBuildFunc(func(act *api.ActionContext) error { return writeTarget(one, "ONE") })
		two := ctx.BuildPath("outputs", "two.bin")
		ctx.Target("two").SetKind(api.TargetVoid).AddInputs("two.txt").AddOutputs(two).SetInstall(true).
			SetBuildFunc(func(act *api.ActionContext) error {
				data, err := os.ReadFile("two.txt")
				if err != nil { return err }
				return writeTarget(two, string(data))
			})
		ctx.AddInstalls(two, "two-copy.bin")
		ctx.AddInstalls(filepath.Join(filepath.Dir(two), "TWO.bin"), "case-alias.bin")
		ctx.AddInstalls(filepath.Dir(two), "copies")
		ctx.AddInstalls("data.txt", "data.txt")
		check := ctx.BuildPath("test-only.bin")
		ctx.Target("check").SetKind(api.TargetVoid).SetTest(true).AddInputs("build.go").AddOutputs(check).
			SetBuildFunc(func(act *api.ActionContext) error { return writeTarget(check, "TEST") })
		ctx.AddInstalls(check, "test-copy.bin")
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

	build := func(args ...string) {
		t.Helper()
		if out, stderr, code := runCLI(t, root, state, nil, append([]string{"build", "-i"}, args...)...); code != 0 {
			t.Fatalf("build %v: %s %s", args, out, stderr)
		}
	}
	check := func(name, want string) {
		t.Helper()
		if data, err := os.ReadFile(filepath.Join(root, "install", name)); err != nil || string(data) != want {
			t.Errorf("installed %s = %q, %v, want %q", name, data, err, want)
		}
	}
	build()
	check("two-copy.bin", "old")
	check("copies/two.bin", "old")
	writeCLIFiles(t, root, map[string]string{"app/two.txt": "changed"})
	build("--target", "//app:one")
	check("copies/one.bin", "ONE")
	check("data.txt", "static")
	for _, name := range []string{"two.bin", "two-copy.bin", "copies/two.bin", "case-alias.bin"} {
		if _, err := os.Stat(filepath.Join(root, "install", name)); !os.IsNotExist(err) {
			t.Errorf("filtered output still installed: %s", name)
		}
	}
	reportBytes, err = os.ReadFile(filepath.Join(root, "build", "vmake-build.json"))
	if err != nil || strings.Contains(string(reportBytes), "two.bin") || strings.Contains(string(reportBytes), "two-copy.bin") {
		t.Errorf("filtered output in report or unreadable report: %v", err)
	}
	build("--tests", "--package", "//app")
	check("two-copy.bin", "changed")
	check("copies/two.bin", "changed")
	if _, err := os.Stat(filepath.Join(root, "install", "test-copy.bin")); !os.IsNotExist(err) {
		t.Errorf("test-only output installed: %v", err)
	}

	out, stderr, code = runCLI(t, root, state, []string{"HOME=" + state}, "build", "--target", "//app:one", "--target", "//app:missing")
	if code == 0 || !strings.Contains(out+stderr, "matched no active targets") || !strings.Contains(out+stderr, "//app:missing") {
		t.Fatalf("partially unmatched filter accepted: code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}

func TestFilteredBuildDoesNotRequireUnselectedOutputDirectory(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"blocked": "file, not a directory",
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("one").SetKind(api.TargetVoid).SetBuildFunc(func(*api.ActionContext) error { return nil })
		ctx.Target("two").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(ctx.RecipePath("blocked", "other.bin")).
			SetBuildFunc(func(*api.ActionContext) error { return nil })
	})
}`,
	})
	for _, args := range [][]string{{"build", "--target", "//:one"}, {"build", "-i", "--target", "//:one"}} {
		out, stderr, code := runCLI(t, root, state, []string{"HOME=" + state}, args...)
		if code != 0 {
			t.Fatalf("filtered build %v: %s %s", args, out, stderr)
		}
	}
}

func TestKeepGoingAcrossUnits(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//a","//b","//c"]}`,
		"configs/default.json": `{"version":"1","units":{"a":{"roots":["//a"]},"b":{"roots":["//b"]},"c":{"roots":["//c"]}}}`,
		"a/build.go": `package main
import ("errors"; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) { p.OnBuild(func(c *api.BuildContext) {
 c.Target("fail").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(c.BuildPath("out")).SetBuildFunc(func(act *api.ActionContext) error {return errors.New("failed upstream")})
}) }`,
		"b/build.go": `package main
import ("os"; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) { p.OnBuild(func(c *api.BuildContext) {
 t:=c.Target("consumer").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error {return os.WriteFile("bad",[]byte("ran"),0644)})
 t.UseTargetOutput("@a://a:fail")
 c.Target("independent").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error {return os.WriteFile("ok",[]byte("ran"),0644)})
}) }`,
		"c/build.go": `package main
import ("os"; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) { p.OnBuild(func(c *api.BuildContext) {
 c.Target("independent").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error {return os.WriteFile("ok",[]byte("ran"),0644)})
}) }`,
	})
	for _, args := range [][]string{{"build"}, {"build", "-k"}} {
		out, stderr, code := runCLI(t, root, state, nil, args...)
		if code == 0 || !strings.Contains(out+stderr, "failed upstream") {
			t.Fatalf("%v: %s %s", args, out, stderr)
		}
		for _, name := range []string{"b/bad", "b/ok", "c/ok"} {
			_, err := os.Stat(filepath.Join(root, name))
			want := len(args) > 1 && name != "b/bad"
			if (err == nil) != want {
				t.Errorf("%v: %s exists=%t, want %t", args, name, err == nil, want)
			}
		}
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
			SetBuildFunc(func(act *api.ActionContext) error { return writeFile(boot, "BOOT") })
		extra := ctx.BuildPath("extra.bin")
		ctx.Target("extra").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(extra).SetInstall(true).
			SetBuildFunc(func(act *api.ActionContext) error { return writeFile(extra, "EXTRA") })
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
		out := ctx.BuildPath("app.bin")
		t := ctx.Target("app").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(out).SetInstall(true)
		bootBin := t.UseTargetOutput("@boot://boot:boot")
		ctx.AddInstalls(bootBin, "boot-copy.bin")
		ctx.AddInstalls(filepath.Join(filepath.Dir(bootBin), "extra.bin"), "extra-copy.bin")
		t.SetBuildFunc(func(act *api.ActionContext) error {
			data, err := os.ReadFile(bootBin)
			if err != nil { return err }
			if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil { return err }
			return os.WriteFile(out, append(data, []byte("+APP")...), 0644)
		})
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
			SetBuildFunc(func(act *api.ActionContext) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil { return err }
				return os.WriteFile(out, []byte("OTHER"), 0644)
			})
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot": {"roots": ["//boot"], "install": true},
    "app": {"roots": ["//app"], "install": true},
    "other": {"roots": ["//other"], "install": true}
  }
}
`,
	})
	out, stderr, code := runCLI(t, root, state, []string{"HOME=" + state}, "build", "-i")
	if code != 0 {
		t.Fatalf("full build failed: %s %s", out, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(root, "install", "extra-copy.bin")); err != nil || string(got) != "EXTRA" {
		t.Fatalf("extra install output = %q, %v", got, err)
	}
	out, stderr, code = runCLI(t, root, state, nil, "build", "-i", "--target", "//app:app")
	if code != 0 {
		t.Fatalf("filtered multi-unit build failed (code=%d): stdout=%s stderr=%s", code, out, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(root, "install", "app.bin")); err != nil || string(got) != "BOOT+APP" {
		t.Fatalf("app install output = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "install", "boot.bin")); err != nil || string(got) != "BOOT" {
		t.Fatalf("cross-unit dependency was not retained/installed: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "install", "boot-copy.bin")); err != nil || string(got) != "BOOT" {
		t.Fatalf("cross-unit extra install output = %q, %v", got, err)
	}
	for _, name := range []string{"extra.bin", "extra-copy.bin", "other.bin"} {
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

func TestTestCommandRejectsBuildOnlyFlags(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{"vmake.json": `{"roots":["//"]}`, "build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}`})
	for _, flag := range []string{"--install", "--prefix", "--tests"} {
		out, stderr, code := runCLI(t, root, state, nil, "test", flag, "val")
		if code == 0 || !strings.Contains(out+stderr, "unknown flag: "+flag) {
			t.Fatalf("%s: %d %s%s", flag, code, out, stderr)
		}
	}
	for _, flag := range []string{"--package", "--target"} {
		out, stderr, code := runCLI(t, root, state, nil, "test", flag, "//app:one")
		if code == 0 || !strings.Contains(out+stderr, "matched no active targets") {
			t.Fatalf("%s: %d %s%s", flag, code, out, stderr)
		}
	}
}

func TestBuildFilterFlagsSelectPackageAndTarget(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//a","//b"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"a/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("one").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error { return os.WriteFile(` + "`" + filepath.ToSlash(filepath.Join(root, "a-ran")) + "`" + `, []byte("1"), 0644) })
		ctx.Target("two").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error { return os.WriteFile(` + "`" + filepath.ToSlash(filepath.Join(root, "a-two-ran")) + "`" + `, []byte("1"), 0644) })
	})
}
`,
		"b/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("other").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error { return os.WriteFile(` + "`" + filepath.ToSlash(filepath.Join(root, "b-ran")) + "`" + `, []byte("1"), 0644) })
	})
}
`,
	})

	if out, stderr, code := runCLI(t, root, state, nil, "build", "--target", "//a:one"); code != 0 {
		t.Fatalf("filtered build failed code=%d stdout=%s stderr=%s", code, out, stderr)
	}
	for _, name := range []string{"a-ran", "a-two-ran", "b-ran"} {
		_, err := os.Stat(filepath.Join(root, name))
		if name == "a-ran" {
			if err != nil {
				t.Fatalf("selected target did not run: %v", err)
			}
		} else if !os.IsNotExist(err) {
			t.Fatalf("unselected %s ran or stat failed: %v", name, err)
		}
	}
	var report struct {
		Targets []struct {
			Package string `json:"package"`
			Target  string `json:"target"`
		} `json:"targets"`
	}
	data, err := os.ReadFile(filepath.Join(root, "build", "vmake-build.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Targets) != 1 || report.Targets[0].Package != "//a" || report.Targets[0].Target != "one" {
		t.Fatalf("filtered build report targets = %+v", report.Targets)
	}

	if out, stderr, code := runCLI(t, root, state, nil, []string{}...); code != 0 {
		t.Fatalf("default build failed code=%d stdout=%s stderr=%s", code, out, stderr)
	}
	for _, name := range []string{"a-two-ran", "b-ran"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatalf("default build missed %s after filtered build: %v", name, err)
		}
	}

	out, stderr, code := runCLI(t, root, state, nil, "build", "--target", "//a:missing")
	if code == 0 || !strings.Contains(out+stderr, "matched no active targets") {
		t.Fatalf("unknown filter accepted: code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}
