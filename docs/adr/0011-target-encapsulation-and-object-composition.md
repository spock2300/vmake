# ADR-0011: Target Encapsulation, On-Demand Activation, and Declarative Object Composition

- **Status:** Accepted
- **Date:** 2026-12-13
- **Related:** [ADR-0005](0005-host-packages-and-target-outputs.md), [ADR-0006](0006-multi-unit-builds.md), [ADR-0009](0009-pure-declarative-onbuild.md), [DD-34](../DESIGN_DECISIONS.md)

## Context

Large layered C/C++ and embedded SDKs expose three structural gaps in VMake's target graph model:

1. **No on-demand target or package-wildcard boundary.** `SetDefault(false)` currently disables a target completely—even when an active default target explicitly depends on it—yet package wildcard expansion (`UseRequires()` / `AddDeps("pkg")` / `pkg:*`) still pulls every declared target of a package (including `SetDefault(false)` and `SetTest(true)`) into `node.Deps`. A package therefore cannot declare an opt-in helper object (e.g., non-linked resource objects) or a restricted interface target (e.g., `admin-iface`) without either forcing every consumer to build it or breaking `UseRequires()` consumers with missing-artifact errors and header leaks.
2. **No declarative `.o` composition.** VMake supports `TargetObject`, `SetLinkable(false)`, `SetKeepGlobalSymbols`, and `SetSymbolPrefix`, yet `TargetObject` cannot absorb existing `.o` targets. Projects that isolate compiler warnings across upstream and port sources—or combine cross-package resource objects—must fall back to `TargetVoid` callbacks invoking `ld -r` and `objcopy` by hand. Meanwhile, `Linker.objectCommand` invokes bare `cc -r -o` without `-nostdlib` or driver/ABI selection flags, which fails under cross-Clang, LLD, and multilib toolchains.
3. **Only public dependency edges exist.** Every `AddDeps` edge—and every implicit edge added by `UseTargetOutput`—propagates `PublicIncludes`, `PublicDefines`, `PublicCFlags`, and `PublicCxxFlags` transitively to all upstream consumers and `compile_commands.json`, polluting consumer compilation surfaces and violating internal header boundaries.

## Decision

1. **Upgrade `SetDefault(false)` to on-demand target semantics and bound `pkg:*` expansion.**
   - Package wildcard expansion (`UseRequires()`, `AddDeps("pkg")`, `pkg:*`) includes only default non-test targets (`IsDefault() && !IsTest()`). A package with no default targets contributes an empty default set and continues expanding transitive package requirements without error.
   - `SetDefault(false)` targets (on-demand targets) are excluded from default build roots, but enter the active build closure whenever explicitly referenced by an active target (`pkg:target` via `AddDeps`, `AddPrivateDeps`, `AddObjectInputs`, `UseTargetOutput`, or cross-unit `UseTargetOutput("@unit:pkg:target")`).
   - `SetTest(true).SetDefault(false)` remains excluded from `vmake test` and `vmake build --tests`. A non-test on-demand target referenced only by test targets builds only under `--tests` / `vmake test`, and is excluded from the non-test install closure (so `vmake build --tests -i` never installs test-only helpers, whether intra-unit or cross-unit). Any explicit dependency from a non-test target onto a `SetTest(true)` target is a graph error.
   - Build execution, installation (`ArtifactInstaller`), and symbol auditing (`check-symbols`) all operate on `BuildGraph.ActiveClosure(...)` rather than raw `IsDefault()` filtering (`ForEachDefault` is removed); `TargetClosure.CrossUnitDeps` keeps `pkg/build` single-unit while `pkg/pipeline` propagates cross-unit closures in reverse unit order.

2. **Add explicit declarative object absorption via `AddObjectInputs` on `TargetObject` and `TargetStatic`.**
   - `Target` gains `AddObjectInputs(targets ...any)`, `RemoveObjectInputs(targets ...any)`, and `ObjectInputs() []string`, valid only on `TargetObject` and `TargetStatic`.
   - Each reference must resolve to a concrete `TargetObject` (same-package or direct-`AddRequires` cross-package; `SetLinkable(false)`, `SetDefault(false)`, and `SetPrebuilt` are allowed). Wildcards, bare package references, non-`TargetObject` targets, cross-unit references, and host/target mismatches (`from.Host != to.Host`, preventing cross-ABI `.o` merging in either direction) are rejected in graph build and cold-tree `deps check`. Zero-source targets with object inputs are valid.
   - An object-input edge enforces build ordering, activates on-demand targets, feeds the target's `.o` output into `cc -r` (for `TargetObject`) or `ar rcs` (for `TargetStatic`, deduplicated with any linkable `DepArtifacts`), propagates `needsCXXLink`, and preserves link-time `PublicLdFlags` / `PublicLinks`. It never propagates compile-time `PublicIncludes`, `PublicDefines`, `PublicCFlags`, `PublicCxxFlags`, or header-boundary permissions.
   - `Linker.objectCommand` invokes `cc -r -nostdlib` with a curated whitelist of driver/target/linker/ABI selection flags (`--target`/`-target`, `-B`, `-fuse-ld`, `--ld-path`, `--sysroot`/`-isysroot`, `--gcc-toolchain`, `-m32`/`-m64`, `-march`, `-mabi`, `-mcpu`, `-mthumb`/`-marm`, `-EB`/`-EL`, `-mbig-endian`/`-mlittle-endian`), excluding final-link-only flags (`-pie`, `-shared`, `-static`, `-T`, `--gc-sections`, `-l*`, `-L*`, `-specs=...`, etc.).

