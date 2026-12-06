package main

import (
	"strings"
	"testing"
)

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
      "root": "//a",
      "entries": { "//sdk": { "kconfig": "CONFIG_A=y\n" } }
    },
    "b": {
      "root": "//b",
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
