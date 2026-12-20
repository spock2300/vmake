# Advanced Gotchas

## Trust, VMAKE_HOME Isolation, and Credential Redaction

Remote buildscripts and extension code require a matching, non-empty trust record URL; legacy URL-less records are treated as untrusted read-only (re-trust with `vmake repo trust <name> --url <origin-url>`). Extension repositories without a readable origin URL are not trusted. `VMAKE_TRUST_ALL=1` is test/CI-only and only works when `VMAKE_HOME` is set to an existing absolute temporary directory other than `$HOME/.vmake`; vmake prints a one-time stderr warning, otherwise trust checks fail closed. Point `HOME`, `VMAKE_HOME`, and `VMAKE_CACHE` at temporary directories in tests and never touch live `~/.vmake`. Credentialed repository URLs are redacted from logs, errors, cache metadata/listing, and inspect/manifest output; the object cache normalizes URLs without credentials so different tokens share one namespace. `install/manifest.json` and `vmake.lock` may still contain raw URLs needed for restoration, so treat them as potentially sensitive. Old cache namespaces under `VMAKE_HOME/cache` are not migrated or removed by `distclean --purge-sources`. Pre-DD-51 source keys (`//` vs `//root`, native root `SetGit`) are not migrated automatically; affected packages re-materialize and old `.vmake_deps` directories remain until removed or purged with `vmake distclean --purge-sources`.

## Do Not Export PATH or CC for vmake

vmake resolves the selected toolchain's tools for every command it runs. A `PATH` directory containing `gcc`/`g++` (Linux) or `cc`/`c++` (macOS) does change which binary the built-in `host` toolchain finds, but `PATH` does not select a differently named cross compiler, and setting `CC`/`CXX`/`AR`/`LD` in the shell or in `build.go` has no effect on selection. An extension toolchain resolves relative names only under `<InstallPath>/bin` when `InstallPath` is set. A manifest with no `installations` map falls back to `PATH`; a manifest with `installations` but no current-host entry is rejected; a current-host entry whose archive is not installed yet has no `InstallPath` in `show`/`doctor` (a build installs it).

Use `vmake toolchain show <name>` to see the resolved absolute paths. Inside `build.go`, `ctx.Env()["CC"]` is the absolute path while `ctx.CC()` is the configured name; pass `ctx.Env()` to manual build commands and prefer `ctx.CMakeConfigure()`/`ctx.Make()`. If the compiler is outside PATH, declare it in a `toolchain.json` and select it with `--toolchain` or `vmake config --set toolchain=<name>`. See [toolchains.md](toolchains.md).

This rule covers vmake's own commands. A command you run yourself (`nm`, `objcopy`, `addr2line`) or a host test script is different: it may need the toolchain on PATH. Use the absolute paths from `ctx.Env()` or prepend the toolchain directory only for that command.

## Static Library Deps with Symbols Not Referenced by Your Code

On ELF and PE binary links, vmake places `AddDeps` dependency archives inside `--start-group`/`--end-group` and wraps `.a`/`.so`/`.dylib` inputs in `-Wl,--whole-archive` (PE `.dll.a` import libraries are excluded), so every object of such an archive is pulled in; shared-library links pass archives as plain inputs and pull only referenced members. On Mach-O targets there is no group or whole-archive: binary targets force-load dependency archives with `-force_load` (same all-members effect); shared-library links pass archives as ordinary inputs. Your `-l`/`-L` ldflags are inside the group but not whole-archived; what lands after the group are libraries the compiler driver appends itself (e.g., libc pulled in by `-specs=nano.specs`). A library supplied as a plain `-l` fails when its symbols are only referenced by those post-group libraries — nothing in the group caused the linker to scan it. Symptom: `undefined reference to ...` from libc/crt code.

**Fix (preferred):** Use `-nostdlib` in global LdFlags and `AddGlobalLinks("c_nano", "gcc")` in `SetOnApply`. This places `-lc_nano -lgcc` inside the `--start-group`/`--end-group` for all binary targets, so libc's references to your dep's symbols resolve during group scanning. No changes to the linker script needed.

