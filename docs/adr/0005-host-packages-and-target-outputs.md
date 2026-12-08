---
status: accepted
---

# Package-level host isolation and unified target output references

## Context

Cross-compiled C/C++ and firmware projects routinely need to build and run
host-side tools (written in C/C++, Go, or other languages) and compose multiple
build artifacts (target ELF, `.bin`/`.hex` post-link outputs, layout manifests,
host tool binaries, and optional bootloaders) into final packaged outputs.

In current VMake:

1. Host tools cannot be isolated from project-level cross settings: global
   compiler/linker flags (`AddGlobal*Flags`), `CONFIG_*` defines, target build
   axes (`optimization`/`debug_info`/`assertions`), `target_triple`, and
   `chipProfile` leak into every package, breaking host builds or rotating their
   `BuildDir` whenever the target SKU changes. `resolvePkgToolchain` also
   ignores `ToolchainOption().SetDefault(...)`.
2. Consumers have to wire host tools manually with `BuildSubGraph` in `OnBuild`
   and avoid linking host outputs into cross targets by hand.
3. `DepOutput` returns `""` for same-package targets and in dry-run, cannot
   address named post-link or multi-output `TargetVoid` artifacts, and forces
   scripts to repeat `AddDeps`, `AddInputs`, and path resolution separately.
4. `TargetVoid` closures have no structured signature input for parameters,
   requiring boilerplate `WriteBuildFile` calls and manual `AddInstalls`.

## Decision

1. **Package-level host isolation (`ctx.SetHostPackage(true)`).**
   - Host execution is a package-level property declared statically in `OnConfig`
     via `ctx.SetHostPackage(true)` (mutually exclusive with
     `ctx.SetChipProfile`, and rejected during `OnApply`), preserving VMake's
     one-binding-per-package invariant and strict `PackageDef` immutability
     (ADR-0007). Host status is carried strictly in per-workspace/per-unit
     evaluation data rather than mutating `*api.Package` (`Package.IsHostPackage`
     and `Package.SetChipProfile`/`ChipProfile` were removed in 2026-12-08).
   - A host package binds to the `host` toolchain by default (overridable only
     to another host-compatible toolchain with no foreign `target_os` or
     `target_triple`), fixes `target_os = runtime.GOOS` and `target_triple = ""`,
     and rejects explicit `target_os`/`target_triple` overrides in configs,
     CLI `--set`, and TUI.
   - Host C/C++ toolchain binaries are validated lazily: pure `TargetVoid` host
     packages (e.g. wrapping `go build`) do not require a host C compiler and
     use `CCKey = "host:<GOOS>/<GOARCH>"`.
   - Host packages are isolated from project `AddGlobal*Flags`, `CONFIG_*`
     global options, and target build axes (using fixed host defaults
     `optimization="2", debug_info=false, assertions=true`), and cannot declare
     or inherit `GlobalOption`. Their `BuildKey` excludes target cross/SKU
     state, so switching target chips, toolchains, or SKUs never rebuilds host
     tools.
   - As a companion fix, `resolvePkgToolchain` respects
     `ToolchainOption().SetDefault(...)` for ordinary packages when no explicit
     override is set.
2. **One-way DAG scheduling and cross-boundary isolation.**
   - Target packages may depend on host packages via normal `AddDeps`,
     scheduled topologically by `BuildJob.Run()` without `BuildSubGraph`. Host
     packages may depend only on other host packages; host -> target edges are
     hard errors in graph audit, `config check`, `deps check`, and `build`.
   - Across a target -> host edge, the scheduler never propagates host link
     artifacts or `Public*` flags. Host packages are exposed across containers
     through existing ADR-0002 `vmake.json` `"exports"`.
   - `api.HostExeName(name)` provides cross-platform executable naming
     (`.exe` on Windows) for `TargetVoid` host tools.
