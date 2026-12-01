# Configuration Options

Demonstrates the option system: defining build-time options and using conditional expressions to adapt compilation flags.

## Prerequisites

- VMake installed with a host C toolchain (`gcc`/`g++` on Linux, `cc`/`c++` on macOS); run from the project directory (VMake searches upward for `vmake.json` or `build.go`; a `.vmake/`-only directory counts only when it is the starting directory).

## build.go

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("debug").
			SetType(api.OptionBool).
			SetDefault(false).
			SetDescription("Enable debug mode").
			SetGroup("General")

		ctx.Option("features").
			SetType(api.OptionChoice).
			SetDefault("standard").
			SetValues("minimal", "standard", "full").
			SetDescription("Feature set").
			SetGroup("General")

		ctx.Option("ssl").
			SetType(api.OptionBool).
			SetDefault(false).
			SetDescription("Enable SSL support").
			SetGroup("SSL")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("config_app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddDefines(ctx.If("ssl", "USE_SSL")).
			AddDefines(ctx.If("debug", "DEBUG=1")).
			AddDefines(ctx.Select("features", map[string]string{
				"minimal":  "FEATURES_MINIMAL",
				"standard": "FEATURES_STANDARD",
				"full":     "FEATURES_FULL",
			})).
			AddDefines("FEATURE_SET=\"" + ctx.String("features") + "\"").
			AddLinks(ctx.If("ssl", "ssl", "crypto"))
	})
}
```

## Project Structure

```
myproject/
├── build.go
└── src/
    └── main.c
```

```c
#include <stdio.h>

int main(void) {
#ifdef USE_SSL
    puts("ssl enabled");
#endif
    return 0;
}
```

## What This Demonstrates

- **`p.OnConfig`** - Config phase hook (Phase 2 in the lifecycle)
- **`ctx.Option(name)`** - Define an option with fluent API
- **`SetType(api.OptionBool/Choice/String/Int)`** - Option type
- **`SetDefault(value)`** - Default value
- **`SetDescription(text)`** - Help text
- **`SetGroup(name)`** - TUI group; `SetGroup(api.GroupGlobal)` also makes the option global (`IsGlobal()`), so it is excluded from package `GenerateConfigDefines`/`GenerateConfigHeader` output and handled as a global option
- **`ctx.If("option", vals...)`** - Conditional for **bool** options (returns the chosen strings when true, `nil` otherwise; pass the slice directly to `...any` helpers such as `AddCFlags`/`AddDefines`/`AddDeps` — no `...` spread there)
- **`ctx.Select("option", map)`** - Map a String/Choice option value to a flag or define
- **`ctx.String("option")`** - Read a String/Choice option

## Running with Options

```bash
# Use TUI to configure
vmake config

# Or set / unset option values non-interactively (format: [pkg:]option=value).
# The package prefix must be a canonical package ID ("//", "//app"); it is
# required for non-global options.
vmake config --set //:debug=true --set //:features=full
vmake config --unset //:debug

# Show effective option values and generated -DCONFIG_* defines
vmake query config //

# Build-mode axes can be overridden per build without touching configs/
vmake build
vmake build --set optimization=2 --set debug_info=on
vmake build --set optimization=s --set assertions=off
```

## Switching Configuration Files

```bash
vmake config copy minimal
vmake config describe -c minimal "minimal feature set, no SSL"
vmake config use minimal
vmake config --set //:features=minimal
vmake build
vmake build -c default
vmake config list
vmake config check --all
```

Tracked configuration profiles live under `<project>/configs/**/*.json` (`configs/default.json` by default, or `default_config` in `.vmake/project.json` alongside optional project-wide dependency `pins` managed by `vmake deps pin` / `vmake deps unpin`). `vmake config use <profile>` stores the developer's machine-local active selection in `.vmake/local.json` (`{"config": "configs/minimal.json"}`), while `-c` / `--config <profile>` overrides the selection statelessly for a single invocation without touching `.vmake/local.json`. Each configuration file stores sparse explicit global and per-package overrides and KConfig data, plus optional top-level `description`, `root`, and `roots` fields (`roots` lists multiple entry packages; `root` supplies one; these configuration overrides replace the manifest roots). `copy` leaves the active selection unchanged and rejects existing destinations; `describe` prints or sets the description; `use` switches the local cursor without running build scripts; `check` (`--all`) validates option types/choices, reachability, toolchains, `OnConfigureDeps`, and dry-run target declaration. TUI, `--set`, and `--unset` save only the selected file sparsely (derived `OnConfigureDeps`, `ChipProfile`, and `Option.Default()` values are not pinned unless explicitly overridden). If there was no saved default configuration before copying, use `vmake config copy default` to create `configs/default.json` from the active configuration before switching back, since `use` requires an existing file. In the TUI the description is the fixed `Description` row at the top of the options panel, edited with `D` or a click.

A configuration file in full:

```json
{
  "version": "1",
  "description": "Board A debug build",
  "root": "//",
  "global": { "toolchain": "host", "options": { "optimization": "2", "assertions": "off" } },
  "entries": {
    "//": { "options": { "debug": true } }
  }
}
```

All configurations share `.vmake/vmake.lock` and the existing BuildKey rules.
Use distinct installation `--prefix` directories to keep multiple installed builds.
See `SKILL.md - Multiple Project Configurations` for compatibility and error handling.

## Key Points

- Options are typed: Bool, String, Int, Choice
- `AddDefines(ctx.If("ssl", "USE_SSL"))` passes the `[]string` directly — `...any` methods (`AddDefines`, `AddCFlags`, `AddFiles`, `AddDeps`, ...) flatten slices. Do NOT spread into those (Go cannot spread `[]string` into `[]any`); `AddDeps`/`AddRequires` are also `...any`, so pass the slice directly rather than `deps...`
- `ctx.If` only accepts `OptionBool`; `ctx.Select` and `ctx.String` work for String/Choice options, and `ctx.When`/`ctx.Int`/`ctx.Bool` cover the rest (a mismatched accessor is a build error)
- Options are declared in `OnConfig`; `ctx.Option(...)` on `BuildContext`/`InstallContext`/`CleanContext` after the config phase is a build error. A late declaration through a path that is not locked (for example a captured `*Package`) is never resolved, so only its default/zero value is readable
- Choice options declare their allowed values with `SetValues(...)`; a non-empty `SetDefault` is validated against them after `OnConfig` (validation is skipped when the default is empty or `SetValues` was never called). `vmake config --set <pkg>:<option>=<value>` rejects invalid choices
- Don't map options to `-O*`: axis flags are appended after target flags, so the `optimization` axis wins for GCC — see `SKILL.md - Global Flags & Build Axes`
- Turn options into `-DCONFIG_*` defines or a generated `autoconf.h` with `ctx.GenerateConfigDefines()` / `ctx.GenerateConfigHeader()` in `OnBuild` — see `examples/config-to-define.md`
- Reading an option with a mismatched accessor (e.g. `ctx.Bool` on an OptionChoice) is a build error — use the accessor matching `SetType`: `ctx.Bool`, `ctx.String`, `ctx.Int` (there is no Choice accessor; OptionChoice is read with `ctx.String`)

## See Also

- references/api.md - Complete Option API, ConfigAccessor
- examples/config-to-define.md - Option → `-DCONFIG_*` / `autoconf.h` generation
- SKILL.md - Option & Conditional
