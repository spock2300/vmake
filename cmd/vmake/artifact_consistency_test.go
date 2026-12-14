package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFinalOutputBinding(t *testing.T) {
	for _, tc := range []struct{ name, use, change, diagnostic string }{
		{"remove", `pack.UseTargetOutput(":rom", "img")`, `rom.RemoveOutputs("a")`, "no longer valid"},
		{"redirect", `pack.UseOptionalTargetOutput("rom", "img")`, `rom.RemoveOutputs("a").AddNamedOutput("img", "b")`, "no longer valid"},
		{"ambiguous", `pack.UseTargetOutput("//:rom")`, `rom.AddOutputs("b")`, "no longer valid"},
		{"restore", `pack.UseTargetOutput(":rom", "img")`, `rom.RemoveOutputs("a").AddNamedOutput("img", "a")`, ""},
		{"query", `ctx.TargetOutput(":rom", "img")`, `rom.RemoveOutputs("a")`, ""},
		{"optional missing", `rom.RemoveOutputs("a"); if pack.UseOptionalTargetOutput(":rom", "img")!="" || len(pack.Inputs())!=0 || len(pack.PrivateDeps())!=0 { panic("stale binding") }`, `rom.AddOutputs("b")`, ""},
		{"strict missing", `rom.RemoveOutputs("a"); pack.UseTargetOutput(":rom", "img")`, `rom.AddOutputs("b")`, "has no named output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := canonicalTempDir(t)
			writeExtensionFile(t, filepath.Join(dir, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
 p.OnBuild(func(ctx *api.BuildContext){
  rom:=ctx.Target("rom").SetKind(api.TargetVoid).SetDefault(false).AddNamedOutput("img","a")
  pack:=ctx.Target("pack").SetKind(api.TargetVoid).SetDefault(false)
  _=rom; _=pack
  `+tc.use+`
 })
 p.OnBuild(func(ctx *api.BuildContext){
  rom:=ctx.Target("rom")
  `+tc.change+`
 })
}`)
			for _, cmd := range []string{"inspect", "build"} {
				out, stderr, code := runInspectCommand(t, dir, cmd)
				wantFailure := tc.diagnostic != "" && cmd == "build"
				if (code != 0) != wantFailure || !strings.Contains(out+stderr, tc.diagnostic) || (tc.diagnostic == "" && strings.Contains(out, "VMAKE_W_TARGET_DECLARE")) {
					t.Errorf("%s (%d): %s %s", cmd, code, out, stderr)
				}
			}
		})
	}
}

func TestVoidPostLinkConsumption(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires ELF post-link tools")
	}
	if _, err := exec.LookPath("objcopy"); err != nil {
		t.Skip(err)
	}
	dir := canonicalTempDir(t)
	writeExtensionFile(t, filepath.Join(dir, "main.c"), "int main(void) { return 0; }\n")
	writeExtensionFile(t, filepath.Join(dir, "build.go"), `package main
import (
 "bytes"
 "fmt"
 "os"
 "path/filepath"
 "github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
 p.OnBuild(func(ctx *api.BuildContext) {
  ctx.Target("firmware").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
   ctx.Run(ctx.CC(), filepath.Join(ctx.SourceDir(), "main.c"), "-o", ctx.BuildPath("firmware"))
   return nil
  }).AddPostLinkBin().AddPostLinkHex()
  pack := ctx.Target("pack").SetKind(api.TargetVoid).AddOutputs(ctx.BuildPath("verified"))
  bin := pack.UseTargetOutput(":firmware", "bin")
  hex := pack.UseTargetOutput(":firmware", "hex")
  pack.SetBuildFunc(func(p *api.Package) error {
   for ext, path := range map[string]string{"bin":bin, "hex":hex} {
    got, err := os.ReadFile(path)
    if err != nil { return err }
    want, err := os.ReadFile(ctx.BuildPath("firmware."+ext))
    if err != nil { return err }
    if len(got)==0 || !bytes.Equal(got,want) { return fmt.Errorf("wrong artifact %s",path) }
   }
   return os.WriteFile(ctx.BuildPath("verified"), []byte("ok"), 0644)
  })
 })
}`)
	if out, stderr, code := runBuildCommand(t, dir, "build"); code != 0 {
		t.Fatalf("build failed: %s\n%s", out, stderr)
	}
}
