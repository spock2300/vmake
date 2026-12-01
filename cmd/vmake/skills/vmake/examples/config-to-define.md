# Config Options → C Compiler Defines

There are **four mechanisms** for mapping config options to `-D` compiler flags, plus `GenerateConfigHeader()` when you want the configuration in an `autoconf.h` header instead.
Pick the right one based on **macro naming** and **scope**.

## Prerequisites

- Go 1.26+ and a vmake binary built from the repository root: `CGO_ENABLED=0 go build -o vmake ./cmd/vmake`
- A working C compiler for the `host` toolchain
- Run commands from the project directory that contains `build.go` (the root package ID is `//`, not the directory name)

## Decision Table

| Mechanism | Scope | Macro naming | When |
|---|---|---|---|
| `GenerateConfigDefines()` | All targets in this package | Auto: `-DCONFIG_<NAME>=<value>` (bool true → `=1`, string → quoted; disabled bool → no define) | You control both option names and C code (`#if CONFIG_FOO`) |
| `OnBuild` + `ctx.Bool()` + `AddDefines` | One target (in this package) | Manual: any name | Third-party library expects specific names (e.g., lwIP wants `LWIP_PERF`, not `CONFIG_LWIP_PERF`) |
| `SetOnApply` + `AddGlobalCFlags` | Global (all packages) | Manual: any name | Architecture-wide flags all packages need (e.g., `-DAIC8800M40`) |
| `GlobalOption(...)` auto-export | Global (all packages) | Auto: `-DCONFIG_<NAME>=<value>`; rename with `SetMacroName` | Platform contracts and feature switches everyone must see, value driven by configuration |

For the same automatic `CONFIG_*` macros as `GenerateConfigDefines` but from imported packages, see `examples/config-propagate.md`.

## Mechanism 1: GenerateConfigDefines — Automatic CONFIG_ Prefix

Simplest. Register options in `OnConfig`, call `ctx.GenerateConfigDefines()` in `OnBuild`. The defines are applied to every target of this package after `OnBuild` returns, so call position doesn't matter. Macro names are `CONFIG_<OPTION_NAME>` (uppercased, `-` → `_`); disabled bools emit no define (the generated header writes `/* #undef */` instead), and Choice options emit a second `CONFIG_X_<VALUE>=1` macro where the value is uppercased with `-` replaced by `_`.

The primary Choice macro is a **quoted string**: the argv element `-DCONFIG_PLATFORM="linux"` literally contains the quote characters (no shell is involved), and `compile_commands.json` stores it as `"-DCONFIG_PLATFORM=\"linux\""`. `SetValues` entries containing anything other than letters, digits, `_` or `-` (spaces, dots, `/`) produce invalid secondary macro names — keep choice values identifier-safe.

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("debug").SetType(api.OptionBool).
			SetDefault(false).
			SetDescription("Enable debug mode")
		ctx.Option("tick_hz").SetType(api.OptionInt).
			SetDefault(1000).
			SetDescription("Tick rate in Hz")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.GenerateConfigDefines()   // debug defaults to false → no define; emits -DCONFIG_TICK_HZ=1000

		ctx.Target("app").SetKind(api.TargetBinary).
			AddFiles("src/*.c")
	})
}
```

C code: `#if CONFIG_DEBUG`, configure with `vmake config`.

`SyncConfigDefines("a", "b")` is shorthand for `GenerateConfigDefines()` + `ImportConfig("a", "b")` (see `examples/config-propagate.md`).

The default macro name is `CONFIG_<OPTION_NAME>` (uppercased, `-` → `_`); `SetMacroName("LWIP_STATS")` overrides it on package and global options. Disabled bools emit no `-D` at all.

## GenerateConfigHeader: generated/autoconf.h

`ctx.GenerateConfigHeader()` in `OnBuild` writes `generated/autoconf.h` under the package's build directory (`build/<keyDir>/generated/` for local packages) and adds that directory to the include path of **this package's targets only** — dependents do not see it, and it is not installed. Include it from the package's own C sources as `#include "autoconf.h"`.

Content rules (same option collection as `GenerateConfigDefines`, driven by `ConfigToHeader`):

- Bool true → `#define CONFIG_X 1`; bool false → `/* #undef CONFIG_X */`
- Int → `#define CONFIG_X 42`; String/Choice → `#define CONFIG_X "value"`
- Choice additionally emits `#define CONFIG_X_VALUE 1` (uppercase, `-` → `_`)
- An option with neither a configured value nor a `SetDefault` is skipped entirely (not even an `#undef` comment)
- `Group("Global")` options (including the build axes, `toolchain` and `ctx.GlobalOption`) are excluded from the header; custom global options are exported globally as `-D` instead (see Mechanism 4)

