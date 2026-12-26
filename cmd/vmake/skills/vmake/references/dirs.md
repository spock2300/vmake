# Directory Reference

## Quick Reference Table

| Property | What it returns | When to use |
|----------|-----------------|-------------|
| `p.RecipeDir()` / `ctx.RecipeDir()` / `act.RecipeDir()` (`*Path(elem...)`) | Directory containing `build.go` (for local/native packages the package root; for registry packages the wrapper directory) | Fixed callback CWD; base for all bare relative declaration paths (`AddFiles`, `RemoveFiles`, `AddIncludes`, `AddInputs`, `AddPatches`, `AddInstalls` `src`), wrapper files, overlays |
| `ctx.SourceDir()` / `act.SourceDir()` (`*Path(elem...)`) | Materialized upstream source tree (`SetGit` checkout or `pkg link` tree; equals `RecipeDir()` for plain in-place packages) | Upstream source files/headers for `SetGit`, registry, and firmware/third-party builds |
| `ctx.BuildPath(elem...)` / `act.BuildDir()` / `act.BuildPath(elem...)` | Per-`BuildKey` compilation & intermediate output directory (`BuildPath` returns symbolic `$builddir/...` during unmaterialized inspection; `BuildDir()` is concrete on `ActionContext` / `CleanContext`) | Declarative target/codegen paths in `OnBuild`, base for relative `AddOutputs`/`AddNamedOutput`, and scratch execution in `SetBuildFunc` / `OnClean` |
| `ctx.StagingDir()` / `act.StagingDir()` (`*Path(elem...)`) | Per-package external-build staging prefix: remote package install prefix or local `BuildDir()/staging`, unless overridden via `ctx.SetStagingDir(dir)` | External-build staged `include/` and `lib/` trees (CMake `--install`, Make/Configure `--prefix=`, etc., consumed by `AddProvidedLibs` and `SetPrebuilt`) |
| `ctx.CMakeBuildDir()` / `act.CMakeBuildDir()` | `BuildDir()/cmake`, unless overridden via `ctx.SetCMakeBuildDir(dir)` | CMake `-B` build tree, cache, and intermediate CMake build artifacts |

## BuildKey — Build Directory Naming

The `build/` directory is named by the **first 16 hex characters of the SHA-256 build key** (`build.KeyDir`), not a readable name — so multiple build variants coexist under `build/` without clobbering each other, and the generated paths stay inside the Windows `MAX_PATH` budget:

```
build/69970c4f511b8711/
```

The full 64-character build key remains the identity reported by `vmake inspect`; only the directory name is shortened. Remote output roots are `SourceStore.OutputDir(package)` (the canonical source key, e.g. `official/zlib` or `<repo>/<module>__<member-slug>`) plus `<keyDir>`, the same 16-hex projection.

BuildDir path by package origin:
- **Local packages**: `<RecipeDir>/build/<keyDir>/`
- **Remote packages**: `.vmake_deps/out/<canonical-key>/<keyDir>/build/` — the sibling `install/` holds published headers/libs. The package's single working tree lives at `.vmake_deps/src/<canonical-key>/src`, and switching configurations only changes the `out/<canonical-key>/<keyDir>` directory

