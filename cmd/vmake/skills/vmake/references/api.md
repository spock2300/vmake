# VMake Build Script API Reference

Go-based C/C++ build system. Build scripts (`build.go`, `package main`, importing `github.com/spock2300/vmake/pkg/api`) are interpreted at runtime by yaegi through a closed 5-phase lifecycle.

> **Script Import Boundary**: Build scripts and `script.module` helpers import `github.com/spock2300/vmake/pkg/api` (plus controlled Go standard-library packages and authorized `script.module` helpers). `github.com/spock2300/vmake/pkg/toolchain` is **only** available to extension plugins (`main.go` in extension repositories), never `build.go` or `script.module` helpers.

## Project Structure

	myproject/
	├── vmake.json        <- container manifest (optional for local-only projects; required for external modules, script.module, exports, visibility)
	├── build.go          <- buildscript entry (package main)
	├── src/
	│   └── main.c
	├── lib/
	│   └── build.go      <- sub-package ("//lib")
	└── include/

## 5-Phase Script Lifecycle

| Phase | Hook / Context | Purpose |
|-------|----------------|---------|
| 1 | `Main(p *api.Package)` | Declare package metadata, `SetGit`/`AddVersion`/`AddPatches`, `AddRequires*` / `AddSourceRequires*` edges, and register lifecycle callbacks |
| 2 | `OnConfig(func(ctx *api.ConfigContext))` | Declare options, `KConfig` entry, `SetChipProfile`, `SetCompilerIndependent`, `SetHostPackage`, and unconditional or `ctx.When(...)`-gated `AddGlobal*`, `SetDefaultVisibilityHidden`, `RejectIf`, and `RequireUnit` rules |
| 3 | `OnConfigureDeps(func(ctx *api.DepConfigContext))` | Propagate derived option defaults top-down (`ctx.SetDefault`, `ctx.RequireUnit`) after dependency condition filtering |
| 4 | `OnBuild(func(ctx *api.BuildContext))` | Purely declare targets, `WriteBuildFile`/`GenerateFile`, `GenerateConfigDefines`/`GenerateConfigHeader`, `ImportExternalBuildPlan`, and `AddInstalls` (`BuildContext` freezes on return) |
| 5 | `SetBuildFunc(func(act *api.ActionContext) error)` / `OnClean(func(ctx *api.CleanContext))` | Execute external commands, Make/CMake helpers, `EnsureConfig`, and custom cleanup with resolved `BuildDir()` and absolute toolchain paths |

Scripts run with controlled standard-library bindings in fixed CWD `RecipeDir()` across all package origins (`local`, `native`, and `registry`), restoring cwd on return or panic: `os.Exit`, `syscall`, `flag`, `testing`, `log` Fatal methods, `os.Chdir`, and `os.File.Chdir` raise a script error; use callback errors and `act.Run`/`act.Cmd`. During read-only queries (`inspect`, `deps graph|check`, `check-symbols`), `api.CopyFile`/`CopyDir*`, execution methods on `ActionContext`/`CleanContext`/`Cmd`, and running file generators fail with `read-only inspection` (`WriteBuildFile`/`GenerateFile` declaration in `OnBuild` stays allowed). `--script-timeout <duration>` bounds each interpreted callback (including `SetSeed`/`OnRenderText` KConfig hooks and plugin Cobra hooks; `0` disables it). SIGINT/SIGTERM cancels child process groups and finalizes uncooperative build/test callbacks as `cancelled`; timeouts finalize as `failed` with `VMAKE_E_SCRIPT_TIMEOUT`. See [gotchas.md](gotchas.md).

## Option Reads & Declarative Conditions

`DepConfigContext`, `BuildContext`, `ActionContext`, and `CleanContext` expose four read-only option value accessors — `Bool(name)`, `String(name)`, `Int(name)`, and `Matches(condition)` — for imperative Go `if`/`switch` logic (`ConfigContext` is pure declaration and has no value readers). `DepConfigContext`, `BuildContext`, and `ActionContext` evaluate own/visible global options and same-unit cross-package `"<pkg>:<opt>"` predicates for any visible package in the dependency graph (including live non-explicit `DepConfigContext.SetDefault` writes in `OnConfigureDeps`). `CleanContext` (`Bool`/`String`/`Int`/`Matches`), `ConfigContext.When` / `RejectIf`, and `Option.SetShowIf` accept this package's declared options plus built-in and other packages' visible `GlobalOption`s (rejecting `<pkg>:<opt>`), while `Package.AddRequiresIf`, `Package.AddRequiresBy`, and `Package.AddSourceRequiresIf` require options declared in this package's own `OnConfig` (source-only `AddSourceRequiresIf` packages also see visible globals). Declarative `api.Condition` values are constructed with `api.Enabled`, `api.Eq`, `api.Ne`, `api.In`, `api.NotIn` and composed with `api.All`, `api.Any`, `api.Not`.

All fluent setters return the receiver for chaining. All variadic string-list methods take `...string` — spread slices normally (`flags...`). Package IDs use `/` (`//lib`, `official/zlib`), target references use `:` (`//lib:utils`, `@boot://app:elf`).

---

## Package (`*api.Package`)

Passed to `func Main(p *api.Package)`.

### Lifecycle Registration

| Method | Callback Signature |
|--------|--------------------|
| `OnConfig(fn api.ConfigFunc) *Package` | `func(ctx *api.ConfigContext)` |
| `OnConfigureDeps(fn api.ConfigureDepsFunc) *Package` | `func(ctx *api.DepConfigContext)` |
| `OnBuild(fn api.BuildFunc) *Package` | `func(ctx *api.BuildContext)` |
| `OnClean(fn api.CleanFunc) *Package` | `func(ctx *api.CleanContext)` |

