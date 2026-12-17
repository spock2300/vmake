package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c")
		if ctx.TargetOS() == "none" {
			t.AddLdFlags("-nostdlib", "-Wl,-e,main")
		}
	})
}
