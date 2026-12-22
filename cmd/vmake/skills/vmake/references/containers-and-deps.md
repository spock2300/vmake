# Module Containers, Packages & Dependencies

VMake 2.0 separates **module containers** (distribution, versioning, and git checkouts declared in `vmake.json`) from **build packages** (any directory with a `build.go`, identified strictly by container + relative path and loaded lazily on demand — no directory scanning).

## Package Types & Canonical IDs

| Type | Canonical ID / Manifest | Characteristics |
| --- | --- | --- |
| **Root Manifest** | `vmake.json` | Declares `roots`, `dev_roots`, `exports`, `repos`, `modules`, `sources`, and optional root-only `visibility` |
| **Local Package** | `"//"` (root) or `"//<rel/path>"` | Identified strictly by path relative to the workspace root (e.g. `"//libs/math"`, `"//apps/cli"`). Loaded lazily from `roots` and `AddRequires` |
| **Native Module Container** | `<repo>/<module>` (members `<repo>/<module>[/<rel/path>]`) | Git repo registered via `vmake repo add --native`; no root `build.go` is required. Members load lazily by path; intra-container references use `"//<rel/path>"` which resolves inside the same container |
| **Registry Package** | `<repo>/<pkg>` (container `<repo>`) | Wrapper `build.go` under `~/.vmake/repos/<repo>/packages/<first-char>/<pkg>/`; declare `"<repo>": "*"` in `vmake.json` `modules`, and optional source constraint in `sources` |
| **Independent Upstream Source (`SetGit`)** | Any local, native, or registry package calling `p.SetGit(...)` | Orthogonal to container identity: all `SetGit` sources materialize under `.vmake_deps/src/<canonical-key>/src` (with sibling `state.json`) via `SourceStore` and expose that path as `ctx.SourceDir()`; no local `src` symlinks are created; versions/commits lock in `vmake.lock` `sources` |
| **Local Source Link** | `.vmake/local.json` | `vmake pkg link <target> <git-tree>`; supports native containers, registry packages, native `SetGit` members, and local `SetGit` packages (`//...`). Ignores version/lock/constraints while linked; `pkg unlink` restores lock resolution |

## Root Manifest (`vmake.json`)

Multi-package workspaces and projects with external dependencies declare a root `vmake.json`:

```json
{
  "roots": ["//apps/firmware"],
  "modules": {
    "official": "*",
    "myrepo/sdk": ">=1.2.0"
  },
  "sources": {
    "official/zlib": ">=1.2.11"
  }
}
```