3. **Add `AddPrivateDeps` aligned with VMake's existing link model, and make `UseTargetOutput` edges private.**
   - `Target` gains `AddPrivateDeps(targets ...any)`, `RemovePrivateDeps(targets ...any)`, `PrivateDeps() []string`, and `HasPrivateDep(ref string) bool`, accepting the same reference forms as `AddDeps`.
   - For the declaring target `A`, `A.AddPrivateDeps(B)` provides build ordering, compile-time `Public*` attributes, direct link inputs (when `A` links concrete artifacts), `needsCXXLink`, and link-time `PublicLdFlags` / `PublicLinks`. For upstream consumers `C -> A`, the private edge cuts off compile-time `PublicIncludes`, `PublicDefines`, `PublicCFlags`, `PublicCxxFlags`, and `headerAuditor` visibility while preserving link-time `PublicLdFlags` / `PublicLinks` and `needsCXXLink`.
   - Concrete target-to-target artifact non-transitivity (`stops at concrete static lib`) remains unchanged for both `AddDeps` and `AddPrivateDeps`. Grouping targets (`GroupingVoid`) may use `AddPrivateDeps` as link-only facades: they suppress members' compile-time attributes and headers while continuing to forward linkable artifacts and link flags.
   - In diamond graphs or overlapping declarations (`AddDeps` + `AddPrivateDeps`), public visibility wins whenever at least one unblocked public path exists. A consumer `#include` across a private edge fails `headerAuditor` with `undeclared header dependency`.
   - `UseTargetOutput` and `UseOptionalTargetOutput` record their intra-unit dependency edge via `AddPrivateDeps` rather than `AddDeps`, preventing artifact-consumption dataflow edges from leaking upstream C/C++ compile attributes.
   - `checkTargetDeclaredPaths` fixes cold-tree `$target_output(...)` false positives on same-package `AddFiles(UseTargetOutput(...))`, while keeping `AddFiles` strictly intra-package.

4. **Observability and DD-34 exceptions.**
   - `inspect --json` (schema v1) additively exposes `targets[].privateDeps` and `targets[].objectInputs`; `deps graph --targets` additively exposes `targetEdges[].kinds` (`"public"`, `"private"`, `"object-input"`, mirroring `packageEdges[].kinds`) and marks edge kinds in text/DOT/Mermaid views; `deps why` reports unreferenced on-demand targets explicitly.
   - Three narrow 1.x behavior adjustments are recorded as explicit adopter-authorized DD-34 exceptions: (a) `SetDefault(false)` builds on demand when explicitly referenced and is excluded (along with `SetTest(true)`) from `pkg:*`; (b) non-test explicit dependencies on `SetTest(true)` targets fail graph validation; (c) `UseTargetOutput` records a private dependency edge instead of a public `AddDeps` edge.

## Considered Options

- **Overload `AddFiles` to accept `.o` files and cross-package `UseTargetOutput`.** Rejected: blurs package source ownership with link-artifact absorption, forces cross-package exemptions in `checkTargetDeclaredPaths` and `glob.Match`, silently leaks `Public*` via `UseTargetOutput`, and hides object composition from `inspect`.
- **Add a fifth target boolean (`SetOnDemand`) while leaving `SetDefault(false)` as disabled.** Rejected: in Go scripts, truly absent targets are simply omitted with `if`; adding another boolean creates redundant state combinations without solving `pkg:*` pollution cleanly.
- **Switch both `AddDeps` and `AddPrivateDeps` to CMake-style transitive concrete `.a`/`.o` linking.** Rejected for 1.x: breaks existing non-transitive link invariants and risks duplicate symbols or `whole-archive` bloat in projects that use `AddDeps` between libraries for headers and ordering.
- **Add `TargetVoid.AddDepFiles` and `BuildContext.EffectiveCFlags` for custom compiler probes.** Rejected: creates an escape hatch that bypasses `headerAuditor`, cannot supply target-level dependency flags/defines cleanly, and encourages imperative compiler wrappers when ABI probes can already be expressed declaratively via `WriteBuildFile` + `TargetObject` + `UseTargetOutput`.

## Consequences

- Packages can cleanly encapsulate internal sub-objects, opt-in build artifacts, and restricted interfaces without `TargetVoid` `ld -r`/`objcopy` wrappers or `UseRequires()` leaks.
- Operators gain full graph-level visibility into public deps, private deps, object inputs, and on-demand target reachability via `inspect`, `deps graph`, `deps why`, and `deps check`.
- Existing scripts or tests that inspected `Target.Deps()` specifically for edges created by `UseTargetOutput` must read `PrivateDeps()` (or `inspect.targets[].privateDeps`); scripts that relied on `UseTargetOutput` to re-export a producer's `PublicIncludes` to downstream consumers must add an explicit `AddDeps`.