### Macro table

| Option kind | Value | `-D` form (defines) | `autoconf.h` form |
|---|---|---|---|
| Bool | true | `-DCONFIG_X=1` | `#define CONFIG_X 1` |
| Bool | false | (none) | `/* #undef CONFIG_X */` |
| Int | 42 | `-DCONFIG_X=42` | `#define CONFIG_X 42` |
| String | `"uart0"` | `-DCONFIG_X="uart0"` | `#define CONFIG_X "uart0"` |
| Choice | `"fast"` | `-DCONFIG_X="fast"` + `-DCONFIG_X_FAST=1` | `#define CONFIG_X "fast"` + `#define CONFIG_X_FAST 1` |
| any | unset, no default | (none) | (none) |

```go
p.OnBuild(func(ctx *api.BuildContext) {
	ctx.GenerateConfigHeader()   // writes generated/autoconf.h, adds it to this package's include path

	ctx.Target("app").SetKind(api.TargetBinary).
		AddFiles("src/*.c")
})
```

Both mechanisms can be used together; `autoconf.h` never propagates, so public headers must not include it. `test_data/18_config_header` is the reference fixture.

## Mechanism 2: AddDefines with Manual Naming — Per-Target Control

Register options normally. In `OnBuild`, read values with `ctx.Bool()`/`ctx.Int()`/`ctx.String()` and build a define list manually. Pass to `target.AddDefines()`. Macro names are completely under your control.

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("perf").SetType(api.OptionBool).
			SetDefault(false).
			SetDescription("Enable performance counters")
		ctx.Option("stats").SetType(api.OptionBool).
			SetDefault(true).
			SetDescription("Enable statistics collection")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		var defines []string
		if ctx.Bool("perf") {
			defines = append(defines, "LWIP_PERF=1")
		}
		if !ctx.Bool("stats") {
			defines = append(defines, "LWIP_STATS=0")
		}

		ctx.Target("lwip").SetKind(api.TargetStatic).
			AddDefines(defines). // []string flattens into ...any — no "..." spread
			AddFiles("src/*.c")
	})
}
```

**Key points**:
- `AddDefines("LWIP_PERF=1")` produces `-DLWIP_PERF=1` on the compiler command line
- `AddDefines("KEY")` (no value) produces `-DKEY`
- Boolean options do NOT auto-convert to 1/0 — you must construct the string yourself
- The accessor must match `SetType`: `ctx.Bool` for `OptionBool`, `ctx.String` for `OptionString`/`OptionChoice` — a mismatch is a build error
- Use `ctx.BoolStr("name")` to get `"ON"` / `"OFF"` strings instead of `true`/`false`

**Also works with `AddCFlags` directly** — useful for flags that aren't pure defines:

```go
ctx.Target("app").SetKind(api.TargetBinary).
	AddCFlags(ctx.If("debug", "-DDEBUG=1")).
	AddCFlags(ctx.If("perf", "-DLWIP_PERF=1"))