- **`roots`**: entry package IDs (`"//"` or `"//<rel/path>"`). Optional when a root `build.go` exists (defaults to `["//"]`). Active configuration `"root"`/`"roots"` overrides this when set.
- **`dev_roots`**: local-only entry packages active when this container is opened as the root workspace and `roots` is omitted (for example SDK internal self-tests); ignored when another project consumes the container externally.
- **`exports`**: optional container public surface whitelist (`{"publicName": "//internal/rel"}` or `{"publicName": {"target": "//internal/rel", "catalog": false}}`, 1-to-1). When present, external consumers may only depend on or configure listed export names (`<container>/<publicName>`); unlisted members remain private to the container. Setting `"catalog": false` keeps the export importable while omitting it from `vmake config`'s unwired `◌` module catalog. When `exports` is omitted, all non-`internal/` members remain directly importable.
- **`repos`**: optional self-contained native repository declarations (`{"myrepo": {"native": "https://.../myrepo/{name}.git"}}`), allowing projects to build without prior global `vmake repo add --native` (global `~/.vmake/repos` still overrides; trust is still required and bound to `(repo, url-template)` via `vmake repo trust <name> --url <template>`).
- **`modules`**: external containers required by this module and their version constraints (`"*"` for registry repositories, semver constraints for native containers, or object form `{"version": ">=1.2.0"}` / `{"path": "../sdk"}` for local path containers that do not lock in `vmake.lock`). A native container does **not** need a root `build.go`; consumers can require `"myrepo/sdk/hal"` directly as long as `"myrepo/sdk"` is declared in `modules`.
- **`sources`**: optional version constraints for independent `SetGit` upstream sources (registry packages, local `SetGit` packages, or native `SetGit` members).
- **`visibility`** (root `vmake.json` only; parsed and ignored in non-root containers): optional package-level dependency policy with required `default` (`"allow"` | `"deny"`), optional non-nested `groups` (`name -> []pattern`), and `rules` (`[{name, from, allow?, deny?}]`). Patterns are package-level only: exact (`//app`, `hl/sdk/sys`), subtree (`//board/...`, `hl/sdk/...`), `//...` (all local packages including `//`), `...` (all workspace packages), and `group:<name>` in rules. Unknown fields or invalid schemas fail closed everywhere with `VMAKE_E_VISIBILITY_CONFIG`. Evaluated per active unit on post-`FilterDeps` edges (normalizing `AddDeps`/`AddPrivateDeps`/`AddObjectInputs`/`UseRequires`/`UseTargetOutput`/cross-unit target outputs and `SetTest(true)` targets to package pairs; same-package and cross-unit same-package exempt; no transitive closure). When no rule matches `from`, local sources use `default` while remote sources are default-exempt; when one or more rules match `from`, every matching rule must pass (AND; `deny` wins over `allow`; omitted `allow` checks `deny` only while `allow: []` denies all targets; no fallback to `default`). Blocking commands (`build`, `rebuild`, `test`, `check-symbols`, `deps check`, `config check`) fail pre-compile with `VMAKE_E_VISIBILITY`; query commands (`inspect`, `inspect --batch`, `query`) preserve complete data and attach error diagnostics sorted by `(unit, from, to, rule)` while exiting 0. For `build`/`rebuild`/`test`, package-level edges are checked after active unit configuration (`OnConfig`/`OnConfigureDeps` may run) and before source materialization, patches, lockfile write, `build/` creation, `compile_commands.json` removal, compilation/install, or report persistence; target-level edges are checked right after `OnBuild` declaration and before lockfile write, `build/` creation, `compile_commands.json` removal, compilation/install, and report persistence. Configuration identity is staged in memory before preflight callbacks without writing the report, so a preflight timeout/SIGINT still finalizes with full config identity; a visibility rejection returns before `Bind`/`Finish` and leaves previous reports and `build/compile_commands.json` untouched. Target-level checks may need local/SetGit layout or source preparation and `OnBuild` to run; `rebuild` may still run `OnClean`/clean the active `BuildDir` before the check, and command setup still creates `.vmake/_locks/project.lock`, the cache lifecycle lock, and initializes `.gitignore` if missing. With `--install`, an invalid `--prefix` path/ownership target is rejected read-only before preflight (before source materialization/`OnBuild`); visibility rejection skips full install-prefix preparation and defers pending interrupted-install recovery to the next non-visibility failure or completed install.

## Dependencies: `AddRequires` vs `AddDeps`

Declare static package dependencies with `p.AddRequires(...)` or conditional ones with `p.AddRequiresIf(...)` or `p.AddRequiresBy(...)`, and wire target build edges in `OnBuild`. `AddRequires` accepts **pure package IDs only** (no inline version constraints — put constraints in `vmake.json` `modules`/`sources`):

```go
p.AddRequires("//shell", "//wifi", "official/cjson")
p.OnBuild(func(ctx *api.BuildContext) {
    ctx.Target("firmware").SetKind(api.TargetBinary).
        AddFiles("src/*.c").
        UseRequires() // Equivalent to AddDeps("//shell:*", "//wifi:*", "official/cjson:*") for active requires
})
```

- **Canonical target references**: In `AddDeps`, a bare name (`"helper"`) always means a same-package target; cross-package references always use a canonical package path (`"//shell"`, `"//shell:lib"`, `"official/cjson"`, `"official/cjson:*"`). Inside a native container, `"//<rel/path>"` resolves to a sibling package inside that same container.
- **Package edge vs target edge**: `AddRequires` resolves and fetches the package into the graph, creating no target build edge; `AddDeps`/`UseRequires()` creates the ordering, linking, and public-propagation edge.
- **Patches**: `AddPatches`/`SetPatches` apply to remote packages and local `SetGit` trees; ordinary local sources reject patches.

## Conditional dependencies

```go
p.AddRequiresIf(api.Any(api.Enabled("http"), api.Enabled("websocket")), "//webclient")
p.AddRequiresBy("board", api.Case("evb", "//board/evb"), api.Case("virtual"), api.Default("//board/common"))
```

Declare options in `OnConfig`. Declare dependency rules in `Main`, not in callbacks. VMake discovers every referenced package, validates every branch against the option schema, then filters per build unit. Only packages reachable from selected roots through matching edges participate. Editing an unreachable package does not itself make the package reachable.

