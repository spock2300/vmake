# Complete API Demo

The most comprehensive example covering nearly the entire VMake API.

## Prerequisites

- VMake installed with a host C/C++ toolchain (the example sources are C++).
- Run commands from the project directory; VMake finds `build.go` by searching upward.

## build.go

```go
package main

import (
	"strconv"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("customer").
			SetType(api.OptionString).
			SetDefault("default").
			SetDescription("Customer name for branding")

		ctx.GlobalOption("product").
			SetType(api.OptionChoice).
			SetDefault("standard").
			SetValues("lite", "standard", "professional", "enterprise").
			SetDescription("Product edition")

		ctx.Option("debug").
			SetType(api.OptionBool).
			SetDefault(false).
			SetDescription("Enable debug mode").
			SetGroup("General")

		ctx.Option("verbose").
			SetType(api.OptionBool).
			SetDefault(false).
			SetDescription("Show compiler driver invocations (-v)").
			SetGroup("General")

		ctx.Option("ssl").
			SetType(api.OptionBool).
			SetDefault(false).
			SetDescription("Enable SSL support").
			SetGroup("SSL")

		ctx.Option("ssl_version").
			SetType(api.OptionString).
			SetDefault("1.1.1").
			SetDescription("SSL library version").
			SetGroup("SSL").
			SetShowIf(api.Enabled("ssl"))

		ctx.Option("thread_count").
			SetType(api.OptionInt).
			SetDefault(4).
			SetRange(1, 64).
			SetDescription("Number of worker threads").
			SetGroup("Performance")

		ctx.Option("shared_lib").
			SetType(api.OptionBool).
			SetDefault(false).
			SetDescription("Build as shared library").
			SetGroup("Build")

		ctx.Option("custom_prefix").
			SetType(api.OptionString).
			SetDefault("/usr/local").
			SetDescription("Installation prefix").
			SetGroup("Installation")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		threads := ctx.Int("thread_count")
		prefix := ctx.String("custom_prefix")
		sslVersion := ctx.String("ssl_version")

		ctx.Target("core_obj").
			SetKind(api.TargetObject).
			AddFiles("src/core.cpp").
			AddIncludes("include").
			AddDefines(ctx.Select("product", map[string]string{
				"lite":         "PRODUCT_LITE",
				"standard":     "PRODUCT_STANDARD",
				"professional": "PRODUCT_PROFESSIONAL",
				"enterprise":   "PRODUCT_ENTERPRISE",
			})).
			AddCxxFlags(ctx.If("debug", "-g", "-DDEBUG"))

		ctx.Target("utils_obj").
			SetKind(api.TargetObject).
			AddFiles("src/utils.cpp").
			AddIncludes("include")

		if ctx.When("shared_lib", true) {
			ctx.Target("mylib").
				SetKind(api.TargetShared).
				AddFiles("src/library.cpp").
				AddIncludes("src/internal").
				AddPublicIncludes("include").
				AddDeps("core_obj", "utils_obj").
				AddDefines(ctx.If("ssl", "USE_SSL")).
				AddDefines(ctx.If("ssl", "SSL_VERSION=\""+sslVersion+"\"")).
				AddDefines("THREAD_COUNT=" + strconv.Itoa(threads)).
				AddDefines("PREFIX=\"" + prefix + "\"")
		} else {
			ctx.Target("mylib").
				SetKind(api.TargetStatic).
				AddFiles("src/library.cpp").
				AddIncludes("src/internal").
				AddPublicIncludes("include").
				AddDeps("core_obj", "utils_obj").
				AddDefines(ctx.If("ssl", "USE_SSL")).
				AddDefines(ctx.If("ssl", "SSL_VERSION=\""+sslVersion+"\"")).
				AddDefines("THREAD_COUNT=" + strconv.Itoa(threads)).
				AddDefines("PREFIX=\"" + prefix + "\"")
		}

		ctx.Target("myapp").
			SetKind(api.TargetBinary).
			AddFiles("src/main.cpp").
			AddDeps("mylib").
			AddDefines("PREFIX=\"" + prefix + "\"").
			AddDefines(ctx.If("ssl", "USE_SSL")).
			AddDefines(ctx.If("ssl", "SSL_VERSION=\""+sslVersion+"\"")).
			AddCxxFlags(ctx.If("debug", "-g", "-fsanitize=address")).
			AddCxxFlags(ctx.If("verbose", "-v")).
			AddLinks(ctx.If("ssl", "ssl", "crypto")).
			AddLdFlags(ctx.If("debug", "-fsanitize=address"))

		ctx.Target("benchmark").
			SetKind(api.TargetBinary).
			AddFiles("src/benchmark.cpp").
			AddDeps("core_obj").
			AddCxxFlags("-DNDEBUG").
			SetTest(true)

		if ctx.Bool("verbose") {
			ctx.Target("debug_info").
				SetKind(api.TargetBinary).
				AddFiles("src/debug.cpp").
				AddDefines("VERBOSE_MODE").
				SetDefault(false) // [on-demand]: skipped unless explicitly referenced by an active target
		}
	})
}
```

