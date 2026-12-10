---
status: accepted
---

# Multi-unit builds and removal of BuildSubGraph

## Context

Firmware and heterogeneous C/C++ projects routinely produce multiple linked images
from the same repository and SDK in a single build—for example, an `-Os` bare-metal
or RTOS recovery bootloader paired with an `-O2` application firmware, dual-core
ARM + RISC-V images, or TrustZone Secure and Non-Secure worlds.

VMake's single-graph model enforces one toolchain, one set of build axes
(`optimization`, `debug_info`, `assertions`), one global flag set, one option space
per package, and one `SetProvidedLinkerScript` slot per build. Projects worked
around this in two unsustainable ways:

1. Calling the imperative `BuildContext.BuildSubGraph` escape hatch inside
   `OnBuild`, which hid secondary builds behind opaque script callbacks, could not
   be represented cleanly in `configs/**/*.json`, `vmake config` TUI, or
   `vmake inspect`, and required special-case re-entrancy and `SubGraphRoots`
   filtering across the pipeline.
2. Duplicating packages and targets inside one graph (`py32f5xx-min-raw`,
   `boot-min`, split `board-base`, dual-mode `standalone_gate`, manual
   `if req.Name == "//bootloader"` dependency filtering, and cross-package option
   probing).

## Decision

1. **Unify VMake's execution model around `1..N` named build units.**
   - Every invocation runs a DAG of 1 or more **build units** (`BuildUnit`).
     Single-unit configurations (without `"units"`) normalize at the config layer to a
     single implicit `default` unit.
   - **Implementation note (2026-12-08):** build execution, project inspection
     (`InspectProject` + `ProjectInspection`), cached target declaration
     (`unitDeclarator`, one finalized declaration per package per build unit;
     a host package is redeclared once if its non-void targets require a different compiler-bound layout), strict validation
     (`validateUnitOptionsStrict` + `validateMultiUnitPlanStrict`), dependency
     checking (`CheckProjectDeps` with `-s` overrides and per-unit header
     boundary checks), `clean` (`RunCleanUnits`), and `install`
     (`installUnitPackages`) are unified across `1..N` build units. Single-unit
     output remains unchanged (and single-unit install writes directly to the
     prefix without an extra staging copy). `vmake query config <pkg>` supports
     multi-unit configs via `--unit` and `@<unit>:<pkg>`.
   - Explicit unit names match `^[a-z][a-z0-9_-]{0,31}$` and forbid reserved
     names `default`, `all`, `host`, `global`, and `shared`.
   - All units share one project-level container resolution, script AST/digest
     cache, materialized `SourceWorkspace` (`.vmake_deps`), `.vmake/vmake.lock`,
     and `build.Session` / `-j` worker budget.
   - Each unit owns an independent `*api.Package` graph instance with its own
     `root(s)`, `global` settings (toolchain, chip, build axes, `AddGlobal*Flags`,
     `CONFIG_*`), package option space (`entries`), and `SetProvidedLinkerScript`
     slot.
   - Packages cannot introspect which unit they belong to (no `UnitName()` or
     `HasUnit()` APIs); behavior varies strictly through explicit options and
     build axes. `build --unit` discovers upstream units before materializing
     the selected sources: choose cross-unit dependencies from configuration,
     not from a concrete build directory or how often `OnBuild` has run.
   - `BuildKey` remains purely content-addressed without `UnitID` (and includes
     cross-package options read by the package). `build.Session` deduplicates
     target execution by `(BuildKey, PkgName, TargetName)`, so standalone and
     multi-unit configs share incremental caches and host packages
     (`SetHostPackage(true)`) compile once across all units.
   - Multiple active units sharing a package must agree on its source
     commit/version, `PatchSetHash`, and any Kconfig `.config` written into the
     shared `SrcDir()`, or preparation fails explicitly.

2. **Delete `BuildSubGraph`; retain package-level `SetHostPackage(true)`.**
   - `BuildContext.BuildSubGraph` and all `SubGraphRoots`/re-entrant subgraph
     machinery are removed outright.
   - ADR-0005 `SetHostPackage(true)` remains as the transparent mechanism for
     external SDK containers to encapsulate internal host tools.