```go
ctx.Option("mcu").SetType(api.OptionChoice).SetDefault("stm32f405").
    SetOnApply(func(ctx *api.ConfigContext, val any) {
        ctx.AddGlobalLdFlags("-nostdlib", "-nostartfiles")
        ctx.AddGlobalLinks("c_nano", "gcc", "nosys")
    })
```

**Fix (per-target):** Use `AddLinks("c_nano", "gcc")` on the binary target. Same mechanism, scoped to one target instead of global.

**Fix (alternative):** Use `EXTERN(symbol ...)` in the linker script. It forces the linker to treat those symbols as undefined before archive scanning. This works but requires maintaining a symbol list in the linker script.

## Script lifecycle and cancellation

Buildscripts and plugins run with controlled standard-library bindings. `os.Exit`, `syscall`, `flag`, `testing`, `log` Fatal entry points, and `os.File.Chdir` are rejected with a script error; use callback errors and `ctx.Run`/`ctx.RunIn`. KConfig hooks run in the script's `RecipeDir()` and restore cwd on return/panic. Built-in Kconfig hardening (shell opt-in/timeout/minimal env, Repo-root `source` containment) applies to `SetRoot`; setting `SetTree`/`OnEval`/`OnLoad` switches to trusted script callback mode (`OnRender` completes tree mode) and skips those built-in parser checks. `SetConfigPath` validation applies to every entry, including callback mode. `--script-timeout 30s` limits one callback, including its child command, KConfig hooks, and plugin Main/Cobra hooks; `0` keeps the limit disabled. SIGINT/SIGTERM cancels child process groups first while keeping repeated signals captured during the grace period; if a non-cooperative callback remains active, the process watchdog writes a terminal `cancelled` report for build/test. A timeout writes `failed` with `VMAKE_E_SCRIPT_TIMEOUT`. External SIGKILL, host crashes, or a failed first report write can still leave a `running` record, which is not proof of a live process. The watchdog is process-level and does not provide an OS sandbox; reflection, `runtime.Goexit`, or unknown cross-file `Chdir` receivers are outside the static guarantee.

## OnApply Callbacks, Global Flags, and Discovery Reads

`SetOnApply` callbacks run during the config phase for every package with declared options, after all option values are resolved (in sorted option-name order within each package; packages follow resolver order). Build and inspection preparation runs them again for needed packages after `FilterDeps` resolves derived options, so one callback can execute twice per invocation — keep it idempotent. The context carries real option values — reading other options inside the callback works, and `ctx.Select` sees actual values (no discovery pass runs callbacks).

Global flags registered via `AddGlobalCFlags/CxxFlags/LdFlags/Links/Defines` are **buffered per package**; only needed packages' buffers are aggregated into the invocation's global flags and applied by the scheduler, so flags from pruned packages never leak. The toolchain manager holds only toolchain/extension globals. Global flag changes also change the BuildKey (via the global-flags hash), so every non-host package's `BuildDir` rotates when global flags change; host packages use only toolchain global flags and keep their key. When only consumers of a specific target need defines, flags, or links, prefer `AddPublicDefines` / `AddPublicCFlags` / `AddPublicCxxFlags` / `AddPublicLdFlags` / `AddPublicLinks` on that target instead of global flags.

`ctx.GlobalCFlags()` and generated `-D` flags are compiler inputs, not an option API. Do not scan them to infer another package's option; in `OnBuild` read the owner's resolved value directly with `ctx.Bool("//owner:option")` / `ctx.String` / `ctx.Int` / `ctx.When` / `ctx.If` / `ctx.Select`. Cross-package reads are available only in `OnBuild` and `OnConfigureDeps` (`OnConfig`, `OnInstall`, and `OnClean` reject them), and require canonical package IDs (`<pkg>:<option>`). Qualifying a global option does not make it a package option. Cross-package reads are also not part of a `TargetVoid` incremental signature: if a `SetBuildFunc` reads a cross-package option, declare the decision in `AddInputs`/`AddOutputs` or expect the callback to be skipped when only that option changes.

