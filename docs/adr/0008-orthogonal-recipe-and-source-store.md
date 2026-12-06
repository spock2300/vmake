# ADR-0008: Orthogonal RecipeDir and SourceStore Layout

- **Status:** Accepted
- **Date:** 2026-12-06
- **Supersedes:** DD-19, DD-41 (`SourceWorkspace` / `SourceDisposition` / `packageLocation`)

## Context

Previously, source placement and materialization were spread across `pkg/pipeline/location.go`, `pkg/pipeline/source_workspace.go`, and `pkg/repo/source.go`, driven by a Cartesian product of `SourceKind` (`local`, `native`, `registry`) × `HasOwnGit()` × four `SourceDisposition` states (`Unlinked`, `Linked`, `ContainerLinked`, `ContainerLinkedOwnGit`) × `ContainerLocalPath`.

This produced:
- Six overlapping directory fields (`OwnerTreeRoot`, `PackageRoot`, `BuildRoot`, `SourceTree`, `ThirdPartyRoot`, `TreeRoot`) plus `.vmake_deps` path concatenation inside `pkg/pipeline`.
- Three distinct on-disk materialization layouts (`.vmake_deps/<repo>/<owner>/src`, `.vmake_deps/<repo>/<owner>/third_party/<memberDir>/src`, and `.vmake_deps/local/<memberDir>/src`).
- A managed `<pkgDir>/src` symlink created inside local `SetGit` package directories, polluting working trees and requiring Windows symlink guards.

## Decision

1. **Model every package orthogonally with `RecipeDir ⊥ SourceSpec`**:
   - `RecipeDir` is the directory containing `build.go`.
   - `SourceSpec` has exactly two kinds, carried by one struct with a `Kind` discriminator (fields that do not apply to the selected kind are ignored):
     - `InPlace{Dir}`: plain local packages, local-path containers, and any `vmake pkg link` target.
     - `Git{Key, URLs, Version, Ref, Commit, PatchHash, Submodules, Refresh, ResolveOnly, Offline}`: any external container or `SetGit` independent upstream source.

2. **Deepen `pkg/repo` into `SourceStore`**:
   - `SourceStore` owns all `.vmake_deps/` path derivation, materialization, shared Git object caching (`~/.vmake/cache/git/`), per-tree locking (`tree_*.lock`), shallow-clone fallbacks, patch restoration, `state.json` identity, and cleanup (`ReleaseSource`, `ReleaseOutputs`, `ReleaseAll`, `ReleaseOutputsAll`).
   - Narrow interface: `Materialize(SourceSpec) -> (SourceHandle{Root, Dir, URL, Commit, Materialized}, error)`, `WouldMaterialize(SourceSpec) -> bool`, `Release(key, mode)`.

3. **Unify `.vmake_deps/` layout (clean switch, no legacy migration layer)**:
   - All materialized Git trees live under `.vmake_deps/src/<canonical-key>/src` with sibling `.vmake_deps/src/<canonical-key>/state.json`.
   - All remote per-build outputs live under `.vmake_deps/out/<canonical-key>/<keyDir>/{build,install}`.
   - Local `SetGit` packages materialize under `.vmake_deps/src/local/<memberDir>/src` and expose that path directly via `ctx.SourceDir()`; VMake no longer creates `<pkgDir>/src` symlinks inside local package directories.
   - `pkg/pipeline/location.go`, `pkg/pipeline/source_workspace.go`, and `SourceDisposition` are deleted; `pkg/pipeline` performs zero `.vmake_deps` path concatenation, and `pkg/pipeline/layout.go` is solely responsible for build keys and build/install directories.

## Consequences

- **Positive**:
  - `pkg/pipeline` drops ~780 lines of path-derivation and disposition-branching code.
  - `pkg link` is simply `SourceSpecInPlace` with zero special-case disposition states.
  - Local `SetGit` packages no longer require symlink support or `.gitignore` entries for a synthetic `src/` link.
- **Tradeoffs**:
  - Clean on-disk layout switch under `.vmake_deps/`: existing `.vmake_deps` directories from older layouts are ignored and fresh trees materialize under `.vmake_deps/src/` on next build (sharing the existing `~/.vmake/cache/git/` object cache).
