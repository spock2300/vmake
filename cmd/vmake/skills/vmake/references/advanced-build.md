# Targets, Hooks, Embedded & Advanced Builds

## Target API & Public Propagation

```go
t := ctx.Target("mylib").
    SetKind(api.TargetStatic).                  // TargetBinary, TargetStatic, TargetShared, TargetObject, TargetVoid
    AddFiles("src/*.c", "src/**/*.cpp").        // Globs relative to RecipeDir()
    RemoveFiles("src/excluded.c").              // Exclude specific files/globs
    AddIncludes("src/internal").                // Private include dirs (-I)
    AddPublicIncludes("include").               // Propagated to dependents along AddDeps
    AddDefines("VERSION=2", "DEBUG").           // Private defines (-D)
    AddPublicDefines("MYLIB_API_V2=1").         // Propagated to dependents along AddDeps
    AddCFlags("-Wall", "-O2").                  // Private C flags (also AddPublicCFlags)
    RemoveCFlags("-Werror").                    // Exact-match remove from own private C flags (also RemoveCxxFlags/RemoveLdFlags/RemovePublic*Flags)
    AddCxxFlags("-std=c++17").                  // Private C++ flags (also AddPublicCxxFlags)
    AddLdFlags("-Wl,--gc-sections").            // Private linker flags (also AddPublicLdFlags)
    AddLinks("m", "pthread").                   // Private -l libs (also AddPublicLinks)
    AddDeps("//math", "official/zlib")          // Target & package dependencies
```

