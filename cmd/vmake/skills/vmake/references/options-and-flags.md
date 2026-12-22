# Options, Configurations, Defines & Build Flags

## Declaring Options in `OnConfig`

`SetDefault` and `SetValues` infer the option type automatically (`bool` → `OptionBool`, `int` → `OptionInt`, `string` → `OptionString`, `SetValues(...)` → `OptionChoice`), so `SetType(...)` is optional when a default or value list is supplied.

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.Option("enable_dma").SetDefault(true).SetDescription("Enable DMA")           // OptionBool
    ctx.Option("rx_buf_size").SetDefault(1024).SetDescription("RX buffer bytes")     // OptionInt
    ctx.Option("log_level").SetDefault("info").SetValues("debug", "info", "error")   // OptionChoice
    ctx.Option("custom_ld").SetDefault("board.ld")                                   // OptionString
    ctx.Option("cache_size").SetDefault(16).SetAdvanced(true)                        // Hidden in TUI until toggled ('a'); overridable via CLI/configs
    ctx.Option("internal_knob").SetDefault(false).SetInternal(true)                  // Container-internal only
})
```

- **Advanced options (`SetAdvanced(true)`)**: Display tier only. The TUI hides unmodified default-valued advanced options by default (toggle via header/in-list controls or press `a`; explicitly configured values stay visible), while CLI `--set`, `configs/*.json`, and `OnConfigureDeps` always allow overriding them.
- **Container-internal options (`SetInternal(true)`)**: May only be configured or read within the same container (e.g. via `OnConfigureDeps`). External consumers cannot set them in `configs/*.json`, CLI `--set`, `OnConfigureDeps`, or cross-package reads, and the TUI workbench hides them. `GlobalOption` cannot be marked internal.
- **Strict accessors**: In script contexts, reading an unknown option or using an accessor that mismatches the option's type is a build error. Options must be declared in `OnConfig`; declaring options in `OnBuild`/`OnInstall`/`OnClean` is a build error.

## Multiple Project Configurations

In the interactive `vmake config` workbench, packages stay in place inside their container directory tree with four states: `●` mandatory (roots and unconditionally reachable packages), `[x]` active optional, `[ ]` inactive conditional, and `◌` unwired exported packages from imported container `exports` manifests with `catalog != false` (read-only preview with `p.SetUsageHint(...)` / `p.AddRequires(...)` guidance; external subdirectories with zero active descendants start collapsed). Pure `SetCompilerIndependent(true)` units automatically omit the `Global` compiler node. Press `Space` on an optional package (or on the top enable row in the right pane) to toggle `[ ]` ↔ `[x]` directly in the draft when a unique unblocked edit (or unique single-package self-activation) without collateral sibling flips exists (`U` undoes; ambiguous, blocked, or collateral-impact edits open the candidate/impact confirmation modal), and press `f` to cycle tree filtering (`all` / `wired` / `active`). Multi-unit configs show real build units in the top bar (with live `●`/`○` active/on-demand unit badges) while keeping every unit's complete package tree intact; options inherited from `shared` or marked `SetShared(true)` edit `@shared` in place (`[shared]`, syncing all units live), and pressing `w` on any option row toggles its write scope between `@shared` and `@<unit>`. Use `F1` for help, `u` for units, `P` to switch profiles, `S` to save as a new `configs/<path>.json` profile, `/` for cross-unit search (`Esc` restores the prior position), `?` for option details, `r` to reset and `R` to clear or mask. `Ctrl+D` shows draft changes; Enter locates a change. `Ctrl+S` exits only after saving succeeds. A changed configuration or parent file blocks saving. In the main view, `q` cancels without saving (an unsaved draft opens the Save/Discard confirmation); Esc in the package tree also cancels, and `q` is literal while typing in inputs or handled by the active dialog. Return with Esc, or explicitly confirm reload (`l`, then `y`) to discard the draft. Read-only units show their repair reason; use headless `--unset` to remove an invalid override.

In multi-unit configurations, units execute on demand: default builds and target-aware `inspect` evaluate the active unit closure rooted at `install: true` units (or explicit `--unit <name>` selections) and pull in `install: false` producer units only when an active target references them via cross-unit `UseTargetOutput("@producer:...")`. Unreferenced `install: false` units are skipped and reported in `inspect` `data.inactiveUnits` (`inspect --no-targets` outputs all declared units in declaration order, and `vmake clean` without `--unit` cleans all declared units including currently inactive ones).

Tracked configurations live under `configs/**/*.json` (default `configs/default.json`) and share `.vmake/vmake.lock` and `.vmake/project.json` (`default_config` and `pins`). For CI and upgrades, run `vmake config check --all` to check every profile, including package reachability and target declarations.

- **Load errors:** Configuration version `"1"` still supports `extends` and `null` to clear inherited values. Every object rejects unknown fields. Fix the indicated field in JSON: a package entry allows only `options`, `kconfig`, and `selected_preset`. Remove old `entries.<pkg>.version` fields and use `vmake deps pin` or `vmake deps update`.
- **Unknown option:** `build` and `inspect` check the global keys and active package keys in each selected unit. Use the listed names to correct typos, or remove an obsolete override with `vmake config --unset`. Shared defaults for other units' packages are filtered by reachability. Move ordinary global options to `global.options`; the project toolchain goes in `global.toolchain`. The special package scopes for `toolchain`, `target_os`, and `target_triple` are unchanged.

```bash
vmake config copy release_o3
vmake config use release_o3        # Stores local cursor in .vmake/local.json
vmake build -i -c release_o3       # Build statelessly without changing .vmake/local.json
vmake config check --all           # Validate all tracked configurations
```

## Finding and changing an option

Use `vmake inspect --no-targets` to discover all units, or select a unit with `--unit app`. In `data` (or each `data.units[]`), match `packages[]` by `name` and check `needed`. Read `options[key]` for the effective value and `optionDefs[key].values` for choices when present. A definition with `group: "Global"` belongs to the unit's `global` and `globalOptionDefs` tables. Address that key without a package prefix, e.g. `@app:level`. See [references/inspect.md](inspect.md).

Choose the command for the intended scope. These examples are alternatives.

```bash
vmake build -i -s @app://lib:level=info               # This build only (unit override)
vmake build -i -s @shared://policy:algo=ed25519       # This build only (multi-unit shared default)
vmake config --set @app://lib:level=info              # Save in unit app of the active file
vmake config --set @shared://policy:algo=ed25519      # Save in top-level shared of a multi-unit file
vmake config -c release --set @app://lib:level=info   # Save in release without switching
vmake config --unset @app://lib:level                 # Clear in unit app (masks inherited/shared)
vmake config --unset @shared://policy:algo            # Clear in top-level shared (masks parent shared)
```

Files without a top-level `units` field use `[pkg:]option=value` (and reject `@shared:`). With a top-level `units` field, every `config --set` or `--unset` requires `@<unit>:` or `@shared:` even if `units` has only one entry (`@<unit>:` rejects packages outside that unit's static reachable closure; `@shared:` targets the top-level `shared` default layer, which `@<unit>:` entries override). Omit `=value` for `--unset`, which masks inherited values in the selected file and leaves parents unchanged. An unqualified `-s board=revC` broadcasts to units where the global option `board` is active, while `-s @shared:[pkg:]opt=val` injects a temporary override at the `shared` tier. `-s @boot:board=revC` requires that definition in `boot` itself. To verify a saved edit, inspect the same configuration without `-s`.

## Explaining inactive packages

An inactive package can be preconfigured. Its own settings do not make it reachable. Inspect the incoming edges and controlling options first. In a multi-unit project:

```bash
vmake config explain //lib
vmake config explain @app://lib --goal active --check --json
vmake config explain //lib --unit app --goal inactive -s @app://app:feature=true
```

Without a goal there is no search. A goal needs one unit; overrides still need their unit prefix. Inspect `units[].analysis`: exit 0 includes blocked and incomplete results. Never apply a blocked group, assume an unchecked group passed, or treat `complete` as an exhaustive proof. A strict check covers all units but is not a build. The command never saves edits. Present alternatives and impact before changing configuration.

In the editor use `i` for conditions, `v` to switch views, `Enter` to expand or locate, `e` to analyze, `Ctrl+K` to check the draft or selected suggestion, and `Esc` to return. Review the impact against the draft and explicitly confirm. `U` undoes the latest guided group; `Ctrl+D` compares the draft with its baseline. Save separately.

## Generated Defines (`CONFIG_` Prefix) & Dual Choice Macros

- **Package options**: Become C macros only when `ctx.GenerateConfigDefines()` (`-D` flags) or `ctx.GenerateConfigHeader()` (`generated/autoconf.h`) is called in `OnBuild`. By default, `"enable_dma"` emits `CONFIG_ENABLE_DMA=1` (bool `false` is omitted in `-D` and `/* #undef */` in headers).
- **`OptionChoice` dual macros**: A choice option `"log_level"` with value `"info"` emits **both** `CONFIG_LOG_LEVEL="info"` (string) and `CONFIG_LOG_LEVEL_INFO=1` (boolean selector for `#ifdef CONFIG_LOG_LEVEL_INFO`). The default derived choice suffix uppercases the value and normalizes only `-`, `+`, and legacy `/` to `_` (for example `puya/py32f539/hl/hlt53-k137` emits `CONFIG_BOARD="puya/py32f539/hl/hlt53-k137"` and `CONFIG_BOARD_PUYA_PY32F539_HL_HLT53_K137=1`); other characters such as spaces, quotes, `#`, newlines, NUL/controls, and `.` are still rejected.
- **`GlobalOption` auto-export**: Emits `CONFIG_<UPPER_NAME>` to every non-host package by default unless `SetExportDefine(false)` is set; host packages (`SetHostPackage(true)`) receive only toolchain global flags and no auto-exported macros. Built-in/project target globals (`optimization`, `debug_info`, `assertions`, `toolchain`, `target_os`, `target_triple`) are skipped from auto-export unless `SetMacroName` supplies a name. Globals are excluded from per-package `GenerateConfigDefines`/`autoconf.h`.
- **Option names**: Use ASCII letters, digits, `_`, and `-` (legacy `+` also normalizes to `_`). The derived `CONFIG_<NAME>` must be a valid C identifier; spaces, quotes, `#`, newlines, `/`, and `:` are rejected by `Option`/`ValidateOption`.
- **`SetMacroName(name)`**: Overrides the emitted macro name on both `Option` and `GlobalOption`. A fixed name must be a valid C identifier. A template must start with an identifier and contain at most one `%s`/`%v` with identifier characters only (for example `SetMacroName("CONFIG_%s")` or `SetMacroName("PY32F539xx%s")`); whitespace, `#`, quotes, newlines, extra `%`, and unsafe symbols are rejected. The default, all declared choice values, and runtime values must render to valid C identifiers (for example `PREFIX%s` with `M-1` or `a b` fails), and invalid templates/values fail declaration, config validation, or generation without writing `autoconf.h` or emitting bad `-D` flags.
- **String macro escaping**: String values are emitted as one C string literal in both `-D` and `#define`: `\`→`\\`, `"`→`\"`, newline→`\n`, CR→`\r`, tab→`\t`, and other control bytes use three-digit octal escapes (NUL→`\000`); trigraph sequences are broken. Values cannot inject a raw newline or an extra `#define`. Choice values like `arm-cortex` still emit `CONFIG_ARCH="arm-cortex"` and `CONFIG_ARCH_ARM_CORTEX=1`; slash-separated legacy IDs like `puya/py32f539/hl/hlt53-k137` normalize `-`/`+`/`/` to `_` in the derived selector macro only. Choice values whose suffix contains any other non-identifier character (space, quote, `#`, newline, NUL/control, `.`) are rejected at declaration/config/generation. `SetMacroName` templates are not sanitized and reject a slash in the rendered macro name.
- **Cross-package config propagation**: `ctx.ImportConfig("//chip")` + `ctx.GenerateConfigDefines()` merges `"//chip"`'s options into the current package's generated `-D` defines; add `GenerateConfigHeader()` for `autoconf.h`. `ctx.SyncConfigDefines("//chip")` is the defines-only shorthand and does not enable `autoconf.h`. No export declaration is needed in `"//chip"`. Never include `autoconf.h` from public headers.

