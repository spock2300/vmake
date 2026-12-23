# Example: Multi-Target & Multi-Package Workspace

Combines multiple targets in one package (static library, binary, object library, and native test target) with a multi-package workspace wired via `vmake.json` `roots`, `AddRequires`, and `<pkg>:<target>` edges.

## Workspace Layout

```text
myproject/
├── vmake.json          # Entry roots: ["//", "//app"] (or ["//app"])
├── build.go            # Optional root ("//") for shared GlobalOption definitions
├── lib/
│   ├── build.go        # Static library + unit test ("//lib")
│   ├── include/utils.h
│   ├── src/common.c
│   ├── src/utils.c
│   └── tests/utils_test.c
└── app/
    ├── build.go        # Binary consuming "//lib" ("//app")
    └── src/main.c
```

## `vmake.json`

```json
{
  "roots": ["//", "//app"]
}
```

## `build.go` (Optional Root for Global Options)

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("enable_trace").
			SetDefault(false).
			SetDescription("Enable trace logging across all packages")
	})
}
```

## `lib/build.go` (Library + Shared Object + Test Target)

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		// Compile shared code once and reuse across targets
		ctx.Target("common").
			SetKind(api.TargetObject).
			AddFiles("src/common.c")

		ctx.Target("utils").
			SetKind(api.TargetStatic).
			AddFiles("src/utils.c").
			AddPublicIncludes("include").
			AddDeps("common")

		// Native test target: excluded from plain `vmake build` and `install/`
		ctx.Target("utils_test").
			SetKind(api.TargetBinary).
			SetTest(true).
			AddFiles("tests/utils_test.c").
			AddDeps("utils")
	})
}
```

## `app/build.go` (Cross-Package Consumer)

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//lib") // Package-graph edge (lazy loading)
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("myapp").
			SetKind(api.TargetBinary).
			AddFiles("src/main.c").
			AddDeps("//lib:utils") // Target-DAG edge (or UseRequires() for all active requires)
	})
}
```

## Running & Verifying

```bash
vmake build                                # Builds //lib:utils then //app:myapp (skips tests)
vmake build --tests                        # Also builds //lib:utils_test
vmake test                                 # Builds defaults and runs native test targets
vmake build --install                      # Installs bin/myapp (skips static libs)
vmake build --install --install-type sdk   # Also installs lib/libutils.a + public includes
vmake deps graph --targets                 # Dependency & target graph
vmake deps check                           # Audits cycles, internal/, and header boundaries
```

## Key Points

- **Lazy loading from roots**: Only packages listed in `vmake.json` `"roots"` (or active config `"root"`/`"roots"`) and reachable via `AddRequires` are loaded. Unreferenced directories with `build.go` are ignored.
- **Canonical IDs**: Local packages are `"//"` or `"//<rel/path>"`. Same-package target deps use bare names (`"utils"`); cross-package deps use `"//lib:utils"` or `"//lib:*"`.
- **Target defaults & tests**: `ctx.Target(name)` defaults to `api.TargetBinary` and `IsDefault() == true`. `SetTest(true)` skips normal builds and installation; combining `SetTest(true)` with `SetDefault(false)` excludes a test from `vmake test` and `--tests`. In a single-unit build, `vmake test` fails preflight if no effective root is host-runnable. Multi-unit builds skip that preflight and check the platform of each default binary test target before running it. If preflight and build succeed and there are no such targets, `vmake test` exits 0 (`Tests succeeded: no test targets`), even for all-cross multi-unit builds. Use `vmake build --tests` to build tests without executing them.
- **`AddPublicIncludes` implies `AddIncludes`** and propagates transitively along `AddDeps`.

## See Also

- `references/containers-and-deps.md` — `vmake.json`, canonical IDs, and architecture boundaries
- `references/advanced-build.md` — Target kinds, `AddPublic*`, and test targets
- `references/api.md` — Target and Package setters
