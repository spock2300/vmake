# Directory Reference

## Quick Reference Table

| Property | What it returns | When to use |
|----------|-----------------|-------------|
| `ctx.RecipeDir()` | Directory containing `build.go` (for local/native packages the package root; for registry packages the wrapper directory) | Package metadata files, overlay dirs, patches |
| `ctx.SourceDir()` | Actual source tree (downloaded checkout for `SetGit`; link path for linked packages; same as `ctx.RecipeDir()` for plain in-place packages) | Source files for firmware/third-party builds |
| `ctx.BuildDir()` | Scratch dir for intermediate artifacts | Build outputs and action success records |
| `ctx.InstallDir()` | Remote package installation prefix; empty for local packages | Remote package publication |
| `ctx.CMakeBuildDir()` | `ctx.BuildDir()/cmake`, unless explicitly set | CMake cache and intermediate artifacts |
| `ctx.CMakeInstallDir()` | Remote `ctx.InstallDir()` or local `ctx.BuildDir()/staging`, unless explicitly set | Headers/libs installed by CMake |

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

## RecipeDir vs SourceDir

Every package has two orthogonal directory concepts: `ctx.RecipeDir()` (the directory containing `build.go`, wrapper files, and patches) and `ctx.SourceDir()` (the actual upstream source tree to compile).

For local `SetGit`, `ctx.RecipeDir()` stays at the package root and `ctx.SourceDir()` points directly at the materialized working tree under `.vmake_deps/src/local/<segment>/src` (or at the link path while `pkg link` is active). Use `ctx.SourceDir()` in scripts or `srcDir` from `vmake inspect` to locate the checkout. The root `//` and `//root` have distinct path digests. VMake creates no `src` symlink inside the package.

Remote registry and native packages materialize into `.vmake_deps/src/<canonical-key>/src` with sibling `state.json`. Native container members without their own `SetGit` share the container tree at `.vmake_deps/src/<repo>/<module>/src/<member>`; members with their own `SetGit` materialize into `.vmake_deps/src/<repo>/<module>__<segment>/src`. This includes the module root package. Its recipe stays in the container tree. Patches apply to `ctx.SourceDir()` in place (a changed patch set resets the tree to its pinned commit first). Build outputs live in `.vmake_deps/out/<canonical-key>/<keyDir>/{build,install}`; do not treat the working tree as immutable — it is the shared writable source for every configuration of the project.

`pkg link` resolves the target as an `InPlace` source without changing where outputs live. A linked local `SetGit` package keeps `ctx.RecipeDir()` at its package root and points `ctx.SourceDir()` at the link path, with `ctx.BuildDir()` under the package root; a linked native container or registry package points `ctx.SourceDir()` at the link path while its `ctx.BuildDir()`/`ctx.InstallDir()` stay under `.vmake_deps/out/<canonical-key>/<keyDir>/`. A native sub-package with its own `SetGit` source keeps `ctx.RecipeDir()` in the container tree (or linked container tree) and points `ctx.SourceDir()` at `.vmake_deps/src/<repo>/<module>__<segment>/src`, or at the link path when that member itself is linked. Link packages build the linked worktree directly: lock/project-pin versions, tags and constraints are ignored while linked. Linking removes any existing materialized `src` and `state.json` for that target while keeping `out/` and sibling sources; `pkg unlink` restores lock-based resolution on the next build.

For local packages without SetGit, `ctx.SourceDir()` equals `ctx.RecipeDir()`. Pre-DD-51 source keys for `//` versus `//root` and native root `SetGit` packages are not migrated automatically; affected packages re-materialize under the new keys, and old `.vmake_deps` directories remain until manually removed or purged with `vmake distclean --purge-sources`. Old cache namespaces under `VMAKE_HOME/cache` are also not migrated and are not removed by `distclean --purge-sources`. Once OnBuild exposes paths for a package, the session retains those paths through installation. `OnPackage` and `OnConfig` do not expose `SourceDir()`/`BuildDir()`; those getters are bound for `OnBuild`/`OnInstall`/`OnClean` after the package's source preparation.