Dependency declarations and option values:

- Declare conditional dependencies in `Main` with `AddRequiresIf` or `AddRequiresBy`. Never guard package discovery with runtime reads.
- Inside `SetOnApply` and `OnBuild`, `Select` sees the resolved value and returns `[]string{mapped}` (or `nil` when unmapped/empty). `Target.AddFiles`/`AddIncludes`/`AddDefines`/`AddCFlags`/`AddLinks`/`AddDeps` and `AddGlobal*` all take `...any` and expand slices via `flattenAny` (which drops empty strings), so `ctx.If(...)` and `ctx.Select(...)` can be passed directly:

```go
ctx.Option("optimization").
    SetDefault("O2").
    SetValues("O0", "O1", "O2", "O3", "Os").
    SetOnApply(func(ctx *api.ConfigContext, val any) {
        ctx.AddGlobalCFlags(ctx.Select("optimization", map[string]string{
            "O0": "-O0", "O1": "-O1", "O2": "-O2", "O3": "-O3", "Os": "-Os",
        }))
    })
```

- `When`, `WhenNot`, and `WhenAny` compare numerics across `int`/`float64` (JSON round-trips decode numbers as `float64`) — `ctx.When("threads", 4)` works regardless of how the value was stored.

## Patching Source Before Build

Registry packages sometimes need source modifications before building (e.g., enabling a `#define` in a config header). Since `ctx.SourceDir()` points to the downloaded source, you can patch files inside `SetBuildFunc` using Go's standard `os` and `strings` packages. Use absolute paths under `ctx.SourceDir()` for upstream files. For relative paths, distinguish wrapped script I/O (`os.ReadFile`, `os.WriteFile`, `filepath.Walk`/`WalkDir`, `exec.Command`) from APIs that use the process cwd (`os.Readlink`, `exec.CommandContext` without an explicit `Dir`):

- `Main`, `OnPackage`, `OnConfig` and `OnConfigureDeps` use `RecipeDir()`. `OnBuild`, generators, `SetBuildFunc`, `OnInstall` and `OnClean` use `SourceDir()` (declaration falls back to the recipe when sources are absent). The process cwd is restored after each callback. Use `ctx.RecipeDir()` explicitly for wrapper resources in a `SetGit` package.
- Do not change cwd or leave work running after the callback. `ctx.Exec` uses `SourceDir()`; a relative `ctx.RunIn` directory resolves from the callback cwd. `ctx.Run`, `ctx.RunEnv` and `ctx.Make` use `BuildDir()`.

Raw writes persist in the shared working tree and are not part of the BuildKey. A local `SetGit` patch-only change is restored and re-applied but also does not rotate the key; changed source content still invalidates compile actions. Remote patch content is part of the remote key. Prefer `AddPatches` for reproducible changes:

```go
ctx.Target("external").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
    configPath := filepath.Join(ctx.SourceDir(), "include", "config.h")
    raw, _ := os.ReadFile(configPath)
    raw = []byte(strings.Replace(string(raw),
        "//#define MY_FEATURE\n",
        "#define MY_FEATURE\n", 1))
    os.WriteFile(configPath, raw, 0644)
    ctx.CMakeConfigure("-DBUILD_SHARED_LIBS=OFF")
    ctx.CMakeBuild()
    ctx.CMakeInstall()
    return nil
})
```

This pattern is useful for libraries that use header-based configuration (mbedtls 2.x, some RTOS SDKs) where CMake options don't cover all config flags. For multi-file or complex changes, prefer `AddPatches` (see the Applying Git Patches section below).

## Applying Git Patches (AddPatches / SetPatches)

For registry packages that need source modifications that Go string replacement can't handle (multi-file changes, binary patches, etc.), vmake supports git patch application:

```go
// In OnPackage — patches are applied before OnBuild runs
p.AddPatches("patches/fix-cross.patch", "patches/disable-avx.patch")
```

