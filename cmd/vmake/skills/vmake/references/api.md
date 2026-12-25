# VMake

Go-based C/C++ build system. Build instructions are written in Go (`build.go`) using a fluent API. Each `build.go` is interpreted at runtime by yaegi (Go interpreter) and executed through a multi-phase lifecycle.

## Project Structure

	myproject/
	├── build.go          <- buildscript entry (package main)
	├── src/
	│   └── main.c
	├── lib/
	│   └── build.go      <- sub-package
	└── include/

## Lifecycle

| Phase | Hook / Step | Purpose |
|-------|-------------|---------|
| 1 | Package discovery | Load every declared package dependency |
| 2 | `OnConfig` | Define build options, resolve values, run `OnApply` callbacks |
| 3 | `FilterDeps` | Evaluates declared conditions with resolved option values; BFS needed packages |
| 4 | `OnBuild` | Generate build targets |
| 5 | Compile & Link | Scheduler compiles sources and links targets |
| 6* | Install | Optional install (only with `--install` flag) |
| — | `OnInstall` | Install-phase hook: declare `AddInstalls` entries / install filter (runs before files are copied) |

`OnPackage` runs during buildscript extraction, right after `Main()` is called and before any lifecycle phases. Use it for package metadata (`SetDescription`, `SetLicense`, `SetHomepage`). `SetGit`/`AddVersion` inside `OnPackage` is for **registry repo** packages — native repo versions come from git tags automatically; local packages can also use `SetGit`/`AddVersion` for source download.

Scripts use controlled standard-library bindings: `os.Exit`, `syscall`, `flag`, `testing`, `log.Default()`/`log.New()` Fatal methods, and `os.File.Chdir` raise or report a script error; use callback errors and `ctx.Run`/`ctx.RunIn`. KConfig hooks execute in `RecipeDir()` and restore cwd after return or panic. `--script-timeout <duration>` bounds each interpreted callback, including KConfig hooks and plugin Cobra hooks (including child commands; `0` disables it). SIGINT/SIGTERM cancels commands and the process watchdog finalizes an uncooperative build/test callback as `cancelled`; timeouts finalize as `failed` with `VMAKE_E_SCRIPT_TIMEOUT`. External SIGKILL or a failed first report write can still leave a `running` record. See [gotchas.md](gotchas.md).

## Conditional API

`If` (if bool then values), `Select` (map option value), `When` (matches any of the supplied values, returns bool), `WhenNot` (inverse compare against `values`), `WhenAny` (alias for `When` with multiple values). Conditional package dependencies use `AddRequiresIf` and `AddRequiresBy` instead.

All setter methods return the receiver for chaining (exceptions: `SetDefaultFlags` returns nothing; `ConfigContext.AddGlobalCFlags`/`AddGlobalCxxFlags`/`AddGlobalDefines`/`AddGlobalLdFlags`/`AddGlobalLinks` return nothing; `ConfigAccessor.MergeGlobals`, `Requires.Add`/`AddInfos`/`Reset` also return nothing). Use `filepath.Join()` for filesystem paths. Package IDs use `/` (e.g., `official/zlib`), target IDs use `:` (e.g., `lib:utils`). `SetBuildFunc` callback receives `*Package`, returns `error`.

# API Reference

## Package

Import: `github.com/spock2300/vmake/pkg/api`

### Lifecycle Hooks

| Method | Callback Type |
|--------|---------------|
| `OnConfig(fn ConfigFunc)` | `func(ctx *ConfigContext)` |
| `OnConfigureDeps(fn ConfigureDepsFunc)` | `func(ctx *DepConfigContext)` — downward default option derivation (`ctx.RequireUnit(units...)`, `ctx.HasOption(depPkg, option)`, `ctx.IsExplicit(depPkg, option)`, `ctx.SetDefault(depPkg, option, val)`, `ctx.SourceDir()`; multi-unit supports `"@<unit>:<pkg>"` after `ctx.RequireUnit("<unit>")`) |
| `OnBuild(fn BuildFunc)` | `func(ctx *BuildContext)` |
| `OnInstall(fn InstallFunc)` | `func(ctx *InstallContext)` |
| `OnClean(fn CleanFunc)` | `func(ctx *CleanContext)` |
| `OnPackage(fn PackageFunc)` | `func(p *Package)` — single-slot: a second registration is a build error |

### Metadata (fluent, returns `*Package`)

| Method | Signature | Description |
|--------|-----------|-------------|
| `SetGit` | `(urls ...string)` | Git repository URLs (tried in order); registry packages and local packages wrapping remote source |
| `SetHomepage` | `(url string)` | Project homepage |
| `SetDescription` | `(desc string)` | Package description |
| `SetLicense` | `(license string)` | License identifier |
| `AddVersion` | `(version, ref string)` | Version to git ref mapping |
| `SetVersions` | `(versions map[string]string)` | Bulk version map |
| `SetSubmodules` | `(v bool)` | Enable git submodules |
| `SetRepo` | `(repo string)` | Repository name |
| `SetName` | `(name string)` | Package name |
| `AddPatches` | `(paths ...string)` | Git patches to apply |
| `SetPatches` | `(paths ...string)` | Set git patches |
| `SetScriptDir` | `(dir string)` | Build script directory |
| `ScriptModuleDir` | `(modulePath string) string` | Absolute root directory of a mounted script module (available in `Main` and all later phases, including declaration) |
| `ScriptModulePackage` | `(modulePath, relPkg string) string` | Canonical package ID for `relPkg` inside a mounted script module's container (`"//<rel>"` locally or `"<container>/<rel>"` externally) |

### Targets & Dependencies

| Method | Signature | Description |
|--------|-----------|-------------|
| `AddRequires` | `(deps ...any) *Package` | Declare unconditional package dependencies (`string`, `[]string`) directly in `Main(p)` or `OnPackage` |
| `AddRequiresIf` | `(condition Condition, deps ...any) *Package` | Declare a conditional dependency |
| `AddRequiresBy` | `(option string, cases ...RequireCase) *Package` | Dispatch by string or choice |
| `AddSourceRequires` | `(deps ...any) *Package` | Materialize `SetGit`/linked upstream source trees for `ctx.DepSrcDir` without activating those packages or their transitive dependencies in the build/target graph (subject to `exports`/`internal/`/root visibility) |
| `AddSourceRequiresIf` | `(condition Condition, deps ...any) *Package` | Conditional form of `AddSourceRequires` |

### Build Helpers (methods on `ctx *api.BuildContext`)

The following helpers return **nothing** and raise a script error on failure; the execution boundary catches it and releases resources: `Run`, `RunIn`, `CMakeConfigure`, `CMakeBuild`, `CMakeInstall` (plus the `CleanContext` `Run`/`RunIn` wrappers). Real-error helpers: `RunEnv`, `Make`, `Configure`. Never `return` a void-return helper — call it as a statement. Capture `ctx` from `OnBuild` and call commands inside `SetBuildFunc`. `OnPackage` and `OnConfig` run before toolchain/directory binding, so toolchain getters (`CC`, `Env`, ...) and command helpers must not be used there. `BuildContext` also offers `Exec` for one-off commands; `CleanContext` has its own `Run`/`RunIn`/`RunEnv`/`Make` wrappers.

| Method | Signature | Description |
|--------|-----------|-------------|
| `Run` | `(name string, args ...string)` | Run command in BuildDir (script error on failure) |
| `RunIn` | `(dir, name string, args ...string)` | Run command in dir (script error on failure) |
| `RunEnv` | `(env map[string]string, name string, args ...string) error` | Run with extra env vars in BuildDir (**returns real error**) |
| `CMakeConfigure` | `(extraArgs ...string)` | Configure SourceDir into CMakeBuildDir with CMakeInstallDir, resolved tools, build type, target settings, package visibility, and global flags |
| `CMakeGlobalFlagsArgs` | `() []string` | Package visibility and global flag arguments for special manual CMake calls; CMakeConfigure already includes them |
| `MergedCFlags` | `(extra ...string) string` | Merge package visibility defaults + global C flags + extra, space-joined with shell/CRT quoting for spaced or special arguments |
| `MergedCxxFlags` | `(extra ...string) string` | Merge package visibility defaults + global C++ flags + extra, space-joined with shell/CRT quoting for spaced or special arguments |
| `MergedLdFlags` | `(extra ...string) string` | Merge global linker flags + extra, space-joined with shell/CRT quoting for spaced or special arguments |
| `CMakeBuild` | `(args ...string)` | Build CMakeBuildDir with the default configuration and session jobs budget |
| `CMakeInstall` | `(args ...string)` | Install CMakeBuildDir using the same default configuration; accepts --component and other install options |
| `Configure` | `(extraArgs ...string) error` | SourceDir/configure --prefix=... (+ --host when cross) |
| `Make` | `(args ...string) error` | make -C BuildDir with `ctx.Env()` and the session jobs budget (**returns real error**) |
| `BuildPath` | `(elem ...string) string` | Path inside `ctx.BuildDir()` (returns symbolic `$builddir/...` when `BuildDir()` is empty during unmaterialized inspection) |
| `WriteBuildFile` | `(relPath string, content any) string` | Declaratively register a `string`/`[]byte` file under `ctx.BuildDir()` during `OnBuild` (written if changed when the package builds) and return its `BuildPath` |
| `GenerateFile` | `(relPath string, fn func() ([]byte, error)) string` | Declaratively register a generated file callback under `ctx.BuildDir()` during `OnBuild` and return its `BuildPath` |
| `Generate` | `(fn func() error) *BuildContext` | Declaratively register a multi-file generator callback during `OnBuild` (runs before target resolution/compilation during `build`) |