Inspection commands (`vmake inspect`, `query`, `query targets`, `query config` config phase, `deps graph|why|check`, `check-symbols`) use the restricted read-only interpreter for all script phases: writes, process execution, network clients, working-directory changes, exits and side-effecting API helpers fail with `read-only inspection`. `OnBuild` must still stay pure — declare actions instead of writing files or running commands; move side effects to `SetBuildFunc`/generators/`OnInstall`/`OnClean`. `os.Process` signal/wait methods (including JSON-populated `exec.Cmd.Process`), all `toolchain.Manager` methods (including `RegisterRepo`/`SelectToolchain`), HTTP request/response/header writes or `ParseMultipartForm`, template `Execute`/`Parse*`, `log.Logger` fatal methods, API host execution/writes from zero-value contexts or a `BuildContext` saved after `OnBuild` returns (including background goroutines) are rejected the same way. Pure HTTP data wrappers match standard library semantics (including Method*/Status*, Clone(ctx)/WithContext(ctx), pure interfaces); pure template functions/safe types/metadata methods and safe pure stdlib constants/packages remain, while template Execute/Parse* stay rejected. Goroutine violations may end with a Go panic stack trace (non-zero, containing `read-only inspection`). Query-time trust checks are read-only (`--yes` does not write `trust.json`). The restriction is a capability limit, not an OS sandbox; query trusted projects. With targets enabled, native remote resolution during `Require` may materialize a tree.

`vmake inspect --no-targets` uses existing local sources and skips `OnBuild` and compiler probes. It omits compiler-dependent `buildDir` and `buildKey`. Compiler-independent packages can still report their layout when all inputs are known, including global flags (see [inspect](inspect.md)). Needed packages whose layout is ready carry their computed `BuildDir()` during `inspect`; a local `SetGit` package or remote package whose expected tree is absent, and a remote package whose version/commit cannot be resolved (no lock/pin/native decision, or an empty commit), omit `buildDir` and `buildKey` even when `sourcePresent` is true; a native member with its own repository also requires its nested source tree to exist and expose a commit, unless it is linked directly (`pkg link`), where the link commit supplies the key; otherwise both fields are omitted. Use `ctx.WriteBuildFile`/`ctx.GenerateFile`/`ctx.Generate` (and `SetBuildFunc` for real commands) instead of direct file I/O in `OnBuild`.

## Action → Directory

| Action | Working directory | Notes |
|--------|-------------------|-------|
| `ctx.Make(...)` | `ctx.BuildDir()` | For a source-tree Makefile use `ctx.Make("-C", filepath.ToSlash(absSrcDir), ...)` with an absolute `ctx.SourceDir()` |
| `ctx.Run(...)` / `ctx.RunIn(dir, ...)` | `ctx.BuildDir()` by default | `RunIn` selects the directory explicitly |
| `ctx.Configure(...)` | configures `ctx.SourceDir()` out-of-source into `ctx.BuildDir()` | install prefix from `ctx.InstallDir()`; empty for local packages |
| `ctx.CMakeConfigure` / `ctx.CMakeBuild` / `ctx.CMakeInstall` | `ctx.BuildDir()` (configure with `--preset` uses `ctx.SourceDir()`) | `ctx.CMakeBuildDir()`/`ctx.CMakeInstallDir()` are passed as `-B`/`--build`/`--install`/`--prefix` arguments; see CMake Directories |
| `SetPrebuilt(path)` source | existing file at `path` (absolute or relative to the package build source root: `RecipeDir()` for local/native, `SourceDir()` for registry) | output published at `BuildDir()/<TargetFilename>` (copy on Windows hosts or with post-link steps, otherwise a symlink) |
| Install / publish | remote `ctx.InstallDir()`; local `--prefix` (default `./install/`) | `ctx.InstallDir()` is empty for local packages |

Within `SetBuildFunc`, built-in helpers (`ctx.CMakeConfigure`, `ctx.CMakeBuild`, `ctx.CMakeInstall`) automatically use the correct directories. If you need to read or patch source files manually, use `ctx.SourceDir()` to locate the downloaded source tree.

## CMake Directories

Prefer the CMake helpers for configuring, building, and installing CMake projects.
All three use `CMakeBuildDir()`; configure reads `SourceDir()` and install writes to
`CMakeInstallDir()`. Use the getters when referring to generated files, installed
headers, or `SetPrebuilt` artifacts.

`SetCMakeBuildDir(dir)` and `SetCMakeInstallDir(dir)` return `*BuildContext`. Relative
paths resolve against `BuildDir()`; absolute paths remain absolute. These settings
do not change `PkgDirs` or the once-per-session execution of void targets.
If a remote wrapper chooses a custom CMake install directory, it must publish its
results into the package's `InstallDir()` or declare them explicitly.

