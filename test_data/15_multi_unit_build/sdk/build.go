package main

import (
	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("mode").SetDefault("app").SetValues("boot", "app")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("sdk").
			SetKind(api.TargetStatic).
			AddFiles("sdk.c").
			AddPublicIncludes("include")
		if ctx.String("mode") == "boot" {
			t.AddDefines("SDK_MODE=1")
		} else {
			t.AddDefines("SDK_MODE=2")
		}
	})
}
