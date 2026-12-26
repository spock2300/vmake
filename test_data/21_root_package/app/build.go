package main

import (
	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.AddRequires("//lib_a")

	p.OnBuild(func(ctx *api.BuildContext) {
		app := ctx.Target("root_app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			UseRequires()
		app.AddLdFlags(app.UseTargetOutput("//lib_a:lib_a"))
	})
}
