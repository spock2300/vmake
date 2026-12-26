package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//libs/libcore", "//libs/libnet")

	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("controlpanel").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddDeps("//libs/libcore:core", "//libs/libnet:net")
		libcoreSo := t.UseTargetOutput("//libs/libcore:core")
		libnetSo := t.UseTargetOutput("//libs/libnet:net")
		t.AddLdFlags(libcoreSo, libnetSo, "-Wl,-rpath=/usr/lib")
	})
}
