package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("greeting").SetDefault("hello").SetValues("hello", "bonjour")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("greeter").SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddDefines("GREETING=\"" + ctx.String("greeting") + "\"")
	})
}
