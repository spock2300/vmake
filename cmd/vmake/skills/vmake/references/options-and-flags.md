# Options, Configurations, Defines & Build Flags

## Declaring Options in `OnConfig`

`SetDefault`, `SetValues`, and `SetRange` infer the option type automatically (`bool` → `OptionBool`, `int` → `OptionInt`, `string` → `OptionString`, `SetValues(...)` → `OptionChoice`):

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.Option("enable_dma").SetDefault(true).SetDescription("Enable DMA")
    ctx.Option("rx_buf_size").SetDefault(1024).SetRange(64, 65536)
    ctx.Option("log_level").SetDefault("info").SetValues("debug", "info", "error")
    ctx.Option("cache_size").SetDefault(16).SetAdvanced(true)       // Collapsed in TUI ('a' toggles); overridable everywhere
    ctx.Option("internal_knob").SetDefault(false).SetInternal(true) // Same-container only; hidden from external consumers
})
```

- Declare options only at top-level `OnConfig` (never inside `ctx.When`). `ConfigContext` has no value readers; `DepConfigContext`, `BuildContext`, `ActionContext`, and `CleanContext` expose strict type-checked `Bool`, `String`, `Int`, and `Matches`.

## Project Configurations (`configs/**/*.json`)

Tracked profiles live under `configs/**/*.json` (resolved in order: `-c / --config` → `.vmake/local.json` `config` → `.vmake/project.json` `default_config` → `configs/default.json`) and share `.vmake/vmake.lock` and `.vmake/project.json` `pins`. Every JSON object rejects unknown fields:

- **Single-unit schema**: `{"version": "1", "description"?: "...", "extends"?: "...", "roots"?: ["//..."], "global"?: {"toolchain"?: "...", "options"?: {...}}, "entries"?: {"<pkg>": {"options"?: {...}, "kconfig"?: "...", "selected_preset"?: "..."}}}` (entry selection uses `"roots": ["//..."]` only; JSON `null` clears/masks inherited values).
- **Multi-unit schema**: top-level `{"version": "1", "description"?: "...", "extends"?: "...", "units": {"<unit>": {"install"?: bool, "extends"?: "...", "roots"?: ["//..."], "global"?: {...}, "entries"?: {...}}}}` (forbids top-level `roots`/`global`/`entries`; `"<unit>": null` removes an inherited unit). `install: true` (default) marks delivery root units; `install: false` units execute on demand only when transitively referenced via `RequireUnit` or cross-unit `UseTargetOutput` (skipped ones appear in `inspect` `data.inactiveUnits`).

```bash
vmake config copy release_o2
vmake config use release_o2                         # Updates local cursor in .vmake/local.json
vmake build -i -c release_o2                        # Stateless single-run profile selection
vmake config check --all                            # Strictly validate all tracked configs/**/*.json
```

### Discovering, Setting & Explaining Options

Use `vmake inspect --no-targets` to inspect active `global`, `globalOptionDefs`, and per-package `options` / `optionDefs`. Address packages by canonical ID (`//`, `//lib`, `vendor/sdk/hal`) and globals without a package prefix:

- **Files without `units`**: `vmake config --set //lib:level=info` / `vmake config --unset //lib:level`.
- **Files with `units`**: `config --set` and `--unset` require `@<unit>:` (`vmake config --set @app://lib:level=info`). On `build`/`inspect`/`test`/`deps`, `-s @boot:board=revC` targets one unit while unprefixed `-s board=revC` broadcasts across every unit declaring that option.
- **Reachability (`config explain`)**: editing an unreachable package does not activate it. Trace incoming conditional edges and preview verified activation edits without saving:

```bash
vmake config explain //lib
vmake config explain @app://lib --goal active --check --json
```

- **Interactive TUI (`vmake config`)**:
  - Displays reachable packages in place (`●` mandatory, `[x]` active optional, `[ ]` inactive conditional); `Space` toggles optional packages directly (`U` undoes; ambiguous/collateral edits open confirmation).
  - Keys: `u` switch displayed unit (`E` enables an inactive `install: false` unit or jumps to its ambiguous caller option), `/` cross-unit search, `a` advanced options, `i`/`e` conditions & activation analysis, `Ctrl+K` strict check, `r`/`R` reset or clear/mask, `Ctrl+D` diff preview, `Ctrl+S` atomic save (blocks if disk files changed; `l` then `y` reloads), `q` quit.

