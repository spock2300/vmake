package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//chip_sim")

	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("debug").
			SetDefault(true).
			SetDescription("Enable debug symbols")

		ctx.Option("optimize").
			SetDefault("O2").
			SetValues("O0", "O2", "Os").
			SetDescription("Optimization level")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		fw := ctx.Target("firmware").SetKind(api.TargetBinary).SetDefault(true).
			AddFiles("src/*.c").
			AddIncludes("include").
			AddCFlags("-"+ctx.String("optimize")).
			AddLdFlags(
				"-Wl,--print-memory-usage",
				"-nostartfiles",
			).
			UseRequires().
			AddPostLinkHex().
			AddPostLinkBin().
			AddPostLinkSize()
		if ctx.Bool("debug") {
			fw.AddCFlags("-g")
		}
		fw.SetLinkerScript(fw.UseTargetOutput("//chip_sim:linker", "linker_script"))

		tr := ctx.Target("test_runner").SetKind(api.TargetBinary).SetDefault(false).
			AddFiles("src/*.c").
			AddIncludes("include").
			AddCFlags("-DUNIT_TEST", "-Wall")
		if ctx.Bool("debug") {
			tr.AddCFlags("-g")
		}
	})
}