### Metadata, Upstream Git Source & Dependencies

| Method | Signature | Description |
|--------|-----------|-------------|
| `SetGit` | `(urls ...string) *Package` | Upstream Git repository URLs (tried in order); used by registry packages and local/native packages wrapping an independent Git source |
| `SetHomepage` | `(url string) *Package` | Project homepage |
| `SetDescription` | `(desc string) *Package` | Package description |
| `SetLicense` | `(license string) *Package` | License identifier |
| `AddVersion` | `(version, ref string) *Package` | Map semver version to Git tag/branch/commit ref |
| `SetSubmodules` | `(v bool) *Package` | Initialize Git submodules when materializing `SetGit` or a remote `native` container |
| `AddPatches` | `(paths ...string) *Package` | Append Git patch files relative to `RecipeDir()` (applied in order via `git apply --3way` to managed `SetGit`/remote trees) |
| `Patches` | `() []string` | Cloned slice of declared patch paths |
| `AddRequires` | `(deps ...string) *Package` | Unconditional package dependencies (pure canonical package IDs only; version constraints live in `vmake.json` `modules`/`sources`) |
| `AddRequiresIf` | `(condition Condition, deps ...string) *Package` | Conditional package dependencies (options declared in this package's own `OnConfig` only) |
| `AddRequiresBy` | `(option string, cases ...RequireCase) *Package` | String/choice dispatch over `api.Case`, `api.Cases`, `api.Default` (option declared in own `OnConfig`) |
| `AddSourceRequires` | `(deps ...string) *Package` | Materialize `SetGit`/linked upstream source trees for `ctx.DepSourceDir` / `ctx.LookupDepSourceDir` without activating those packages or their transitive dependencies in the build/target graph |
| `AddSourceRequiresIf` | `(condition Condition, deps ...string) *Package` | Conditional form of `AddSourceRequires` (options declared in own `OnConfig`, plus visible globals on source-only packages) |
| `RecipeDir` | `() string` | Directory containing `build.go` (package directory for local/native; wrapper directory under `$VMAKE_HOME/repos/...` for registry) |
| `RecipePath` | `(elem ...string) string` | Join path elements under `RecipeDir()` |
| `ScriptModuleDir` | `(modulePath string) string` | Absolute root directory of a mounted `script.module` |
| `ScriptModulePackage` | `(modulePath, relPkg string) string` | Canonical package ID for `relPkg` inside a mounted `script.module`'s container (`"//<rel>"` locally or `"<container>/<rel>"` externally) |

---

## ConfigContext (`*api.ConfigContext`)

Pure declaration context in `OnConfig` (no option value readers).

| Method | Signature | Description |
|--------|-----------|-------------|
| `Option` | `(name string) *Option` | Declare or retrieve a package option (top-level `OnConfig` only; disallowed inside `When`) |
| `LookupOption` | `(name string) (*Option, bool)` | Look up an option already declared on this `ConfigContext` |
| `GlobalOption` | `(name string) *Option` | Declare or retrieve a global option (top-level `OnConfig` only; sets `IsGlobal() == true`, leaves `Group() == ""`) |
| `ToolchainOption` | `() *Option` | Declare/retrieve a package-local `toolchain` `OptionChoice` (`IsGlobal() == false`, default `"host"`, values `Toolchains()`; top-level `OnConfig` only) |
| `Toolchains` | `() []string` | Registered toolchain names |
| `KConfig` | `(name string) *KConfigEntry` | Declare the package's KConfig entry (top-level `OnConfig` only; at most one per package) |
| `SetChipProfile` | `(profile ChipProfile) *ConfigContext` | Declare the package's `api.ChipProfile` (top-level `OnConfig` only; mutually exclusive with `SetHostPackage`) |
| `SetCompilerIndependent` | `(v bool) *ConfigContext` | Declare that the entire package uses no C/C++ toolchain (top-level `OnConfig` only) |
| `SetHostPackage` | `(v bool) *ConfigContext` | Declare a host-tool package isolated from target globals, axes, and `GlobalOption` (top-level `OnConfig` only) |
| `When` | `(c Condition, fn func(ctx *ConfigContext)) *ConfigContext` | Gate nested `AddGlobal*`, `SetDefaultVisibilityHidden`, `RejectIf`, and `RequireUnit` declarations under `c` |
| `AddGlobalCFlags` | `(flags ...string) *ConfigContext` | Buffer global C flags (applied only if this package survives `FilterDeps`) |
| `AddGlobalCxxFlags` | `(flags ...string) *ConfigContext` | Buffer global C++ flags |
| `AddGlobalDefines` | `(defines ...string) *ConfigContext` | Buffer `-D` defines into both global C and C++ flags |
| `AddGlobalLdFlags` | `(flags ...string) *ConfigContext` | Buffer global linker flags |
| `AddGlobalLinks` | `(links ...string) *ConfigContext` | Buffer global `-l` link libraries |
| `SetDefaultVisibilityHidden` | `() *ConfigContext` | Enable `-fvisibility=hidden` (and C++ `-fvisibility-inlines-hidden`) for this package |
| `RejectIf` | `(c Condition, reason string) *ConfigContext` | Reject invalid option combinations on active packages before `OnBuild` (composes with enclosing `When`) |
| `RequireUnit` | `(units ...string) *ConfigContext` | Activate named sibling build units when this package (and any enclosing `When`) is active in a multi-unit build |
| `PackageName` | `() string` | Canonical package name |
| `RecipeDir` / `RecipePath` | `() string` / `(elem ...string) string` | Directory containing `build.go` and path join helper |
| `ScriptModuleDir` / `ScriptModulePackage` | `(modulePath string) string` / `(modulePath, relPkg string) string` | Mounted script module root directory and canonical package ID |

---

## Option (`*api.Option`)

All setters return `*Option` for chaining. `SetDefault`, `SetValues`, and `SetRange` auto-infer `OptionType` when `SetType` was not explicitly called.

| Method | Signature | Description |
|--------|-----------|-------------|
| `SetType` | `(t OptionType) *Option` | `OptionBool`, `OptionString`, `OptionInt`, or `OptionChoice` |
| `SetDefault` | `(v any) *Option` | Default value (`bool` → `OptionBool`, `string` → `OptionString`, `int` → `OptionInt`) |
| `SetDescription` | `(desc string) *Option` | Human-readable description |
| `SetValues` | `(vals ...string) *Option` | Allowed values (auto-infers `OptionChoice`) |
| `SetRange` | `(min, max int) *Option` | Inclusive integer bounds `[min, max]` (auto-infers `OptionInt`) |
| `SetShowIf` | `(c Condition) *Option` | Conditional TUI visibility predicate (exported as `showIf` in `vmake inspect`) |
| `SetGroup` | `(group string) *Option` | UI display group (`""` by default, including on `GlobalOption`; `"Global"` is reserved and rejected) |
| `SetMacroName` | `(name string) *Option` | Override emitted `CONFIG_<NAME>` macro name (fixed C identifier or single-`%s`/`%v` identifier template) |
| `SetExportDefine` | `(export bool) *Option` | Enable/disable automatic global `-DCONFIG_<NAME>` export on a `GlobalOption` (default `true`; `false` also hides the `GlobalOption` from remote packages that did not redeclare it and from `<pkg>:<opt>` global fallback; built-in globals do not auto-export unless `SetMacroName` is set) |
| `SetInternal` | `(internal bool) *Option` | Restrict option to its owning container (`GlobalOption` cannot be internal) |
| `SetAdvanced` | `(advanced bool) *Option` | Collapse unmodified default-valued option in TUI by default (`a` toggles); always overridable via CLI/configs |

Getters: `Name() string`, `Type() OptionType`, `Default() any`, `Description() string`, `Values() []string`, `Range() (int, int, bool)`, `ShowIf() (Condition, bool)`, `Group() string`, `MacroName() string`, `ExportDefine() bool`, `IsGlobal() bool`, `IsInternal() bool`, `IsAdvanced() bool`.

---

## DepConfigContext (`*api.DepConfigContext`)

Passed to `OnConfigureDeps` in topological parent-before-dependency order after `FilterDeps`.

| Method | Signature | Description |
|--------|-----------|-------------|
| `Bool` / `String` / `Int` / `Matches` | `(name string) ...` / `(c Condition) bool` | Strict read-only option accessors (accepts own `<option>` and same-unit `<pkg>:<option>`) |
| `RequireUnit` | `(units ...string) *DepConfigContext` | Activate named sibling build units dynamically before deriving cross-unit defaults |
| `HasOption` | `(depPkg, option string) bool` | Report whether active reachable (direct or transitive) `depPkg` — or `"@<unit>:<pkg>"` after `ConfigContext`/`DepConfigContext` `RequireUnit` — declares a visible non-global package `option` |
| `IsExplicit` | `(depPkg, option string) bool` | Report whether `option` on `depPkg` was explicitly set in config JSON or CLI `-s` |
| `SetDefault` | `(depPkg, option string, val any) *DepConfigContext` | Derive default value on `depPkg` when not explicitly overridden; immediately visible to subsequent `ctx.Bool("<depPkg>:<option>")` / `String` / `Int` / `Matches` reads in `OnConfigureDeps` |
| `PackageName` | `() string` | Canonical package name |
| `RecipeDir` / `RecipePath` | `() string` / `(elem ...string) string` | Directory containing `build.go` and path join helper |
| `SourceDir` / `SourcePath` | `() string` / `(elem ...string) string` | Upstream/package source tree (when materialized/linked, else `RecipeDir()`) and path join helper |
| `TargetOS` / `TargetTriple` | `() string` | Resolved target OS and target triple (no `ToolchainName()` in `OnConfigureDeps`) |
| `ScriptModuleDir` / `ScriptModulePackage` | `(modulePath string) string` / `(modulePath, relPkg string) string` | Mounted script module directory and canonical package ID |

---

## BuildContext (`*api.BuildContext`)

Pure declaration context in `OnBuild`; **frozen when `OnBuild` returns** (mutating `BuildContext` or any `*Target` after `OnBuild` returns raises a script error).

| Method | Signature | Description |
|--------|-----------|-------------|
| `Target` | `(name string) *Target` | Create or retrieve a target in this package |
| `SetDefaultFlags` | `(cflags, cxxflags, ldflags []string) *BuildContext` | Replace default private compile/link flags copied into targets created afterwards |
| `Bool` / `String` / `Int` / `Matches` | `(name string) ...` / `(c Condition) bool` | Strict read-only option accessors (accepts own `<option>` and same-unit `<pkg>:<option>`) |
| `OptionSource` | `(name string) string` | Configuration provenance label for `option` or `pkg:option` |
| `GenerateConfigDefines` | `(importPkgs ...string) *BuildContext` | Emit `-DCONFIG_*` defines across all targets in this package (optionally merging options from canonical `importPkgs` first) |
| `GenerateConfigHeader` | `(importPkgs ...string) *BuildContext` | Emit `BuildDir()/generated/autoconf.h` and add `BuildDir()/generated` to package target includes (optionally merging `importPkgs`) |
| `KConfigResult` | `(name string) (*KConfigResult, bool)` | Resolved values, symbol types, `.config` text, `autoconf.h` text, and warnings for a built-in `SetRoot` KConfig entry |
| `BuildPath` | `(elem ...string) string` | Path under the package build directory (returns symbolic `$builddir/...` when layout is not yet bound during unmaterialized inspection) |
| `WriteBuildFile` | `(relPath string, content any) string` | Declaratively register a `string`/`[]byte` file under `BuildDir()` (written if changed during build execution) and return `BuildPath(relPath)` |
| `GenerateFile` | `(relPath string, fn func() ([]byte, error)) string` | Declaratively register a single-file generator callback under `BuildDir()` and return `BuildPath(relPath)` |
| `ImportExternalBuildPlan` | `(path string) *BuildContext` | Import a schemaVersion 1 external build plan JSON as targets and signed incremental actions |
| `AddInstalls` | `(src, dest string) *BuildContext` | Stage file/directory from `src` (`RecipeDir()`-relative, `SourcePath`, `BuildPath`, or absolute) to prefix-relative `/` path `dest` (`""` or `"."` selects prefix root) |
| `SetInstallFilter` | `(filter func(path string, isTargetOutput bool) bool) *BuildContext` | Filter staged install files for this package |
| `TargetMeta` | `(ref, key string) (any, bool)` | Read structured metadata (`string`/`bool`/`int`) set via `Target.SetMeta` on a same-package, directly required, or cross-unit (`@<unit>:<pkg>:<target>`) target |
| `DepSourceDir` | `(depRef string) string` | Upstream `SourceDir()` of a directly required (`AddRequires` or `AddSourceRequires`) visible package (fatal if unresolved) |
| `LookupDepSourceDir` | `(depRef string) (string, bool)` | Non-fatal sibling of `DepSourceDir` returning `(dir, true)` when `depRef` is an active direct package or source dependency with a resolved `SourceDir()`, else `("", false)` |
| `SetStagingDir` | `(dir string) *BuildContext` | Override the package's external-build staging prefix (`BuildDir()`-relative or absolute; default is remote package install dir or local `BuildDir()/staging`), consumed by `CMakeInstall` and `AddProvidedLibs` |
| `StagingDir` / `StagingPath` | `() string` / `(elem ...string) string` | Resolved per-package external-build staging prefix (`include/` and `lib/` for CMake `--install`, Make/Configure `--prefix=`, etc.) and path join helper |
| `SetCMakeBuildDir` / `SetCMakeBuildType` | `(dir/config string) *BuildContext` | Declaratively configure CMake `-B` build tree (`BuildDir()`-relative or absolute) and `CMAKE_BUILD_TYPE` |
| `CMakeBuildDir` | `() string` | Resolved CMake `-B` build directory (`BuildDir()/cmake` default) |
| `GlobalCFlags` / `GlobalCxxFlags` / `GlobalLdFlags` / `GlobalLinks` | `() []string` | Effective global flag and link slices |
| `ToolchainName` / `TargetOS` / `TargetTriple` | `() string` | Selected toolchain name (`""` when compiler-independent or unbound), target OS, and target triple |
| `PackageName` / `ProjectRoot` | `() string` | Canonical package name and project root directory |
| `RecipeDir` / `RecipePath` | `() string` / `(elem ...string) string` | Directory containing `build.go` and path join helper |
| `SourceDir` / `SourcePath` | `() string` / `(elem ...string) string` | Upstream/package source tree (`SetGit`/registry checkout or link path, else `RecipeDir()`) and path join helper |
| `ScriptModuleDir` / `ScriptModulePackage` | `(modulePath string) string` / `(modulePath, relPkg string) string` | Mounted script module directory and canonical package ID |
| `Warn` | `(format string, args ...any) *BuildContext` | Record a package build declaration warning |

---

## ActionContext (`*api.ActionContext`) & Cmd (`*api.Cmd`)

Passed to `Target.SetBuildFunc(func(act *api.ActionContext) error)` when executing `TargetVoid` targets.

Void-return execution helpers (`Run`, `Make`, `CMakeConfigure`, `CMakeBuild`, `CMakeInstall`, `Cmd.Run`) fail fast with a script error on non-zero exit — call them as statements, never `return act.Make(...)`. Use `act.Cmd(name, args...).TryRun()` or `.TryOutput()` when recoverable error handling is needed.

| Method | Signature | Description |
|--------|-----------|-------------|
| `BuildDir` / `BuildPath` | `() string` / `(elem ...string) string` | Concrete resolved package build directory and path join helper |
| `StagingDir` / `StagingPath` | `() string` / `(elem ...string) string` | Per-package external-build staging prefix (remote package install dir or local `BuildDir()/staging`, unless overridden via `SetStagingDir`) and path join helper |
| `RecipeDir` / `RecipePath` | `() string` / `(elem ...string) string` | Directory containing `build.go` and path join helper |
| `SourceDir` / `SourcePath` | `() string` / `(elem ...string) string` | Upstream/package source tree and path join helper |
| `ProjectRoot` / `PackageName` | `() string` | Project root directory and canonical package name |
| `Bool` / `String` / `Int` / `Matches` | `(name string) ...` / `(c Condition) bool` | Strict read-only option accessors (accepts own `<option>` and same-unit `<pkg>:<option>`) |
| `OptionSource` | `(name string) string` | Configuration provenance label for `option` or `pkg:option` |
| `KConfigResult` | `(name string) (*KConfigResult, bool)` | Resolved KConfig values, symbol types, `.config`, `autoconf.h`, and warnings |
| `ToolchainName` / `TargetOS` / `TargetTriple` | `() string` | Selected toolchain name, target OS, and target triple |
| `CC` / `CXX` / `AR` / `ObjCopy` / `ObjDump` / `NM` / `Size` | `() string` | Resolved **absolute** executable paths for configured toolchain tools |
| `ToolPrefix` | `() string` | Toolchain prefix including trailing `-` (prepends `<InstallPath>/bin/` when `InstallPath` is set; append `"gcc"`, never `"-gcc"`) |
| `DefaultCFlags` / `DefaultCxxFlags` / `DefaultLdFlags` | `() []string` | Built-in `host` default flag slices (empty on non-host toolchains) |
| `GlobalCFlags` / `GlobalCxxFlags` / `GlobalLdFlags` / `GlobalLinks` | `() []string` | Effective global flag and link slices |
| `MergedCFlags` / `MergedCxxFlags` / `MergedLdFlags` | `(extra ...string) string` | Space-joined, quoted merged visibility + global + `extra` flags |
| `Env` | `() map[string]string` | Toolchain environment map with resolved absolute tool paths, `CROSS_COMPILE`, merged `CFLAGS`/`CXXFLAGS`/`LDFLAGS`, and toolchain-prepended `PATH` |
| `Run` | `(name string, args ...string)` | Execute command in `BuildDir()` with toolchain-prepended `PATH` (resolves configured toolchain tool names; void, script error on failure; does not auto-inject `Env()`) |
| `Cmd` | `(name string, args ...string) *Cmd` | Fluent command builder defaulting to `BuildDir()` and toolchain-prepended `PATH` (call `.Env(act.Env())` to inject full `Env()`) |
| `Make` | `(args ...string)` | Run `make` in `BuildDir()` with `Env()` and session `-j` jobs budget (void; script error on failure) |
| `EnsureConfig` | `(srcDir string) bool` | Materialize/update KConfig `.config` via `make <preset>` (returns `false` when profile has saved `kconfig` text; runs `make <preset>` once per build when a preset is configured, skipping an existing non-empty `.config` only on unconfigured default-preset fallback) |
| `CMakeConfigure` / `CMakeBuild` / `CMakeInstall` | `(args ...string)` | Managed CMake configure (fingerprinted in `<CMakeBuildDir>/.vmake_configure.json`), parallel build, and install (into `StagingDir()`) stages (void) |
| `CMakeBuildDir` | `() string` | Resolved CMake `-B` build directory (`BuildDir()/cmake` default) |
| `CMakeGlobalFlagsArgs` | `() []string` | Visibility + global flag arguments for manual CMake calls (`CMakeConfigure` includes them automatically) |
| `ScriptModuleDir` / `ScriptModulePackage` | `(modulePath string) string` / `(modulePath, relPkg string) string` | Mounted script module directory and canonical package ID |

`Cmd` methods:
- `Dir(dir string) *Cmd` — override working directory
- `Env(extra map[string]string) *Cmd` — merge/override environment variables
- `Run()` — execute command (void; script error on failure)
- `TryRun() error` — execute command and return any error
- `Output() string` — execute command and return stdout (script error on failure)
- `TryOutput() (string, error)` — execute command and return stdout and any error

```go
ctx.SetCMakeBuildType("MinSizeRel")
ctx.Target("lib").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error {
	cflags := act.MergedCFlags("-fno-builtin")
	act.CMakeConfigure(
		"-DBUILD_SHARED_LIBS=OFF",
		"-DCMAKE_C_FLAGS="+cflags,
		"-DCMAKE_ASM_FLAGS="+cflags,
	)
	act.CMakeBuild()
	act.CMakeInstall()
	return nil
})
```

---

## CleanContext (`*api.CleanContext`)

Passed to `OnClean` during `vmake clean` before VMake removes `BuildDir()`.

| Method | Signature | Description |
|--------|-----------|-------------|
| `BuildDir` / `BuildPath` | `() string` / `(elem ...string) string` | Package build directory and path join helper |
| `RecipeDir` / `RecipePath` | `() string` / `(elem ...string) string` | Directory containing `build.go` and path join helper |
| `SourceDir` / `SourcePath` | `() string` / `(elem ...string) string` | Upstream/package source tree and path join helper |
| `ToolchainName` / `TargetOS` / `TargetTriple` | `() string` | Selected toolchain name, target OS, and target triple |
| `PackageName` | `() string` | Canonical package name |
| `Bool` / `String` / `Int` / `Matches` | `(name string) ...` / `(c Condition) bool` | Strict read-only option accessors for own and visible global options (cross-package `<pkg>:<opt>` reads are rejected in `OnClean`) |
| `Run` | `(name string, args ...string)` | Execute command in `BuildDir()` (void; script error on failure) |
| `Cmd` | `(name string, args ...string) *Cmd` | Fluent command builder (`.Dir`, `.Env`, `.Run`, `.TryRun`, `.Output`, `.TryOutput`) |
| `Make` | `(args ...string)` | Run `make` in `BuildDir()` (void; script error on failure) |
| `ScriptModuleDir` / `ScriptModulePackage` | `(modulePath string) string` / `(modulePath, relPkg string) string` | Mounted script module directory and canonical package ID |

---

## Target (`*api.Target`)

All setters return `*Target` for chaining (`UseTargetOutput` and `UseOptionalTargetOutput` return the resolved/symbolic output path `string`). Bare relative declaration paths (`AddFiles`, `RemoveFiles`, `AddIncludes`, `AddPublicIncludes`, `AddPublicIncludeFiles`, `SetLinkerScript`, `SetVersionScript`, `SetPrebuilt`, `AddPostLinkDeps`, `AddInputs`) anchor to `RecipeDir()`; use `ctx.SourcePath(...)` for upstream `SetGit`/registry files, `ctx.StagingPath(...)` for external-build staged files, and `ctx.BuildPath(...)` for generated files. Relative output paths (`AddOutputs`, `AddNamedOutput`) anchor to `BuildDir()`.

### Setters & Output Wiring

| Method | Signature | Description |
|--------|-----------|-------------|
| `SetKind` | `(kind TargetKind) *Target` | `TargetBinary` (default), `TargetStatic`, `TargetShared`, `TargetObject`, or `TargetVoid` |
| `SetDefault` | `(isDefault bool) *Target` | Default `true`; `false` marks an on-demand target excluded from default roots and `<pkg>:*` / `UseRequires()`, built only when explicitly referenced |
| `SetTest` | `(v bool) *Target` | Mark as test target (excluded from normal `build`, install, and `<pkg>:*` / `UseRequires()`; built/run by `vmake test` or `vmake build --tests`) |
| `SetSkip` | `(reason string) *Target` | Declaratively skip a `SetTest(true)` `TargetBinary` or `TargetVoid` with non-empty `reason` (reported as `SKIP` by `vmake test` and `build/vmake-test.json`) |
| `SetTestSerial` | `(v bool) *Target` | Run this `SetTest(true)` `TargetBinary` serially after parallel tests |
| `SetTestTimeout` | `(seconds int) *Target` | Per-target test execution timeout in seconds (`0` = unlimited; `--test-timeout` overrides when non-zero) |
| `SetLinkable` | `(linkable bool) *Target` | Default `true`; `false` suppresses auto-linking on `TargetObject`/`TargetStatic` and link forwarding on grouping `TargetVoid` |
| `AddFiles` / `RemoveFiles` | `(files ...string) *Target` | Add source files/globs (`RecipeDir()`-relative or absolute); `RemoveFiles` excludes matching patterns from glob expansion |
| `AddIncludes` / `AddPublicIncludes` | `(dirs ...string) *Target` | Private `-I` dirs and public `-I` dirs propagated along `AddDeps` (`@`-prefixed filters rejected) |
| `AddPublicIncludeFiles` | `(dir string, patterns ...string) *Target` | Propagate `dir` as a public include and restrict both compile-time header boundary checks and `--install-type sdk` installed headers under `dir` to basename `path.Match` `patterns` (no `/` or `@` prefix) |
| `AddDefines` / `AddPublicDefines` | `(defines ...string) *Target` | Private `-D` defines and public `-D` defines propagated along `AddDeps` |
| `AddCFlags` / `AddPublicCFlags` | `(flags ...string) *Target` | Private and public C compiler flags |
| `AddCxxFlags` / `AddPublicCxxFlags` | `(flags ...string) *Target` | Private and public C++ compiler flags |
| `AddLdFlags` / `AddPublicLdFlags` | `(flags ...string) *Target` | Private and public linker flags |
| `AddLinks` / `AddPublicLinks` | `(libs ...string) *Target` | Private and public `-l` link libraries |
| `AddProvidedLibs` | `(libs ...string) *Target` | Libraries provided from `StagingDir()` by a wrapper target (e.g. `"ssl"`, `"crypto"`; automatic on remote packages, requires explicit `ctx.SetStagingDir(...)` on local `TargetVoid` wrappers) |
| `AddDeps` | `(targets ...string) *Target` | Public target dependencies (`"local"`, `"//pkg:target"`, `"//pkg:*"`, `"//pkg"`, `"official/zlib"`); propagates compile and link `Public*` |
| `AddPrivateDeps` | `(targets ...string) *Target` | Private target dependencies: Hop-1 `Public*` applies to this target, cutting off Hop-2+ compile `Public*` and header permissions while keeping link `PublicLdFlags`/`PublicLinks` and C++ linker detection |
| `AddObjectInputs` | `(targets ...string) *Target` | Absorb concrete `TargetObject` `.o` outputs into a `TargetObject` (`cc -r -nostdlib`) or `TargetStatic` (`ar`) without propagating compile `Public*` |
| `UseRequires` | `() *Target` | Wire all active required packages of this package (post-`FilterDeps`) as `<pkg>:*` public dependencies |
| `SetBuildFunc` | `(fn ActionFunc) *Target` | Custom build action `func(act *ActionContext) error` (executed for `TargetVoid` only; parent dirs of declared `Outputs` are auto-created) |
| `AddInputs` | `(files ...string) *Target` | Incremental `TargetVoid` inputs: relative paths/globs inside `RecipeDir()`, `ctx.BuildPath(...)` / `UseTargetOutput(...)` tokens, and paths/globs inside `RecipeDir()`, `SourceDir()`, or `DepSourceDir(...)`; combine with `AddOutputs` to enable incremental skip |
| `AddOutputs` | `(files ...string) *Target` | Unified declared outputs (relative paths anchor to `BuildDir()`), all returned by `Outputs()`: at build and `inspect` time, non-`{output}` paths on `TargetVoid` become primary outputs (`targets[].outputs`), while `{output}` template paths on `TargetVoid` and all `AddOutputs`/`AddNamedOutput` on compiled/linked targets become post-link outputs (`targets[].postLinkOutputs`); incremental `TargetVoid` accepts either |
| `AddNamedOutput` | `(name, path string) *Target` | Register a unique output name and append `path` to `AddOutputs` (`AddPostLinkBin`/`AddPostLinkHex` auto-register `"bin"`/`"hex"`) |
| `UseTargetOutput` | `(ref string, name ...string) string` | Wire `AddPrivateDeps` (or cross-unit `unitDep`) + `AddInputs` and return the resolved/symbolic output path for same-package, directly required cross-package, or `@<unit>:<pkg>:<target>` targets |
| `UseOptionalTargetOutput` | `(ref string, name ...string) string` | Like `UseTargetOutput`, returning `""` with no edge/input only when the requested named output is absent on a valid target |
| `SetMeta` | `(key string, value any) *Target` | Attach structured target metadata (`string`, `bool`, or `int`), readable via `ctx.TargetMeta` and `vmake inspect` `targets[].meta` |
| `AddActionInput` | `(key string, value any) *Target` | Include typed parameter (`string`, `bool`, ints, floats, `[]string`) in incremental action signatures and `--explain` (fatal on empty or duplicate key) |
| `SetPrebuilt` | `(path string) *Target` | Publish an existing pre-compiled artifact instead of compiling sources (fatal on double-set) |
| `SetInstall` | `(install bool) *Target` | Override default install policy (ordinary non-host C/C++ targets default `true`; `TargetVoid` and host targets default `false`; `SetInstall(true)` on `TargetVoid` installs declared `Outputs`) |
| `SetInstallDir` | `(dir string) *Target` | Prefix-relative `/` install subdirectory (`.` selects prefix root; `""` restores kind default) |
| `SetLinkerScript` | `(path string) *Target` | Pass `-T <path>` on `TargetBinary` (fatal on double-set) |
| `SetVersionScript` | `(path string) *Target` | Pass `-Wl,--version-script=<path>` on ELF `TargetShared`/`TargetBinary` (fatal on double-set) |
| `AddExcludeLibs` | `(libs ...string) *Target` | Pass `-Wl,--exclude-libs=` on ELF `TargetShared`/`TargetBinary` |
| `SetSymbolBinding` | `(mode string) *Target` | `"static"` (`-Bsymbolic`) or `"static-functions"` (`-Bsymbolic-functions`) on ELF `TargetShared`/`TargetBinary` |
| `SetSymbolPrefix` | `(prefix string) *Target` | Post-link `objcopy --prefix-symbols=<prefix>` (fatal on double-set) |
| `SetKeepGlobalSymbols` | `(path string) *Target` | Post-link `objcopy --keep-global-symbols=<path> {output}` and auto-register `path` in `AddPostLinkDeps` (fatal on double-set) |
| `AddPostLink` | `(tool string, args ...string) *Target` | Run toolchain `objcopy`/`size`/`objdump`/`nm`/`strip` post-link step (`{output}` placeholder supported) |
| `AddPostLinkHex` / `AddPostLinkBin` / `AddPostLinkSize` / `AddPostLinkStrip` | `() *Target` | Standard post-link `ihex` (`"hex"`), raw binary (`"bin"`), `size`, and `.stripped` helpers |
| `AddPostLinkDeps` | `(files ...string) *Target` | Extra input dependencies triggering relink + post-link rerun when changed |
| `AddBinHeader` | `(inputs ...string) *Target` | Convert binary files into `BuildDir()/generated/<stem>.h` C byte-array headers |

### Removers

All removers take `...string` (spread slices with `flags...`) and perform immediate exact-match removal from this target's own slices (except `RemoveFiles`, which defers glob-pattern exclusion to build time):
`RemoveCFlags`, `RemovePublicCFlags`, `RemoveCxxFlags`, `RemovePublicCxxFlags`, `RemoveLdFlags`, `RemovePublicLdFlags`, `RemoveDefines`, `RemovePublicDefines`, `RemoveIncludes`, `RemovePublicIncludes`, `RemoveLinks`, `RemovePublicLinks`, `RemoveProvidedLibs`, `RemoveDeps`, `RemovePrivateDeps`, `RemoveObjectInputs`, `RemoveInputs`, `RemoveOutputs`, `RemoveFiles`.

### Getters

`Name() string`, `Kind() TargetKind`, `IsDefault() bool`, `IsTest() bool`, `IsLinkable() bool`, `Files() []string`, `Includes() []string`, `PublicIncludes() []string`, `Defines() []string`, `PublicDefines() []string`, `Links() []string`, `PublicLinks() []string`, `ProvidedLibs() []string`, `Deps() []string`, `PrivateDeps() []string`, `ObjectInputs() []string`, `CFlags() []string`, `PublicCFlags() []string`, `CxxFlags() []string`, `PublicCxxFlags() []string`, `LdFlags() []string`, `PublicLdFlags() []string`, `Inputs() []string`, `Outputs() []string`, `NamedOutputs() map[string]string`, `Meta() map[string]any`, `InstallDir() string`, `Prebuilt() string`, `LinkerScript() string`, `VersionScript() string`, `ExcludeLibs() []string`, `SymbolBinding() string`, `SymbolPrefix() string`, `KeepGlobalSymbols() string`.

---

## KConfig (`*api.KConfigEntry`, `api.KConfigResult`, `api.RenderResult`, `api.Diagnostic`)

Created via `ctx.KConfig(name)` in top-level `OnConfig`. Supports two modes:
1. **Built-in parser (`SetRoot`)**: VMake evaluates the `Kconfig` tree directly, renders it in `vmake config`, and exposes `ctx.KConfigResult(name)` / `act.KConfigResult(name)` (`$(shell,...)` disabled unless `SetAllowShell(true)`; `source` files and symlinks confined to the resolved `SetRoot` directory).
2. **External menuconfig / defconfig presets**: `AddPreset` / `SetDefaultPreset` / `SetMenuconfigCmd`, materialized via `act.EnsureConfig(act.SourceDir())` inside `SetBuildFunc`.

| `KConfigEntry` Method | Signature | Description |
|-----------------------|-----------|-------------|
| `SetDescription` | `(desc string) *KConfigEntry` | Entry description |
| `SetSrcDir` | `(dir string) *KConfigEntry` | KConfig source directory (relative to package source root or absolute) |
| `SetRoot` | `(dir string) *KConfigEntry` | Enable built-in `pkg/kconfig` evaluation rooted at non-empty `<dir>/Kconfig` (relative to KConfig source directory, e.g. `"."`) |
| `SetConfigPath` | `(path string) *KConfigEntry` | Relative `.config` path inside the KConfig source directory (`SourceDir()` or `SetSrcDir`, default `".config"`; symlink escapes/loops rejected) |
| `SetBuildConfigPath` | `(path string) *KConfigEntry` | Place per-unit generated KConfig file at relative path inside `BuildDir()` |
| `SetPrefix` | `(prefix string) *KConfigEntry` | Symbol prefix in `.config` / `autoconf.h` (default `"CONFIG_"`) |
| `AddPreset` | `(name string) *KConfigEntry` | Register a defconfig preset target name |
| `SetDefaultPreset` | `(presetName string) *KConfigEntry` | Default preset name |
| `SetMenuconfigCmd` | `(program string, args ...string) *KConfigEntry` | Custom external menuconfig command and arguments |
| `SetKConfigPatches` | `(patches map[string]string) *KConfigEntry` | Key-line replacements applied after preset generation / `.config` restore |
| `SetSeed` | `(fn func() string) *KConfigEntry` | Initial `.config` seed text callback when the profile has no saved text |
| `SetEnv` | `(env map[string]string) *KConfigEntry` | Explicit environment variables for `$(VAR)` and `$(shell,...)` |
| `SetAllowShell` | `(allow bool) *KConfigEntry` | Explicitly allow `$(shell,...)` in built-in `SetRoot` evaluation (default `false`) |
| `SetShellTimeout` | `(timeout time.Duration) *KConfigEntry` | Per-shell command timeout (default `30s`) |
| `SetHiddenSymbols` | `(names ...string) *KConfigEntry` | Hide listed symbols in the TUI menu without changing evaluation |
| `SetForcedValues` | `(values map[string]string) *KConfigEntry` | Force symbol values after built-in evaluation |
| `OnRenderText` | `(fn func(values map[string]string, text string) RenderResult) *KConfigEntry` | Transform rendered `.config` text and attach optional `[]api.Diagnostic` warnings |

```text
type KConfigResult struct {
    Values   map[string]string
    Types    map[string]string
    Config   string
    Autoconf string
    Warnings []string
}
type Diagnostic struct { Message string }
type RenderResult struct { Text string; Diagnostics []Diagnostic }
```

---

## Exported Types, Constants & Functions (`pkg/api`)

### Callback & Error Types

```text
type ConfigFunc        func(ctx *ConfigContext)
type ConfigureDepsFunc func(ctx *DepConfigContext)
type BuildFunc         func(ctx *BuildContext)
type ActionFunc        func(act *ActionContext) error
type CleanFunc         func(ctx *CleanContext)
type CopyFilter        func(path string, isDir bool) bool

type BuildScriptError struct { Package, Op string; Err error }
func (e *BuildScriptError) Error() string
func (e *BuildScriptError) Unwrap() error

type ChipProfile struct {
    Name               string
    PreferredToolchain string
    TargetOS           string
    TargetTriple       string
}
```

### Target Kinds, Option Types & Built-in Option Names

```text
type TargetKind string
const (
    TargetBinary TargetKind = "binary"
    TargetStatic TargetKind = "static"
    TargetShared TargetKind = "shared"
    TargetObject TargetKind = "object"
    TargetVoid   TargetKind = "void"
)
func (k TargetKind) ExtFor(targetOS string) string
func (k TargetKind) PrefixFor(targetOS string) string
func (k TargetKind) InstallDir() string

type OptionType int
const (
    OptionBool   OptionType = 0
    OptionString OptionType = 1
    OptionInt    OptionType = 2
    OptionChoice OptionType = 3
)
func (t OptionType) String() string

const (
    OptimizationOptionName = "optimization"
    DebugInfoOptionName    = "debug_info"
    AssertionsOptionName   = "assertions"
    ToolchainOptionName    = "toolchain"
    TargetOSOptionName     = "target_os"
    TargetTripleOptionName = "target_triple"
    ChipOptionName          = "chip"
)
```

### Declarative Conditions, Dispatch & Utility Functions

| Function | Signature | Description |
|----------|-----------|-------------|
| `Enabled` | `(option string) Condition` | Equivalent to `Eq(option, true)` |
| `Eq` / `Ne` | `(option string, value any) Condition` | Option equality / inequality predicate |
| `In` / `NotIn` | `(option string, values ...any) Condition` | Option membership / non-membership predicate |
| `All` / `Any` | `(conds ...Condition) Condition` | Logical AND / OR composition |
| `Not` | `(cond Condition) Condition` | Logical negation |
| `Case` | `(value string, deps ...string) RequireCase` | Match branch for `AddRequiresBy` (empty `deps` suppresses `Default`) |
| `Cases` | `(mapping map[string]string) []RequireCase` | Deterministic sorted single-dep branches from a map for `AddRequiresBy` |
| `Default` | `(deps ...string) RequireCase` | Fallback branch for `AddRequiresBy` |
| `TargetFilename` | `(kind TargetKind, name, targetOS string) string` | Platform-specific primary artifact filename (`PrefixFor` + `name` + `ExtFor`) |
| `HostExeName` | `(name string) string` | Host executable filename (appends `.exe` on Windows hosts) |
| `CopyFile` | `(src, dest string) error` | Copy a single file (refuses self-copy; denied during read-only inspection) |
| `CopyDir` | `(src, dest string) error` | Recursively copy directory (skips `.git`; denied during read-only inspection) |
| `CopyDirWithFilter` | `(src, dest string, filter CopyFilter) error` | Copy directory entries accepted by `filter` (denied during read-only inspection) |
| `CopyDirIfExists` | `(src, dst string) error` | Copy directory when `src` exists; no-op when absent (denied during read-only inspection) |
| `MatchPatterns` | `(patterns []string, name string) bool` | Report whether slash-normalized `name` matches any `path.Match` pattern |