3. **Declare multi-unit topology and reuse in `configs/**/*.json`.**
   - Multi-unit configs declare a top-level `"units"` map (`version: "1"`,
     forbidding top-level `root`/`roots`/`global`/`entries`) and may declare an
     optional top-level `"shared"` object (`global` and/or `entries`, rejected in
     single-unit configs) for defaults shared across units; cross-unit profile
     reuse still goes explicitly through `extends`. Each unit only absorbs
     shared entries for packages reachable in its own graph, so a shared OTA or
     packaging policy can name `//bootloader`, `//firmware`, and SDK packages in
     one place without tripping unrelated units.
   - Static, acyclic `extends` (max depth 8, confined to `configs/**/*.json`)
     is supported at file level (same-kind only: single→single, multi→multi) and
     unit level (`units.<name>.extends` targeting a single-unit config only).
     Resolution follows a layered model (`shared` → `extends` → leaf `unit`:
     chained `"shared"` → unit-level `extends` → parent multi-unit
     `units.<name>` → current leaf `units.<name>`) with explicit `null` clearing
     inherited values, clearing `"shared"`, or removing inherited units
     (`units.<name>: null`).
   - CLI addresses unit options via `@<unit>:<opt>=<val>` and
     `@<unit>:<pkg>:<opt>=<val>` (forbidden in single-unit configs), and selects
     a unit closure via repeatable `--unit <name>`. Persistent mutations
     (`vmake config --set`/`--unset`) require an explicit `@<unit>:` prefix on
     multi-unit configs and write only to the leaf file; ephemeral `-s`
     overrides on build/inspect/query/check-symbols accept unprefixed broadcast
     at highest precedence across matching active units as well as `@<unit>:`.

4. **One-way cross-unit DAG via artifact-only `TargetOutput` / `UseTargetOutput`.**
   - Extend `TargetOutput` / `UseTargetOutput` with `@<unit>:<pkg>:<target>`
     (and optional output name). `AddDeps` rejects `@<unit>:` references;
     cross-unit wiring transfers only file inputs and never propagates headers,
     compiler flags, libraries, or linker scripts.
   - The unit DAG is derived automatically from cross-unit references during
     on-demand recursive `OnBuild` (with cycle detection, self-unit rejection,
     container `exports` visibility enforcement, host directionality, and
     forbidden test-target references). Declaration emits
     `$target_output(@<unit>:<canonical_pkg>:<target>[#<name>])`.
   - `vmake build -i` aggregates all installable units (`units.<name>.install`,
     default `true`) in one atomic install transaction, silently deduplicating
     identical content at the same path and failing on conflicting content.

## Considered Options

- **Keep `BuildSubGraph` and add config-file overrides for it.** Leaves the
  secondary build opaque to `inspect`, `config` TUI, `config check`, and
  `vmake.lock`, and preserves re-entrant scheduler complexity. Rejected.
- **Declare unit topology in `vmake.json` and activate units from `configs/*.json`.**
  Splits single-unit vs multi-unit SKU structure across two files and forces
  `vmake.json` edits whenever a product adds a specialized SKU topology (such as
  an external frozen bootloader). Rejected.
- **Expose `UnitName()` / `HasUnit()` to build scripts.** Encourages hidden
  `if unit == "bootloader"` branching inside reusable SDK packages and breaks
  cache sharing between standalone and multi-unit builds. Rejected.
- **Include `UnitID` in `BuildKey`.** Prevents standalone `bootloader.json` and
  multi-unit OTA configs from sharing `BuildDir`s and duplicates identical builds
  across units. Rejected.

## Consequences

- Every pipeline stage (`Configure`, `FilterDeps`, `Declare`, `BuildJob`,
  `Install`, `Clean`, `Inspect`, `Workbench`) operates over a slice of
  `BuildUnit`s with a single code path for 1 and N units.
- `build/vmake-build.json` (v2), `build/vmake-test.json` (v2) and
  `vmake inspect --json` (v1) remain unchanged for single-unit configs and gain
  additive `units[]` and per-target/per-inspection `unit` fields for multi-unit
  configs. `install/manifest.json` gains a top-level `units[]` and a per-package
  `units[]` attribution listing every unit that installed a file from that
  package (sorted); package entries stay one per package and are not duplicated
  per unit.
- `build/compile_commands.json` naturally retains multi-unit translation units
  via existing `(file, output)` keying.
- Existing `BuildSubGraph` fixtures (`test_data/07, 15, 16`) migrate to host
  packages or multi-unit fixtures; `hl-soc-sdk` and `hl-demo-clean` drop all
  shadow slices and dual-mode bootloader workarounds in one coordinated cutover.
