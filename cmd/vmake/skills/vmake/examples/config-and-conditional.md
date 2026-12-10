# Example: Options, Conditional Dependencies & Config Propagation

Demonstrates declaring typed options in `OnConfig`, conditional package edges in `OnRequire`, generating `CONFIG_*` defines or `autoconf.h`, cross-package `ImportConfig`/`SyncConfigDefines`, and downward default derivation via `OnConfigureDeps`.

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

	// Two-phase OnRequire: always use discovery-safe When/WhenNot/WhenAny/If/Select
	p.OnRequire(func(ctx *api.RequireContext) {
		if ctx.When("enable_tls", true) {
			ctx.AddRequires("official/mbedtls")
		}
	})

	// Top-down default derivation along dependency edges
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		if ctx.HasOption("//chip", "use_dma") && ctx.Bool("enable_tls") {
			ctx.SetDefault("//chip", "use_dma", true)
		}
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		// Import //chip options and emit both -DCONFIG_* defines and generated/autoconf.h
		ctx.SyncConfigDefines("//chip")
		ctx.GenerateConfigHeader()

		t := ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddDefines(ctx.If("enable_tls", "USE_TLS=1")).
			AddDefines(ctx.Select("log_level", map[string]string{
				"debug": "LOG_VERBOSITY=3",
				"info":  "LOG_VERBOSITY=2",
				"error": "LOG_VERBOSITY=1",
			})).
			UseRequires()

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

The `official` registry must be registered and trusted (`vmake repo add official <url>` then `vmake repo trust official`). Discovery evaluates `When(...)` as true, so `official/mbedtls` must be resolvable even when `enable_tls` is false; `FilterDeps` prunes the edge afterwards.

## Commands

```bash
vmake config --set //app:enable_tls=true --set //chip:mcu=stm32f407
vmake query config //app
vmake config copy release_o2
vmake config use release_o2
vmake build --set optimization=2 --set assertions=off
vmake config check --all
```

## Key Points

- **`OnRequire` runs twice**: Phase 1 (discovery, nil config) evaluates `When`/`WhenNot`/`WhenAny` as `true`, `If` as its values, and `Select` as all mapped values; direct `ctx.Bool`/`String`/`Int` reads fail. Phase 2 (`FilterDeps`) prunes unselected branches.
- **Four macro mechanisms**: `GenerateConfigDefines()` (`-DCONFIG_*`), `GenerateConfigHeader()` (package-local `generated/autoconf.h` — never include from public headers), manual `AddDefines`, and `GlobalOption` auto-export (`CONFIG_*` unless `SetExportDefine(false)`).
- **`OptionChoice` dual macros**: Emits both `CONFIG_X="val"` and `CONFIG_X_VAL=1`.
- **No per-target `-O*` flags**: Build axes (`optimization`, `debug_info`, `assertions`) are appended after private target flags; control optimization via `--set optimization=2` or a tracked `configs/*.json` profile.
- **Pass slices directly**: `AddDefines(ctx.If(...))` flattens `[]string` automatically; never spread `...` into `...any` setters.

## See Also

- `references/options-and-flags.md` — Option rules, build axes, `GlobalOption` consistency, and cross-package reads
- `references/containers-and-deps.md` — `OnRequire` two-phase execution
- `references/api.md` — `Option`, `ConfigAccessor`, `DepConfigContext`