`OnBuild` is declaration-only: `WriteBuildFile`/`GenerateFile`/`Generate` register generators that the scheduler runs during a real build, and direct calls to `Run`, `RunIn`, `RunEnv`, `Exec`, `Make`, `Configure`, `EnsureConfig` or CMake commands fail before execution. Even CMake-only builds need an explicit `TargetVoid` with `SetBuildFunc`. Deferred generator callbacks may invoke tools when executed. `inspect` and `check-symbols` execute `OnBuild` with the restricted read-only interpreter. Prefer `ctx.WriteBuildFile`/`ctx.GenerateFile`/`ctx.Generate` and `ctx.BuildPath` over raw `os.WriteFile` and `filepath.Rel(ctx.RecipeDir(), ctx.BuildDir())`; target/package path setters (`AddFiles`, `AddIncludes`, `AddPublicIncludes`, `SetLinkerScript`, `SetVersionScript`, `SetPrebuilt`, `AddPostLinkDeps`, `AddPostLinkOutputs`, the `src` of `AddInstalls`) accept paths relative to the package build source root (`RecipeDir()` for local/native, `SourceDir()` for registry), absolute paths, and `BuildPath` paths directly; a local/native `SetGit` checkout needs an absolute `ctx.SourceDir()` path.

```go
ctx.Target("zlib").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
    ctx.CMakeConfigure("-DBUILD_SHARED_LIBS=OFF")
    ctx.CMakeBuild()
    ctx.CMakeInstall()
    return nil
})
```

### CMake Integration

Prefer `CMakeConfigure`, `CMakeBuild`, and `CMakeInstall` for CMake projects. Keep
project options in build.go and let the helpers manage the tools, paths, target
system, configuration, and parallelism. Direct `cmake` calls are for special
operations the helpers cannot express.

- Defaults: `SourceDir()` for sources, `BuildDir()/cmake` for the build tree, remote
  `InstallDir()` or local `BuildDir()/staging` for installation. Use
  `CMakeBuildDir()` / `CMakeInstallDir()` when referring to artifacts. Directory
  setters do not change `PkgDirs`; void callbacks still run once per session.
- `SetCMakeBuildType("MinSizeRel")` changes the configuration used by all three
  stages. Otherwise the `optimization`/`debug_info` axes choose Debug,
  RelWithDebInfo, Release or MinSizeRel.
  Explicit `--config` on build or install overrides that invocation's configuration.
- Use setters for build directory, install prefix, and default build type. Raw
  directory overrides, `--prefix`, `-DCMAKE_INSTALL_PREFIX`, and
  `-DCMAKE_BUILD_TYPE` are rejected with a setter hint. Other project arguments
  are forwarded, including explicit generators and configure presets.
  `CMakeBuild` rejects `--preset` because a build preset's `binaryDir` overrides
  the managed build directory. Use `CMakeConfigure("--preset", "name")`, then
  elsewhere select build targets/configuration with `--target` / `--config`.
- Configured compilers/binutils resolve strictly to paths. ASM defaults to the
  resolved CC driver. CMake chooses its underlying linker; VMake's `Tools.LD`
  is not passed as `CMAKE_LINKER`. The target OS sets `CMAKE_SYSTEM_NAME`; bare
  metal uses Generic, static-library compiler checks, host program search and
  target-only library/include search. Set `CMAKE_SYSTEM_PROCESSOR`
  explicitly when needed.
- C/CXX flags start with the package's visibility defaults, then inherit the
  project's global flags. Executable/shared/module linker flags inherit global
  flags. Explicit cache arguments for a
  flags variable replace its automatic value. Use `MergedCFlags(extra...)` when
  that override should retain package defaults and global flags. ASM flags must
  be explicit. Make/Configure inherit the merged C/CXX/linker flags through `ctx.Env()`.
- Windows defaults to Ninja unless a generator or configure preset is explicit. Build
  uses the normalized VMake jobs budget (`-j0` means CPU count). If the caller
  passes `-j`/`--jobs`/`--parallel` or sets `CMAKE_BUILD_PARALLEL_LEVEL`, VMake
  forwards that value unchanged and does not add its own `-jN`; explicit values
  are not clamped to the budget. Make jobserver flags in
  `MAKEFLAGS`/`GNUMAKEFLAGS`/`MFLAGS` also suppress the automatic `-jN`.
  CMakeInstall stays serial unless parallelism is requested. Default make is
  resolved only when make is used.
- `CMakeConfigure` re-runs configure when its fingerprint changes or the recorded
  configure outputs are missing, so repeated builds reuse an intact configured
  tree. The fingerprint covers the generated and
  forwarded configure arguments, `CMAKE_*`/`PATH` environment, the resolved cmake
  executable contents, and the contents of every
  `CMakeLists.txt`/`CMakePresets.json`/`CMakeUserPresets.json`/`*.cmake`/`*.cmake.in`
  under `SourceDir()`; the scan skips `.git`, `.vmake_deps`, `CMakeFiles/`,
  `cmake_install.cmake`, and the invocation's build roots when they are nested
  inside `SourceDir()` (`BuildDir()`, `CMakeBuildDir()`, and the parent of `BuildDir()`).
  A cache hit also requires `CMakeCache.txt`, `CMakeFiles/`, and (when the
  generator is known) its top-level build file to still exist; it logs
  `cmake configure (cached): <CMakeBuildDir>` and skips configure; each successful
  configure writes `<CMakeBuildDir>/.vmake_configure.json`. A configure that
  fails never writes the stamp, and any fingerprint failure is treated as a
  miss, never a build error. Projects using `file(GLOB)` must add `CONFIGURE_DEPENDS` or list
  files explicitly, or new files will not re-trigger configure.

```go
ctx.SetCMakeBuildType("MinSizeRel")
cflags := ctx.MergedCFlags("-fno-builtin")
ctx.CMakeConfigure(
    "-DBUILD_SHARED_LIBS=OFF",
    "-DCMAKE_C_FLAGS="+cflags,
    "-DCMAKE_ASM_FLAGS="+cflags,
)
ctx.CMakeBuild()
ctx.CMakeInstall()
```

Migration: old CMake artifacts directly under `BuildDir()` now live under
`CMakeBuildDir()`. Replace manual directory/prefix/build-type arguments with
setters, remove redundant `CMakeGlobalFlagsArgs()` from helper calls, and replace
make-after-CMake with `CMakeBuild()` / `CMakeInstall()`. Clean the old build tree
before rebuilding. For local `SetPrebuilt` wrappers, keep CMake's archive in its
own build tree and publish the staged archive through the getter.

### Static Getters

| Method | Returns | Description |
|--------|---------|-------------|
| `RecipeDir()` | `string` | Directory containing `build.go` |
| `GetRequires()` | `*Requires` | Package requires |
| `GetSourceRequires()` | `*Requires` | Package source-only requires |
| `GitURLs()` | `[]string` | Git repository URLs |
| `Homepage()` | `string` | Project homepage |
| `Description()` | `string` | Package description |
| `License()` | `string` | License identifier |
| `Versions()` | `map[string]string` | Version to ref mapping |
| `GetVersions()` | `[]string` | Available version list (unsorted) |
| `GetRef` | `(version string) string` | Git ref for a version |
| `SelectVersion` | `(constraint string) (string, error)` | Best version match |
| `SelectVersionMulti` | `(constraints []string) (string, error)` | Best version matching multiple constraints |
| `Submodules()` | `bool` | Git submodules enabled |
| `GetPatches()` | `[]string` | Git patch paths |