## Global Flags & Build Axes

Use `SetOnApply` in `OnConfig` when an option must set workspace-wide flags (`AddGlobalCFlags`, `AddGlobalCxxFlags`, `AddGlobalLdFlags`, `AddGlobalLinks`, `AddGlobalDefines`). Keep the callback idempotent. It runs after option collection and can run again for needed packages after dependency filtering.

```go
ctx.GlobalOption("board_rev").SetDefault("revB").SetValues("revA", "revB").
    SetOnApply(func(ctx *api.ConfigContext, val any) {
        ctx.AddGlobalDefines("BOARD_REV_" + strings.ToUpper(val.(string)))
    })
```

Build mode is three independent built-in global options (no `mode` preset, no `--mode` flag):

| Option | Values | Default | Emits |
| --- | --- | --- | --- |
| `optimization` | `0`, `1`, `2`, `3`, `s` | `0` | `-O<level>` |
| `debug_info` | `on`, `off` | `on` | `-g` |
| `assertions` | `on`, `off` | `on` | `off` emits `NDEBUG` (assert disabled) |

- Defaults produce an unoptimized debug build (`-O0 -g`, no `NDEBUG`). A release-style build is `--set optimization=2 --set assertions=off`; `-O2 -g` is `--set optimization=2`; `-Os` is `--set optimization=s`. `NDEBUG` is the only assertion macro VMake owns (`-DDEBUG` is user-defined via `AddDefines`).
- **Flag merge order**: private target → build axes → global (`AddGlobal*`) → public target / propagated `AddPublic*`. A global `-O` overrides the axis level, while `AddPublicCFlags` can still override the global flag. `AddGlobal*` calls from `SetOnApply` are buffered per package and applied only to packages that survive `FilterDeps`.
- **Axis scope**: Move `entries.<pkg>.options.optimization` to `global.options.optimization`, or use `vmake build -s optimization=2` for one invocation.
- **BuildKey & CMake**: The axes are BuildKey material (`opt=0;dbg=on;assert=on`) for ordinary packages, so changing one rebuilds them; host packages use the fixed host axes (`opt=2;dbg=off;assert=on`) and do not rotate. The axes also map to CMake build types (`Debug`, `Release`, `MinSizeRel`, `RelWithDebInfo`); use `SetCMakeBuildType` when a combination cannot be expressed by those four presets. Put repeatable profiles in `configs/*.json` (`vmake build -c release`).