The BuildKey hashes the format version and `(toolchain identity, build_axes = opt=<0-3|s>;dbg=<on|off>;assert=<on|off>, options)` plus extra material: the **global-flags hash**, extended with a `default-visibility=hidden` marker when `SetDefaultVisibilityHidden()` is active. Host packages (`SetHostPackage(true)`) use the host default axes (`opt=2;dbg=off;assert=on`) and the toolchain-global-flags hash instead of project global flags, so project global flags and mode axes do not rotate their key. `SetCompilerIndependent(true)` selects a `no-compiler:` identity that includes the toolchain name and platform, even for a host package. Otherwise, a void-only host package uses `host:<GOOS>/<GOARCH>` and a host package with non-void targets keys on its resolved host-compatible toolchain. The visibility marker still applies to host packages. Local `SetGit` packages additionally contribute the resolved **source commit** and, while `pkg link` is active, the **linked source path**; remote packages contribute **source version, commit, patch-set hash, and the linked source path while `pkg link` is active**. Buildscript text is action-level: commands, includes/defines and file lists are captured by action signatures, so a comment-only build.go edit does not rotate `BuildDir`. `AddBinHeader` rules additionally record a hash of the declared input path and file contents in the generated header's first line so switching the input or modifying its bytes regenerates the header even without a key rotation or timestamp change. Artifacts written into `BuildDir()` by the script outside declared actions are not tracked. Version switches, global flag changes and remote patch edits produce a fresh key instead of silently reusing stale artifacts. A local `SetGit` patch-only change is restored into the existing tree but does not rotate its `BuildDir`. The BuildKey is deterministic — same inputs always produce the same hash. `compile_commands.json` is rebuilt for the current session and merged across schedulers by `(source file, object output)` at `<project root>/build/compile_commands.json`. `AddBinHeader` output goes to `BuildDir()/generated/`.

## Four Package Directories (`RecipeDir`, `SourceDir`, `BuildDir`, `StagingDir`)

Every package across all three origins (`local`, `native`, and `registry`) separates four directory roles:
- `RecipeDir()` / `RecipePath(elem...)`: the directory containing `build.go`, wrapper files, and patches (for local/native packages the package directory; for registry packages the registry wrapper directory under `$VMAKE_HOME/repos/<repo>/packages/...`). It is the fixed `CWD` for **all** script callbacks (`Main`, `OnConfig`, `OnConfigureDeps`, `OnBuild`, `GenerateFile`, `SetBuildFunc`, `OnClean`) and the sole base for bare relative declaration paths (`AddFiles`, `RemoveFiles`, `AddIncludes`, `AddPublicIncludes`, `AddPublicIncludeFiles`, `SetLinkerScript`, `SetVersionScript`, `SetPrebuilt`, `AddPostLinkDeps`, `AddInputs`, `AddPatches`, and `AddInstalls` `src`).
- `SourceDir()` / `SourcePath(elem...)`: the materialized upstream source tree to compile (`.vmake_deps/src/<canonical-key>/src` or the `pkg link` tree for `SetGit` and registry packages; equal to `RecipeDir()` for plain in-place packages).
- `BuildDir()` (on `ActionContext` / `CleanContext`) / `BuildPath(elem...)` (on `BuildContext` / `ActionContext` / `CleanContext`): the per-`BuildKey` compilation and intermediate output directory (and the base for relative `AddOutputs`/`AddNamedOutput` declarations).
- `StagingDir()` / `StagingPath(elem...)` (on `BuildContext` / `ActionContext`) + `SetStagingDir(dir)` (on `BuildContext`): the per-package external-build staging prefix (`include/` and `lib/` for CMake `--install`, Make/Configure `--prefix=`, etc., consumed by `AddProvidedLibs` and `SetPrebuilt`). Defaults to the remote package's install prefix (`.vmake_deps/out/<canonical-key>/<keyDir>/install/`) or `BuildDir()/staging` for local packages. CMake's own `-B` build tree and build type remain separate on `CMakeBuildDir()` / `SetCMakeBuildDir(dir)` and `SetCMakeBuildType(cfg)`.

For local `SetGit`, `ctx.RecipeDir()` stays at the package root and `ctx.SourceDir()` points directly at the materialized working tree under `.vmake_deps/src/local/<segment>/src` (or at the link path while `pkg link` is active). Use `ctx.SourcePath(...)` / `ctx.SourceDir()` in scripts or `srcDir` from `vmake inspect` to locate the checkout. The root `//` and `//root` have distinct path digests. VMake creates no `src` symlink inside the package.

