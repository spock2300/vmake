package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigSetPreservesExistingFormattingAndOrder(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)
	original := `{
  "version": "1",
  "description": "CLI sparse",
  "entries": {
    "//": {
      "options": {
        "legacy": false
      }
    }
  }
}
`
	writeCLIFiles(t, dir, map[string]string{
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("legacy").SetType(api.OptionBool).SetDefault(false)
		ctx.Option("debug_symbols").SetType(api.OptionBool).SetDefault(false)
	})
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("app").SetKind(api.TargetVoid) })
}
`,
		"configs/default.json": original,
	})
	path := filepath.Join(dir, "configs", "default.json")
	if _, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "config", "--set", "//:debug_symbols=true"); code != 0 {
		t.Fatalf("config --set failed: %s", stderr)
	}
	wantAdd := `{
  "version": "1",
  "description": "CLI sparse",
  "entries": {
    "//": {
      "options": {
        "legacy": false,
        "debug_symbols": true
      }
    }
  }
}
`
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != wantAdd {
		t.Fatalf("config --set rewrote order/formatting:\n%s", got)
	}
	if _, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "config", "--unset", "//:debug_symbols"); code != 0 {
		t.Fatalf("config --unset failed: %s", stderr)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != original {
		t.Fatalf("config --unset did not restore original formatting:\n%s", got)
	}
}