- `AddPatches(paths ...string)` — append patch files to the list (applied in declaration order)
- `SetPatches(paths ...string)` — replace the entire patch list
- `SetSubmodules(true)` — clone git submodules before applying patches
- **Remote packages**: patches apply in place to the package's materialized working tree at `.vmake_deps/src/<canonical-key>/src` (a native member carrying its own repository gets `.vmake_deps/src/<container>__<segment>/src`). Ordered patch content contributes to the build key; a changed patch set restores the tree to its pinned commit before patches are applied.
- **Local packages**: ordinary local sources (without `SetGit`) are user-managed and reject `AddPatches`. A local `SetGit` package materializes under `.vmake_deps/src/local/<segment>/src` and exposes that checkout through `ctx.SourceDir()`; completed patch series are skipped on subsequent builds and re-applied after resetting the managed tree if the patch set changes.
- Patch files are relative to the directory containing the package's `build.go`.

Use this when wrapping a library that needs compilation fixes (e.g., cross-compilation `CFLAGS` in a Makefile, missing `#include` guards, hardcoded toolchain assumptions). Raw `os.WriteFile` patching (shown above) is better for simple single-line changes; git patches handle multi-file, multi-line modifications reliably.

## `[]string` Arguments — Spread Only Where the Parameter Is `...string`

Parameters typed `...any` (`AddFiles`, `AddIncludes`, `AddPublicIncludes`, `AddDefines`, `AddPublicDefines`, `AddLinks`, `AddPublicLinks`, `AddCFlags`, `AddPublicCFlags`, `AddCxxFlags`, `AddPublicCxxFlags`, `AddLdFlags`, `AddPublicLdFlags`, `AddDeps`, `AddPrivateDeps`, `AddObjectInputs`, `AddRequires`, `AddProvidedLibs`, `AddExcludeLibs`, `AddGlobalCFlags`, `AddGlobalCxxFlags`, `AddGlobalLdFlags`, `AddGlobalLinks`, `AddGlobalDefines`, `AddInputs`, `AddOutputs`, `AddBinHeader`, `RemoveFiles`, and the other `Remove*` target methods) expand slices via `flattenAny`, which also drops empty strings. Pass the slice whole; spreading `xs...` is a Go compile error, and in yaegi it surfaces at runtime through `reflect.CallSlice` because `[]string` is not `[]any`.

Parameters typed `...string` (`AddPostLinkDeps`, `AddPostLinkOutputs`, `AddPatches`, `SetPatches`, `SetGit`, and `AddPostLink`'s argument list) accept `xs...` normally. `SetKeepGlobalSymbols` takes a single path string.

```go
flags := []string{"-O2", "-Wall"}
target.AddCFlags(flags)    // correct: ...any flattens the slice

deps := []string{"//utils", "official/zlib"}
target.AddDeps(deps)       // correct: AddDeps also takes ...any and flattens []string
```

## AddRequires vs AddDeps

`AddRequires` (in `Main(p)` via `p.AddRequires(...)`) resolves/fetches a package (taking pure package IDs only — constraints live in `vmake.json`) and adds it to the package graph, so its default targets can be built; it does not create the target edge used for ordering, linking, and public propagation. `AddDeps`, `AddPrivateDeps`, `AddObjectInputs`, or `t.UseRequires()` in `OnBuild` creates that target edge. Every cross-package dependency (local or external) needs `AddRequires` to enter the lazily loaded graph and `AddDeps`/`AddPrivateDeps`/`AddObjectInputs`/`UseRequires()` for the target edge. Prefer `t.UseRequires()` on the main target when it should depend on all active package requires, or pass canonical package IDs to `t.AddDeps("//shell", "//wifi")` (auto-expanded to `<pkg>:*`, covering default non-test targets only).

## Options After the Config Phase

Declare options in `OnConfig`. `BuildContext`, `InstallContext`, and `CleanContext` lock option declaration when the config phase ends, so `ctx.Option(...)` there is a build error. `*Package` does not have that guard, but an option declared outside `OnConfig` never participates in value resolution — reads fall back to its default/zero value. Resolved values are readable in `OnBuild`/`OnInstall`/`OnClean` and inside `SetOnApply`.
