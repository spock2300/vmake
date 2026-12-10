package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.SetCompilerIndependent(true) })
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("policy").SetKind(api.TargetVoid) })
}