Remote registry and native packages materialize into `.vmake_deps/src/<canonical-key>/src` with sibling `state.json`. Native container members without their own `SetGit` share the container tree at `.vmake_deps/src/<repo>/<module>/src/<member>`; members with their own `SetGit` materialize into `.vmake_deps/src/<repo>/<module>__<segment>/src`. This includes the module root package. Its recipe stays in the container tree. Patches apply to `ctx.SourceDir()` in place (a changed patch set resets the tree to its pinned commit first). Build outputs live in `.vmake_deps/out/<canonical-key>/<keyDir>/{build,install}`; do not treat the working tree as immutable — it is the shared writable source for every configuration of the project.

`pkg link` resolves the target as an `InPlace` source without changing where outputs live. A linked local `SetGit` package keeps `ctx.RecipeDir()` at its package root and points `ctx.SourceDir()` at the link path, with its build directory under the package root; a linked native container or registry package points `ctx.SourceDir()` at the link path while its build/install directories stay under `.vmake_deps/out/<canonical-key>/<keyDir>/`. A native sub-package with its own `SetGit` source keeps `ctx.RecipeDir()` in the container tree (or linked container tree) and points `ctx.SourceDir()` at `.vmake_deps/src/<repo>/<module>__<segment>/src`, or at the link path when that member itself is linked. Link packages build the linked worktree directly: lock/project-pin versions, tags and constraints are ignored while linked. Linking removes any existing materialized `src` and `state.json` for that target while keeping `out/` and sibling sources; `pkg unlink` restores lock-based resolution on the next build.

For local packages without SetGit, `ctx.SourceDir()` equals `ctx.RecipeDir()`. Pre-DD-51 source keys for `//` versus `//root` and native root `SetGit` packages are not migrated automatically; affected packages re-materialize under the new keys, and old `.vmake_deps` directories remain until manually removed or purged with `vmake distclean --purge-sources`. Old cache namespaces under `VMAKE_HOME/cache` are also not migrated and are not removed by `distclean --purge-sources`. Once OnBuild exposes paths for a package, the session retains those paths through installation. `Main` and `OnConfig` do not expose `SourceDir()`/`BuildDir()`; `SourceDir()`/`BuildPath(...)` are bound on `BuildContext`, and concrete `BuildDir()` is bound on `ActionContext` and `CleanContext`.

Inspection commands (`vmake inspect`, `deps graph|check`, `check-symbols`) use the restricted read-only interpreter for all script phases: writes, process execution, network clients, working-directory changes, exits and side-effecting API helpers fail with `read-only inspection`. `OnBuild` must still stay pure — declare actions instead of writing files or running commands; move side effects to `SetBuildFunc`/generators/`OnClean`. `os.Process` signal/wait methods (including JSON-populated `exec.Cmd.Process`), HTTP request/response/header writes or `ParseMultipartForm`, template `Execute`/`Parse*`, `log.Logger` fatal methods, API host execution/writes from zero-value contexts or a `BuildContext` saved after `OnBuild` returns (including background goroutines) are rejected the same way (and `github.com/spock2300/vmake/pkg/toolchain` is unmounted from build scripts). Pure HTTP data wrappers match standard library semantics (including Method*/Status*, Clone(ctx)/WithContext(ctx), pure interfaces); pure template functions/safe types/metadata methods and safe pure stdlib constants/packages remain, while template Execute/Parse* stay rejected. Goroutine violations may end with a Go panic stack trace (non-zero, containing `read-only inspection`). Query-time trust checks are read-only (`--yes` does not write `trust.json`). The restriction is a capability limit, not an OS sandbox; query trusted projects. With targets enabled, native remote resolution during `Require` may materialize a tree.

`vmake inspect --no-targets` uses existing local sources and skips `OnBuild` and compiler probes. It omits compiler-dependent `buildDir` and `buildKey`. Compiler-independent packages can still report their layout when all inputs are known, including global flags (see [inspect](inspect.md)). Needed packages whose layout is ready carry their computed `buildDir` during `inspect`; a local `SetGit` package or remote package whose expected tree is absent, and a remote package whose version/commit cannot be resolved (no lock/pin/native decision, or an empty commit), omit `buildDir` and `buildKey` even when `sourcePresent` is true; a native member with its own repository also requires its nested source tree to exist and expose a commit, unless it is linked directly (`pkg link`), where the link commit supplies the key; otherwise both fields are omitted. Use `ctx.WriteBuildFile`/`ctx.GenerateFile` (and `SetBuildFunc` for real commands) instead of direct file I/O in `OnBuild`.

