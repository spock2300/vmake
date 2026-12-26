package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.AddRequires("//sdk")

	p.OnBuild(func(ctx *api.BuildContext) {
		app := ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("main.c").
			AddDeps("//sdk:sdk")
		app.UseTargetOutput("@boot://boot:boot")

		bundleOut := ctx.BuildPath("bundle.txt")
		bundle := ctx.Target("bundle").
			SetKind(api.TargetVoid).
			AddInputs("build.go").
			AddOutputs(bundleOut).
			SetInstall(true).
			AddDeps("app")
		bootBin := bundle.UseTargetOutput("@boot://boot:boot")
		bundle.SetBuildFunc(func(act *api.ActionContext) error {
			outPath := act.BuildPath("bundle.txt")
			if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
				return err
			}
			info, err := os.Stat(bootBin)
			if err != nil {
				return err
			}
			return os.WriteFile(outPath, []byte(fmt.Sprintf("boot=%v\n", info.Size() > 0)), 0644)
		})
	})
}
