package main

import (
	"os"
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
		{"replace", `pack.UseTargetOutput(":rom", "img")`, `delete(ctx.GetTargets(), "rom"); ctx.Target("rom").SetKind(api.TargetVoid).SetDefault(false).AddNamedOutput("img", "b")`, "no longer valid"},
		{"different placement", `rom.RemoveOutputs("a").AddNamedOutput("img", "{output}.bin"); pack.UseTargetOutput(":rom", "img")`, `rom.RemoveOutputs("{output}.bin").AddNamedPostLinkOutput("img", "{output}.bin")`, "no longer valid"},
		{"same placement", `pack.UseTargetOutput(":rom", "img")`, `rom.SetKind(api.TargetBinary)`, ""},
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
	const header = `package main
import (
 "os"
 "path/filepath"
 "github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
`
	const producer = `p.OnBuild(func(ctx *api.BuildContext) {
  ctx.Target("firmware").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
   ctx.Run(ctx.CC(), filepath.Join(ctx.SourceDir(), "main.c"), "-o", ctx.BuildPath("firmware"))
   return nil
  }).AddPostLinkBin().AddPostLinkHex()
  ctx.Target("native").SetKind(api.TargetBinary).AddFiles("main.c").AddPostLinkBin().AddPostLinkHex()
 })
`
	const consumer = `p.OnBuild(func(ctx *api.BuildContext) {
  pack := ctx.Target("pack").SetKind(api.TargetVoid)
  files := map[string]string{}
  for _, target := range []string{"firmware", "native"} {
   for _, ext := range []string{"bin", "hex"} {
    name := target+"."+ext
    files[name] = pack.UseTargetOutput("PREFIX"+target, ext)
    pack.AddOutputs(ctx.BuildPath("read-"+name))
   }
  }
  pack.SetBuildFunc(func(p *api.Package) error {
   for name, path := range files {
    data, err := os.ReadFile(path)
    if err != nil { return err }
    if err := os.WriteFile(filepath.Join(ctx.BuildDir(), "read-"+name), data, 0644); err != nil { return err }
   }
   return nil
  })
 })
}`
	for _, tc := range []struct{ scope, prefix string }{{"local", ":"}, {"dependency", "//prod:"}, {"unit", "@boot://prod:"}} {
		t.Run(tc.scope, func(t *testing.T) {
			dir := canonicalTempDir(t)
			prod := dir
			main := header
			if tc.scope == "local" {
				main += producer
			} else {
				prod = filepath.Join(dir, "prod")
				writeExtensionFile(t, filepath.Join(prod, "build.go"), header+producer+"}")
				if tc.scope == "dependency" {
					main += `p.AddRequires("//prod")` + "\n"
				} else {
					writeCLIFiles(t, dir, map[string]string{"vmake.json": `{"roots":["//prod","//"]}`, "configs/default.json": `{"version":"1","units":{"boot":{"root":"//prod"},"app":{"root":"//"}}}`})
				}
			}
			writeExtensionFile(t, filepath.Join(prod, "main.c"), "int main(void) { return 0; }\n")
			writeExtensionFile(t, filepath.Join(dir, "build.go"), main+strings.ReplaceAll(consumer, "PREFIX", tc.prefix))
			if out, stderr, code := runBuildCommand(t, dir, "build"); code != 0 {
				t.Fatalf("%s %s", out, stderr)
			}
			read := func(root, name string) string {
				t.Helper()
				matches, err := filepath.Glob(filepath.Join(root, "build", "*", name))
				if err != nil || len(matches) != 1 {
					t.Fatalf("%s: %v %v", name, matches, err)
				}
				data, err := os.ReadFile(matches[0])
				if err != nil || len(data) == 0 {
					t.Fatalf("%s: empty or unreadable: %v", name, err)
				}
				return string(data)
			}
			for _, name := range []string{"firmware.bin", "firmware.hex", "native.bin", "native.hex"} {
				if read(dir, "read-"+name) != read(prod, name) {
					t.Errorf("wrong artifact: %s", name)
				}
			}
		})
	}
}
