package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("bundle.img")
		t := ctx.Target("bundle").SetKind(api.TargetVoid).AddOutputs(out).SetInstall(true)
		image := t.UseTargetOutput("@app://app:app")
		t.SetBuildFunc(func(p *api.Package) error {
			data, err := os.ReadFile(image)
			if err != nil {
				return err
			}
			if err := os.WriteFile(out, data, 0644); err != nil {
				return err
			}
			f, err := os.OpenFile(filepath.Join(ctx.RecipeDir(), "runs"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = f.WriteString(out + "\n")
			return err
		})
	})
}