## `GlobalOption` Cross-Package Consistency

- `optimization`, `debug_info`, `assertions`, and `toolchain` are built-in globals; `target_os` and `target_triple` are project-declared globals.
- Multiple declarations of the same `GlobalOption` across packages must agree on `Type`, `SetExportDefine`, and `Default`, and non-builtin options must agree on `Values`.
- Exception for `chip`: one declaration may leave `Default` unset (the other fills it) and declared `Values` are unioned.
- `MacroName` conflicts only when both declarations are non-empty and differ; a later non-empty name is adopted when the earlier one is empty.

## Cross-Package Option Reads

In `OnBuild` (including `Target.SetBuildFunc` closures capturing `BuildContext`) and `OnConfigureDeps`, `ctx.Bool/String/Int`, `ctx.If`, `ctx.Select`, and `ctx.When*` accept `<pkg>:<option>` (canonical package ID before `:`, option name after `:`). Cross-package reads are unavailable in `OnConfig`, `OnApply`, `OnInstall`, and `OnClean`.

- **Value precedence**: owner's entry override → `OnConfigureDeps`-derived default → declared default → global fallback (not a value derived inside the owner's `SetOnApply`/`OnBuild`).
- A package-qualified read of a global option (e.g. `"//firmware:chip"`) does not make it a package option. `target_os`/`target_triple` resolve even when no package declares them.
- Unknown packages/options, type mismatches, and malformed references are build errors.
- A composite condition is not a single option: read every participating option or publish a derived value from the owner. Do not infer options from `ctx.GlobalCFlags()` or generated `-D` flags.