## Project Structure

```
myproject/
├── build.go
├── include/
│   └── mylib.h
└── src/
    ├── core.cpp
    ├── utils.cpp
    ├── library.cpp
    ├── main.cpp
    ├── benchmark.cpp
    ├── debug.cpp
    └── internal/
        └── internal.h
```

## Running

```bash
# shared_lib is a package-local option: prefix it with the canonical package ID
# ("//" for the root package)
vmake config --set //:shared_lib=true

vmake build
# -> build/<keyDir>/myapp
# -> build/<keyDir>/libmylib.a       (default)
# -> build/<keyDir>/libmylib.so      (shared_lib=true; libmylib.dylib on macOS, libmylib.dll on Windows)
# Windows binary: build\<keyDir>\myapp.exe

vmake test
# builds and runs the benchmark test target (SetTest(true))
```

## What This Demonstrates

- **`ctx.GlobalOption(name)`** - Package-wide options accessible to all packages
- **`api.OptionInt`** - Integer option type
- **`ctx.Int(name)`** - Read int option value
- **`SetRange(min, max)`** - Inclusive integer option bounds
- **`SetShowIf(api.Condition)`** - Declarative conditional option visibility
- **`api.TargetObject`** - Intermediate object file target
- **`api.TargetShared`** - Shared library (`.so` on Linux, `.dylib` on macOS, `.dll` on Windows)
- **`ctx.When(option, value)`** - Returns bool for imperative conditionals
- **`ctx.Select(option, map)`** - Map a choice value to a define
- **Dynamic target creation** - Targets inside `if` blocks
- **`AddPublicIncludes`** - Propagates to dependents
- **`SetTest(true)`** - Test target: built and run by `vmake test`, skipped by ordinary builds

## API Coverage Summary

| Category | Methods Used |
|----------|-------------|
| Options | Bool, String, Int, Choice, Range, ShowIf, RejectIf, Option/GlobalOption |
| Conditionals | If, Select, When, Bool, String, Int |
| Targets | Object, Static, Shared, Binary, SetTest(true), Default(false) |
| Flags | CxxFlags, LdFlags, Defines |
| Dependencies | AddDeps, AddLinks |
| Utilities | AddIncludes, AddPublicIncludes |

## Key Points

- Choose static vs shared based on option: `if ctx.When("shared_lib", true)`
- Global options apply across packages
- Integer options need `strconv.Itoa()` for defines
- Object targets useful for multi-stage builds
- Language is auto-detected from file extension (`.c` → C, `.cpp`/`.cc`/`.cxx` → C++) — no manual setting needed
- Flags are ordered private target → axes → global → public target/propagated public, so per-target private `-O*` flags lose to the `optimization` axis, and public flags can override the global flag — set the axis instead (`--set optimization=0`); see `references/options-and-flags.md`
- The builtin `host` toolchain already injects `-Wall -Wextra` and `-fPIC` when compiling and `-Wl,--as-needed` when linking (ELF targets), so the targets don't repeat them; see `references/options-and-flags.md`
- Global options may be declared by multiple packages, but each declaration must use the same `Type` and `SetExportDefine`; `Default`s must match, except `chip` may leave one unset (the other fills it) and unions declared values; for other non-builtin options `SetValues` must match. Non-empty `SetMacroName` values must agree; merging is deterministic — sorted package names, first definition wins. Only global options are cross-validated; see `references/options-and-flags.md`
- `benchmark` uses `SetTest(true)`, so `vmake test` builds and runs it; `debug_info` keeps `SetDefault(false)` (listed as `[on-demand]`) and is built only if an active target references it explicitly

## See Also

- references/api.md - Full API reference
- references/gotchas.md - Linker groups, discovery reads, source patching
- references/advanced-build.md - Target API, public propagation, and hooks