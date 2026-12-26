package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("debug").
			SetDefault(false).
			SetDescription("Enable debug mode").
			SetGroup("General")

		ctx.Option("verbose").
			SetDefault(false).
			SetDescription("Enable verbose output").
			SetGroup("General")

		ctx.Option("feature_a").
			SetDefault(true).
			SetDescription("Enable feature A").
			SetGroup("Features")

		ctx.Option("feature_b").
			SetDefault(false).
			SetDescription("Enable feature B").
			SetGroup("Features")

		ctx.Option("platform").
			SetDefault("linux").
			SetValues("linux", "macos", "windows").
			SetDescription("Target platform").
			SetGroup("Platform")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		target := ctx.Target("conditional_app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c")
		if ctx.Bool("debug") {
			target.AddDefines("DEBUG_MODE")
		}
		if ctx.Bool("verbose") {
			target.AddDefines("VERBOSE")
		}
		if ctx.Bool("feature_a") {
			target.AddDefines("FEATURE_A")
		}
		if ctx.Bool("feature_b") {
			target.AddDefines("FEATURE_B")
		}
		target.AddDefines("PLATFORM=\"" + ctx.String("platform") + "\"")
		if ctx.Bool("debug") {
			target.AddCFlags("-g", "-O0")
		} else {
			target.AddCFlags("-O2")
		}
		switch ctx.String("platform") {
		case "linux":
			target.AddCFlags("-DLINUX")
		case "macos":
			target.AddCFlags("-DMACOS")
		case "windows":
			target.AddCFlags("-DWINDOWS")
		}
	})
}
