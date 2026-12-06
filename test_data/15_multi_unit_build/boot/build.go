package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//sdk")

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("boot").
			SetKind(api.TargetBinary).
			AddFiles("main.c").
			AddDeps("//sdk:sdk")
	})
}
