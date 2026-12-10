package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestIncrementalVoidTracksConfiguredTools(t *testing.T) {
	for _, name := range []string{"LD", "RANLIB", "MAKE"} {
		t.Run(name, func(t *testing.T) {
			root, state, bin := canonicalTempDir(t), t.TempDir(), t.TempDir()
			tc := toolchain.GetBuiltinHost()
			tc.Name = "void-tools-" + storage.OwnerKey(root)[:12]
			for _, entry := range tc.Tools.Entries() {
				if entry.Name == name {
					*entry.Value = writeCompilerProbe(t, bin, "probe", "A")
				} else if *entry.Value != "" {
					path, err := exec.LookPath(*entry.Value)
					if err != nil {
						t.Fatal(err)
					}
					*entry.Value = path
				}
			}
			if err := toolchain.GetManager().RegisterToolchain(tc.Name, tc); err != nil {
				t.Fatal(err)
			}
			writeCLIFiles(t, root, map[string]string{"part.c": "int part(void) { return 1; }\n", "build.go": fmt.Sprintf(`package main
import ("os";"os/exec";"github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package){p.OnBuild(func(c *api.BuildContext){
 c.Target("part").SetKind(api.TargetStatic).AddFiles("part.c")
 out:=c.BuildPath("tool.txt");c.Target("probe").SetKind(api.TargetVoid).AddDeps("part").AddInputs("build.go").AddOutputs(out).SetInstall(true).SetBuildFunc(func(_ *api.Package)error{b,err:=exec.Command(c.Env()[%q],"--emit").Output();if err!=nil{return err};return os.WriteFile(out,b,0644)})
 untouched:=c.BuildPath("opaque.txt");c.Target("opaque").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(untouched).SetBuildFunc(func(_ *api.Package)error{return os.WriteFile(untouched,[]byte("opaque"),0644)})
 })}`, name)})
			var nativePath string
			check := func(marker, status string) {
				t.Helper()
				stdout, stderr, code := runCLI(t, root, state, nil, "build", "--install", "--toolchain", tc.Name)
				if code != 0 {
					t.Fatalf("%s\n%s", stdout, stderr)
				}
				report := loadBuildReport(t, root)
				if len(report.Targets) != 3 {
					t.Fatalf("targets: %+v", report.Targets)
				}
				for _, target := range report.Targets {
					if target.Target == "part" {
						if len(target.Outputs) != 1 {
							t.Fatal(target.Outputs)
						}
						if nativePath != "" && (target.Outputs[0] != nativePath || target.Status != "up-to-date") {
							t.Fatalf("native target changed: %+v", target)
						}
						nativePath = target.Outputs[0]
					} else if target.Status != status {
						t.Fatalf("%s: got %s, want %s", target.Target, target.Status, status)
					}
				}
				if got := strings.TrimSpace(string(demandFile(t, filepath.Join(root, "install", "tool.txt")))); got != marker {
					t.Fatalf("installed %q, want %q", got, marker)
				}
			}
			check("A", "built")
			check("A", "up-to-date")
			writeCompilerProbe(t, bin, "probe", "B")
			check("B", "built")
		})
	}
}
