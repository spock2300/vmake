package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("debug").
			SetDefault(false).
			SetDescription("Enable debug mode").
			SetGroup("General")

		ctx.Option("optimization").
			SetDefault("O2").
			SetValues("O0", "O1", "O2", "O3", "Os").
			SetDescription("Optimization level").
			SetGroup("General")

		ctx.Option("ssl").
			SetDefault(false).
			SetDescription("Enable SSL support").
			SetGroup("SSL")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		app := ctx.Target("config_app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddDefines("OPT_LEVEL=\"" + ctx.String("optimization") + "\"").
			AddCFlags("-" + ctx.String("optimization"))
		if ctx.Bool("ssl") {
			app.AddDefines("USE_SSL").AddLinks("ssl", "crypto")
		}
		if ctx.Bool("debug") {
			app.AddDefines("DEBUG=1")
		}
	})
}
