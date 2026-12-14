package main

import (
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) {
		p.SetGit("https://github.com/codeplea/tinyexpr.git").
			AddVersion("1.0.0", "9907207e5def0fabdb60c443517b0d9e9d521393")
	})
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("tinyexpr").SetKind(api.TargetStatic).
			AddFiles(filepath.Join(ctx.SourceDir(), "tinyexpr.c")).
			AddCFlags("-Wno-error=missing-prototypes", "-Wno-error=array-bounds").
			AddPublicIncludes(ctx.SourceDir(), "@tinyexpr.h").
			AddPublicLinks("m")
	})
}
