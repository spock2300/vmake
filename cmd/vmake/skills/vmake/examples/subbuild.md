# Host Codegen Tools and Multi-Unit Builds

Demonstrates building a host code generator with `SetHostPackage(true)` and invoking it via `UseTargetOutput` to produce generated headers before compiling the target application.

## Prerequisites

- Declare `p.AddRequires("//tools")` so the lazy loader loads `tools/build.go`.
- Mark the tool package as a host package in `tools/build.go` with `ctx.SetHostPackage(true)` in `OnConfig` so it builds with the host toolchain even when the main target cross-compiles.

## build.go

```go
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
```

## tools/build.go

```go
package main

import (
    "fmt"

    "github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.SetHostPackage(true)
        ctx.Option("magic").SetDefault("42")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("codegen").
            SetKind(api.TargetBinary).
            AddFiles("*.c").
            AddCFlags(fmt.Sprintf("-DMAGIC=%s", ctx.String("magic")))
    })
}
```

## Read-only queries

`vmake inspect`, `query`, `deps graph|why|check` and `check-symbols` run
`OnConfig`/`OnBuild` with the restricted read-only interpreter, so the
`SetBuildFunc` code above is declared but never executed during queries. Keep
writes and commands inside `SetBuildFunc` (or deferred generators/`OnInstall`)
rather than directly in `OnBuild`; query violations fail with
`read-only inspection`. This is a capability limit, not an OS sandbox.

## See Also

- references/advanced-build.md — Cross-compiling and host packages
- references/containers-and-deps.md — Dependencies and canonical IDs
- SKILL.md - Core Invariants
- references/api.md — BuildContext methods
- examples/multi-package.md — Multi-package dependency wiring
- Fixtures: `test_data/07_subbuild_codegen`
