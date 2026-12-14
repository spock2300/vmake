package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.AddRequires("//tools")

	p.OnBuild(func(ctx *api.BuildContext) {
		genHeader := ctx.BuildPath("output", "generated.h")
		gen := ctx.Target("gen").
			SetKind(api.TargetVoid).
			AddOutputs(genHeader).
			SetBuildFunc(func(p *api.Package) error {
				if err := os.MkdirAll(filepath.Dir(genHeader), 0755); err != nil {
					return err
				}
				ctx.Run(ctx.TargetOutput("//tools:codegen"), genHeader)
				return nil
			})
		gen.UseTargetOutput("//tools:codegen")

		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddDeps("gen").
			AddCFlags(fmt.Sprintf("-I%s", filepath.ToSlash(ctx.BuildPath())))
	})
}
