package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSharedKconfigNeutralUnit(t *testing.T) {
	for _, saved := range []string{"a", "b"} {
		for _, disk := range []string{"", "CONFIG_X=y\n", "CONFIG_Y=y\n"} {
			t.Run(fmt.Sprintf("%s-%d", saved, len(disk)), func(t *testing.T) {
				dir, state := canonicalTempDir(t), canonicalTempDir(t)
				entries := map[string]string{"a": `{"options":{"flag":true}}`, "b": `{"options":{"flag":true}}`}
				entries[saved] = `{"kconfig":"CONFIG_X=y\n"}`
				writeCLIFiles(t, dir, map[string]string{"vmake.json": `{"roots":["//sdk"]}`, "sdk/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
 p.OnConfig(func(c *api.ConfigContext){ c.Option("flag").SetDefault(false); c.KConfig("sdk") })
 p.OnBuild(func(c *api.BuildContext){ c.Target("sdk").SetKind(api.TargetVoid) })
}`, "configs/default.json": fmt.Sprintf(`{"units":{"a":{"roots":["//sdk"],"entries":{"//sdk":%s}},"b":{"roots":["//sdk"],"entries":{"//sdk":%s}}}}`, entries["a"], entries["b"])})
				path := filepath.Join(dir, "sdk", ".config")
				stamp := time.Unix(1700000000, 0)
				if disk != "" {
					if err := os.WriteFile(path, []byte(disk), 0644); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(path, stamp, stamp); err != nil {
						t.Fatal(err)
					}
				}
				for _, cmd := range [][]string{{"config", "check"}, {"build"}} {
					out, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, cmd...)
					if code != 0 {
						t.Errorf("%v: %s %s", cmd, out, stderr)
					}
					got, err := os.ReadFile(path)
					want := disk
					if cmd[0] == "build" {
						want = "CONFIG_X=y\n"
					}
					if string(got) != want || (want == "" && !os.IsNotExist(err)) {
						t.Errorf("%v: got %q %v, want %q", cmd, got, err, want)
					}
					if disk == "CONFIG_X=y\n" {
						if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(stamp) {
							t.Error("matching content rewritten")
						}
					}
				}
			})
		}
	}
}

func TestMultiUnitSharedPackageConflictingKConfigFails(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//a","//b"]}`,
		"sdk/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.KConfig("sdk").SetDescription("SDK configuration")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("sdk").SetKind(api.TargetVoid)
	})
}
`,
		"a/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//sdk")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("a").SetKind(api.TargetVoid)
	})
}
`,
		"b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//sdk")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("b").SetKind(api.TargetVoid)
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "a": {
      "roots": ["//a"],
      "entries": { "//sdk": { "kconfig": "CONFIG_A=y\n" } }
    },
    "b": {
      "roots": ["//b"],
      "entries": { "//sdk": { "kconfig": "CONFIG_B=y\n" } }
    }
  }
}
`,
	})

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "build")
	if code == 0 {
		t.Fatalf("build should fail on conflicting shared KConfig, stdout=%s stderr=%s", stdout, stderr)
	}
	if !strings.Contains(stderr, "conflicting Kconfig .config content") {
		t.Fatalf("error should name the Kconfig conflict, got: %s", stderr)
	}
}
