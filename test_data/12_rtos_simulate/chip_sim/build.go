package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("chip_model").
			SetDefault("sim_v1").
			SetValues("sim_v1", "sim_v2")
		ctx.When(api.Eq("chip_model", "sim_v1"), func(ctx *api.ConfigContext) {
			ctx.AddGlobalCFlags("-DSIM_V1")
		})
		ctx.When(api.Eq("chip_model", "sim_v2"), func(ctx *api.ConfigContext) {
			ctx.AddGlobalCFlags("-DSIM_V2")
		})
		ctx.AddGlobalCFlags("-Wall", "-Wextra", "-ffunction-sections", "-fdata-sections")
		ctx.AddGlobalLdFlags("-Wl,--gc-sections")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("chip").SetKind(api.TargetStatic).SetDefault(true).
			AddFiles("src/*.c").
			AddPublicIncludes("include")
		ctx.Target("linker").SetKind(api.TargetVoid).
			AddNamedOutput("linker_script", ctx.RecipePath("linker", "sim.ld"))
	})
}