## Action → Directory

| Action | Working directory | Notes |
|--------|-------------------|-------|
| `act.Make(...)` | `act.BuildDir()` | Void fail-fast; for a source-tree Makefile use `act.Make("-C", filepath.ToSlash(absSrcDir), ...)` with an absolute `act.SourceDir()` |
| `act.Run(...)` / `act.Cmd(...).Dir(dir).Run()` | `act.BuildDir()` by default | `.Dir(dir)` selects the directory explicitly; `.Env(extra)` adds environment variables |
| `act.CMakeConfigure` / `act.CMakeBuild` / `act.CMakeInstall` | `act.BuildDir()` (configure with `--preset` uses `act.SourceDir()`) | `act.CMakeBuildDir()`/`act.StagingDir()` are passed as `-B`/`--build`/`--install`/`--prefix` arguments; see Staging & CMake Directories |
| `SetPrebuilt(path)` source | existing file at `path` (absolute, `SourcePath(...)`, or relative to `RecipeDir()` across all package origins) | output published at `BuildDir()/<TargetFilename>` (copy on Windows hosts or with post-link steps, otherwise a symlink) |
| Install / publish | remote package install prefix; local `--prefix` (default `./install/`) | remote packages publish to `.vmake_deps/out/<canonical-key>/<keyDir>/install/` |

Within `SetBuildFunc`, built-in helpers (`act.CMakeConfigure`, `act.CMakeBuild`, `act.CMakeInstall`) automatically use the correct directories. If you need to read or patch source files manually, use `act.SourceDir()` to locate the downloaded source tree.

## Staging & CMake Directories

External build systems (CMake, Make, Autotools/Configure, custom scripts) stage installed headers and libraries into `StagingDir()` (`StagingPath("include")`, `StagingPath("lib", ...)`), which defaults to the remote package's install prefix (`.vmake_deps/out/<canonical-key>/<keyDir>/install/`) or `BuildDir()/staging` for local packages. Override it in `OnBuild` with `ctx.SetStagingDir(dir)` (updating where `CMakeInstall` writes and where `AddProvidedLibs` searches for libraries).

Prefer the CMake helpers for configuring, building, and installing CMake projects.
All three use `CMakeBuildDir()` (`BuildDir()/cmake` by default); configure reads `SourceDir()` and install writes to
`StagingDir()`. Use `StagingDir()` / `StagingPath(...)` and `CMakeBuildDir()` when referring to staged headers/libraries, intermediate CMake files, or `SetPrebuilt` artifacts.

`SetCMakeBuildDir(dir)`, `SetStagingDir(dir)`, and `SetCMakeBuildType(cfg)` return `*BuildContext`. Relative
directory paths resolve against `BuildDir()`; absolute paths remain absolute. `SetCMakeBuildDir`
does not change the package's build/install layout or the once-per-session execution of void targets; `SetStagingDir` redirects the package's external-build staging prefix (consumed by `CMakeInstall` and `AddProvidedLibs`).