```

The axis defaults already inject `-O0 -g`, so don't repeat optimization/debug flags in `ctx.If`; `AddDefines` is clearer when the purpose is purely `-D` defines — see `SKILL.md - Global Flags & Build Axes`.

## Mechanism 3: SetOnApply + AddGlobalCFlags — Global Flags

When a flag must be visible to **all packages** in the build, use `SetOnApply` with `AddGlobalCFlags`. The callback fires when config is resolved; you receive the resolved value and inject global compiler flags. Reserve this for real flags (architecture/ABI, link options); for plain `CONFIG_*` macros use Mechanism 4.

```go
p.OnConfig(func(ctx *api.ConfigContext) {
	ctx.Option("cpu").SetType(api.OptionChoice).
		SetDefault("cortex-m4").
		SetValues("cortex-m4", "cortex-m52").
		SetDescription("Target CPU core").
		SetOnApply(func(ctx *api.ConfigContext, val any) {
			ctx.AddGlobalCFlags("-mcpu="+val.(string), "-mthumb")
		})
})
```

Global flags apply to every target of every needed package in the build. They are buffered per package and concatenated in resolver order. Direct `AddGlobal*` calls in `OnConfig` are appended in callback registration order; then `OnApply` callbacks run in sorted option-name order within the package (duplicates are preserved — no deduplication). Flags from packages pruned by `FilterDeps` never leak, and their changes rebuild artifacts (global flags are part of the BuildKey). Use sparingly — prefer Mechanism 1 or 2 unless the flag truly needs cross-package visibility.

**Note**: `val` inside `SetOnApply` is already typed to the declared option type (`string` for Choice). `OptionInt` values are normalized from JSON `float64`/`int64` to `int`; other types are passed through unchanged.

## Mechanism 4: GlobalOption Auto-Export — Global CONFIG_ Macros

Declare a global option in `OnConfig`; vmake exports it to **every package** as `CONFIG_<NAME>` automatically, using the resolved configuration value. This replaces the `SetOnApply` + `AddGlobalCFlags` pair whenever the thing being exported is a macro — the value follows the configuration, so nothing is hardcoded in build.go.

```go
p.OnConfig(func(ctx *api.ConfigContext) {
	ctx.GlobalOption("cpu_clock_hz").SetType(api.OptionInt).SetDefault(416000000)
	ctx.GlobalOption("mcu").SetType(api.OptionChoice).
		SetDefault("py32f539").SetValues("py32f539")
	ctx.GlobalOption("variant").SetType(api.OptionChoice).
		SetDefault("M").SetValues("G", "L", "M").
		SetMacroName("PY32F539xx%s")   // value rendered into the macro name
})
```

With the defaults, every package's compile command contains `-DCONFIG_CPU_CLOCK_HZ=416000000`, `-DCONFIG_MCU="py32f539"`, `-DCONFIG_MCU_PY32F539=1`, and `-DPY32F539xxM=1`. Running `vmake config --set variant=L` changes the last macro to `-DPY32F539xxL=1` and invalidates the BuildKey, so all packages rebuild against the new value.

Value rules match `GenerateConfigDefines`:

| Option kind | Value | Emitted |
|---|---|---|
| Bool | true | `-DCONFIG_X=1` |
| Bool | false | (none) |
| Int | 42 | `-DCONFIG_X=42` |
| String | `"uart0"` | `-DCONFIG_X="uart0"` |
| Choice | `"fast"` | `-DCONFIG_X="fast"` + `-DCONFIG_X_FAST=1` |

- `SetMacroName("NAME")` replaces the default `CONFIG_<NAME>` macro name on **both** package options (emitted by `GenerateConfigDefines` / `GenerateConfigHeader`) and global options (auto-exported to every package); when the name contains `%s`/`%v`, the option value is rendered into it (`PY32F539xx%s` + `M` → `PY32F539xxM=1`) and only that macro is emitted.
- `optimization`, `debug_info`, `assertions`, `toolchain`, `target_os`, `target_triple` are skipped by default. Redeclare the option with a `SetMacroName` to opt it in; a built-in redeclaration must match the built-in Type/Default.
- Two global options producing the same macro with different values abort the configuration phase; identical definitions are deduplicated.
- A non-default package-level value in `entries.<pkg>.options` for a global option still wins inside that package, but the exported macro always uses the global value. A package value equal to the option's default is ignored when a global value exists; remove stale entry values when moving an option to `GlobalOption`.

## Reading Config Values

All accessors (`Bool`, `Int`, `String`, `BoolStr`, `When`, `WhenNot`, `WhenAny`, `If`, `Select`) exist on a shared `ConfigAccessor`, but **which values they see depends on the phase**:

| Phase | Values visible |
|---|---|
| `OnConfig` | Declared `SetDefault` values plus earlier `SetConfigValue` results only. Values saved in the active configuration (`configs/default.json` by default) are NOT loaded yet |
| `SetOnApply` | The resolved value for that option (saved config value, else default); `OptionInt` is normalized to `int`, other types are passed through |
| `OnBuild` / `OnInstall` / `OnClean` | Full resolved values: saved config + defaults + built-in/global options. `OnBuild` and `OnConfigureDeps` additionally accept `<pkg>:<option>` cross-package reads |
| `OnRequire` | Pass 1 (discovery): none; only `When`/`WhenNot`/`WhenAny`/`If`/`Select` are allowed. Pass 2 (`FilterDeps`): this package's `entries.<pkg>.options` values plus resolved global option values; direct reads of those values are allowed |

```go
ctx.Bool("debug")           // bool → bool (OptionBool only — accessor must match type)
ctx.Int("tick_hz")          // int → int (OptionInt only)
ctx.String("platform")      // string → string (OptionString/OptionChoice only)
ctx.BoolStr("debug")        // bool → "ON" / "OFF"
ctx.Bool("//firmware:graphics_accel") // OnBuild/OnConfigureDeps: another package's resolved package-local option
ctx.When("x", "val")        // true iff option "x" == "val" (works in OnRequire too)
ctx.WhenNot("x", "val")     // true iff option "x" != "val" (works in OnRequire too)
ctx.WhenAny("x", "a", "b")  // true iff option "x" is "a" or "b" (works in OnRequire too)
```

Global options (`chip`, `toolchain`, custom `GlobalOption`s) are normally read by bare name. A package-qualified global read uses the canonical package ID (`//owner:chip`, or `<repo>/<pkg>:chip`) and resolves the owner's effective value, including that package's `entries.<pkg>.options` override, so it can differ from the bare-name read.