3. **Language-agnostic `AddInputs` globbing and literal absolute paths.**
   - `Target.AddInputs` supports `internal/glob` wildcards confined to
     `p.SourceDir()` (failing on `..` escapes or empty matches) and permits
     literal absolute paths (without wildcards, e.g. from `ScriptModuleDir` or
     `TargetOutput`). VMake remains language-agnostic and does not embed a Go
     toolchain or Go dependency scanner.
4. **Unified target output references and dry-run tokens.**
   - `Target` gains `AddNamedOutput(name, path)` and
     `AddNamedPostLinkOutput(name, path)` (`AddPostLinkBin`/`AddPostLinkHex`
     auto-register `"bin"`/`"hex"`).
   - `BuildContext.TargetOutput(ref, name...)` and
     `Target.UseTargetOutput(ref, name...)` (`AddDeps` + `AddInputs` + path
     resolution in one call) support both same-package (declare-before-use) and
     direct-`AddRequires` cross-package references. Unnamed resolution returns
     the primary output for C/C++ targets or the sole output for a single-output
     `TargetVoid`, and raises `*BuildScriptError` on 0/multiple `TargetVoid`
     outputs, missing targets/names, or visibility violations.
   - In `DryRun()`, `TargetOutput`/`UseTargetOutput` consistently return
     deterministic tokens `$target_output(<canonical_pkg>:<target>[#<name>])`,
     preserved in `inspect --json`.
5. **Structured action inputs, `AddPostLink` boundary, and tri-state install.**
   - `Target.AddActionInput(key, value)` records typed parameters in
     `plannedAction.signature()` and `actionRecord` v5 (distinct from
     `ScriptDigest` in `--explain`).
   - The scheduler auto-creates parent directories for declared `TargetVoid`
     `Outputs` before running `SetBuildFunc`.
   - `AddPostLink` remains limited to the five toolchain binutils; custom host
     tool packaging belongs in downstream `TargetVoid` targets.
   - Target installation becomes internally tri-state: ordinary non-host C/C++
     targets default to `true`; `TargetVoid` and all host-package targets
     default to `false`. An explicit `SetInstall(true)` on a `TargetVoid`
     installs its declared `Outputs` (defaulting to the install prefix root)
     and reports them in `build/vmake-build.json` and `install/manifest.json`.

## Considered options

- **Target-level `TargetHostTool` inside a target package.** Breaks the
  one-toolchain/one-platform/one-`BuildDir` per package invariant, complicates
  `config` TUI and `BuildKey`, and still requires host library packages to be
  host-isolated. Rejected.
- **Bazel-style cross-package Rules/Aspects or reverse dependency hooks.**
  Breaks VMake's one-way declarative DAG and makes `inspect` harder for
  operators to reason about. Rejected: importing a script helper (ADR-0004) in
  the consumer's `build.go` plus `UseTargetOutput` achieves thin product scripts
  with a strictly one-way DAG.
- **Built-in Go toolchain management and Go source scanning.** Expands VMake
  outside its C/C++ core. Rejected: `TargetVoid` host packages plus `AddInputs`
  globbing (or `go build`'s own cache) handle Go and any other host language
  uniformly.
- **Allow arbitrary host tools in `AddPostLink`.** Blurs toolchain binutils
  post-processing with cross-target packaging and complicates dependency graph
  and cache ownership. Rejected.

## Consequences

- A single package cannot be dual-compiled for both host and target in one
  build invocation; shared code needed on both sides lives in separate packages.
- Switching target chips, cross toolchains, build axes, or product SKUs leaves
  host tool `BuildDir`s untouched (`up-to-date`).
- `inspect --json` (schema v1) gains additive `packages[].host` and
  `targets[].{namedOutputs,actionInputs,installPaths}`; `config` TUI marks host
  packages `[host]`, renders host platform read-only, and filters host
  toolchains.
- Product `build.go` files stay concise, declarative, and fully inspectable
  without MCU- or firmware-specific APIs in VMake.