- **Public vs private propagation (`AddDeps` vs `AddPrivateDeps`)**: `AddPublicIncludes`, `AddPublicIncludeFiles` (basename `path.Match` rules restricting both compile-time header boundary checks and `--install-type sdk` header installation; `@`-prefixed filters rejected on both), `AddPublicDefines`, `AddPublicCFlags`, `AddPublicCxxFlags`, `AddPublicLdFlags`, and `AddPublicLinks` (plus `RemovePublic*` / `Public*`) propagate transitively along public `AddDeps` edges. Use `AddPrivateDeps` when a target needs a dependency's headers/defines/flags for its own compilation without leaking them to upstream consumers: Hop-2+ compile-time `Public*` and header boundary permissions are cut off (public wins on diamonds; unauthorized `#include` fails with `undeclared header dependency`), while link-time `PublicLdFlags`/`PublicLinks` and C++ linker detection still propagate. Concrete `.a`/`.o` linking stays non-transitive on both `AddDeps` and `AddPrivateDeps`. Prefer `AddPublic*` over `AddGlobal*` whenever flags/defines belong to a library's consumers rather than the whole workspace (global flags rotate every non-host package's `BuildDir`).
- **On-demand targets (`SetDefault(false)`) & `pkg:*` boundary**: `SetDefault(false)` excludes a target from default build roots and from `pkg:*` / `UseRequires()` (along with `SetTest(true)`), but builds it automatically whenever an active target references it explicitly (`AddDeps`, `AddPrivateDeps`, `AddObjectInputs`, `UseTargetOutput`, or cross-unit `@unit:pkg:target`). Non-test targets cannot explicitly depend on `SetTest(true)` targets. Non-test on-demand helpers referenced only by test targets build under `vmake test` / `vmake build --tests` and are excluded from the install closure (never installed by `vmake build --tests -i`, intra-unit or cross-unit).
- **Declarative `.o` composition (`AddObjectInputs`)**: Instead of a `TargetVoid` callback running `ld -r` / `objcopy`, declare internal `TargetObject`s with `SetDefault(false).SetLinkable(false)` (isolated warnings/flags per component) and absorb them into a `TargetObject` (relocatable `cc -r -nostdlib` link with curated driver/ABI flags, combinable with `SetKeepGlobalSymbols`/`SetSymbolPrefix`) or `TargetStatic` (`ar rcs`) via `AddObjectInputs(...)`. Zero own source files are valid; cross-package object inputs require direct `AddRequires`, `internal/` visibility, and matching host/target nature (`from.Host == to.Host`). Object inputs never propagate compile-time `Public*` or header permissions.

```go
ctx.Target("upstream_obj").SetKind(api.TargetObject).
    SetDefault(false).SetLinkable(false).
    AddFiles("upstream/*.c").
    AddCFlags("-Wno-unused-parameter").
    AddPrivateDeps("//priv:iface")

ctx.Target("port_obj").SetKind(api.TargetObject).
    SetDefault(false).SetLinkable(false).
    AddFiles("port/*.c")

ctx.Target("component").SetKind(api.TargetObject).
    AddObjectInputs("upstream_obj", "port_obj").
    SetKeepGlobalSymbols("include/public.sym").
    AddPublicIncludes("include")
```

- **Declarative ABI probes**: For compile-time ABI/layout checks (e.g. `_Static_assert` on struct offsets or extracting constants), emit the probe source with `ctx.WriteBuildFile`, compile it as an on-demand `TargetObject` with `AddPrivateDeps(...)`, and consume its output via `UseTargetOutput(...)` instead of invoking `cc` directly inside a `TargetVoid` callback.

```go
probeSrc := ctx.WriteBuildFile("abi_probe.c", "#include \"sdk.h\"\n_Static_assert(sizeof(sdk_hdr_t) == 16, \"abi\");\n")
ctx.Target("abi_probe").SetKind(api.TargetObject).
    SetDefault(false).SetLinkable(false).
    AddFiles(probeSrc).
    AddPrivateDeps("//sdk:sdk")

gen := ctx.Target("gen_offsets").SetKind(api.TargetVoid)
probeObj := gen.UseTargetOutput("abi_probe")
gen.AddOutputs(ctx.BuildPath("offsets.h")).
    SetBuildFunc(func(act *api.ActionContext) error {
        _ = probeObj
        return nil
    })
```
- **Non-linkable objects/archives (`SetLinkable(false)`)**: Compiles a `TargetObject` or `TargetStatic` and exposes its output via `t.UseTargetOutput(...)` or `AddObjectInputs(...)` without automatically linking its `.o`/`.a` into downstream `TargetBinary`/`TargetShared` targets.
- **Grouping `TargetVoid` targets (link forwarding)**: A `TargetVoid` with at least one dependency edge and no `SetBuildFunc`, no `Outputs()` (`AddOutputs`/`AddNamedOutput`), no `AddProvidedLibs`, and no `AddPostLink*` commands acts as a grouping target: it forwards its dependencies' link artifacts (and C++ linker detection) to downstream consumers, recursively through nested grouping `TargetVoid` targets and stopping at concrete targets. It may still declare `AddPublicIncludes`/`AddPublicDefines`/`AddPublic*` to act as an abstract interface facade (header direct-include transparency still requires no own `PublicIncludes`), or use `AddPrivateDeps` as a link-only facade that hides members' headers/compile flags while forwarding link artifacts and link flags. Call `SetLinkable(false)` on a grouping `TargetVoid` to suppress link forwarding while keeping ordering and `AddPublic*` propagation.
- **Opt-in incremental `TargetVoid` (`AddInputs`/`UseTargetOutput`/`AddActionInput` + `AddOutputs`)**: By default, a reachable `TargetVoid` runs its `SetBuildFunc` once per invocation. Having any `t.Inputs()` (`t.AddInputs(...)` or `t.UseTargetOutput(...)`) or `t.AddActionInput(...)` **together with** `t.AddOutputs(...)`/`t.AddNamedOutput(...)` (either non-`{output}` primary outputs or `{output}` post-link outputs) enables VMake-managed incremental stamp checking — the callback is skipped only when the action record matches, source/external input contents and build-product/output stat identities are unchanged, and no declared post-link command changed (explicit `AddInputs` or `AddActionInput` without `AddOutputs` is a build error; `UseTargetOutput` without `AddOutputs` runs non-incrementally). The scheduler auto-creates parent directories for declared `Outputs`.
- **Structured action inputs & tri-state install**: Use `t.AddActionInput(key, value)` for typed parameters (`string`, `bool`, ints, floats, `[]string`) instead of writing scratch files. `TargetVoid` and all host-package targets default to not installing; call `t.SetInstall(true)` on a `TargetVoid` (with optional `SetInstallDir`) to install its declared `Outputs` and record them in `build/vmake-build.json`.
- **Named outputs, optional outputs & target metadata**:
  - `t.Outputs()` returns a cloned slice of all declared `AddOutputs` and `t.AddNamedOutput(name, path)` entries on any target kind (`AddPostLinkBin`/`AddPostLinkHex` auto-register `"bin"`/`"hex"`, and relative output paths anchor to `BuildDir()`). At build and `inspect` time, non-`{output}` paths on `TargetVoid` become primary outputs (`targets[].outputs`), while `{output}` templates on `TargetVoid` and extra outputs on compiled/linked targets become `targets[].postLinkOutputs`.
  - Consume same-package, directly required cross-package, or cross-unit (`@<unit>:<pkg>:<target>`) outputs with `t.UseTargetOutput(ref, name...)`. It wires `AddPrivateDeps` (or cross-unit `unitDep`) plus `AddInputs` and resolves the artifact path without leaking upstream `Public*` compile attributes; an unresolvable cold-tree output yields an internal symbolic `$target_output(...)` token, and same-package `AddFiles(t.UseTargetOutput(...))` passes cold-tree boundary checks while cross-package `AddFiles` is rejected.
  - For conditionally produced outputs (e.g. a GUI-only resource image), `t.UseOptionalTargetOutput(ref, name...)` returns `""` with no dependency or input when the named output is absent on a valid target, while still failing on invalid units, packages, targets, visibility, host direction, or cycles.
  - Publish declarative build facts with `t.SetMeta(key, value)` (`string`/`bool`/`int`) and read upstream facts via `ctx.TargetMeta(ref, key)` (also exposed as `targets[].meta` in `vmake inspect`).

## Prebuilt & Third-Party Wrappers

Wrap pre-compiled `.a`/`.so`/`.dll` artifacts (or **local** CMake/Make outputs staged under `BuildDir()/staging` without `ctx.SetStagingDir`) with `SetPrebuilt(path)`:

```go
ctx.Target("z").SetKind(api.TargetStatic).
    AddDeps("z_build").
    SetPrebuilt(ctx.StagingPath("lib", "libz.a")).
    AddPublicIncludes(ctx.StagingPath("include")).
    AddPublicLinks("m")
```

For **remote (`registry`/`native`)** CMake/Make wrappers (or local wrappers calling `ctx.SetStagingDir(...)`), `PkgDirs.StagingDir` is active: a single `TargetVoid` running `act.CMakeInstall()` (named `"z"` to match `libz.a`, or declaring `AddProvidedLibs("z")`) exposes `<StagingDir>/include` and `<StagingDir>/lib` automatically — do not also pass `ctx.StagingPath("include")` to `AddPublicIncludes` on a compiled/prebuilt target in that package (which would self-copy into `<StagingDir>/include`):

```go
ctx.Target("z_build").SetKind(api.TargetVoid).AddProvidedLibs("z").SetBuildFunc(func(act *api.ActionContext) error {
    act.CMakeConfigure("-DBUILD_SHARED_LIBS=OFF") // Fingerprinted in <CMakeBuildDir>/.vmake_configure.json
    act.CMakeBuild()
    act.CMakeInstall()
    return nil
})
```

- `CMakeConfigure` fingerprints its inputs in `<CMakeBuildDir>/.vmake_configure.json` and skips an unchanged configure; new files matched only by `file(GLOB)` do not invalidate it unless `CONFIGURE_DEPENDS` is used or the build tree is cleaned.
- For in-source Makefiles, pass an absolute forward-slash path: `act.Make("-C", filepath.ToSlash(act.SourceDir()), "all")` (void fail-fast).

## Symbol Management

```go
ctx.SetDefaultVisibilityHidden()                // Package-local -fvisibility=hidden (in OnConfig / ctx.When)
t.SetKeepGlobalSymbols("include/public.sym")    // Post-link objcopy --keep-global-symbols=<file> + auto AddPostLinkDeps
t.SetSymbolPrefix("vendor_")                    // Prefix all symbols via objcopy --prefix-symbols
t.SetVersionScript("exports.map")               // -Wl,--version-script= on ELF Shared/Binary
t.AddExcludeLibs("libinternal")                 // -Wl,--exclude-libs=libinternal on ELF Shared/Binary
t.SetSymbolBinding("static-functions")          // -Wl,-Bsymbolic-functions on ELF Shared/Binary
```

ELF-only symbol policies fail on PE and Mach-O targets. `vmake check-symbols` runs `OnBuild` for real, so scripts must keep `OnBuild` declarative (no direct file writes or commands); a package whose `OnBuild` fails aborts the audit with that error.

## Test Targets

Mark native test binaries with `SetTest(true)`:

```go
ctx.Target("math_test").SetKind(api.TargetBinary).SetTest(true).
    AddFiles("tests/math_test.c").AddDeps("math")
```

- Excluded from normal `vmake build` and `install/`.
- `vmake test` builds and runs native test targets (`-j N`, `--test-timeout`, `-k`, `-s`, `--package`, `--target`, `--unit`, `--toolchain`, `--manifest`, `--explain`, `--locked`, `--offline`), writing `build/vmake-test.json`. Independent test binaries run concurrently up to `-j` unless marked with `SetTestSerial(true)`, with per-target timeouts from `SetTestTimeout(seconds)` or `--test-timeout`. Declaratively skipped `SetTest(true)` targets (`SetSkip(reason)` on `TargetBinary` or `TargetVoid`) skip compilation/linking/execution (`status: "skipped"`) and are reported as `SKIP` (`notRun: true`, `skipReason: reason`) by `vmake test` and `build/vmake-test.json`; runtime exit code `77` is also recorded as `notRun: true`, `skipReason: "skipped (exit 77)"` without failing the run.
- When a host test or codegen package needs another package's materialized `SetGit` source tree via `ctx.DepSourceDir(pkg)` (or `ctx.LookupDepSourceDir(pkg)`) without activating that package's build targets or transitive bare-metal dependencies, declare `p.AddSourceRequires(pkg)` (or `AddSourceRequiresIf`) in `Main`.
- For cross/bare-metal targets (`target_os=none`), compile test binaries without running them via `vmake build --tests`.

## Cross-Compiling, Embedded & KConfig

Set `target_os` (host OS names, `host`, bare-metal `none`; CMake also recognizes `freebsd`, `openbsd`, `netbsd`, `android`) and `target_triple` via toolchain manifests, chip profiles, or project-declared options:

```bash
vmake config --set toolchain=arm-gcc --set target_os=none --set target_triple=arm-none-eabi
vmake build
```

`target_os`/`target_triple` are project-declared global options, not built-in like `optimization`/`debug_info`/`assertions`/`toolchain`; `--set` fails unless the project declares them in `OnConfig` (chip profile and toolchain defaults still fill unset values). Inspect `ctx.TargetOS()` and `ctx.TargetTriple()` in `OnBuild`.

Embedded post-link and codegen helpers:

```go
t.SetLinkerScript("stm32f4.ld").                // Or t.SetLinkerScript(t.UseTargetOutput("//chip:linker", "linker_script"))
    AddPostLinkHex().                           // objcopy -O ihex {output} {output}.hex
    AddPostLinkBin().                           // objcopy -O binary {output} {output}.bin
    AddPostLinkSize().                          // size {output}
    AddPostLinkDeps("scripts/sign.ld").
    AddOutputs("{output}.signed").
    AddPostLink("objcopy", "-O", "binary", "{output}", "{output}.signed")
```

- **Declarative codegen**: Use `ctx.WriteBuildFile(rel, content)` or `ctx.GenerateFile(rel, fn)` in `OnBuild` (or `t.AddBinHeader("fw.bin")`) to emit generated headers/sources into `BuildDir()`; the scheduler writes them during a real build while read-only queries (`inspect`, `deps graph|check`, `check-symbols`) stay side-effect free (see [inspect.md](inspect.md)).
- **Multi-unit builds (`units`)**: Declare a top-level `"units"` map in `configs/<name>.json` (`"version": "1"`, forbidding top-level `roots`/`global`/`entries`) to build 1..N isolated images (e.g. `-Os` bootloader + `-O2` app + compiler-independent `firmware` packer) sharing one lockfile, source workspace, and build session:
  - **Unit DAG & inheritance**: cross-unit defaults flow top-down via `RequireUnit` (in `OnConfig` / `ctx.When` or `OnConfigureDeps`) and `ctx.SetDefault("@<unit>:<pkg>", "opt", val)`. Supports file-level `extends` (same-kind) and unit-level `units.<name>.extends` (targeting a single-unit config), with JSON `null` clearing and `units.<name>: null` removal.
  - **Cross-unit artifacts & metadata**: consume upstream files via `t.UseTargetOutput("@<unit>:<pkg>:<target>", name...)` or `t.UseOptionalTargetOutput(...)` (artifact-only; `AddDeps` rejects `@<unit>:`), and read upstream target facts via `ctx.TargetMeta(ref, key)`.
  - **On-demand execution & CLI filters**: `units.<name>.install` defaults to `true`; `install: false` units build only when transitively referenced by an active unit via `RequireUnit` or `UseTargetOutput` (or selected via `--unit <name>`). Mutate saved options with `vmake config --set @<unit>:[pkg:]opt=val` (`--unset` clears/masks) and ephemeral options with `-s [@<unit>:][pkg:]opt=val`. Repeatable `--package <pkg>` and `--target <pkg>:<target>` on `build`/`rebuild`/`test` validate globally across active units, skip unmatched units, retain required cross-unit producers, and drive `--install` from the same filtered closure.
- **KConfig (built-in `SetRoot` & external presets)**: Declare `ctx.KConfig(name)` in `OnConfig`:
  - **Built-in (`SetRoot(dir)`)**: VMake parses `<dir>/Kconfig` in Go, renders it in `vmake config`, and exposes `ctx.KConfigResult(name)` (`$(shell,...)` disabled unless `SetAllowShell(true)` with `SetShellTimeout(d)` and minimal `SetEnv`; `source` paths and symlinks confined to `<dir>`).
  - **External presets**: register `AddPreset("rk3568_defconfig").SetDefaultPreset(...)` and call `act.EnsureConfig(act.SourceDir())` before `act.Make(...)` inside `SetBuildFunc`. `SetConfigPath` must remain inside the KConfig source directory (`SourceDir()` or `SetSrcDir`) after symlink resolution; use `SetBuildConfigPath("kconfig/.config")` to isolate per-unit generated configs under `BuildDir()`.

## Packing upstream images without a compiler

In the packer's `OnConfig`, call `ctx.SetCompilerIndependent(true)` if **every** target only assembles files or aggregates dependencies. Use `t.UseTargetOutput(...)` for upstream images, `AddInputs` for the resolved external signer and script files (the packer tracks their bytes, not the compiler search `PATH`), and `AddOutputs` for the bundle. `inspect --no-targets`, `build`, and `clean` use the same build directory without probing a compiler. The declared toolchain must still exist; producing the ELF still requires its own compiler. Do not use this declaration on a package that compiles sources, requests `CC`/`Env`, uses Make/CMake helpers, or invokes a compiler directly from a callback. It is not a host-package declaration.

## Host Packages

Declare a host tool package at top-level `OnConfig` with `ctx.SetHostPackage(true)` (mutually exclusive with `ctx.SetChipProfile`; not allowed inside `ctx.When`).

- Binds to `host` (or another host-compatible toolchain), fixes `target_os = runtime.GOOS` / `target_triple = ""`, and is isolated from project `AddGlobal*` flags, `CONFIG_*` global macros, `GlobalOption`, and target build axes (`BuildDir` stays stable and `up-to-date` across target SKU/toolchain switches).
- Pure `TargetVoid` host packages do not require a host C compiler.
- Target packages depend on host packages via normal `AddDeps` (host → target is rejected); cross target→host edges never propagate host link outputs or `Public*` flags. Use `api.HostExeName(name)` for cross-platform host executable names.

## Install & Clean

- **Install defaults**: `TargetBinary` → `install/bin/`, `TargetShared` → `install/lib/`, `TargetStatic` → installed only with `--install-type sdk` (default `runtime` skips it; `--install-type sdk` also installs `PublicIncludes` filtered by `AddPublicIncludeFiles` into `install/include/` for active `TargetStatic`, `TargetShared`, and `TargetBinary` targets). Override with `t.SetInstall(false)` or `t.SetInstallDir("lib/plugins")`.
- **`AddInstalls` & `SetInstallFilter`**: Use `ctx.AddInstalls("include", "include")` (and optional `ctx.SetInstallFilter(...)`) in `OnBuild` to stage headers, configs, and extra assets. Installation runs after builds and reuses the invocation's `BuildContext`s without replaying `OnBuild`.
- **`install/manifest.json`**: Records vmake version, toolchain, mode axes, generation time, and package versions/refs. Multi-unit installs replace the top-level toolchain/axes with a top-level `units[]` carrying `{name, install, toolchain, optimization, debugInfo, assertions, roots?, dependsOn?}` and add a per-package `units[]` attribution (every unit that installed a file from that package); package entries stay one per package. Installed artifact paths, sizes, and SHA-256 hashes live in `build/vmake-build.json`, not the manifest.
- **Clean**: `vmake clean` runs `OnClean` across all declared units in the active configuration (including currently inactive `install: false` units; `--unit <name>` restricts to named units), removes the active configuration's build outputs and `build/compile_commands.json`, and keeps `.vmake_deps/`, `install/`, and other configurations' `BuildDir`s. `vmake clean --all` removes all configurations' build outputs (including `pkg link` `.vmake_deps` outputs) and `compile_commands.json`, keeping `install/`. `vmake distclean` also removes `install/` (`--purge-sources` deletes `.vmake_deps/`) while keeping `configs/` and `.vmake/`. `clean`, `distclean`, and `pkg clean` remove both `build/vmake-build.json` and `build/vmake-test.json`. With a missing toolchain, `clean --all`/`distclean` still remove outputs and skip toolchain-dependent `OnClean` with a warning; plain `clean` fails its toolchain check.

## Multi-File Build Scripts & Cross-Container Script Helpers

Multiple `.go` files (`package main`) in a package directory are merged using the host's `GOOS`/`GOARCH` (`_test.go` and `import "C"` files are excluded).

To share pure-Go helper packages within a container or across containers (interpreted by yaegi, no `go build`, never reads `go.mod` or relative `./...` imports):

- **Provider / intra-container `vmake.json`**: declare `script.module`, optional `script.root` (default `"."`), and (for cross-container sharing) an exact package whitelist in `script.exports` (e.g. `["buildlib/pack"]` or `["."]`; omitted/empty means private to this container; `vendor`/`internal` segments and `<x>/<x>` paths are rejected).
- **Consumer `vmake.json`**: list allowed direct external containers in `script.imports` (must also appear in `modules`) and import helpers using the provider's `script.module` path.
- **Boundary & lockfile**: VMake statically checks every import edge before evaluation (`script.exports`, Go `internal/` visibility, host `//go:build` filtering, `repo:<name>` trust) and mounts only authorized files in `moduleFS`. Imported external containers — including pure-helper containers without any `build.go` — are tracked in `vmake.lock` v2, `vmake pkg link`, `install/manifest.json`, and `vmake inspect` (`containers[].scriptModule` and `usages`).
- **Assets & canonical IDs**: use `ctx.ScriptModuleDir(modulePath)` for static assets inside a helper's container and `ctx.ScriptModulePackage(modulePath, relPkg)` for canonical package IDs (`"//<rel>"` locally or `"<container>/<rel>"` externally). Both work across every execution context.
- **Incremental `TargetVoid` invalidation**: editing `build.go` or an imported helper does not rotate `BuildDir`; incremental `TargetVoid` actions record a comment-stripped AST `ScriptDigest` (`vmake build --explain` reports `build script or imported helper changed` for logic edits and `action inputs changed` for `AddActionInput` changes; comment-only edits stay `up-to-date`).
- **Script performance & observability**: compatible packages share Yaegi interpreter sessions within an invocation so `script.module` helpers compile once per module binding set, while every discovered package still evaluates `Main` eagerly. Keep `Main` and `OnConfig` `O(1)` declarative metadata/edge registration; put heavy parsers, codegen, packers, or crypto in `OnBuild` (`GenerateFile`) or compiled host-tool targets (`SetHostPackage(true)` / incremental `TargetVoid` `SetBuildFunc`) instead of large interpreted helpers. Inspect `[script-timings]` lines under `-v` (or automatic `>= 1s` slow-phase notices) and `.scriptTimings` in `build/vmake-build.json` / `build/vmake-test.json`.