In `OnConfig`, options must already be declared (`ctx.Option(...)`) in that same callback before they can be read. Do not branch on user configuration there — move that logic to `OnBuild`, `OnInstall`, `OnClean`, or `SetOnApply`.

Newly registered options that haven't been written to the active configuration yet (first build after adding an option) will use their `SetDefault` value in `OnBuild`. No need to run `vmake config` first.

## Running / Verifying

Minimal project (the root `build.go` package has canonical ID `//`; the directory name is not a package ID):

`myapp/build.go`:

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("debug").SetType(api.OptionBool).
			SetDefault(false).
			SetDescription("Enable debug output")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.GenerateConfigDefines()

		ctx.Target("app").SetKind(api.TargetBinary).
			AddFiles("src/*.c")
	})
}
```

`myapp/src/main.c`:

```c
#include <stdio.h>

int main(void) {
#ifdef CONFIG_DEBUG
    printf("debug build\n");
#else
    printf("release build\n");
#endif
    return 0;
}
```

```bash
cd myapp
vmake config --set //:debug=true     # local option: <pkg>:<option>; global options use --set debug=true (no prefix)
vmake build --install
./install/bin/app                     # expected: debug build
```

Without the `--set`, `build/compile_commands.json` has no `-DCONFIG_DEBUG` and the binary prints `release build`. With it, the entry for `src/main.c` contains `-DCONFIG_DEBUG=1`. `test_data/19_config_defines` is the reference fixture for the defines path.

## Common Mistakes

**Using `GenerateConfigDefines` but C code expects non-CONFIG_ names:**
```go
// WRONG: generates -DCONFIG_LWIP_PERF=1, but lwIP checks #if LWIP_PERF
ctx.GenerateConfigDefines()
```
Fix: use Mechanism 2 with `AddDefines("LWIP_PERF=1")`.

**Expecting `AddDefines("LWIP_PERF")` to auto-set value from bool option:**
```go
// WRONG: produces -DLWIP_PERF (no value), lwIP expects #if LWIP_PERF=1
AddDefines("LWIP_PERF")
```
Fix: construct the full `"KEY=VALUE"` string: `AddDefines("LWIP_PERF=1")`.

**Reading saved config in `OnConfig`:**
```go
// WRONG: sees SetDefault/SetConfigValue only, never saved configuration values
p.OnConfig(func(ctx *api.ConfigContext) {
    if ctx.Bool("debug") { /* never the user's configured value */ }
})
```
Fix: read resolved values in `OnBuild`/`OnInstall`/`OnClean`, or react with `SetOnApply`.

**Confusing scope of `GenerateConfigDefines`**:
- `GenerateConfigDefines()` emits `-D` flags for the current package's targets only. It does NOT propagate to dependent packages automatically. For that, the dependent package must call `ImportConfig` then `GenerateConfigDefines` (or `SyncConfigDefines`), and `autoconf.h` never crosses package boundaries. Global options are excluded from per-package generated defines; custom global options are auto-exported to every package as `-DCONFIG_*` instead (Mechanism 4).

## See Also

- **examples/config.md** — Options basics (ctx.If, ctx.Select, SetGroup)
- **examples/conditional.md** — Bool toggles, platform selection, conditional compilation
- **examples/config-propagate.md** — Cross-package config propagation with ImportConfig/SyncConfigDefines
- Option types, SetOnApply, accessor rules — `SKILL.md - Option & Conditional`
- The Choice primary + secondary macro pair — `SKILL.md - OptionChoice Generates Dual Macros`
- The general `CONFIG_` naming rule — `SKILL.md - Generated Defines Always Use the CONFIG_ Prefix`
- Frequent build.go errors — `SKILL.md - Common Mistakes`