Runtime paths, toolchain queries, generators, command helpers, KConfig and linker-script registration live on the execution contexts, not on `*Package` (ADR-0007). See [Context Types](#context-types).

`ctx.Prefix()` includes the separator: append `"gcc"`, never `"-gcc"`. Use `ctx.TargetTriple()` for an external argument that expects a target triple such as `arm-none-eabi`.

`ctx.Env()` resolves configured tools to **absolute executable paths**. For an installed toolchain, `ctx.Env()["CROSS_COMPILE"]` includes its `bin` directory and complete prefix, such as `/path/to/toolchain/bin/arm-none-eabi-`; do not append another hyphen. When the toolchain contributes directories (an installed toolchain or absolute compilers), `ctx.Env()["PATH"]` already has the toolchain's `bin` and compiler directories prepended; the built-in `host` leaves `PATH` to the inherited process environment. Do not export PATH or CC/CXX/AR/LD in the shell or in the script. `ctx.CC()`/`ctx.CXX()`/`ctx.AR()` return the configured names, which may be relative; use `ctx.Env()["CC"]`, `["CXX"]` and `["AR"]` when an external command needs the executable path. Prefer `ctx.CMakeConfigure()`, which passes resolved tools automatically.

---

## Target

All setters are fluent (return `*Target`).

### Setters

| Method | Signature | Description |
|--------|-----------|-------------|
| `SetKind` | `(kind TargetKind)` | Binary/Static/Shared/Object/Void |
| `SetDefault` | `(isDefault bool)` | Default `true`; `false` declares an **on-demand target**: excluded from default roots and from `pkg:*` / `UseRequires()`, built automatically only when explicitly referenced by an active target (`pkg:target`, bare name, or cross-unit `@unit:pkg:target`) |
| `SetTest` | `(v bool)` | Mark as test target (does NOT touch `isDefault`; skipped by normal `vmake build`, installation, and `pkg:*` / `UseRequires()`; `--tests` / `vmake test` include default test targets, while `SetTest(true).SetDefault(false)` stays excluded from top-level test runs; non-test explicit deps on test targets fail graph validation) |
| `SetSkip` | `(reason string)` | Declaratively skip a `SetTest(true)` `TargetBinary` (`reason` must be non-empty; `status: "skipped"` without compiling/linking; recorded as `notRun: true`, `skipReason: reason` in `vmake-test.json`; build error on non-test or non-binary targets, and active targets cannot depend on a skipped test target) |
| `SetTestSerial` | `(v bool)` | Run this `SetTest(true)` `TargetBinary` serially after parallel tests instead of concurrently under `-j` |
| `SetTestTimeout` | `(seconds int)` | Per-target default execution timeout in seconds for `SetTest(true)` `TargetBinary` (`0` means unlimited; `--test-timeout` overrides per-target timeouts when non-zero; timed-out tests exit 124 and fail) |
| `SetLinkable` | `(linkable bool)` | Default `true`; when `false` on `TargetObject`/`TargetStatic`, compiles/archives and orders via `AddDeps`/`AddPrivateDeps`, skips auto-linking its output into dependent binaries/libraries (still usable via `DepOutput` or `AddObjectInputs`); on a grouping `TargetVoid`, blocks link-artifact forwarding and C++ linker penetration while preserving ordering and `AddPublic*` propagation |
| `AddFiles` | `(files ...any)` | Source files (globs, strings, []string) |
| `RemoveFiles` | `(files ...any)` | Exclude files from AddFiles glob expansion (pattern matching) |
| `AddIncludes` | `(dirs ...any)` | Include directories |
| `AddPublicIncludes` | `(args ...any)` | Includes applied to this target and propagated to dependents along `AddDeps` (use `@"pattern"` as last arg to filter installed headers) |
| `AddDefines` | `(defines ...any)` | Preprocessor defines |
| `AddPublicDefines` | `(defines ...any)` | Preprocessor defines applied to this target and propagated to dependents along `AddDeps` |
| `AddLinks` | `(libs ...any)` | Libraries to link (`-l`) |
| `AddPublicLinks` | `(libs ...any)` | Link libraries (`-l`) applied to this target and propagated to dependents along `AddDeps` |
| `AddProvidedLibs` | `(libs ...any)` | Libraries this target provides to consumers (e.g. `"ssl"`, `"crypto"`; accepts slices via `flattenAny`). A void target without declared libs only auto-links the installed same-name static archive `lib<name>.a` |
| `AddDeps` | `(targets ...any)` | Public dependencies (`string`, `[]string` such as `ctx.If`/`ctx.Select`): same-package target (`"utils"`), cross-package (`"<pkg>:<target>"`), wildcard (`"<pkg>:*"`), or package path (`"//shell"`, `"official/zlib"`). Package/wildcard forms expand to default non-test targets (`IsDefault() && !IsTest()`) only. Propagates compile-time and link-time `Public*` attributes |
| `AddPrivateDeps` | `(targets ...any)` | Private dependencies (same ref grammar as `AddDeps`): Hop-1 `Public*` attributes and direct link inputs apply to the declaring target, but compile-time `PublicIncludes`/`PublicDefines`/`PublicCFlags`/`PublicCxxFlags` and header-boundary permissions stop at the declaring target (link-time `PublicLdFlags`/`PublicLinks` and C++ linker detection still propagate; public wins on diamonds) |
| `AddObjectInputs` | `(targets ...any)` | Declarative `.o` absorption on `TargetObject` and `TargetStatic` only: absorbs concrete `TargetObject` outputs (including `SetLinkable(false)`, `SetDefault(false)`, `SetPrebuilt`; 0 own source files allowed; cross-package requires direct `AddRequires`, `internal/` visibility, and `from.Host == to.Host`). Propagates ordering, `.o` merging (`cc -r -nostdlib`) / archiving (`ar`), C++ linker detection, and `PublicLdFlags`/`PublicLinks`; blocks compile-time `Public*` and headers |
| `UseRequires` | `()` | Wire all active required packages of this package (post-`FilterDeps`) as `<pkg>:*` (default non-test targets only) public dependencies on this target |
| `AddCFlags` | `(flags ...any)` | C compiler flags |
| `AddPublicCFlags` | `(flags ...any)` | C compiler flags applied to this target and propagated to dependents along `AddDeps` |
| `AddCxxFlags` | `(flags ...any)` | C++ compiler flags |
| `AddPublicCxxFlags` | `(flags ...any)` | C++ compiler flags applied to this target and propagated to dependents along `AddDeps` |
| `AddLdFlags` | `(flags ...any)` | Linker flags |
| `AddPublicLdFlags` | `(flags ...any)` | Linker flags applied to this target and propagated to dependents along `AddDeps` |
| `SetBuildFunc` | `(fn func(p *Package) error)` | Custom build logic; executed only for `TargetVoid` (ignored for other kinds); scheduler auto-creates parent directories for declared `Outputs` before invocation |
| `AddInputs` | `(paths ...any)` | Incremental inputs for `TargetVoid`: supports relative globs confined to the package build source root (`RecipeDir()` for local/native, `SourceDir()` for registry; e.g. `"**/*.go"`; rejects `..` escapes and empty matches) and wildcard-free literal absolute paths (e.g. from `ScriptModuleDir` or `TargetOutput`). Both `AddInputs` and `AddOutputs` are required for incremental skip; skip decision covers signature, `ScriptDigest`, `ActionInputs`, input hashes, and output stats |
| `AddOutputs` | `(paths ...any)` | Literal output files for opt-in incremental `TargetVoid` (no glob expansion) |
| `AddNamedOutput` | `(name, path string)` | Register a unique nonempty name and append `path` to `Outputs`. `RemoveOutputs` removes all matching ordinary names by exact path and preserves separate post-link names. Finish all `OnBuild` callbacks with successful bindings still pointing to the same files. |
| `AddNamedPostLinkOutput` | `(name, path string)` | Register a named post-link output and append `path` to `PostLinkOutputs` (`AddPostLinkBin`/`AddPostLinkHex` auto-register `"bin"`/`"hex"`) |
| `UseTargetOutput` | `(ref string, name ...string) string` | One-step `AddPrivateDeps` (or cross-unit `unitDep`) + `AddInputs` + `TargetOutput` for same-package, directly required cross-package, or cross-unit (`@<unit>:<pkg>:<target>`) targets (returns a symbolic `$target_output(...)` reference while the output path is not yet resolvable) |
| `UseOptionalTargetOutput` | `(ref string, name ...string) string` | Like `UseTargetOutput`, but returns `""` without adding a dependency or input only when the requested named output is absent on an eligible target (an unnamed request for a zero-output `TargetVoid` fails); unknown units/packages/targets, visibility, host direction, and cycle errors still fail |
| `SetMeta` | `(key string, value any)` | Attach declarative target metadata (`string`, `bool`, or `int`; empty key or unsupported type is a build error); exposed in `vmake inspect` as `targets[].meta` and queried via `ctx.TargetMeta*` |
| `AddActionInput` | `(key string, value any)` | Record a typed parameter (`string`, `bool`, ints, floats, `[]string`) in the incremental action signature and `--explain` diagnostics |
| `SetPrebuilt` | `(path string)` | Pre-compiled artifact — skip compilation; output is a copy on Windows hosts or when post-link steps exist, otherwise a symlink to the source (fatal on double-set; ignored for `TargetVoid`) |
| `SetInstallDir` | `(dir string)` | Prefix-relative subdirectory. `.` selects the prefix root; `""` restores `bin`/`lib` for C/C++ targets or the root for opted-in `TargetVoid` |
| `SetInstall` | `(install bool)` | Tri-state install override: ordinary non-host C/C++ targets default to `true`; `TargetVoid` and all host-package targets default to `false`; explicit `SetInstall(true)` on `TargetVoid` installs declared `Outputs` |
| `SetLinkerScript` | `(path string)` | Linker script (passes `-T` to linker; `TargetBinary` only; fatal on double-set) |
| `SetVersionScript` | `(path string)` | Version script for symbol visibility (Shared/Binary only, ELF only; fatal on double-set) |
| `AddExcludeLibs` | `(libs ...any)` | Strip symbols from absorbed static archives via `-Wl,--exclude-libs=` (Shared/Binary only, ELF only; accepts slices via `flattenAny`) |
| `SetSymbolBinding` | `(mode string)` | `"static"` → `-Bsymbolic`; `"static-functions"` → `-Bsymbolic-functions` (Shared/Binary only, ELF only) |
| `SetSymbolPrefix` | `(prefix string)` | Post-link `objcopy --prefix-symbols=` (fatal on double-set) |
| `SetKeepGlobalSymbols` | `(path string)` | Post-link `objcopy --keep-global-symbols=<path> {output}` and auto-registers `path` in `AddPostLinkDeps` (fatal on double-set) |
| `UseDependencyLinkerScript` | `()` | Auto-inherit linker script from dependency (`TargetBinary` only) |
| `AddPostLink` | `(tool string, args ...string)` | Post-link step; only the toolchain tools objcopy/size/objdump/nm/strip resolve (other names fail with "post-link tool not found"). Supports the `{output}` placeholder |
| `AddPostLinkOutputs` | `(paths ...string)` | Explicit extra outputs for missing-output rebuilds and automatic installation; supports `{output}`, build-source-root-relative paths and absolute paths. Hex/Bin/Strip helpers declare their outputs automatically; command arguments never imply outputs |
| `AddPostLinkHex` | `()` | `objcopy -O ihex {output} {output}.hex` |
| `AddPostLinkBin` | `()` | `objcopy -O binary {output} {output}.bin` |
| `AddPostLinkSize` | `()` | `size {output}` |
| `AddPostLinkStrip` | `()` | `strip -o {output}.stripped {output}` |
| `AddPostLinkDeps` | `(files ...string)` | Extra input files for post-link steps (build-source-root-relative); any content or permission change (a bare `touch` does not count) or a missing input → relink + re-run all post-link steps. Prebuilt targets with post-link steps are copied before modification and still relink when these inputs change |
| `AddBinHeader` | `(inputs ...any)` | Binary files → `.h` headers; output to `BuildDir()/generated/`; regenerates when the declared input path or file contents change |

`AddDeps` / `AddPrivateDeps` ref grammar (`pkg/api/depref.go`): a ref without `:` and `/` is a target of the declaring package only. Cross-package refs always use a canonical package ID: `<pkg>:<target>` selects one target, and `<pkg>:*` or a package path (for example `"//shell"` or `"official/zlib"`) expands to default non-test targets (`IsDefault() && !IsTest()`) of that package plus its transitive package deps (flat closure, deduplicated; packages with no default targets contribute an empty set without error). The text before `:` is the package ID; there is no literal `pkg:` marker. `t.UseRequires()` wires all active required packages of the declaring package (post-`FilterDeps`) as `<pkg>:*` deps automatically. `AddObjectInputs` accepts only explicit same-package or directly required `<pkg>:<target>` refs to concrete `TargetObject`s (no wildcards, bare packages, or `@unit:`). Validation is fatal at declaration time for whitespace, multiple `:`, empty segments, and invalid package references; an exactly empty entry is silently ignored. Unknown targets (`dependency not found`), unknown packages (`package not found in build graph`), non-test→test edges (`test-dependency`), invalid object inputs (`invalid-object-input`), and cycles fail at build-graph time and in `vmake deps check`.

`AddPublicIncludes`, `AddPublicDefines`, `AddPublicCFlags`, `AddPublicCxxFlags`, `AddPublicLdFlags`, and `AddPublicLinks` apply to the target itself and propagate transitively along public `AddDeps` edges; `AddPrivateDeps` cuts off compile-time `Public*` propagation and header permissions beyond Hop-1 while keeping link-time `PublicLdFlags`/`PublicLinks` and C++ linker detection. Prefer `AddPublic*` over `AddGlobal*` when flags/defines belong to a module or library rather than every package in the workspace (global flag changes rotate every non-host package's `BuildDir`).

Source language is auto-detected from file extension (`.c` → C, `.cc/.cpp/.cxx/.C` → C++).

Sub-packages: a nested `build.go` in a native module container (`<repo>/<module>`) is an independent package named `<repo>/<module>/<rel/path>`, versioned at the container level in `vmake.json` `modules` and `.vmake/vmake.lock` `containers` (any independent `SetGit` source is tracked orthogonally in `sources`). Only native containers hold nested packages (registry containers wrap one upstream source with a single wrapper `build.go`); packages load lazily O(1) by canonical path when depended on. A container root `build.go` is optional and does not need to exist, be listed before nested packages in `AddRequires`, or be needed for a nested package to build (when present, a root `build.go` is a normal package and may depend on `//<rel/path>` packages in the same container). Reference from outside by full canonical ID (`"subtest/mother/sub_a:*"`, subject to container `"exports"` when declared). Inside a container, reference a sibling with a local canonical path (`"//sub_b"`, `"//sub_b:utils_b"`), which resolves within that same container. `DepOutput`/`DepBuildDir` and `ImportConfig` use the same canonical-reference rule; there is no trailing-name or short-name resolution. Example: `test_data/25_subpackage`.

### Removers

All removers take variadic `...any` (strings or `[]string` via `flattenAny`, e.g. `ctx.If(...)`) and return `*Target` for chaining.

| Method | Scope & Behavior |
|--------|------------------|
| `RemoveCFlags`, `RemoveCxxFlags`, `RemoveLdFlags` | Immediate exact-match deletion from this target's own private flag slice (seeded from `SetDefaultFlags` / `host` defaults at `ctx.Target` creation, plus prior `Add*Flags`). Does **not** remove build-axis flags, `SetDefaultVisibilityHidden`, global (`AddGlobal*`/toolchain) flags, or dependency-propagated `AddPublic*Flags` |
| `RemovePublicCFlags`, `RemovePublicCxxFlags`, `RemovePublicLdFlags` | Immediate exact-match deletion from this target's own `Public*Flags` slice (cannot remove a dependency's propagated `Public*Flags`) |
| `RemoveDefines`, `RemovePublicDefines`, `RemoveIncludes`, `RemovePublicIncludes`, `RemoveLinks`, `RemovePublicLinks`, `RemoveDeps`, `RemovePrivateDeps`, `RemoveObjectInputs`, `RemoveProvidedLibs`, `RemoveInputs`, `RemoveOutputs` | Immediate exact-match deletion from this target's corresponding own slice (`RemovePublicIncludes` also clears matching `@` install rules for those dirs) |
| `RemoveFiles` | **Deferred pattern matching** against glob-expanded `AddFiles` paths at build time (e.g. `RemoveFiles("src/test_*.c")` after `AddFiles("src/*.c")`) |

### Key Getters

| Method | Returns |
|--------|---------|
| `Name()` | `string` |
| `Kind()` | `TargetKind` |
| `IsDefault()` | `bool` |
| `IsTest()` | `bool` |
| `IsTestSerial()` | `bool` |
| `IsLinkable()` | `bool` |
| `SkipReason()` | `string` |
| `TestTimeout()` | `int` |
| `UsesRequires()` | `bool` |
| `Files()` | `[]string` |
| `ExcludedFiles()` | `[]string` |
| `Includes()` / `PublicIncludes()` | `[]string` |
| `Defines()` / `PublicDefines()` | `[]string` |
| `Links()` / `PublicLinks()` | `[]string` |
| `Deps()` / `PrivateDeps()` / `ObjectInputs()` | `[]string` |
| `CFlags()` / `PublicCFlags()` | `[]string` |
| `CxxFlags()` / `PublicCxxFlags()` | `[]string` |
| `LdFlags()` / `PublicLdFlags()` | `[]string` |
| `Inputs()` / `Outputs()` | `[]string` |
| `NamedOutputs()` | `map[string]string` |
| `Meta()` | `map[string]any` |
| `ActionInputs()` | `map[string]any` |
| `InstallDir()` | `string` |
| `NoInstall()` | `bool` |
| `BuildFunc()` | `func(p *Package) error` |
| `Prebuilt()` | `string` |
| `LinkerScript()` | `string` |
| `VersionScript()` | `string` |
| `ExcludeLibs()` | `[]string` |
| `SymbolBinding()` | `string` |
| `SymbolPrefix()` | `string` |
| `KeepGlobalSymbols()` | `string` |
| `ProvidedLibs()` | `[]string` |
| `UseDepLinkerScript()` | `bool` |
| `PostLinkSteps()` | `[]PostLinkStep` |
| `PostLinkOutputs()` | `[]string` |
| `PostLinkDeps()` | `[]string` |
| `GenRules()` | `[]GenRule` |
| `HasDep(depRef)` / `HasPrivateDep(depRef)` | `bool` |
| `IncludeRule(dir)` | `[]string` |

---

## Context Types

All context types embed `ConfigAccessor` for option value access (see below).

### ConfigContext

| Method | Description |
|--------|-------------|
| `Option(name) *Option` | Get or create option |
| `GlobalOption(name) *Option` | Get or create global option |
| `ToolchainOption() *Option` | Toolchain choice option (auto-populated) |
| `Toolchains() []string` | Available toolchain names |
| `SetConfigValue(name, val) *ConfigContext` | Set config value |
| `GetOptions() map[string]*Option` | All options |
| `PackageName() string` | Package name |
| `KConfig(name) *KConfigEntry` | Create KConfig entry (single slot — a second call is a build error) |
| `SetProvidedLinkerScript(path) *ConfigContext` | Declare linker script for consumers |
| `SetChipProfile(profile ChipProfile) *ConfigContext` | Declare the chip profile on this package (usually a chip package's OnConfig) |
| `SetCompilerIndependent(v bool) *ConfigContext` | `OnConfig` only, default false. Declare that the entire package uses no C/C++ toolchain (e.g. a Void firmware packer). Does not select the host platform. |
| `SetHostPackage(v bool) *ConfigContext` | Declare this package as a host tool package (mutually exclusive with `SetChipProfile`; binds host platform/toolchain and isolates from target globals, axes, and `GlobalOption`) |
| `AddGlobalCFlags(flags ...any)` | Add global C flags (`string`, `[]string` such as `ctx.If`/`ctx.Select`; effective in OnConfig and OnApply; only applied for packages that survive FilterDeps) |
| `AddGlobalCxxFlags(flags ...any)` | Add global C++ flags (same) |
| `AddGlobalDefines(defines ...any)` | Add `-D` preprocessor defines to both global C and C++ flags (same) |
| `AddGlobalLdFlags(flags ...any)` | Add global linker flags (same) |
| `AddGlobalLinks(links ...any)` | Add global link libraries (same) |
| `SetDefaultVisibilityHidden() *ConfigContext` | Add `-fvisibility=hidden` to this package (C+C++) and `-fvisibility-inlines-hidden` (C++ only); idempotent in OnConfig/OnApply, BuildScriptError without a package |
| `RejectIf(c Condition, reason string) *ConfigContext` | `OnConfig` only. Declare an illegal package option combination using `api.Condition`; statically validated and enforced on active packages before `OnBuild` |
| `RequireUnit(units ...string) *ConfigContext` | `OnConfig` only. Declaratively activate named sibling build units when this package is active in a multi-unit build (exported in `inspect` `packages[].unitRequires`) |
| `RequireUnitIf(c Condition, units ...string) *ConfigContext` | `OnConfig` only. Declaratively activate named sibling build units when `c` matches on this active package (statically validated; target unit existence checked lazily when matched; drives TUI `[unit ○]` white-box activation banner and `E` shortcut) |

`ConfigContext` has no `RemoveGlobal*` methods; global flags are additive only (gate them inside `SetOnApply`, or use target `Add*Flags`/`Remove*Flags`).

### BuildContext

| Method | Description |
|--------|-------------|
| `Target(name) *Target` | Get or create target |
| `GetTargets() map[string]*Target` | All targets |
| `SetDefaultFlags(cflags, cxxflags, ldflags []string)` | Set default private compile/link flags copied into targets created afterwards (strip individual flags per target with `RemoveCFlags`/`RemoveCxxFlags`/`RemoveLdFlags`) |
| `PackageName() string` | Package name |
| `AddInstalls(src, dest)` | Declare a prefix-relative destination (same rules as `InstallContext` below) |
| `SetInstallFilter(filter)` | Install file filter |
| `TargetOutput(ref string, name ...string) string` | Strict same-package, directly required cross-package, or cross-unit (`@<unit>:<pkg>:<target>`) target output lookup (default primary/sole output or named output; build error on missing/ambiguous/invisible; returns a symbolic `$target_output(...)` reference while the output path is not yet resolvable) |
| `TargetMeta(ref, key string) (any, bool)` | Read structured target metadata (`string`/`bool`/`int`) attached via `SetMeta` on a same-package, directly required cross-package, or cross-unit target; returns `(nil, false)` when unset; fails on unknown target, visibility, host-direction, or test-target violations |
| `TargetMetaBool(ref, key string) bool` | Typed `bool` wrapper over `TargetMeta` (returns `false` if absent; build error on type mismatch) |
| `TargetMetaString(ref, key string) string` | Typed `string` wrapper over `TargetMeta` (returns `""` if absent; build error on type mismatch) |
| `TargetMetaInt(ref, key string) int` | Typed `int` wrapper over `TargetMeta` (returns `0` if absent; build error on type mismatch) |
| `DepOutput(depRef) string` | Get output path of dependency target (`<pkg>` or `<pkg>:<target>`, plus same-package and single-output `TargetVoid`; returns `""` when the target output is unavailable) |
| `DepBuildDir(depRef) string` | Get build directory of dependency target (same ref rules as `DepOutput`); returns `""` when `DepOutput` is empty |
| `DepSrcDir(depRef) string` | Get upstream source directory (`SourceDir()`) of dependency package; returns `""` when the dependency source is not resolvable |
| `DepPackageDir(depRef) string` | Get the package directory of a directly required (`AddRequires`) dependency package (recipe directory for local/native packages, upstream source directory for registry packages; build error if not a direct dependency); returns `""` when the dependency directory is not resolvable (direct-dependency validation still runs) |
| `RecipeDir() string` | Directory containing `build.go` |
| `SourceDir() string` | Actual source tree (downloaded checkout for `SetGit`, the link path while linked, else `RecipeDir()`) |
| `BuildDir() string` | Build output directory |
| `InstallDir() string` | Remote package installation prefix (empty for local packages) |
| `Toolchain() *toolchain.Toolchain` | Selected toolchain for this package |
| `TargetOS() string` | Resolved target OS (`none` for bare metal, host OS when unset) |
| `TargetTriple() string` | Resolved target triple (e.g. `arm-none-eabi`) |
| `ScriptModuleDir(modulePath string) string` | Absolute root directory of a mounted script module |
| `ScriptModulePackage(modulePath, relPkg string) string` | Canonical package ID for `relPkg` inside a mounted script module's container |
| `CC()` / `CXX()` / `AR()` / `Prefix()` / `ObjCopy()` / `Size()` / `ObjDump()` / `NM()` | Toolchain tool names / prefix |
| `CFlags()` / `CXXFlags()` / `LDFlags()` / `GlobalCFlags()` / `GlobalCxxFlags()` / `GlobalLdFlags()` / `GlobalLinks()` / `MergedCFlags(...)` / `MergedCxxFlags(...)` / `MergedLdFlags(...)` | Toolchain, global, and merged compiler/linker flags |
| `Env() map[string]string` | Toolchain environment map with resolved absolute tool paths |
| `Run` / `RunIn` / `RunEnv` / `Make` / `Configure` / `EnsureConfig` | Command, Make, Autotools, and KConfig helpers |
| `CMakeConfigure` / `CMakeBuild` / `CMakeInstall` / `CMakeBuildDir` / `CMakeInstallDir` / `CMakeGlobalFlagsArgs` / `SetCMakeBuildDir` / `SetCMakeInstallDir` / `SetCMakeBuildType` | CMake build helpers and directory/type setters |
| `SetProvidedLinkerScript(path string) *BuildContext` | Declare the linker script for consumers (fatal on double-set) |
| `BuildPath(elem...) string` | Join path elements under `BuildDir()` (resolved at layout time when `BuildDir()` is not yet known) |
| `WriteBuildFile(relPath, content) string` | Register a build-dir file write (`string` or `[]byte`) deferred until build execution; returns `BuildPath(relPath)` |
| `ActiveProfile() string` | Config-profile name derived from the active config file |
| `ProjectRoot() string` | Project root directory |
| `OptionSource(name string) string` | Provenance label for `option` or `pkg:option` from the immutable host-facts snapshot |
| `ImportExternalBuildPlan(path string) *BuildContext` | Read a schemaVersion 1 external build plan JSON in `OnBuild` and declare its targets/actions on the existing target graph (field-scoped `{source}`/`{build}`/`{plan}` plus action `{input:N}`/`{output}`/`{output:N}` tokens, unknown-token rejection, read-only declaration, signed per-action incremental records, `cacheable:false` always runs, metadata/provenance cache-neutral) |
| `GenerateFile(relPath, fn) string` | Register a single-file generator callback deferred until build execution; returns `BuildPath(relPath)` |
| `Generate(fn) *BuildContext` | Register a generator callback deferred until build execution |
| `Exec(name, args...)` | Run command in `ctx.SourceDir()` with logging (script error on failure) |
| `GenerateConfigHeader()` | Set `genConfigHeader = true`; the scheduler writes `generated/autoconf.h` through `api.WriteConfigHeader` |
| `GenerateConfigDefines()` | Set `genConfigDefines = true`; on processing, reads `ImportConfigs()`, merges local + imported options, adds `-DCONFIG_*` defines to all targets |
| `ImportConfig(names...)` | Append package names to `importConfigs` list (merge + `-D` injection happens inside `GenerateConfigDefines`/`GenerateConfigHeader` processing) |
| `ImportConfigs() []string` | Get imported config package names |
| `SyncConfigDefines(names...)` | Shorthand for `GenerateConfigDefines` + `ImportConfig` (for parent/orchestrator packages) |
| `GenConfigDefines() bool` | Whether `genConfigDefines` was set |
| `GenConfigHeader() bool` | Whether `genConfigHeader` was set |
| `GetInstallItems() []InstallItem` | All install items |
| `GetInstallFilter() InstallFilterFunc` | Install file filter |
| `KConfigResult(name string) (*KConfigResult, bool)` | Resolved values, symbol types, `.config` text, `autoconf.h` text, and warnings for a declared KConfig entry |

### InstallContext

| Method | Description |
|--------|-------------|
| `RecipeDir() string` | Directory containing `build.go` |
| `SourceDir() string` | Actual source tree (downloaded checkout for `SetGit`, the link path while linked, else `RecipeDir()`) |
| `BuildDir() string` | Build output directory |
| `InstallDir() string` | Remote package installation prefix (empty for local packages) |
| `Toolchain() *toolchain.Toolchain` | Selected toolchain for this package |
| `TargetOS() string` | Resolved target OS |
| `TargetTriple() string` | Resolved target triple |
| `ScriptModuleDir(modulePath string) string` | Absolute root directory of a mounted script module |
| `ScriptModulePackage(modulePath, relPkg string) string` | Canonical package ID inside a mounted script module's container |
| `SetPrefix(prefix string)` | Absolute package prefix, or empty to use the default; `--prefix` overrides every package |
| `Prefix() string` | Get prefix |
| `PrefixSet() bool` | Was prefix set |
| `AddInstalls(src, dest)` | Copy a file to a relative filename or directory contents to a relative directory. Empty or `.` selects the prefix root (keep the filename). Missing sources are skipped. |
| `SetInstallFilter(filter InstallFilterFunc)` | Filter which files get installed (inherited from `InstallItemHolder`) |
| `GetInstallItems() []InstallItem` | All install items (inherited) |
| `GetInstallFilter() InstallFilterFunc` | Current install filter (inherited) |
| `PackageName() string` | Package name |

Use `/`-separated paths relative to the install prefix for `SetInstallDir` and `AddInstalls` destinations. Absolute or UNC paths, `..` components, backslashes, colons (including drive letters) and control characters fail at declaration. The prefix may resolve through a symlink to a valid directory; paths below it, including final files, must not contain symlinks. Even a symlink at `<project>/install` must point to an allowed destination: never a project source directory, and only an empty or `.vmake-install`-marked directory outside the project.

VMake reserves `manifest.json`, `manifest.json.tmp`, `.vmake-install` and `.vmake-install.tmp` at the resolved global prefix root. A separate external package prefix reserves only `.vmake-install` at its root. An existing marker must be a regular file. VMake rejects symlinks, directories, named pipes (FIFOs) and other special files before writing. VMake reuses that package marker without rewriting it.

Before copying artifacts or creating markers, VMake checks the filtered files and directories, including empty directories and recursive copies. A reserved path or a hard link to a marker fails the install, restores the previous global delivery and leaves new package prefixes unclaimed. Use `share/.vmake-install` instead, unless `share/` is itself another install root.

Multi-unit installs use one transaction. Without `--prefix`, a nonempty `SetPrefix` must resolve to `<project>/install`; use relative subdirectories to separate outputs. Only single-unit builds can redirect a package to a separate external directory. Use a new or empty directory or one carrying `.vmake-install`; VMake validates it against project, home and storage protections, writes the marker and leaves existing files in place. This external directory is outside the default transaction.

### CleanContext

| Method | Description |
|--------|-------------|
| `RecipeDir() string` | Directory containing `build.go` |
| `SourceDir() string` | Actual source tree (downloaded checkout for `SetGit`, the link path while linked, else `RecipeDir()`) |
| `BuildDir() string` | Build output directory |
| `InstallDir() string` | Remote package installation prefix (empty for local packages) |
| `Toolchain() *toolchain.Toolchain` | Selected toolchain for this package |
| `TargetOS() string` | Resolved target OS |
| `TargetTriple() string` | Resolved target triple |
| `ScriptModuleDir(modulePath string) string` | Absolute root directory of a mounted script module |
| `ScriptModulePackage(modulePath, relPkg string) string` | Canonical package ID inside a mounted script module's container |
| `Run(name, args...)` | Run command in BuildDir (script error on failure; returns nothing) |
| `RunIn(dir, name, args...)` | Run command in specified directory (script error on failure; returns nothing) |
| `RunEnv(env, name, args...) error` | Run with custom environment (**returns real error**) |
| `Make(args...) error` | Run make in BuildDir with `ctx.Env()` (**returns real error**) |
| `PackageName() string` | Package name |

### Conditional package dependencies

Use `p.AddRequiresIf(condition, deps...)` for predicates and `p.AddRequiresBy(option, cases...)` for dispatch. `api.Enabled("tls")` is `api.Eq("tls", true)`. Compose `api.Eq`, `api.Ne`, `api.In`, `api.NotIn` with `api.All`, `api.Any`, `api.Not`. Use only options declared by this package, including its own `GlobalOption` declarations. Use `api.Case`, `api.Default` or `api.Cases(mapping)...` for string/choice dispatch. An explicit empty case suppresses the default. All branches are discovered and validated; selected dependencies keep first matching declaration order. Declare target edges separately.

### ConfigAccessor (embedded by all context types)

Strict in script contexts (`OnConfig`/`OnApply`/`OnConfigureDeps`/`OnBuild`/`OnInstall`/`OnClean`): reading an unknown option name, or using an accessor that mismatches the option's `SetType`, is a **build error** (not a silent zero value). TUI/CLI read paths stay lenient.

In `OnBuild` (including `Target.SetBuildFunc` closures that capture the `BuildContext`), the value accessors also accept `<pkg>:<option>`: the package is the canonical package ID before `:`, and the option is the name after `:`. The value is the owner package's resolved configuration (entry override, then `OnConfigureDeps`-derived defaults, then declared default, then global fallback), not a value derived in the owner's `SetOnApply`/`OnBuild`. A package-qualified read of a global option does not authorize a package override. `target_os`/`target_triple` resolve even when no package declares them. The same accessors resolve package-qualified values in `OnConfigureDeps`; cross-package reads are unavailable in `OnConfig`, `OnApply`, `OnInstall`, and `OnClean`. Unknown packages/options, type mismatches, and malformed references are build errors. `Option` is declaration-only and rejects names containing `/` or `:`.

| Method | Signature | Description |
|--------|-----------|-------------|
| `Bool` | `(name string) bool` | Get bool value (strict: only for OptionBool) |
| `String` | `(name string) string` | Get string value (strict: OptionString/OptionChoice) |
| `Int` | `(name string) int` | Get int value (strict: OptionInt; coerces float64/int64) |
| `BoolStr` | `(name string) string` | Returns "ON"/"OFF" |
| `SetCfgVals` | `(vals map[string]any) *ConfigAccessor` | Replace the raw configuration values |
| `SetOptions` | `(options map[string]*Option) *ConfigAccessor` | Replace the option map |
| `MergeGlobals` | `(globalOptions map[string]*Option, globalVals map[string]any)` | Merge global options/values into this accessor |
| `If` | `(option string, then ...string) []string` | `then` values if the bool option is true; returns `nil` when false. When unset, falls back to the declared default; if no config is attached, returns `then`. Bool options only — other types are a build error |
| `Select` | `(option string, mapping map[string]string) []string` | Map option value to `[]string{mapped}` (or `nil` when unmapped/empty); if no config is attached, returns all unique non-empty values in `mapping` sorted. In strict mode on `OptionChoice`, keys not in `SetValues` are a build error |
| `When` | `(option string, values ...any) bool` | True when the option matches any supplied value (numerics across int/float64); requires at least one value; falls back to declared default when unset; if no config is attached, returns `true` |
| `WhenNot` | `(option string, values ...any) bool` | Inverse compare against `values`; requires at least one value; if no config is attached, returns `true`, otherwise `!When(option, values...)` |
| `WhenAny` | `(option string, values ...any) bool` | Multi-value compare: returns `true` if the option matches any of `values` (or if no config is attached) |
| `Option` | `(name string) *Option` | Declare options in `OnConfig` only. Late declarations raise a build error, including in `OnApply`. Use `ctx.GetOptions()` to inspect those callbacks' local definitions. Option names must form a valid `CONFIG_<NAME>` C macro name: ASCII letters, digits, `_`, `-` (legacy `+` normalizes to `_`); `/`, `:`, spaces, quotes, `#`, and newlines are rejected |

---

## Option

All setters are fluent (return `*Option`).

| Method | Signature | Description |
|--------|-----------|-------------|
| `SetType` | `(t OptionType)` | Bool/String/Int/Choice (optional when `SetDefault` or `SetValues` is called) |
| `SetDefault` | `(v any)` | Default value; auto-infers `OptionType` (`bool` → `OptionBool`, `string` → `OptionString`, `int` → `OptionInt`) when `SetType` was not explicitly set |
| `SetDescription` | `(desc string)` | Description |
| `SetValues` | `(vals ...string)` | Choice values; auto-infers `OptionChoice` when `SetType` was not explicitly set; defaults must be among them |
| `SetRange` | `(min, max int)` | Inclusive integer range `[min, max]`; auto-infers `OptionInt` when `SetType` was not explicitly set; enforced across CLI, TUI, config files, and `OnConfigureDeps` |
| `SetShowIf` | `(c Condition)` | Declarative conditional visibility using `api.Condition` (`Enabled`, `Eq`, `All`, `Any`, `Not`, etc.); exported as `showIf` in `vmake inspect` |
| `SetOnApply` | `(fn func(ctx *ConfigContext, val any))` | Callback after option values resolved, in sorted option-name order. It runs during the config phase for every package with declared options and again for needed packages after `FilterDeps` resolves derived options, so a callback can execute twice per invocation — keep it idempotent. `val` is normalized for `OptionInt` only (JSON `float64`/`int64` converted to `int`); other types are passed through unchanged. The callback's context carries real option values, so reading other options works |
| `SetGroup` | `(group string)` | Display group; `GroupGlobal` also makes the option global (`IsGlobal()` is `group == GroupGlobal`) |
| `SetMacroName` | `(name string)` | Override the generated `CONFIG_<NAME>` macro name on both package options (`GenerateConfigDefines`/`GenerateConfigHeader`) and global options (auto-exported). Fixed names must be valid C identifiers; templates must start with an identifier and contain at most one `%s`/`%v` with identifier characters only (`PY32F539xx%s` + `M` → `PY32F539xxM=1`, `CONFIG_%s` is valid). Whitespace, `#`, quotes, newlines, extra `%`, unsafe symbols, or default/choice/runtime values rendering to invalid identifiers fail validation/generation. String values are emitted as one quoted C literal with `\\`→`\\\\`, `"`→`\"`, newline/CR/tab→`\n`/`\r`/`\t`, other controls as three-digit octal escapes, so they cannot inject a raw newline or extra `#define`. Default choice suffix macros uppercase the value and normalize only `-`, `+`, and legacy `/` to `_` (`puya/py32f539/hl/hlt53-k137` → `CONFIG_BOARD_PUYA_PY32F539_HL_HLT53_K137=1`); other non-identifier characters (space, quote, `#`, newline, NUL/control, `.`) remain rejected, and template rendering is not sanitized |
| `SetExportDefine` | `(export bool)` | Enable/disable automatic global `-DCONFIG_<NAME>` export on a `GlobalOption` (`true` by default; `SetExportDefine(false)` keeps the option readable across dependency filtering and `OnBuild` without broadcasting a global compiler define) |
| `SetInternal` | `(internal bool)` | Restrict a package option to its owning container; cannot be set or read across container seams or shown in external TUI workbenches (`GlobalOption` cannot be internal) |
| `SetAdvanced` | `(advanced bool)` | Mark an option as advanced (UI-only tiering): collapsed by default in the TUI (toggle via clickable header/title/in-list controls or `a`; explicitly overridden values remain visible), tagged `advanced: true` in `inspect`, and always overridable externally via `--set`/`configs/*.json` |

Getters: `Name()`, `Type()`, `Default()`, `Description()`, `Values()`, `Range() (int, int, bool)`, `ShowIf() (Condition, bool)`, `OnApply()`, `Group()`, `MacroName()`, `ExportDefine()`, `ExportDefineSet()`, `IsGlobal()`, `IsInternal()`, `IsAdvanced()`, `MacroDefines(val any) ([]string, error)`.

Note: without `SetDefault`, the zero value applies (`false` for OptionBool, `""` for OptionString/OptionChoice, `0` for OptionInt). An unset Choice default is not validated against `SetValues`.

---

## Constants

	type TargetKind string
	const (
		TargetBinary TargetKind = "binary"
		TargetStatic TargetKind = "static"
		TargetShared TargetKind = "shared"
		TargetObject TargetKind = "object"
		TargetVoid   TargetKind = "void"
	)

	func (k TargetKind) Ext() string          // host OS extension; use ExtFor(targetOS) for cross targets
	func (k TargetKind) ExtFor(targetOS string) string
	func (k TargetKind) Prefix() string       // host OS prefix; use PrefixFor(targetOS) for cross targets
	func (k TargetKind) PrefixFor(targetOS string) string
	func (k TargetKind) InstallDir() string   // "bin" (binary), "lib" (static/shared), "" otherwise

	func TargetFilename(kind TargetKind, name, targetOS string) string

	type OptionType int
	const (
		OptionBool   OptionType = 0
		OptionString OptionType = 1
		OptionInt    OptionType = 2
		OptionChoice OptionType = 3
	)

	func (t OptionType) String() string // "bool", "string", "int", "choice"

	const OptimizationOptionName = "optimization"
	const DebugInfoOptionName    = "debug_info"
	const AssertionsOptionName   = "assertions"
	const ToolchainOptionName    = "toolchain"

	const TargetOSOptionName     = "target_os"
	const TargetTripleOptionName = "target_triple"
	const ChipOptionName          = "chip"
	const GroupGlobal             = "Global"

	type ChipProfile struct {
		Name               string
		PreferredToolchain string
		TargetOS           string
		TargetTriple       string
	}

	var BuiltInGlobalOptions = map[string]*Option{...}

Cross-compilation projects declare the platform through these global options; artifact names then follow the target OS (`TargetFilename`, `ExtFor`, `PrefixFor`). A toolchain may declare `target_os`/`target_triple` defaults in `toolchain.json`; precedence is package entry value → package-local non-global option default → project global config/default → active chip profile → toolchain default, and empty values count as unset:

```go
ctx.GlobalOption(api.TargetOSOptionName).SetType(api.OptionString)
ctx.GlobalOption(api.TargetTripleOptionName).SetType(api.OptionString)
```

---

## Types

	type PkgDirs struct { SourceDir string; BuildDir string; InstallDir string }

	type Platform struct { OS string; Triple string }
	func (p Platform) OSOrHost() string

	type DefaultFlags struct { CFlags, CxxFlags, LdFlags []string }

	type DepRef struct { Raw, Unit, Pkg, Target string; Wildcard, Qualified bool }

	type BuildScriptError struct { Package, Op string; Err error }
	func (e *BuildScriptError) Error() string
	func (e *BuildScriptError) Unwrap() error

	type InstallItemHolder struct { ... }
	func (h *InstallItemHolder) AddInstalls(src, dest string) *InstallItemHolder
	func (h *InstallItemHolder) GetInstallItems() []InstallItem
	func (h *InstallItemHolder) SetInstallFilter(filter InstallFilterFunc) *InstallItemHolder
	func (h *InstallItemHolder) GetInstallFilter() InstallFilterFunc

	type TargetRegistry struct { ... }
	func (r *TargetRegistry) Target(name string) *Target
	func (r *TargetRegistry) GetTargets() map[string]*Target
	func (r *TargetRegistry) SetDefaultFlags(cflags, cxxflags, ldflags []string)

	type Requires struct { ... }
	func (r *Requires) Add(deps ...any)
	func (r *Requires) AddInfos(infos ...RequireInfo)
	func (r *Requires) Get() []RequireInfo
	func (r *Requires) Reset()

	type PackageMeta struct { ... }
	func (m *PackageMeta) FullName() string

	type InstalledPackage struct {
		Name, Version, InstallDir string
		IncludeDir, LibDir, BinDir string
		Libs, Deps []string
	}

	func (ip *InstalledPackage) UpdateLibDir()

	type InstallItem struct { Src string; Dest string }
	type RequireInfo struct { Name string }
	type PostLinkStep struct { Tool string; Args []string }

	type SourceOrigin int
	const (
		SourceLocal  SourceOrigin = 0
		SourceRemote SourceOrigin = 1
	)

	type CopyFilter func(path string, isDir bool) bool
	type InstallFilterFunc func(path string, isTargetOutput bool) bool

	type KConfigEntry struct { ... }
	func (k *KConfigEntry) Name() string
	func (k *KConfigEntry) Description() string
	func (k *KConfigEntry) ConfigPath() string // relative local path inside SrcDir()
	func (k *KConfigEntry) BuildConfigPath() string // relative path inside BuildDir(); rejects absolute paths and ".." escapes
	func (k *KConfigEntry) AllowShell() bool // default false
	func (k *KConfigEntry) ShellTimeout() time.Duration // default 30s
	func (k *KConfigEntry) SrcDir() string
	func (k *KConfigEntry) Presets() []string
	func (k *KConfigEntry) DefaultPreset() string
	func (k *KConfigEntry) SelectedPreset() string
	func (k *KConfigEntry) MenuconfigCmd() string
	func (k *KConfigEntry) MenuconfigArgs() []string
	func (k *KConfigEntry) Patches() map[string]string
	func (k *KConfigEntry) SetDescription(desc string) *KConfigEntry
	func (k *KConfigEntry) SetConfigPath(path string) *KConfigEntry // relative path inside SrcDir(); rejects absolute paths, volumes, backslashes, control characters, "..", and symlink escapes/loops after canonicalization
	func (k *KConfigEntry) SetBuildConfigPath(path string) *KConfigEntry // relative path inside BuildDir(); rejects absolute paths and ".." escapes
	func (k *KConfigEntry) SetAllowShell(allow bool) *KConfigEntry // opt in to $(shell,...); disabled by default
	func (k *KConfigEntry) SetShellTimeout(timeout time.Duration) *KConfigEntry // per-shell timeout; <=0 uses default 30s
	func (k *KConfigEntry) SetSrcDir(dir string) *KConfigEntry
	func (k *KConfigEntry) SetMenuconfigCmd(program string, args ...string) *KConfigEntry
	func (k *KConfigEntry) AddPreset(name string) *KConfigEntry
	func (k *KConfigEntry) SetDefaultPreset(presetName string) *KConfigEntry
	func (k *KConfigEntry) SelectPreset(name string) *KConfigEntry
	func (k *KConfigEntry) SetKConfigPatches(patches map[string]string) *KConfigEntry
	func (k *KConfigEntry) SetTree(tree *KConfigTree) *KConfigEntry
	func (k *KConfigEntry) SetRoot(dir string) *KConfigEntry
	func (k *KConfigEntry) RootDir() string
	func (k *KConfigEntry) SetPrefix(prefix string) *KConfigEntry
	func (k *KConfigEntry) Prefix() string
	func (k *KConfigEntry) SetSeed(fn func() string) *KConfigEntry
	func (k *KConfigEntry) SeedText() string
	func (k *KConfigEntry) SetEnv(env map[string]string) *KConfigEntry // explicit $(VAR)/$(shell,...) env; shell child also gets minimal PATH/HOME/TMP runtime keys only
	func (k *KConfigEntry) Env() map[string]string
	func (k *KConfigEntry) SetHiddenSymbols(names ...string) *KConfigEntry
	func (k *KConfigEntry) HiddenSymbols() []string
	func (k *KConfigEntry) SetForcedValues(values map[string]string) *KConfigEntry
	func (k *KConfigEntry) ForcedValues() map[string]string
	func (k *KConfigEntry) OnEval(fn func(map[string]string) EvalResult) *KConfigEntry
	func (k *KConfigEntry) OnRender(fn func(map[string]string) RenderResult) *KConfigEntry
	func (k *KConfigEntry) OnRenderText(fn func(values map[string]string, text string) RenderResult) *KConfigEntry
	func (k *KConfigEntry) OnLoad(fn func(string) LoadResult) *KConfigEntry

	type KConfigResult struct {
		Values   map[string]string
		Types    map[string]KConfigType
		Config   string
		Autoconf string
		Warnings []string
	}

	type KConfigTree struct { ... }
	func NewKConfigTree() *KConfigTree
	func (t *KConfigTree) AddMenu(prompt string) *KConfigNode
	func (t *KConfigTree) AddConfig(name string) *KConfigNode
	func (t *KConfigTree) AddChoice(prompt string) *KConfigNode
	func (t *KConfigTree) AddComment(text string) *KConfigNode
	func (t *KConfigTree) Root() *KConfigNode

	type KConfigNode struct { ... }
	func (n *KConfigNode) AddMenu(prompt string) *KConfigNode
	func (n *KConfigNode) AddConfig(name string) *KConfigNode
	func (n *KConfigNode) AddChoice(prompt string) *KConfigNode
	func (n *KConfigNode) AddComment(text string) *KConfigNode
	func (n *KConfigNode) SetID(id string) *KConfigNode
	func (n *KConfigNode) SetPrompt(prompt string) *KConfigNode
	func (n *KConfigNode) SetHelp(help string) *KConfigNode
	func (n *KConfigNode) SetType(typ KConfigType) *KConfigNode
	func (n *KConfigNode) SetDefault(value string) *KConfigNode
	func (n *KConfigNode) ID() string
	func (n *KConfigNode) Kind() KConfigKind
	func (n *KConfigNode) Prompt() string
	func (n *KConfigNode) Help() string
	func (n *KConfigNode) Type() KConfigType
	func (n *KConfigNode) Default() string
	func (n *KConfigNode) Children() []*KConfigNode

	type KConfigType int
	const (
		KConfigBool KConfigType = iota
		KConfigTristate
		KConfigString
		KConfigInt
		KConfigHex
	)

	type KConfigKind int
	const (
		KConfigKindMenu KConfigKind = iota
		KConfigKindSymbol
		KConfigKindChoice
		KConfigKindComment
	)

	type NodeState struct {
		ID       string
		Hidden   bool
		Disabled bool
		Value    string
	}
	type Diagnostic struct { NodeID, Message string }
	type EvalResult struct { States []NodeState; Diagnostics []Diagnostic }
	type RenderResult struct { Text string; Diagnostics []Diagnostic }
	type LoadResult struct { Values map[string]string; Diagnostics []Diagnostic }

	type GenRuleKind string
	const GenRuleBinHeader GenRuleKind = "binheader"

	type GenRule struct { ... }
	func (r *GenRule) Kind() GenRuleKind
	func (r *GenRule) Input() string
	func (r *GenRule) OutputStem() string

With the built-in parser (`SetRoot`), `$(shell,...)` needs `SetAllowShell(true)` (default 30s timeout; child env is `SetEnv` plus minimal runtime keys only) and `source` files stay inside the Repo root. Setting `SetTree`/`OnEval`/`OnLoad` switches to trusted script callback mode (`OnRender` completes tree mode) and bypasses only those built-in shell/source checks; `SetConfigPath` validation still applies to every entry, and hooks run in `RecipeDir()` and restore cwd.

---

## Constructor Functions

	func NewPackage() *Package
	func NewInstalledPackage(name, version, installDir string, libs []string) *InstalledPackage
	func NewConfigContext(pkgName string) *ConfigContext
	func NewConfigContextWithPackage(pkgName string, pkg *Package) *ConfigContext
	func NewBuildContext(pkgName string, cfgVals map[string]any) *BuildContext
	func NewInstallContext(pkgName string, cfgVals map[string]any) *InstallContext
	func NewCleanContext(pkgName string, cfgVals map[string]any) *CleanContext
	func NewConfigAccessor(cfgVals map[string]any, options map[string]*Option) ConfigAccessor
	func NewDepConfigContext(pkgName, sourceDir string, cfgVals map[string]any, options map[string]*Option) *DepConfigContext
	func NewTargetRegistry() *TargetRegistry

---

## Utility Functions

### KConfig

	func ApplyKConfigPatches(configPath string, patches map[string]string) error

Replaces lines matching a patch key (by `KEY=` prefix) with the patch value; keys sorted for determinism. Called automatically by `EnsureConfig`.

### File Copy

Available as `api.CopyFile`, `api.CopyDir`, etc. — useful in `SetBuildFunc` for post-install layout adjustments.

| Function | Description |
|----------|-------------|
| `CopyFile(src, dest string) error` | Copy a single file |
| `CopyDir(src, dest string) error` | Copy directory (skips `.git`) |
| `CopyDirWithFilter(src, dest string, filter CopyFilter) error` | Copy directory with filter |
| `CopyDirIfExists(src, dst string) error` | Copy directory only if source exists |

### Package Reference & Host Naming

	func SplitPackageRef(ref string) (repo, name string, ok bool)
	func HostExeName(name string) string
	func MatchPatterns(patterns []string, name string) bool
	func CheckCycle(path []string, current string) error

### Build Mode and Defaults

	func ResolveBuildAxes(values map[string]any) BuildAxes // global axis values over the 0/on/on defaults
	func BuildAxesFlags(axes BuildAxes) (cflags []string, defines []string) // -O<level>, -g, NDEBUG
	func BuildAxesCMakeBuildType(axes BuildAxes) string // Debug, RelWithDebInfo, Release or MinSizeRel
	func BuildAxesKeySignature(axes BuildAxes) string // BuildKey material: opt=0;dbg=on;assert=on
	func DefaultBuildFlags(toolchainName, targetOS string) DefaultFlags // host-only defaults; empty for other toolchains

### Options and Dependency Refs

	func NormalizeOptionValue(opt *Option, val any) any
	func ValidateOption(o *Option) error
	func ValidateOptionValue(opt *Option, val any) error // nil option accepted; checks type/choice membership and that any macro rendering stays a valid C identifier
	func ValuesEqual(a, b any) bool // numeric-aware comparison used by When/WhenAny
	func ParseDepRef(ref string) (*DepRef, error)

### Config Export & Merge

	func ConfigToDefines(options map[string]*Option, cfgVals map[string]any) []string // panics *BuildScriptError on invalid macro/value
	func ConfigToHeader(options map[string]*Option, cfgVals map[string]any) string // panics *BuildScriptError on invalid macro/value; still emits quoted C literals with escapes
	func WriteConfigHeader(dir string, content string) error
	func MergeGlobalOptions(allDefs map[string]map[string]*Option, toolchainList []string) (map[string]*Option, error)

### Semver

Version format: `[v]MAJOR[.MINOR][.PATCH][-PRERELEASE]` (e.g. `1.2.3`, `v2.0`, `1.0.0-rc.1`).

```text
type Version struct { Major, Minor, Patch int; Pre string }
type Constraint struct { Op string; Version Version }
func ParseVersion(s string) (Version, bool)
func ParseConstraint(s string) (Constraint, bool)
func (v Version) Compare(other Version) int
func (v Version) String() string
func (c Constraint) Match(v Version) bool
func MatchVersion(available []string, constraint string) (string, bool)
```

**Constraint operators:**

| Op | Meaning | Major lock |
|----|---------|------------|
| `>=` | ≥ (default when no operator) | Yes (when constraint major > 0) |
| `>` | > | Yes (when constraint major > 0) |
| `<=` | ≤ | No |
| `<` | < | No |
| `=` | exact match (including pre) | — |
| `~` | lock major.minor, patch ≥ | Yes |

`>=` and `>` with constraint major > 0 restrict to the same major version (`>=1.2` and `>1.0` won't match `2.0.0`); `>=0.x` / `>0.x` are not major-locked. An empty constraint parses as `>=0.0.0`, but prerelease versions still match only when the constraint pins a prerelease of the same `major.minor.patch`; an empty constraint therefore does not match a prerelease-only list. Selection: highest version satisfying all constraints (mutually satisfiable across packages). Pre-release: `1.0.0-rc.1 < 1.0.0`; numeric identifiers < alpha identifiers in pre-release segments.
