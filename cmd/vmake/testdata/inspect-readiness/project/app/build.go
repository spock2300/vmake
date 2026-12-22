package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("label").SetType(api.OptionString).SetDefault("default")
	})
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetStatic).AddFiles("lib.c")
	})
}