## Enforced Go-Style Architecture Boundaries

Builds (`build`/`rebuild`/`test`) and `vmake deps check` reject:

1. **Package-level and target-level cycles**, including cross-package reverse target edges (`pkgA:t1 -> pkgB:t2` plus `pkgB:t3 -> pkgA:t4`), reporting minimal cycle chains.
2. **`internal/` visibility violations**, where any local package or native container member path containing an `internal` directory segment is imported outside the subtree rooted at `internal`'s parent.
3. **Target edge & object-input rules**, rejecting non-test explicit dependencies on `SetTest(true)` targets (`test-dependency`) and invalid `AddObjectInputs` (`invalid-object-input` for non-`TargetObject`, wildcards/bare packages, or declaration on targets other than `TargetObject`/`TargetStatic`; `missing-dependency` when a cross-package object input lacks a direct `AddRequires`; `host-dependency` on host/target mismatches).
4. **Cross-package path reaches and private/undeclared `#include`s**, ensuring packages do not reach into sibling/parent package directories via `../` (same-package `AddFiles(t.UseTargetOutput(...))` is allowed while cross-package `AddFiles` is rejected), cross-package headers belong to compile-surface-reachable dependencies' `AddPublicIncludes` or `InstallDir/include` (`AddPrivateDeps` cuts off Hop-2+ headers and `AddObjectInputs` grants no header access), and direct source `#include`s come from direct `AddDeps`/`AddPrivateDeps`/`UseRequires` dependencies (verified via `.d` depfiles when built and static `#include` scanning on cold trees).
5. **Root `vmake.json` `visibility` policy**, enforcing layered package dependency rules on active post-`FilterDeps` edges (reported as structured `kind: "visibility"`, `code: "VMAKE_E_VISIBILITY"` issues with `unit`, `from`, `to`, `rule` in `vmake deps check --json`).

Use `vmake deps graph`, `vmake deps why <pkg|pkg:target>`, and `vmake deps check` (supporting `--json`, `--locked`, `--offline`, `-s`) to inspect and audit the unified graph. `deps graph --targets` annotates non-public target edges (`private`, `object-input`) in `text`/`dot`/`mermaid` and reports `targetEdges[].kinds` in `--json`; `deps why` reports edge kinds per hop and distinguishes unreferenced on-demand targets (`SetDefault(false)`) from active or cross-unit activated ones. On multi-unit configs, `deps graph`/`deps why` project each active unit with `@<unit>:` node prefixes (JSON adds `units[]`), accept `--unit` to select a unit closure, and `deps why` also accepts an `@<unit>:<pkg|pkg:target>` query; single-unit output is unchanged.

## Version Constraints & `vmake.lock` (v2)

- **Operators**: `>=`, `>`, `<=`, `<`, `=`, `~`, and `"*"` (any stable version). `>=`/`>` are major-locked when major > 0; `<=`/`<` are not. Prereleases match only when the constraint pins a prerelease of the same `major.minor.patch`. A bare version means `>=`; exact selection requires `=`.
- **Diamond resolution**: When multiple modules constrain the same container, VMake intersects all constraints across the diamond and selects the highest satisfying tag. A container with no usable tags fails with `no valid versions found for <container>`; a package version mismatch fails with `no version matching [<constraints>] for <name> (available: [<versions>])` (a single `SelectVersion` constraint omits the brackets).
- **Default-branch tracking**: Registry packages and local/native `SetGit` packages without declared versions track the default branch and lock its resolved `HEAD` commit, omitting the empty `version` field.
- **Unsupported lock version**: `deps sync` never converts or overwrites an incompatible lock. To resolve anew, move it aside first, then run `vmake deps sync` from the project root. Versions may change. `clean --all` and `distclean` skip `OnClean` in this case and leave the lock untouched.
- **Lockfile schema**: `.vmake/vmake.lock` uses `lockfileVersion: 2` with separate `containers` (native/registry container versions & commits) and `sources` (independent `SetGit` packages). Multi-SKU projects share one `vmake.lock` incrementally: normal builds, `vmake deps sync`, and `vmake deps update` retain lock entries belonging to inactive configurations (and `--locked` tolerates them); run `vmake deps prune` (or `--prune` on `deps sync`/`deps update`) to remove unused entries.
- **Project pins**: Managed via `vmake deps pin <pkg>@<ver|commit>` (`pins` in `.vmake/project.json`) and `vmake deps unpin <pkg>`.