## Default Build Flags & Removing Flags

The built-in `host` toolchain seeds `SetDefaultFlags` with `api.DefaultBuildFlags("host", target_os)`:

- **C**: `-Wall -Wextra -Werror`, `-Wstrict-prototypes -Wmissing-prototypes -Wmissing-declarations -Wold-style-definition -Wundef -Werror-implicit-function-declaration`, `-Wformat=2 -Wshadow`, `-ffunction-sections -fdata-sections`, `-fstack-protector-strong`, `-D_FORTIFY_SOURCE=2` (not Windows/macOS), `-fno-strict-aliasing -fno-common -fPIC`.
- **C++**: same base plus `-Wnon-virtual-dtor -Woverloaded-virtual -Wundef` instead of the C-only prototype warnings.
- **LD**: ELF `-pie -Wl,--as-needed -Wl,--gc-sections -Wl,-z,relro,-z,now`; Windows `-Wl,--gc-sections`; macOS `-Wl,-dead_strip`.

VMake also adds `-MMD -MP` for header dependency tracking; do not duplicate it. Each new `ctx.Target(name)` copies the current `SetDefaultFlags` into its own private `CFlags`/`CxxFlags`/`LdFlags` slices.

- **Package-wide replacement**: call `ctx.SetDefaultFlags(cflags, cxxflags, ldflags)` before creating targets to replace the defaults copied into targets created afterwards.
- **Per-target removal (`Remove*Flags`)**: strip specific default or previously added flags from one target without wiping all defaults using `t.RemoveCFlags(...)`, `t.RemoveCxxFlags(...)`, `t.RemoveLdFlags(...)` (private slices) or `t.RemovePublicCFlags(...)`, `t.RemovePublicCxxFlags(...)`, `t.RemovePublicLdFlags(...)` (that target's own public slices). Each takes variadic `...any` (strings or `[]string`, e.g. `ctx.If(...)`), performs immediate **exact-match** deletion, and returns `*Target` (or append a later flag with `AddCFlags`/`AddCxxFlags`/`AddLdFlags`, e.g. `-Wno-shadow`):

```go
t := ctx.Target("legacy").SetKind(api.TargetBinary).
    AddFiles("vendor/*.c")
t.RemoveCFlags("-Werror", "-Wmissing-prototypes").
    RemoveLdFlags("-pie")
```

- **Scope limits**: `Remove*Flags` only mutates that target's own private or public flag slice. It cannot remove build-axis flags (`optimization`/`debug_info`/`assertions`), `SetDefaultVisibilityHidden` flags, global flags (`AddGlobal*` or toolchain globals), or `AddPublic*Flags` propagated from dependencies — those are appended by the scheduler during build resolution. `ConfigContext` has no `RemoveGlobal*` API; gate global flags inside `SetOnApply` or move target-specific flags to `AddPublic*` / target flags instead.
