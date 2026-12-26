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
			SetKind(api.TargetVoid)
		codegenBin := gen.UseTargetOutput("//tools:codegen")
		gen.AddOutputs(genHeader).
			SetBuildFunc(func(act *api.ActionContext) error {
				outPath := act.BuildPath("output", "generated.h")
				if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
					return err
				}
				act.Run(codegenBin, outPath)
				return nil
			})

		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddDeps("gen").
			AddCFlags(fmt.Sprintf("-I%s", filepath.ToSlash(ctx.BuildPath())))
	})
}
