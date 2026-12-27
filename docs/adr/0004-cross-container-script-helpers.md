---
status: accepted
---

# Cross-container script helpers via explicit exports and AST-checked moduleFS

> **Refined by [ADR-0008](0008-orthogonal-recipe-and-source-store.md) and [ADR-0017](0017-v2-closed-loop-script-contract-and-positive-allowlist.md):** In VMake 2.0, package scripts enter via `Main(p *api.Package)` (replacing `OnRequire`), and `scriptfs` anchors relative paths to the consumer package's `RecipeDir()`.

## Context

VMake already allows a module container to share pure Go helper packages across
its own `build.go` files via `vmake.json` `script.module` and `script.root`.
However, an external SDK module container (for example, an MCU SDK providing
firmware layout and packaging helpers) cannot share those helpers with downstream
product containers. Consumers end up copying helper code into each product
repository or pushing logic into fragile shell scripts.

Direct source inspection of `github.com/traefik/yaegi v0.16.1` revealed four
hard constraints that shape any cross-container import mechanism:

1. Yaegi does not enforce Go's `internal/` package visibility rules.
2. `interp.srcPkg[importPath]` is a flat, interpreter-global cache keyed only by
   import path. Once package B transitively loads a private package C, a later
   direct import of C from package A hits the cache and bypasses
   `SourcecodeFilesystem` completely.
3. Yaegi ignores `//go:build` constraints and actively probes ancestor `vendor/`
   directories.
4. All imported script helpers execute inside the consumer's `scriptfs` instance
   (whose relative-path base is the consumer package's `SourceDir()`).

We also need cross-container script helpers to preserve ADR-0001/ADR-0002
container encapsulation, `~/.vmake/trust.json` trust gates, multi-SKU
`--locked --offline` reproducibility, and `vmake inspect` predictability.

## Decision

1. **Reuse the provider's `script.module` namespace.** Consumers import exported
   helpers under the provider's declared `script.module` path (e.g.
   `"hl-mcu-sdk/buildlib/pack"`). This keeps a single canonical import path
   across `go test`, `gopls`, internal self-tests, and external consumers, and
   avoids Go type splitting inside yaegi's `srcPkg` cache. Containers without
   non-empty `script.exports` or not listed in the consumer's `script.imports`
   are never mounted; conflicting or prefix-overlapping `script.module` values
   are rejected only when actually imported by an interpreter.
2. **Explicit opt-in on both sides (`script.exports` and `script.imports`).**
   - Providers declare exact package paths relative to `script.root` in
     `vmake.json` `script.exports` (`"."` for root; no recursion or wildcards;
     empty/omitted means all script helpers remain private). Non-empty
     `script.exports` requires non-empty `script.module`, and static validation
     rejects `..`, `vendor`, `internal`, duplicates, and `<x>/<x>` paths.
   - Consumers declare allowed external provider container IDs (from the same
     container's `modules`) in `vmake.json` `script.imports`.
3. **Two-layer boundary enforcement (static AST + runtime `moduleFS`).**
   - Before `i.Eval`, VMake parses imports (`go/parser.ImportsOnly`) across the
     `build.go` and every transitively imported helper, filtering `.go` files
     for the host platform via `go/build` (supporting `//go:build` and rejecting
     `package main`). Cross-container edges must target a container in the
     caller container's `script.imports`, pass trust checks, and hit
     `script.exports`; same-container edges enforce Go's `internal/` rules.
   - Only the authorized package/file set is exposed through `moduleFS`, which
     blocks all `vendor/` probes, returns `fs.ErrNotExist` for unauthorized
     paths, and keeps `EvalSymlinks` + `withinDir` containment checks.
4. **On-demand pre-resolution, trust gate, and lockfile reachability.**
   - Before evaluating a `build.go`, VMake scans its imports and pre-resolves
     `script.imports` containers only when unresolved external imports exist
     (recursively for transitive helper imports). Diamond constraint tightening
     reuses `Resolver`'s existing `knownConstraints` + `resetGraph()` full
     re-evaluation pass.
   - Every actually imported external container (including transitive and
     `DeclaredByRemote` path containers) must pass the existing `repo:<name>`
     trust check before `i.Eval`, preserving existing repo/tree lock boundaries.
   - `NeededContainers` is expanded to the union of active build-package
     containers and actually imported external script containers (including
     pure-helper containers with no `build.go`). They reuse `.vmake/vmake.lock`
     schema v2 `containers`, `deps *`, container-level `pkg link`, and
     `install/manifest.json`.
5. **Phase-wide asset and package-ID resolution.** `*api.Package` gains
   `ScriptModuleDir(modulePath)` and `ScriptModulePackage(modulePath, relPkg)`,
   available in `OnRequire` and all subsequent phases (including dry-run), so
   helpers can locate their own static assets and canonical package IDs without
   hardcoding consumer repo aliases.
6. **Action-level invalidation via `ScriptDigest` (`actionRecordVersion = 5`).**
   Editing a `build.go` or imported script helper never rotates `BuildDir`.
   Incremental `TargetVoid` actions record a comment-stripped canonical AST
   SHA-256 (`ScriptDigest`) over the package's Go script files and transitively
   imported helpers, allowing `vmake build --explain` to distinguish script or
   helper changes from `AddActionInput` changes. Non-Go assets must still be
   declared via `AddInputs`.

## Considered options

- **Prefix cross-container imports with `<repo>/<module>/...`.** Avoids module
  name collisions unconditionally, but diverges from the provider's own
  `script.module` and `go.mod`, breaks `go test`/`gopls` parity, and risks
  splitting types across two `srcPkg` entries in yaegi. Rejected.
- **Enforce `script.exports` in `moduleFS` alone.** Impossible in yaegi v0.16.1
  because `SourcecodeFilesystem` is caller-blind and `interp.srcPkg` bypasses
  the filesystem after the first load. Rejected.
- **Pre-resolve every container in `vmake.json` `modules` unconditionally.**
  Would fetch inactive SKU containers during `--offline` or lightweight
  inspection. Rejected in favor of `script.imports` + AST-triggered
  pre-resolution.
- **Rotate `BuildKey`/`BuildDir` when a helper changes.** Breaks VMake's
  invariant that comment/script edits do not rotate `BuildDir` and would
  needlessly recompile unaffected C/C++ object files. Rejected.

## Consequences

- Pure Go script helpers become a first-class, encapsulated, lockfile-tracked
  reuse mechanism across module containers without adding a Go toolchain
  dependency to VMake.
- Pure-helper containers (without any `build.go`) are supported by `vmake
  doctor`, `vmake.lock` v2, `pkg link`, `deps why <container>`, and `inspect
  --json` (`containers[].scriptModule` and `usages`).
- Upgrading `actionRecordVersion` from 4 to 5 triggers a one-time rebuild of
  existing cached actions on upgrade.
- Helpers remain restricted to pure Go interpretable by yaegi (no cgo,
  `//go:embed`, or external `go.mod` dependency graphs); tools requiring the Go
  compiler use host packages (ADR-0005).
