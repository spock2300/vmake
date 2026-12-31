# Directory & BuildKey Reference

## Four Package Directories (`RecipeDir`, `SourceDir`, `BuildDir`, `StagingDir`)

Every package across `local`, `native`, and `registry` origins separates four directory roles:

| Accessor | Returns | Role & Base Path Rules |
|----------|---------|------------------------|
| `p.RecipeDir()` / `ctx.RecipeDir()` / `act.RecipeDir()` (`*Path(elem...)`) | Directory containing `build.go` (package dir for local/native; wrapper dir under `$VMAKE_HOME/repos/...` for registry) | Fixed CWD for **every** script callback (`Main`, `OnConfig`, `OnConfigureDeps`, `OnBuild`, `GenerateFile`, `SetBuildFunc`, `OnClean`); sole base for bare relative declaration paths (`AddFiles`, `RemoveFiles`, `AddIncludes`, `AddPublicIncludes`, `AddPublicIncludeFiles`, `SetLinkerScript`, `SetVersionScript`, `SetPrebuilt`, `AddPostLinkDeps`, `AddInputs`, `AddPatches`, `AddInstalls` `src`). Matches `packages[].recipeDir` in `vmake inspect`. |
| `ctx.SourceDir()` / `act.SourceDir()` (`*Path(elem...)`) | Materialized upstream source tree | Equals `RecipeDir()` for plain in-place local packages and non-`SetGit` native container members (which share `.vmake_deps/src/<repo>/<module>/src[/<rel/path>]`, or `<containerDir>[/<rel/path>]` for path modules / `<linkPath>[/<rel/path>]` when linked); `.vmake_deps/src/<canonical-key>/src` for all local/native/registry `SetGit` packages (never creates a local `src` symlink); `<linkPath>` while `pkg link` is active. Matches `packages[].sourceDir` in `vmake inspect`. |
| `ctx.BuildPath(elem...)` / `act.BuildDir()` / `act.BuildPath(elem...)` | Per-`BuildKey` output directory (`BuildPath` returns symbolic `$builddir/...` during unmaterialized inspection; `BuildDir()` is concrete on `ActionContext`/`CleanContext`) | Base for relative `AddOutputs` / `AddNamedOutput`, `WriteBuildFile`, `GenerateFile`, `AddBinHeader` (`BuildDir()/generated/`), and scratch execution in `SetBuildFunc` / `OnClean`. |
| `ctx.StagingDir()` / `act.StagingDir()` (`*Path(elem...)`) | Per-package external-build staging prefix (`SetStagingDir(dir)` overrides) | Remote `.vmake_deps/out/<canonical-key>/<keyDir>/install/` or local `BuildDir()/staging`. Receives `CMakeInstall` / Make `--prefix=` `include/` and `lib/`, consumed by `AddProvidedLibs`, `SetPrebuilt`, and header boundary audits. |
| `ctx.CMakeBuildDir()` / `act.CMakeBuildDir()` | `BuildDir()/cmake` (`SetCMakeBuildDir(dir)` overrides) | CMake `-B` build tree and `.vmake_configure.json` fingerprint cache. |

`Main` and `OnConfig` expose `RecipeDir()`/`RecipePath(...)` only; `DepConfigContext` adds `SourceDir()`/`SourcePath(...)`; `BuildContext` adds `BuildPath(...)`, `StagingDir()`/`StagingPath(...)`, and `CMakeBuildDir()`; concrete `BuildDir()` appears on `ActionContext` and `CleanContext`. During read-only queries (`inspect`, `deps graph|check`, `check-symbols`), writes and command execution fail with `read-only inspection` — see [inspect.md](inspect.md).

## BuildKey & Layout Locations

Build directories use the **first 16 hex characters** of the full 64-hex SHA-256 `BuildKey` (`<keyDir>`, e.g. `build/69970c4f511b8711/`) to allow variant coexistence within Windows `MAX_PATH`:

