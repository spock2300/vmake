# ADR-0007: Immutable Package Definition and Context-Owned Runtime Methods

- **Status:** Accepted
- **Date:** 2026-12-06

## Context

Previously, `*api.Package` served two conflicting roles:

1. **Static recipe definition**: populated once when yaegi interprets `Main(p *api.Package)` (package name/repo, `SetGit`, `AddVersion`, `AddPatches`, `AddRequires`, and registered lifecycle callbacks `OnRequire`, `OnConfig`, `OnConfigureDeps`, `OnBuild`, `OnInstall`, `OnClean`, `OnPackage`).
2. **Mutable per-build / per-unit runtime carrier**: mutated in place by `pkg/pipeline` with directories (`SetDirs`, `SetSrcDir`), effective options (`SetOptions`, `SetCfgVals`), resolved toolchain/platform (`SetToolchain`, `SetPlatform`), global flags (`SetGlobalFlags`), `dryRun`, generated files, CMake settings, and KConfig/visibility/linker-script outputs.

Mixing static recipe metadata and mutable execution state on the same object caused three structural problems:

- **Multi-unit cloning and script rebinding**: Multi-unit builds had to clone or re-interpret scripts per unit (`BindClonePackageForUnit`, `rebindForUnit`) to prevent units from clobbering each other's `*api.Package` fields.
- **Ambiguous directory naming**: `p.SourceDir()` returned the `build.go` directory while `p.SrcDir()` returned the upstream `SetGit` tree, forcing scripts and pipeline callers to remember a non-obvious distinction.
- **Host-binding proxy bloat**: `pkg/api/bind.go` accumulated proxy helpers to mediate host-only mutation of `Package` fields while hiding them from interpreted scripts.

## Decision

1. **Treat `*api.Package` as an immutable `PackageDef` after script loading**:
   - `Main(p *api.Package)` declares only static metadata and lifecycle callbacks.
   - `*api.Package` no longer embeds `ConfigAccessor` or stores per-build/per-unit runtime state (`dirs`, `srcCodeDir`, `cfgVals`, `options`, `tc`, `platform`, `globalFlags`, `deps`, `dryRun`, `generators`, `providedLinkerScript`, `defaultVisibilityHidden`, `kconfigEntries`, or CMake/helper-stage state).
   - Static, immutable queries remain available on `*api.Package` (`RecipeDir`, `ScriptModuleDir`, `ScriptModulePackage`, `FullName`, `GitURLs`, `Versions`, `GetPatches`, `GetRequires`).
   - **Amendment (2026-12-08):** `Package.SetChipProfile`, `Package.ChipProfile`, and `Package.IsHostPackage` are removed so `*api.Package` is 100% immutable after `Main(p)` returns; `ConfigContext.SetChipProfile` and `ConfigContext.SetHostPackage` (in `OnConfig` only; rejected in `OnApply`) never write back to `*api.Package`. Host-only context wiring in `pkg/api/bind.go` is consolidated into typed `BindEval*` phase evaluators.

2. **Move all runtime state and methods onto per-invocation execution contexts**:
   - `BuildContext`, `InstallContext`, `CleanContext`, `DepConfigContext`, and `ConfigContext` own per-invocation runtime state via an unexported `runtimeEnv` bound by `pkg/pipeline`.
   - Runtime paths, toolchain/platform queries, generators, linker-script registration, and external build helpers (`RecipeDir`, `SourceDir`, `BuildDir`, `InstallDir`, `BuildPath`, `GenerateFile`, `Generate`, `WriteBuildFile`, `SetProvidedLinkerScript`, `Toolchain`, `TargetOS`, `TargetTriple`, `CC`, `CXX`, `AR`, `Prefix`, `ObjCopy`, `Size`, `ObjDump`, `NM`, `CFlags`, `CXXFlags`, `LDFlags`, `Global*`, `Merged*`, `Env`, `Run`, `RunIn`, `RunEnv`, `Make`, `Configure`, `EnsureConfig`, `CMake*`, `SetCMake*`) live on the appropriate execution context.
   - Standardize directory terminology across contexts:
     - `RecipeDir()`: the directory containing `build.go`.
     - `SourceDir()`: the actual source tree to compile (the upstream checkout for `SetGit` packages; identical to `RecipeDir()` for in-place packages).

3. **Eliminate per-unit package cloning**:
   - Remove `BindClonePackageForUnit`, `BindSetScriptRebind`, and `rebindForUnit`.
   - All `BuildUnit` instances in a multi-unit build share the exact same loaded `*api.Package` definition, isolating per-unit configuration, directories, toolchains, platforms, visibility, and linker scripts in unit-scoped `RuntimeContext` and execution contexts.

## Consequences

- **Positive**:
  - Multi-unit builds no longer clone or re-run `Main(p)` per unit, eliminating an entire class of cross-unit mutation bugs.
  - Buildscripts have a single, unambiguous receiver (`ctx`) inside lifecycle callbacks and clear `RecipeDir()` vs `SourceDir()` semantics.
  - `pkg/api/package.go` shrank by roughly 40%, and `pkg/build` consumes explicit per-package runtime maps (`PackagePlatforms`, `PackageSrcDirs`, `VisibilityHidden`, `LinkerScripts`) rather than reading mutable state off `*api.Package`. `pkg/api/bind.go` grew because the host-only `Bind*` accessors that replaced the removed proxy helpers now live there explicitly.
- **Tradeoffs / Migration**:
  - Breaking script API change for callers that invoked runtime methods on `p` inside `OnBuild`/`OnInstall`/`OnClean`/`OnConfig`/`OnConfigureDeps`; all internal fixtures, embedded skill docs, `hl-mcu-sdk-clean`, and `hl-demo-clean` are migrated in lockstep.
