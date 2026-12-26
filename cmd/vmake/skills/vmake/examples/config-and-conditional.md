# Example: Options, Conditional Dependencies & Config Propagation

Demonstrates declaring typed options in `OnConfig`, conditional package edges via `AddRequiresIf`, generating `CONFIG_*` defines or `autoconf.h`, cross-package `GenerateConfigDefines("//chip")` / `GenerateConfigHeader("//chip")`, and downward default derivation via `OnConfigureDeps`.

## Provider Package (`chip/build.go`)

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("mcu").
			SetDefault("stm32f405").
			SetValues("stm32f405", "stm32f407").
			SetDescription("Target microcontroller")
		ctx.Option("use_dma").
			SetDefault(true).
			SetDescription("Enable DMA transfers")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		// Emits -DCONFIG_MCU="stm32f405" -DCONFIG_MCU_STM32F405=1 -DCONFIG_USE_DMA=1
		ctx.GenerateConfigDefines()

		ctx.Target("chip").
			SetKind(api.TargetStatic).
			AddFiles("src/*.c").
			AddPublicIncludes("include")
	})
}
```

## Consumer Package (`app/build.go`)

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//chip")

	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("enable_tls").SetDefault(false).SetDescription("Enable TLS")
		ctx.Option("log_level").SetDefault("info").SetValues("debug", "info", "error")
		ctx.Option("tick_hz").SetDefault(1000)
	})

	p.AddRequiresIf(api.Enabled("enable_tls"), "official/mbedtls")

	// Top-down default derivation along dependency edges
	// (SetDefault is immediately visible to subsequent ctx.Bool("//chip:use_dma") reads when not explicitly overridden)
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		if ctx.HasOption("//chip", "use_dma") && ctx.Bool("enable_tls") {
			ctx.SetDefault("//chip", "use_dma", true)
		}
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		// Import //chip options and emit both -DCONFIG_* defines and generated/autoconf.h
		ctx.GenerateConfigDefines("//chip")
		ctx.GenerateConfigHeader("//chip")

		t := ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			UseRequires()
		if ctx.Bool("enable_tls") {
			t.AddDefines("USE_TLS=1")
		}
		switch ctx.String("log_level") {
		case "debug":
			t.AddDefines("LOG_VERBOSITY=3")
		case "info":
			t.AddDefines("LOG_VERBOSITY=2")
		case "error":
			t.AddDefines("LOG_VERBOSITY=1")
		}

		// Cross-package option read in OnBuild
		if ctx.String("//chip:mcu") == "stm32f407" {
			t.AddDefines("HAS_ETH_MAC=1")
		}
	})
}
```

## Project manifest (`vmake.json`)

```json
{
  "roots": ["//app"],
  "modules": {
    "official": "*"
  }
}
```

The `official` registry must be registered and trusted (`vmake repo add official <url>` then `vmake repo trust official`). Discovery visits every `AddRequiresIf(...)` branch unconditionally, so `official/mbedtls` must be resolvable even when `enable_tls` is false; `FilterDeps` prunes the edge afterwards.

## Read-only queries

`vmake inspect` and the other query commands evaluate `OnConfig`/`OnBuild`
with the restricted read-only interpreter: reads, env queries and declarations
work, while writes, `os/exec`, network calls, `Chdir`, exits and side-effecting
`api` helpers fail with `read-only inspection`. Put side effects in
`SetBuildFunc`/generators/`OnClean`; this is not an OS sandbox.

## Commands

```bash
vmake config --set //app:enable_tls=true --set //chip:mcu=stm32f407
vmake inspect --no-targets
vmake config copy release_o2
vmake config use release_o2
vmake config --set optimization=2 --set assertions=off
vmake build -i
vmake config check --all
```

To override one build only, use `vmake build -i -s optimization=2 -s assertions=off` in place of the last edit and build. This example has no top-level `units` field.

## Key Points

- **Package dependencies**: declare every branch once; VMake selects matching edges from resolved options.
- **Four macro mechanisms**: `GenerateConfigDefines()` (`-DCONFIG_*`), `GenerateConfigHeader()` (package-local `generated/autoconf.h` — never include from public headers), manual `AddDefines`, and `GlobalOption` auto-export (`CONFIG_*` unless `SetExportDefine(false)`).
- **`OptionChoice` dual macros**: Emits both `CONFIG_X="val"` and `CONFIG_X_VAL=1`.
- **No per-target `-O*` flags**: Build axes (`optimization`, `debug_info`, `assertions`) are appended after private target flags; control optimization via `--set optimization=2` or a tracked `configs/*.json` profile.
- **Spread slices normally**: Variadic list setters take `...string` (e.g. `t.AddDefines(defs...)`), and conditionals use plain Go `if`/`switch` or `ctx.Matches(cond)`.

## See Also

- `references/options-and-flags.md` — Option rules, build axes, `GlobalOption` consistency, and cross-package reads
- `references/containers-and-deps.md` — conditional package edges
- `references/api.md` — `Option`, `BuildContext`, `DepConfigContext`