- **Local packages (including local `SetGit`)**: root `"//"` uses `<projectRoot>/build/<keyDir>/`; non-root local packages `"//<rel>"` use `<projectRoot>/build/_pkgs/<slug-12hex>/<keyDir>/` (bounded depth, keeping package source directories clean)
- **Remote packages (`native` and `registry`)**: `.vmake_deps/out/<canonical-key>/<keyDir>/{build,install}/` (`<canonical-key>` is `<repo>/<pkg>` for registry packages and `<repo>/<module>__<segment>` for native members; `//` and `//root` use distinct digests). Registry packages materialize at `.vmake_deps/src/<repo>/<pkg>/src` (with sibling `state.json`); non-`SetGit` native members share one container checkout at `.vmake_deps/src/<repo>/<module>/src[/<rel/path>]`, while native members with their own `SetGit` materialize upstream sources at `.vmake_deps/src/<repo>/<module>__<segment>/src` and keep `RecipeDir()` in the container tree.
- **Compilation database**: merged across all active units at `<projectRoot>/build/compile_commands.json`.
- **Global storage & Git cache**: `$VMAKE_HOME` (default `~/.vmake`: `repos/`, `extensions/`, `toolchains/`, `trust.json` v2) and `$VMAKE_CACHE` (default `$VMAKE_HOME/cache`, holding shared bare Git caches at `<VMAKE_CACHE>/git/<urlhash>.git` with `vmake-cache.json` `"layout": 2`; `VMAKE_GIT_CACHE=off` disables object caching).

### What Rotates `BuildKey` vs What Rebuilds In Place

- **Rotates `BuildKey` (`BuildDir`)**:
  - **Ordinary packages**: format version, toolchain identity (including tool executable hashes), build axes (`opt=<0-3|s>;dbg=<on|off>;assert=<on|off>`), effective package options, global-flags hash (including `SetDefaultVisibilityHidden()`), `SetBuildConfigPath` path + effective Kconfig inputs, active `pkg link` path, local `SetGit` commit, and (for remote packages) source version, commit, and patch-set hash.
  - **Host packages (`SetHostPackage(true)`)**: fixed host axes (`opt=2;dbg=off;assert=on`) and toolchain-only global flags (plus `SetDefaultVisibilityHidden()` when set on the host package), so target SKU/axis/project-global-flag switches do **not** rotate host `BuildDir`. Tool identity uses `no-compiler:...` when `SetCompilerIndependent(true)` is set, `host:<GOOS>/<GOARCH>` for void-only host packages, or the resolved host compiler toolchain when non-void targets exist.
- **Does NOT rotate `BuildKey` (action-level)**:
  - Editing `build.go` comments or target `AddFiles`/`AddCFlags`/`AddDefines`/commands (captured by per-action signatures; `AddBinHeader` hashes its input path and bytes in the generated header's first line).
  - Local `SetGit` patch-only edits (restores and re-applies patches in `.vmake_deps/src/local/<segment>/src` without rotating the package's `BuildDir`).
  - Configuration filename and `description`.

### `pkg link` Directory Behavior

`vmake pkg link` treats the linked worktree as an `InPlace` `SourceDir()` without moving outputs: linked local `SetGit` packages keep their `<projectRoot>/build/.../<keyDir>/` output directory, and linked native/registry packages keep `.vmake_deps/out/<canonical-key>/<keyDir>/`. Linking deletes any prior `.vmake_deps/src/<canonical-key>/{src,state.json}` while keeping `out/` and sibling sources; `pkg unlink` restores lock-based materialization on the next build.

## Action Working Directories & CMake Staging

| Action | Default Working Directory | Key Rules |
|--------|---------------------------|-----------|
| `act.Run(...)` / `act.Cmd(...)` | `act.BuildDir()` | Override with `act.Cmd(name, args...).Dir(dir).Env(extra)` |
| `act.Make(...)` | `act.BuildDir()` | For in-source Makefiles pass `act.Make("-C", filepath.ToSlash(act.SourceDir()), ...)` |
| `act.CMakeConfigure` / `CMakeBuild` / `CMakeInstall` | `act.BuildDir()` (`--preset` configure runs in `act.SourceDir()`) | Reads `act.SourceDir()`, builds in `act.CMakeBuildDir()`, installs into `act.StagingDir()`. Fingerprinted in `<CMakeBuildDir>/.vmake_configure.json` (invalidated by arg/tool/env or `CMakeLists.txt`/`*.cmake` changes, or missing `CMakeCache.txt`/build files). |
| `SetPrebuilt(path)` | Resolves `path` from `RecipeDir()` (or absolute `StagingPath`/`SourcePath`) | Publishes to `BuildDir()/<TargetFilename>` (symlink on Unix without post-link; copy on Windows or when post-link steps exist). Keep `CMakeBuildDir()`, `StagingDir()`, and `BuildDir()/<TargetFilename>` distinct! |

## Path Resolution Pattern for `SetGit` & Registry Wrappers

Because bare relative paths on `*Target` always resolve from **`RecipeDir()`** (and relative `AddOutputs`/`AddNamedOutput` resolve from **`BuildDir()`**), always wrap upstream `SetGit` or registry source files and headers with `ctx.SourcePath(...)` / `ctx.SourceDir()` (never prepend `"src/"`):

```go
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