`CMakeConfigure` records its fingerprint in `<CMakeBuildDir>/.vmake_configure.json`
and skips configure while the fingerprint is unchanged **and** the recorded
configure outputs still exist (`CMakeCache.txt`, `CMakeFiles/`, and the known
generator's top-level build file). It logs `cmake configure (cached):
<CMakeBuildDir>`. Changing the configure arguments, the resolved cmake
executable, `CMAKE_*`/`PATH`, or any `CMakeLists.txt`/`*.cmake` input under
`SourceDir()` invalidates the cache and re-runs configure; deleting the outputs
also forces a re-run.

For a local static library named `foo`, CMake may build
`<BuildDir>/cmake/libfoo.a`, install `<BuildDir>/staging/lib/libfoo.a` (under `StagingDir()`), and VMake can
publish `<BuildDir>/libfoo.a` with `SetPrebuilt(ctx.StagingPath("lib", "libfoo.a"))`. Keep these paths distinct so the
CMake archive does not occupy VMake's symlink destination.

## Target Source Paths

Relative `AddFiles`, `RemoveFiles`, `AddIncludes`, `AddPublicIncludes`, `AddPublicIncludeFiles`, `SetLinkerScript`, `SetVersionScript`, `SetPrebuilt`, `AddPostLinkDeps`, `AddInputs`, and `AddInstalls` `src` paths always resolve against **`RecipeDir()`** across all three package origins (`local`, `native`, and `registry`). `AddInputs` accepts relative paths and globs inside `RecipeDir()` (cannot escape via `..`), `ctx.BuildPath(...)` / `UseTargetOutput(...)` tokens (no wildcards under `BuildPath`), and absolute paths or globs inside `RecipeDir()`, `SourceDir()`, or a declared dependency's `DepSourceDir(...)`. Relative `AddOutputs` and `AddNamedOutput` paths anchor to **`BuildDir()`**. For any `SetGit` or registry package, the upstream checkout is `ctx.SourceDir()`, which differs from `RecipeDir()`; pass `ctx.SourcePath(...)` (or `filepath.Join(ctx.SourceDir(), ...)`) for files and headers in that checkout. Absolute paths are used as-is. Relative `AddPublicIncludes`/`AddPublicIncludeFiles` propagated to dependents resolve from `RecipeDir()` through `PkgInfo.ResolvePath`; absolute paths (including `ctx.SourcePath(...)` and `ctx.StagingPath(...)`) are preserved.

## Path Resolution for SetGit and Registry Packages

`ctx.SourceDir()` is the upstream source tree: the materialized checkout (`.vmake_deps/src/<canonical-key>/src`) or `pkg link` tree for any `SetGit` or registry package, and `RecipeDir()` for plain in-place packages. `ctx.RecipeDir()` is always where `build.go` lives. There is no `src/` nesting and no `SrcDir()` method.

- **`AddFiles` / `RemoveFiles`** relative paths and glob exclusions always resolve from `RecipeDir()`. For any `SetGit` or registry checkout, use `ctx.SourcePath(...)`; do not add a `src/` prefix. Absolute paths are used as-is.
- **`AddIncludes`** paths follow the same `RecipeDir()` base. For any `SetGit` or registry checkout, pass `ctx.SourcePath(...)` / `ctx.SourceDir()`.
- **`AddPublicIncludes` / `AddPublicIncludeFiles`** relative paths propagate to dependents resolved from `RecipeDir()` through `PkgInfo.ResolvePath`; absolute paths (such as `ctx.SourcePath("include")`) are preserved.
- **Relative parent paths** (`"../include"`) in `AddPublicIncludes` resolve to the parent of `RecipeDir()`, i.e. outside the package; prefer paths inside the tree.
- **Absolute paths** in `AddFiles` and `AddPublicIncludes` are used as-is; use `ctx.SourcePath(...)` for `SetGit` and registry checkouts.

```go
// Uniform pattern for any local, native, or registry package wrapping a SetGit download:
p.SetGit("https://github.com/FreeRTOS/FreeRTOS-Kernel.git")
p.AddVersion("11.3.0", "V11.3.0")
p.OnBuild(func(ctx *api.BuildContext) {
    ctx.Target("freertos").SetKind(api.TargetStatic).
        AddFiles(
            ctx.SourcePath("tasks.c"),
            ctx.SourcePath("portable/GCC/ARM_CM4F/port.c"),
        ).
        AddPublicIncludes(
            ctx.SourcePath("include"),
            ctx.SourcePath("portable/GCC/ARM_CM4F"),
        )
})
```
