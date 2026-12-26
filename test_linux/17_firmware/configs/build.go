package main

import (
	"os"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("configs").SetKind(api.TargetVoid).
			AddInputs("overlay").
			AddOutputs("output").
			SetBuildFunc(func(act *api.ActionContext) error {
				stageDir := act.BuildPath("output")
				os.RemoveAll(stageDir)
				return api.CopyDir(act.RecipePath("overlay"), stageDir)
			})
	})
}
