package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//libs/libcore")

	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("net").
			SetKind(api.TargetShared).
			AddFiles("src/*.c").
			AddPublicIncludes("include").
			AddCFlags("-fPIC").
			AddDeps("//libs/libcore:core").
			AddExcludeLibs("libcore")
		libcoreSo := t.UseTargetOutput("//libs/libcore:core")
		t.AddLdFlags(libcoreSo)
	})
}
