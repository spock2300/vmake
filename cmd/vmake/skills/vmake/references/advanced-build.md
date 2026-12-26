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

- **Public vs private propagation (`AddDeps` vs `AddPrivateDeps`)**: `AddPublicIncludes`, `AddPublicDefines`, `AddPublicCFlags`, `AddPublicCxxFlags`, `AddPublicLdFlags`, and `AddPublicLinks` (plus `RemovePublic*` / `Public*`) propagate transitively along public `AddDeps` edges. Use `AddPrivateDeps` when a target needs a dependency's headers/defines/flags for its own compilation without leaking them to upstream consumers: Hop-2+ compile-time `Public*` and `headerAuditor` access are cut off (public wins on diamonds; unauthorized `#include` fails with `undeclared header dependency`), while link-time `PublicLdFlags`/`PublicLinks` and C++ linker detection still propagate. Concrete `.a`/`.o` linking stays non-transitive on both `AddDeps` and `AddPrivateDeps`. Prefer `AddPublic*` over `AddGlobal*` whenever flags/defines belong to a library's consumers rather than the whole workspace (global flags rotate every non-host package's `BuildDir`).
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
- **Grouping `TargetVoid` targets (link forwarding)**: A `TargetVoid` with no `SetBuildFunc`, no `AddOutputs`, and no `AddProvidedLibs` acts as a grouping target: it forwards its dependencies' link artifacts (and C++ linker detection) to downstream consumers, recursively through nested grouping `TargetVoid` targets and stopping at concrete targets. It may still declare `AddPublicIncludes`/`AddPublicDefines`/`AddPublic*` to act as an abstract interface facade (header direct-include transparency still requires no own `PublicIncludes`), or use `AddPrivateDeps` as a link-only facade that hides members' headers/compile flags while forwarding link artifacts and link flags. Call `SetLinkable(false)` on a grouping `TargetVoid` to suppress link forwarding while keeping ordering and `AddPublic*` propagation.
- **Opt-in incremental `TargetVoid` (`AddInputs` / `AddOutputs`)**: By default, a reachable `TargetVoid` runs its `SetBuildFunc` once per invocation. Declaring **both** `t.AddInputs(...)` and `t.AddOutputs(...)` (either non-`{output}` primary outputs or `{output}` post-link outputs) enables VMake-managed incremental stamp checking — the callback is skipped only when the action record matches, declared input contents and output size/mtime are unchanged, and no declared post-link command changed. The scheduler auto-creates parent directories for declared `Outputs`.
- **Structured action inputs & tri-state install**: Use `t.AddActionInput(key, value)` for typed parameters (`string`, `bool`, ints, floats, `[]string`) instead of writing scratch files. `TargetVoid` and all host-package targets default to not installing; call `t.SetInstall(true)` on a `TargetVoid` (with optional `SetInstallDir`) to install its declared `Outputs` and record them in `build/vmake-build.json`.
- **Named outputs, optional outputs & target metadata**: `t.Outputs()` returns `TargetVoid` non-`{output}` primary action outputs, while `{output}` template outputs on `TargetVoid` and all `AddOutputs` / `t.AddNamedOutput(name, path)` on compiled/linked targets route to post-link outputs (`AddPostLinkBin`/`AddPostLinkHex` auto-register `"bin"`/`"hex"`, and relative output paths anchor to `BuildDir()`). Consume same-package, directly required cross-package, or cross-unit (`@<unit>:<pkg>:<target>`) outputs with `t.UseTargetOutput(ref, name...)` (wires `AddPrivateDeps` — or cross-unit `unitDep` — plus `AddInputs` + path resolution so artifact edges do not leak upstream `Public*` compile attributes; the path resolves at layout time, and an unresolvable output yields a symbolic `$target_output(...)` reference internally; same-package `AddFiles(t.UseTargetOutput(...))` passes cold-tree boundary checks while cross-package `AddFiles` is rejected). When an output may be conditionally absent (for example an app that only produces a resource image for GUI builds), use `t.UseOptionalTargetOutput(ref, name...)`: it returns `""` and adds no dependency/input when the named output is missing, while real errors (unknown unit/package/target, visibility, host direction, cycles) still fail. Publish declarative build facts with `t.SetMeta(key, value)` (`string`/`bool`/`int`) and read upstream facts with `ctx.TargetMeta(ref, key)` — metadata is exposed in `vmake inspect` as `targets[].meta` and is the sanctioned way for a downstream unit to learn an upstream fact (diagnostics mode, runtime profile, produced artifacts) without mirroring it as a user option.

## Prebuilt & Third-Party Wrappers

Wrap pre-compiled `.a`/`.so`/`.dll` artifacts (or CMake/Make outputs staged under `StagingDir()`) with `SetPrebuilt(path)`:

```go
ctx.Target("z").SetKind(api.TargetStatic).
    SetPrebuilt(ctx.StagingPath("lib", "libz.a")).
    AddPublicIncludes(ctx.StagingPath("include")).
    AddPublicLinks("m")
```

For third-party CMake/Make libraries, use the high-level helpers on `act *api.ActionContext` inside a `TargetVoid` `SetBuildFunc`:

```go
ctx.Target("z_build").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error {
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
t.SetLinkerScript("stm32f4.ld").                // Or t.SetLinkerScript(t.UseTargetOutput("//chip:chip", "linker_script"))
    AddPostLinkHex().                           // objcopy -O ihex {output} {output}.hex
    AddPostLinkBin().                           // objcopy -O binary {output} {output}.bin
    AddPostLinkSize().                          // size {output}
    AddPostLinkDeps("scripts/sign.ld").
    AddOutputs("{output}.signed").
    AddPostLink("objcopy", "-O", "binary", "{output}", "{output}.signed")
```

- **External build plans**: `ctx.ImportExternalBuildPlan("plan.json")` in `OnBuild` imports a schemaVersion 1 plan as ordinary targets plus host-side opaque actions. Path fields use `{source}`/`{build}`/`{plan}`; action command/env/path fields also use `{input:N}`/`{output}`/`{output:N}`; unknown or misplaced tokens fail at import. Declaration stays read-only; each action is a signed `plannedAction` (command, env, work dir, inputs/outputs, `ActionInputs`), `cacheable:false` always runs, and producer version/digest/provenance/metadata never rotate signatures.
- **Declarative codegen**: Use `ctx.WriteBuildFile(rel, content)` or `ctx.GenerateFile(rel, fn)` in `OnBuild` (or `t.AddBinHeader("fw.bin")`) to generate headers/sources into the package build directory; the scheduler performs the write during a real build. All inspection commands (`inspect`, `deps graph|check`, `check-symbols`) run `OnConfig`/`OnBuild` with the restricted read-only interpreter: file writes, `os/exec`, network clients, `Chdir`, `os.Exit`/`syscall`, side-effecting `api` helpers and `reflect` fail with `read-only inspection`. Keep side effects in `SetBuildFunc`, generators, or `OnClean`; this is a capability limit, not an OS sandbox, so query only trusted projects.
- **Multi-unit builds**: Declare a top-level `"units"` map in `configs/<name>.json` (version `"1"`, forbidding top-level `root`/`roots`/`global`/`entries`) to build 1..N isolated images (e.g. `-Os` bootloader + `-O2` app + compiler-independent `firmware` delivery root) sharing one lockfile, source workspace, and build session. Cross-unit configuration flows top-down along the Unit DAG (`RequireUnit` / `ctx.When(..., func(ctx *api.ConfigContext) { ctx.RequireUnit(...) })` + `OnConfigureDeps` `ctx.SetDefault("@<unit>:<pkg>", "opt", val)`), complemented by explicit file-level `extends` (same-kind) and unit-level `units.<name>.extends` (targeting a single-unit config), with explicit JSON `null` clearing and `units.<name>: null` removal. Wire upstream artifacts into downstream units via `t.UseTargetOutput("@<unit>:<pkg>:<target>", name...)` or `t.UseOptionalTargetOutput(...)` (artifact-only; `AddDeps` rejects `@<unit>:`), and query read-only upstream target facts via `ctx.TargetMeta(ref, key)`. Control per-unit installation with `units.<name>.install` (default `true`; `install: false` units execute on demand only when transitively referenced via `RequireUnit` or `UseTargetOutput`, appearing in the TUI workbench with live `●` active / `○` on-demand badges and in `inspect` `data.inactiveUnits` when skipped), mutate leaf unit options with `vmake config --set @<unit>:[pkg:]opt=val` (`--unset` clears/masks), override ephemeral run options with `-s [@<unit>:][pkg:]opt=val` (unprefixed broadcasts across matching units), and filter closures with repeatable `--unit <name>` (non-expanding on `clean --unit`). `build`/`rebuild`/`test` also accept repeatable `--package <pkg>` / `--target <pkg>:<target>` filters: every entry must match an active target, matching units are selected globally, unmatched units are skipped, required cross-unit target dependencies are retained, and `--install` uses the same filtered install closure.
- **KConfig presets (Linux kernel / U-Boot / BusyBox)**: Declare `ctx.KConfig("u-boot").AddPreset("rk3568_defconfig").SetDefaultPreset("rk3568_defconfig")` in `OnConfig`, then call `act.EnsureConfig(act.SourceDir())` inside the `TargetVoid` `SetBuildFunc` before `act.Make(...)`. Use `SetBuildConfigPath("kconfig/config.txt")` to place per-unit generated KConfig content under `BuildDir()` (relative path only; absolute paths and `..` escapes are rejected); `SetConfigPath` likewise accepts only a relative local path inside the KConfig source directory (`SourceDir()` or `SetSrcDir`), and the canonical target (following file/parent symlinks and chains) must remain inside that canonical source directory; missing targets inside are normalized, while escapes/loops are rejected by claim/restore/preset/TUI. With the built-in resolver (`SetRoot`), `$(shell,...)` is disabled unless the entry calls `SetAllowShell(true)`; set `SetShellTimeout(d)` to bound it (default 30s) and remember its child env gets only `SetEnv` plus minimal runtime keys, while `$(VAR)` may read host env read-only. The root `Kconfig` and `source` files stay inside the Repo root (symlink escapes rejected), detect cycles and limit depth/file count. Shared packages may then differ per unit while shared source `.config` content must agree across units.

## Packing upstream images without a compiler

In the packer's `OnConfig`, call `ctx.SetCompilerIndependent(true)` if **every** target only assembles files or aggregates dependencies. Use `t.UseTargetOutput(...)` for upstream images, `AddInputs` for the resolved external signer and script files (the packer tracks their bytes, not the compiler search `PATH`), and `AddOutputs` for the bundle. `inspect --no-targets`, `build`, and `clean` use the same build directory without probing a compiler. The declared toolchain must still exist; producing the ELF still requires its own compiler. Do not use this declaration on a package that compiles sources, requests `CC`/`Env`, uses Make/CMake helpers, or invokes a compiler directly from a callback. It is not a host-package declaration.

## Host Packages

Declare a host tool package at top-level `OnConfig` with `ctx.SetHostPackage(true)` (mutually exclusive with `ctx.SetChipProfile`; not allowed inside `ctx.When`).

- Binds to `host` (or another host-compatible toolchain), fixes `target_os = runtime.GOOS` / `target_triple = ""`, and is isolated from project `AddGlobal*` flags, `CONFIG_*` global macros, `GlobalOption`, and target build axes (`BuildDir` stays stable and `up-to-date` across target SKU/toolchain switches).
- Pure `TargetVoid` host packages do not require a host C compiler.
- Target packages depend on host packages via normal `AddDeps` (host → target is rejected); cross target→host edges never propagate host link outputs or `Public*` flags. Use `api.HostExeName(name)` for cross-platform host executable names.

## Install & Clean

- **Install defaults**: `TargetBinary` → `install/bin/`, `TargetShared` → `install/lib/`, `TargetStatic` → installed only with `--install-type sdk` (default `runtime` skips it). Override with `t.SetInstall(false)` or `t.SetInstallDir("lib/plugins")`.
- **`AddInstalls` & `SetInstallFilter`**: Use `ctx.AddInstalls("include", "include")` (and optional `ctx.SetInstallFilter(...)`) in `OnBuild` to stage headers, configs, and extra assets. Installation runs after builds and reuses the invocation's `BuildContext`s without replaying `OnBuild`.
- **`install/manifest.json`**: Records vmake version, toolchain, mode axes, generation time, and package versions/refs. Multi-unit installs replace the top-level toolchain/axes with a top-level `units[]` carrying `{name, install, toolchain, optimization, debugInfo, assertions, roots?, dependsOn?}` and add a per-package `units[]` attribution (every unit that installed a file from that package); package entries stay one per package. Installed artifact paths, sizes, and SHA-256 hashes live in `build/vmake-build.json`, not the manifest.
- **Clean**: `vmake clean` runs `OnClean` across all declared units in the active configuration (including currently inactive `install: false` units; `--unit <name>` restricts to named units), removes the active configuration's build outputs and `build/compile_commands.json`, and keeps `.vmake_deps/`, `install/`, and other configurations' `BuildDir`s. `vmake clean --all` removes all configurations' build outputs (including `pkg link` `.vmake_deps` outputs) and `compile_commands.json`, keeping `install/`. `vmake distclean` also removes `install/` (`--purge-sources` deletes `.vmake_deps/`) while keeping `configs/` and `.vmake/`. `clean`, `distclean`, and `pkg clean` remove both `build/vmake-build.json` and `build/vmake-test.json`. With a missing toolchain, `clean --all`/`distclean` still remove outputs and skip toolchain-dependent `OnClean` with a warning; plain `clean` fails its toolchain check.

## Multi-File Build Scripts & Cross-Container Script Helpers

Multiple `.go` files (`package main`) in a package directory are merged using the host's `GOOS`/`GOARCH` (`_test.go` and `import "C"` files are excluded).

To share pure-Go helper packages across containers (interpreted by yaegi, no `go build`):

- **Provider `vmake.json`**: declare `script.module`, optional `script.root` (default `"."`), and an exact package whitelist in `script.exports` (e.g. `["buildlib/pack"]` or `["."]`; omitted/empty means private).
- **Consumer `vmake.json`**: list allowed direct external containers in `script.imports` (must also appear in `modules`) and import helpers using the provider's `script.module` path.
- **Boundary & lockfile**: VMake statically checks every import edge before evaluation (`script.exports`, Go `internal/` visibility, host `//go:build` filtering, `repo:<name>` trust) and mounts only authorized files in `moduleFS`. Imported external containers — including pure-helper containers without any `build.go` — are tracked in `vmake.lock` v2, `vmake pkg link`, `install/manifest.json`, and `vmake inspect` (`containers[].scriptModule` and `usages`).
- **Assets & canonical IDs**: use `ctx.ScriptModuleDir(modulePath)` for static assets inside a helper's container and `ctx.ScriptModulePackage(modulePath, relPkg)` for canonical package IDs (`"//<rel>"` locally or `"<container>/<rel>"` externally). Both work across every execution context.
- **Incremental `TargetVoid` invalidation**: editing `build.go` or an imported helper does not rotate `BuildDir`; incremental `TargetVoid` actions record a comment-stripped AST `ScriptDigest` (`vmake build --explain` reports `build script or imported helper changed` for logic edits and `action inputs changed` for `AddActionInput` changes; comment-only edits stay `up-to-date`).
