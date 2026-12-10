package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetCompilerIndependent(true) })
	p.OnRequire(func(ctx *api.RequireContext) { ctx.AddRequires("//policy") })
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("bundle.img")
		if !filepath.IsAbs(out) {
			panic("firmware declaration has no build directory: " + out)
		}
		t := ctx.Target("bundle").SetKind(api.TargetVoid).UseRequires().AddOutputs(out).SetInstall(true)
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
