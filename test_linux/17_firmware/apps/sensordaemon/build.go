package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//libs/libcore")

	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("sensordaemon").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddDeps("//libs/libcore:core")
		libcoreSo := t.UseTargetOutput("//libs/libcore:core")
		t.AddLdFlags(libcoreSo, "-Wl,-rpath=/usr/lib")
	})
}
