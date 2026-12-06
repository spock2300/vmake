package main

import (
	"fmt"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.AddRequires("official/tinyexpr")

	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)

		ctx.Option("magic").
			SetDefault("42").
			SetValues("42", "99", "256")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		magic := ctx.String("magic")
		ctx.Target("codegen").
			SetKind(api.TargetBinary).
			AddFiles("*.c").
			AddCFlags(fmt.Sprintf("-DMAGIC=%s", magic)).
			UseRequires()
	})
}