## Generated Defines (`CONFIG_`) & Cross-Package Reads

- **Package macros**: emitted only when `OnBuild` calls `ctx.GenerateConfigDefines(importPkgs...)` (`-D`) or `ctx.GenerateConfigHeader(importPkgs...)` (`BuildDir()/generated/autoconf.h` — never include from public headers). Passing canonical `importPkgs` (e.g. `"//chip"`) merges those packages' options.
- **Naming & escaping**: `"enable_dma"` → `CONFIG_ENABLE_DMA=1` (`false` omitted in `-D`, `/* #undef */` in headers). Option names allow ASCII letters, digits, `_`, `-` (`+` also normalizes to `_`). `OptionChoice` emits **dual macros**: `CONFIG_LOG_LEVEL="info"` and `CONFIG_LOG_LEVEL_INFO=1` (derived choice selector normalizes `-`, `+`, `/` to `_` and rejects other non-identifier characters). Strings escape `\`, `"`, `\n`, `\r`, `\t`, control bytes, and trigraphs safely. Override names via `SetMacroName("CUSTOM_NAME")` or single-placeholder `SetMacroName("MCU_%s")` (must render to valid C identifiers).
- **`GlobalOption` auto-export & consistency**: user `GlobalOption`s auto-export `-DCONFIG_<UPPER_NAME>` to all non-host packages unless `SetExportDefine(false)` is set (built-in/platform globals `optimization`, `debug_info`, `assertions`, `toolchain`, `target_os`, `target_triple` do not auto-export unless `SetMacroName` is set). Multiple declarations of the same `GlobalOption` must match on `Type`, `SetExportDefine`, `Default`, and `Values` (except `chip`, which unions `Values` and allows one side to omit `Default`).
- **Cross-package option reads**: `OnConfigureDeps`, `OnBuild`, and `ActionContext` support `Bool`/`String`/`Int`/`Matches` with `"<canonical_pkg>:<option>"` (seeing live non-explicit `DepConfigContext.SetDefault` writes immediately in `OnConfigureDeps`; precedence is explicit override → `OnConfigureDeps` derived → declared default → global fallback). Cross-package reads are rejected in `OnClean` and in declarative `OnConfig`/`Main` conditions.

## Build Axes, Flag Order & `Remove*Flags`

Build mode consists of three independent built-in global options (no `mode` preset or `--mode` flag):

| Option | Values | Default | Effect |
| --- | --- | --- | --- |
| `optimization` | `0`, `1`, `2`, `3`, `s` | `0` | `-O<level>` |
| `debug_info` | `on`, `off` | `on` | `-g` |
| `assertions` | `on`, `off` | `on` | `off` adds `-DNDEBUG` |

- **Flag merge order**: `private target` → `build axes` → `global (AddGlobal*)` → `public target / propagated AddPublic*`. Because axes follow private target flags, set optimization via `optimization=2` rather than `t.AddCFlags("-O2")`. `AddGlobal*` declarations in `OnConfig` (and `ctx.When`) are buffered per package and applied only if that package survives `FilterDeps`. Ordinary packages include axes and global flags in `BuildKey` (and map axes to CMake `Debug`/`Release`/`MinSizeRel`/`RelWithDebInfo` unless `SetCMakeBuildType` overrides); host packages use fixed `opt=2;dbg=off;assert=on` and toolchain-only globals.
- **Built-in `host` defaults & `Remove*Flags`**: `host` seeds `SetDefaultFlags` with strict warnings/hardening (`-Wall -Wextra -Werror`, C prototype warnings / C++ virtual-dtor warnings, `-ffunction-sections -fdata-sections -fstack-protector-strong -fno-strict-aliasing -fno-common -fPIC`, `_FORTIFY_SOURCE=2` on Linux, and `-pie -Wl,--as-needed -Wl,--gc-sections -Wl,-z,relro,-z,now` / `-Wl,-dead_strip`). VMake adds `-MMD -MP` automatically. Replace package-wide defaults before creating targets via `ctx.SetDefaultFlags(c, cxx, ld)`, or strip exact flags from one target's own private/public slices with `t.RemoveCFlags(...)`, `t.RemoveCxxFlags(...)`, `t.RemoveLdFlags(...)`, or `t.RemovePublic*Flags(...)` (cannot strip build-axis, `SetDefaultVisibilityHidden`, `AddGlobal*`, or dependency-propagated `AddPublic*` flags).
