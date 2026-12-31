---
name: vmake
description: >-
  VMake C/C++ build system with Go build.go scripts interpreted by yaegi.
  Load before running any vmake command (build, rebuild, test, config, inspect, deps, clean, distclean, doctor, toolchain),
  before editing build.go or vmake.json, or when diagnosing compiler/flag/toolchain/artifact issues.
  Authoritative over guesses: model projects as a two-level dependency graph extended through lifecycle hooks,
  and let vmake resolve toolchains internally instead of exporting PATH/CC/CFLAGS.
---

# VMake Build System

VMake builds C/C++ projects using standard Go scripts (`build.go`, `package main`, importing `github.com/spock2300/vmake/pkg/api`) interpreted at runtime by [yaegi](https://github.com/traefik/yaegi).

## 0. Before You Run vmake

Five rules prevent the expensive misunderstandings:

**Interrupted Kconfig edit:** `.vmake/_kconfig/edit.json` is private recovery data for the declared file only. Stop the editor, preserve both files, and ask the operator to verify the project, path, symlink and SHA-256 against the Base64 original before manual restoration. Do not auto-delete the record or overwrite external changes. Move the record aside only after verification. Generated headers and `.config.old` are not protected.

1. **Compilers are resolved, never inherited.** Do not `export PATH`, `CC`, `CXX`, `AR`, or `LD` to make a build pass. VMake invokes the resolved toolchain by absolute path (including in CMake stages); the built-in `host` still reads `PATH`. Missing compiler → `vmake toolchain list`, a `toolchain.json`, or an extension. See [references/toolchains.md](references/toolchains.md).
2. **Flag order is private target → build axes → global → public.** Build mode is three independent built-in global options — `optimization` (`0`–`3`, `s`), `debug_info` (`on`/`off`), and `assertions` (`on`/`off` → `NDEBUG`) — with no `mode` preset and no `--mode` flag. Global flags are buffered per declaring package and contributed only if that package survives `FilterDeps` (applying workspace-wide to needed non-host packages). See [references/options-and-flags.md](references/options-and-flags.md).
3. **Only some changes rotate the BuildKey.** With `SetBuildConfigPath`, the artifact path and effective Kconfig inputs rotate the key, not the unit name or leftover `.config`. For ordinary packages, global flags (including `SetDefaultVisibilityHidden`), mode axes, toolchain, package options, local `SetGit` commit, active `pkg link` path, and remote version/commit/patch rotate `BuildDir()`. Host packages (`SetHostPackage(true)`) use the host default axes and the toolchain-global-flags hash, so project global flags and mode axes do not rotate their `BuildDir()`. For the tool identity, `SetCompilerIndependent(true)` takes precedence; otherwise a void-only host package uses `host:<GOOS>/<GOARCH>` and a host package with non-void targets uses its resolved host-compatible toolchain. `SetDefaultVisibilityHidden` still rotates a host package's key. Target flags/defines/files are action signatures and rebuild in place; normal `build.go` edits do not need `vmake distclean`. `install/` keeps old artifacts until `vmake build -i`. See [references/dirs.md](references/dirs.md).
4. **`-g` is host-side data.** DWARF grows the ELF, not the flashed image; source-level debugging needs `-g`, and a `.map` file holds addresses only (no lines or variables). VMake injects `-ffile-prefix-map` for project and external package roots so `__FILE__` and DWARF paths stay workspace- or package-relative.
5. **Model the project as a dependency graph and extend through hooks.** VMake executes a two-level DAG — package graph (`AddRequires` / `AddRequiresIf` / `AddRequiresBy`) then target DAG (`AddDeps` / `UseRequires` / `UseTargetOutput`). Place every custom step in its matching lifecycle or declarative hook so VMake orders and caches it instead of wrapping builds in external shell scripts or imperative `OnBuild` glue.

## Lifecycle & Dependency-Graph Model

During script loading, each package runs `Main` (declaring package metadata, `SetGit`/`AddVersion`/`AddPatches`, and `AddRequires*` edges) before its dependencies load.

| Phase | Graph Layer | Hooks & Declarative Primitives | What Belongs Here |
| --- | --- | --- | --- |
| 1 | Package graph | `Main` | Package metadata, upstream git URL (`SetGit`), versions, patches (`AddPatches`), `AddRequires*` edges |
| 2 | Package graph | Discovery | Visit every declared dependency, including conditional branches |
| 3 | Package graph | `OnConfig`, `When` | Options (`SetDefault`/`SetValues` infer type), `KConfig` entries/presets/seed, `SetChipProfile`, `SetHostPackage`, `RejectIf`, `RequireUnit`, conditional/unconditional `AddGlobal*` flags and `SetDefaultVisibilityHidden` |
| 4 | Package graph | Dependency filtering, `OnConfigureDeps` | Evaluates conditions with resolved options to prune unreachable deps; `OnConfigureDeps` propagates defaults top-down (runs in `OnConfig` preview and again here); evaluates `OnConfig` flag/visibility rules for needed packages |
| 5 | Source prep | Lockfile & patches | Fetch/checkout git sources, apply patches, write/verify `.vmake/vmake.lock` (v2), restore shared Kconfig text by file; ordinary options never delete `.config` |
| 6 | Target DAG | `OnBuild`, `WriteBuildFile`, `GenerateFile`, `TargetVoid` + `SetBuildFunc`, `AddPostLink*` | Compile/link targets (`AddDeps`/`UseRequires`/`UseTargetOutput`), declarative codegen into `BuildDir()`, custom/CMake/Make nodes (`AddInputs` + `AddOutputs` for caching), post-link binary transforms, `AddInstalls`; targets execute serially in topological order; `-j` controls compilation within each target and Make/CMake helpers (ADR-0015) |
| 7 | Post-build / Clean | Install, `OnClean` | Atomic installation reusing `BuildContext`s (`--install`, no `OnBuild` replay); package-specific cleanup (`vmake clean`) |

## Minimal `build.go`

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
    p.AddRequires("//utils", "official/zlib") // Pure package IDs; declare external containers in vmake.json "modules"
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.Option("enable_tls").SetDefault(false).SetDescription("Enable TLS")
    })
    p.AddRequiresIf(api.Enabled("enable_tls"), "official/mbedtls")
    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.GenerateConfigDefines() // Emit CONFIG_<OPT> defines
        ctx.Target("myapp").SetKind(api.TargetBinary).
            AddFiles("src/*.c").AddIncludes("include").
            UseRequires() // Wire all active package requires as target deps
    })
}
```

## Quick Commands

```bash
vmake                                  # Build all default targets in needed packages
vmake build -j 8 -i                    # Parallel compile (-j0 = CPU count) + install to install/
vmake rebuild                          # Clean + build
vmake test                             # Build & run native test targets (cross: vmake build --tests)
vmake config --set //:opt=val          # Save in a file without a top-level units field
vmake config --set @app://lib:opt=val  # Files with units require @unit:
vmake config --unset @app://lib:opt    # Clear the override and mask inherited values
vmake build -i -s @app://lib:opt=val   # Override for this build only (unprefixed broadcasts across matching units)
vmake config check --all               # Validate all tracked profiles under configs/
vmake config explain //lib             # Why is a package active or inactive?
vmake config explain //lib --goal active --check --json  # Read-only suggestions for a single unit
vmake inspect --no-targets             # Discover packages, option keys, ranges, constraints and provenance without OnBuild
vmake inspect --batch requests.jsonl   # Serial read-only JSONL batch inspect
vmake deps graph --targets             # Unified package or target dependency graph without building
vmake deps status                      # Dependency versions, pins, working trees, cache state
vmake deps check                       # Audit cycles, internal/, visibility, and header boundaries
vmake deps update                      # Re-resolve dependencies in .vmake/vmake.lock
vmake pkg link <repo>/<pkg> ../<pkg>   # Build from a local git worktree (pkg unlink to restore)
vmake clean                            # Clean active config outputs (clean --all / distclean)
vmake doctor [--toolchain <name>]      # Check environment, toolchain, and installed skill version
vmake toolchain show <name>            # Show resolved absolute compiler/binutils paths
```

- **Reports**: `build`/`rebuild` write `build/vmake-build.json` and `test` writes `build/vmake-test.json` (schemaVersion 2: status, diagnostics, script & target timings, test results, SHA-256 installed artifacts); `clean`/`distclean`/`pkg clean` remove both. See [references/build-result.md](references/build-result.md).
- **Inspection**: Use `vmake inspect --no-targets` to read effective options and choices from local sources. It skips `OnBuild`. If a required dependency is unavailable, prepare it separately before inspecting again. Other queries can resolve remote sources or declare targets, but every query runs scripts with the restricted read-only interpreter: no writes, process execution, network, `Chdir`, exits or side-effecting API helpers (`read-only inspection` error). It is not an OS sandbox. Keep `OnBuild` pure and defer file writes and commands to `SetBuildFunc`. Use `vmake inspect --toolchain-readiness` (optionally with `--no-targets`, or `vmake inspect --batch - --toolchain-readiness < requests.jsonl`) for static read-only toolchain and executable readiness without executing tools. See [references/inspect.md](references/inspect.md).
- **Stale Skill**: If a command fails with an unknown flag or subcommand, run `vmake version` and `vmake skill install`. Full CLI reference: [references/cli.md](references/cli.md).

## Directory Layout

```text
myproject/
├── vmake.json      # Module container manifest: roots, modules, sources, script, root visibility (optional for local-only projects with root build.go or config roots)
├── build.go        # Optional root package (canonical ID "//")
├── configs/        # Tracked configurations (configs/default.json, SKU profiles)
├── .vmake/         # project.json (default_config & pins), local.json (local cursor & links), vmake.lock (v2)
├── .vmake_deps/    # Materialized external containers & SetGit trees
├── build/          # compile_commands.json, vmake-build/test.json; root "//" at build/<keyDir>/, "//<rel>" at build/_pkgs/<slug>/<keyDir>/
└── install/        # Staging: bin/, lib/, include/, manifest.json
```

Local packages (including local `SetGit`) write under `<projectRoot>/build/`: root `"//"` writes `build/<keyDir>/` and non-root local packages `"//<rel>"` write `build/_pkgs/<slug-12hex>/<keyDir>/`; remote registry and native packages write their per-package build and install output under `.vmake_deps/out/<canonical-key>/<keyDir>/{build,install}`.

## Core Invariants

- **Build Scope**: Roots come from active config `"roots"` → `vmake.json` `"roots"` → `dev_roots` → `"//"` (if root `build.go` exists). `vmake build`/`rebuild`/`test` support repeatable `--package <pkg>` and `--target <package>:<target>` filters (`-p`/`--prefix` is the install prefix; `vmake -C <dir>` selects the project root). Filters select globally across requested units, validate every entry against active targets, skip units with no match while retaining required cross-unit target dependencies, and install/test consume the same filtered closure.
- **Toolchain Resolution Order**: (1) `-s [@unit:]<pkg>:toolchain=<name>` (requires a declared package `toolchain` option, e.g. `ctx.ToolchainOption()`) → (2) `entries.<pkg>.options.toolchain` → (3) `OnConfigureDeps` derived `toolchain` → (4) package `Option("toolchain")` default (`ToolchainOption()` defaults to `"host"`) → (5) `SetHostPackage(true)` (`"host"`) → (6) `--toolchain <name>` (build/test/rebuild/doctor/check-symbols; `inspect` rejects it) → (7) `-s [@unit:]toolchain=<name>` → (8) `configs` `global.toolchain` → (9) active chip profile `PreferredToolchain` (`ctx.SetChipProfile`) → (10) built-in `host`. Inspect via `vmake toolchain list`, `vmake toolchain show <name>`, and `vmake doctor --toolchain <name>`; inside `SetBuildFunc`, `act.CC()` and `act.Env()["CC"]` resolve the absolute compiler path.
- **High-Frequency Script Pitfalls**:
  - All variadic list setters/removers take `...string` — spread slices normally (`t.AddCFlags(flags...)`, `t.RemoveCFlags(flags...)`, `t.AddFiles(files...)`).
  - Use `p.AddRequiresIf(api.Enabled("tls"), "//tls")` or `p.AddRequiresBy` for conditional dependencies in `Main`.
  - Use `t.AddPublic*` for library-consumer flags/defines/links; reserve `AddGlobal*` for workspace-wide flags (which rotate every non-host package's `BuildDir`).
  - Strip default (e.g. `host`) or previously added target flags by exact match with `t.RemoveCFlags` / `t.RemoveCxxFlags` / `t.RemoveLdFlags` (and `t.RemovePublic*Flags` for own public flags); they cannot remove build-axis, global (`AddGlobal*`), or dependency-propagated `AddPublic*` flags (there is no `RemoveGlobal*` API).
  - Declare options only in `OnConfig`; `OnBuild` is pure declaration (frozen on return), so use `ctx.WriteBuildFile`/`ctx.GenerateFile` + `ctx.BuildPath` instead of `os.WriteFile`, and put real commands in `SetBuildFunc(func(act *api.ActionContext) error)`.
  - For in-source Makefiles, pass `act.Make("-C", filepath.ToSlash(act.SourceDir()), ...)` (void fail-fast).
  - While `pkg link` is active, edit and run `vmake build` directly — no commit, tag, version bump, or `deps update` is needed. Put version pins in `.vmake/project.json` via `vmake deps pin`, never in `configs/*.json`.

## Task Routing (References & Examples)

Read the matching reference before acting on that area:

| Task / Area | Reference | Example |
| --- | --- | --- |
| Package containers, `vmake.json`, `AddRequires`, `vmake.lock` v2, `pkg link`, `internal/` & header boundaries, repo/ext trust | [references/containers-and-deps.md](references/containers-and-deps.md) | [examples/multi-package.md](examples/multi-package.md), [examples/third-party.md](examples/third-party.md) |
| Option lookup, saved and temporary overrides, `configs/**/*.json`, `CONFIG_` defines/`autoconf.h`, cross-package `<pkg>:<opt>`, build axes, default flags & `Remove*Flags` | [references/options-and-flags.md](references/options-and-flags.md) | [examples/config-and-conditional.md](examples/config-and-conditional.md) |
| Target kinds, `AddPublic*`, incremental `TargetVoid`, `UseTargetOutput`, host packages, CMake/prebuilt, symbols, RTOS/KConfig, `AddInstalls`/`OnClean`, `script.module` | [references/advanced-build.md](references/advanced-build.md) | [examples/embedded-firmware.md](examples/embedded-firmware.md), [examples/lifecycle-hooks.md](examples/lifecycle-hooks.md), [examples/subbuild.md](examples/subbuild.md), [examples/symbol-management.md](examples/symbol-management.md) |
| Toolchain resolution, `toolchain.json` install manifests, compiler outside PATH, `act.Env()` | [references/toolchains.md](references/toolchains.md) | [examples/simple.md](examples/simple.md) |
| Linux / macOS / Windows host requirements & `target_os` cross-platform rules | [references/platforms.md](references/platforms.md) | — |
| `RecipeDir`, `SourceDir`, `BuildDir` / BuildKey hashing, `StagingDir` & CMake dirs, `SetGit` path resolution | [references/dirs.md](references/dirs.md) | [examples/third-party.md](examples/third-party.md) |
| `vmake inspect` JSON schema, option provenance, constraints, diagnostics, declaration semantics | [references/inspect.md](references/inspect.md) | — |
| `build/vmake-build.json` & `vmake-test.json` schema and error diagnostics | [references/build-result.md](references/build-result.md) | — |
| Complete `pkg/api` signatures and methods | [references/api.md](references/api.md) | [examples/complete.md](examples/complete.md) |
| Full CLI commands and flags | [references/cli.md](references/cli.md) | — |
| Static archive linking, script CWD & timeouts, incremental `TargetVoid` option reads, and patching | [references/gotchas.md](references/gotchas.md) | — |