`CMakeConfigure` records its fingerprint in `<CMakeBuildDir>/.vmake_configure.json`
and skips configure while the fingerprint is unchanged **and** the recorded
configure outputs still exist (`CMakeCache.txt`, `CMakeFiles/`, and the known
generator's top-level build file). It logs `cmake configure (cached):
<CMakeBuildDir>`. Changing the configure arguments, the resolved cmake
executable, `CMAKE_*`/`PATH`, or any `CMakeLists.txt`/`*.cmake` input under
`SourceDir()` invalidates the cache and re-runs configure; deleting the outputs
also forces a re-run.

For a local static library named `foo`, CMake may build
`<BuildDir>/cmake/libfoo.a`, install `<BuildDir>/staging/lib/libfoo.a`, and VMake can
publish `<BuildDir>/libfoo.a` with `SetPrebuilt`. Keep these paths distinct so the
CMake archive does not occupy VMake's symlink destination.

Migration: replace old `BuildDir()` references to CMake artifacts with
`CMakeBuildDir()`, and use `CMakeInstallDir()` for CMake-installed artifacts. Replace
raw `-B`/installation-prefix overrides with the setters, and use `CMakeBuild()` /
`CMakeInstall()` instead of running make after configure. Clean the old build tree
before the first build after migration.

## Target Source Paths

Relative `AddFiles`/`AddIncludes` paths resolve against the package's **build source root**: `RecipeDir()` for local and native packages, and the materialized or linked checkout (`SourceDir()`) for registry packages. For a local or native `SetGit` package the checkout is `ctx.SourceDir()`, which differs from `RecipeDir()`; pass an absolute `filepath.Join(ctx.SourceDir(), ...)` path for files in that checkout. Absolute paths are used as-is. Relative `AddPublicIncludes` propagated to dependents resolves from the same build source root through `PkgInfo.ResolvePath`; absolute paths are preserved.

## Path Resolution for Packages Using SetGit

`ctx.SourceDir()` is the upstream source tree: the materialized checkout for `SetGit` packages (`.vmake_deps/src/<canonical-key>/src`) and the package directory for in-place packages. It is the tree to read or patch, not always the target-path root (see [Target Source Paths](#target-source-paths)). `ctx.RecipeDir()` is where `build.go` lives. There is no `src/` nesting and no `SrcDir()` method.

- **`AddFiles`** relative paths resolve from the package build source root (`RecipeDir()` for local/native, `SourceDir()` for registry). For a local or native `SetGit` checkout, use an absolute `filepath.Join(ctx.SourceDir(), ...)` path; do not add a `src/` prefix. Absolute paths are used as-is.
- **`AddIncludes`** paths follow the same root. For a local or native `SetGit` checkout, prefer absolute paths under `ctx.SourceDir()`.
- **`AddPublicIncludes`** relative paths propagate to dependents resolved from the same build source root through `PkgInfo.ResolvePath`; absolute paths are preserved. The target's own `-I` entries are relative to the compile working directory, which is that same root (not a separate `SourceDir()` CWD).
- **Relative parent paths** (`"../include"`) in `AddPublicIncludes` resolve to the parent of the build source root, i.e. outside the package; prefer paths inside the tree.
- **Absolute paths** in `AddFiles` (and in `AddPublicIncludes` when propagated to dependents) are used as-is; they do not get the build source root prepended. Prefer absolute `ctx.SourceDir()` paths for local/native `SetGit` checkouts.

```go
// Correct pattern for a local package wrapping a SetGit download:
p.OnPackage(func(p *api.Package) {
    p.SetGit("https://github.com/FreeRTOS/FreeRTOS-Kernel.git")
    p.AddVersion("11.3.0", "V11.3.0")
})
p.OnBuild(func(ctx *api.BuildContext) {
    src := ctx.SourceDir()
    ctx.Target("freertos").SetKind(api.TargetStatic).
        AddFiles(
            filepath.Join(src, "tasks.c"),
            filepath.Join(src, "portable/GCC/ARM_CM4F/port.c"),
        ).
        AddPublicIncludes(
            filepath.Join(src, "include"),
            filepath.Join(src, "portable/GCC/ARM_CM4F"),
        )
})
```