## Local Source Development (`pkg link` / `pkg unlink`)

- `vmake pkg link <target> <path>` (run in the consuming project) records the link in `.vmake/local.json` (machine-local, never committed), builds from that local git worktree as an `InPlace` source, and removes any existing `.vmake_deps/src/<canonical-key>/{src,state.json}` while keeping `.vmake_deps/out/` and sibling sources. The path must itself be an independent Git worktree root; an ordinary subdirectory of an enclosing repository is rejected (a nested repository or linked worktree root is valid).
- Supported targets: native containers (`<repo>/<module>`), registry packages (`<repo>/<pkg>`), native `SetGit` members (`<repo>/<module>/<path>`), and local `SetGit` packages (`//<path>`).
- Native container links supply `vmake.json`, member `build.go`s, `OnConfig` options, and flags/defines from the link tree; registry and `SetGit` source links keep the wrapper `build.go` and replace only the upstream source.
- While linked, lock/pin versions, tags, and constraints are ignored, and uncommitted edits are compiled directly — **no commit, tag, version bump, or `vmake deps update` is required to test**. Check active links with `vmake pkg list` (`Source links:`), `vmake deps status`, or `vmake inspect --no-targets` (`linked: true`, version `0.0.0-local`).
- An explicitly named linked package is rejected by `deps update` and `deps pin`; bare `vmake deps update` keeps linked packages' existing lock entries unchanged.
- `vmake pkg unlink <target>` removes the link; the next build uses the existing `vmake.lock` entry when present (otherwise resolves and writes one), and untagged linked HEADs are not selected. Run `vmake deps update <target>` only if you want to re-resolve newer versions before building.

## Package Discovery & Repository Trust

```bash
vmake pkg search tls --details         # Search names, descriptions and licenses in trusted repositories
vmake pkg show official/zlib           # Package metadata, versions and AddRequires snippet
vmake repo add <name> <url>            # Register a registry package repository
vmake repo add --native <name> <url>   # Register a native VMake repository
vmake repo update <name>               # Pull latest definitions for a registry repository
vmake repo trust <name> --url <template> # Trust a repository (or manifest-declared repo URL)
vmake ext add <name> <url>             # Add an extension repository (plugins/toolchains)
vmake ext trust <name>                 # Trust an extension and its future updates
vmake ext provision <name>             # Install toolchains declared for the current host
```

- `pkg search` matches repository/package names by default; `--details` reads `build.go` only for trusted repositories and also matches description, license, and latest version. `--for-project` adds cached/locked/installed status (installed status reads the default `<project>/install/manifest.json`, so custom `--prefix` installs are not detected). Native repositories only expose packages already cached in the current project; native sub-packages are read through their parent package. Neither `pkg search` nor `pkg show` writes an index or cache.
- Trust is bound to repository identity (`kind:name` and exact non-empty origin URL or native URL template), not a commit; trust survives new commits and `deps update`. Native repositories do not use `repo update`.
- Trust fails closed: an empty/missing origin URL, a mismatched URL, or a legacy record without a URL is untrusted. `vmake repo trust` without an origin fails; re-trust with `vmake repo trust <name> --url <origin-url>` (explicitly trusting a manifest-declared repo works without a global entry). Legacy trust files are read-only and never rewritten automatically on verification. Extension repos also require a readable non-empty origin; fix the origin or re-add the extension before `vmake ext trust`.
- `VMAKE_TRUST_ALL=1` is test/CI-only and is honored only together with an existing absolute isolated `VMAKE_HOME` different from `$HOME/.vmake`; it prints a one-time stderr warning. Without that isolation trust checks return an error. `VMAKE_HOME` selects the storage root (`repos/`, `extensions/`, `toolchains/`, `trust.json`, default `cache/`) and `VMAKE_CACHE` still overrides cache; keep both under temporary paths in tests.
- Package/container IDs and source keys use portable path segments: empty/`.`/`..`, backslashes, control characters, Windows-invalid characters (`<>:"|?*`), trailing dots/spaces, and Windows reserved device names (CON/PRN/AUX/NUL/COM1-9/LPT1-9) are rejected on every platform. Repository URLs with embedded credentials are redacted in logs, errors, cache metadata/listing, and inspect/manifest display, while git still receives the original URL; lock/manifest files may retain sensitive URLs.
