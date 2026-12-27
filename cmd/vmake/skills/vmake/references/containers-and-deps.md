# Module Containers, Packages & Dependencies

VMake separates **module containers** (versioning, distribution, trust, and checkouts declared in `vmake.json`) from **build packages** (directories containing `build.go`, identified by container + relative path and loaded lazily from roots without directory scanning).

## Package Types & Canonical IDs

| Type | Canonical ID / Manifest | Characteristics |
| --- | --- | --- |
| **Root Manifest** | `vmake.json` | Declares `roots`, `dev_roots`, `exports`, `repos`, `modules`, `sources`, `script`, and root-only `visibility` (unknown top-level fields rejected; required whenever external `modules`, `script.module`, `exports`, or `visibility` are used) |
| **Local Package** | `"//"` or `"//<rel/path>"` | Path relative to workspace root (e.g. `"//libs/math"`), loaded lazily from `roots` and `AddRequires*` |
| **Native Module Container** | `<repo>/<module>` (members `<repo>/<module>[/<rel/path>]`) | Git repo registered via `vmake repo add --native` (or `vmake.json` `repos`) with a root `build.go` and/or `vmake.json` (`vmake.json` required when root `build.go` is omitted or when declaring `exports`, `modules`, `sources`, `repos`, or `script`); intra-container `"//<rel/path>"` anchors to the owning container |
| **Registry Package** | `<repo>/<pkg>` (container `<repo>`) | Wrapper `build.go` under `$VMAKE_HOME/repos/<repo>/packages/<first-char>/<pkg>/`; declare `"<repo>": "*"` in `modules` and optional version constraint in `sources` |
| **Independent Upstream Source (`SetGit`)** | Any package calling `p.SetGit(...)` | Materializes under `.vmake_deps/src/<canonical-key>/src` via `SourceStore` as `ctx.SourceDir()`; locks in `vmake.lock` `sources` |
| **Local Source Link** | `.vmake/local.json` | `vmake pkg link <target> <git-worktree-root>` for native containers, registry packages, native `SetGit` members, or local `SetGit` packages |

All container/package path segments enforce a strict portable ASCII allowlist (`[A-Za-z0-9._-]`) per segment: empty/`.`/`..`, trailing dots, spaces, non-ASCII or other punctuation characters, and Windows reserved device names (`CON`, `PRN`, `AUX`, `NUL`, `COM1`–`9`, `LPT1`–`9`, with or without extensions) are rejected.

## Root Manifest (`vmake.json`)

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

- **`roots`**: entry package IDs (`"//"` or `"//<rel/path>"`). Defaults to `["//"]` when omitted and a root `build.go` exists; overridden by active config `"roots"`.
- **`dev_roots`**: local-only entry packages used when this container is the root workspace and `roots` is omitted; ignored when consumed externally.
- **`exports`**: optional 1-to-1 public package whitelist (`{"hal": "//drivers/hal"}`). When present, external consumers can only depend on or configure `<container>/<exportName>`; when omitted, all non-`internal/` members are importable.
- **`repos`**: optional self-contained native repo templates (`{"myrepo": {"native": "https://.../myrepo/{name}.git"}}`); global `$VMAKE_HOME/repos` overrides, and trust is still required (`vmake repo trust myrepo --url <template>`).
- **`modules`**: required external container map (`"*"` for registries, semver constraint or 40-hex commit SHA — string or `{"version": "..."}` — for native containers, or `{"path": "../sdk"}` for unlocked local path containers). Every external package or `script.imports` container referenced by a container must be declared in that container's `vmake.json` `"modules"`.
- **`sources`**: optional semver constraints or exact 40-hex commit SHAs for `SetGit` upstream sources.
- **`visibility`** (workspace root `vmake.json` only; ignored in external containers; invalid schemas fail closed everywhere with `VMAKE_E_VISIBILITY_CONFIG`):
  - **Schema**: required `default` (`"allow"` | `"deny"`), optional non-nested `groups` (`name -> []pattern`), and `rules` (`[{name, from, allow?, deny?}]`). Package patterns: exact (`//app`, `hl/sdk/sys`), subtree (`//board/...`, `hl/sdk/...`), `//...` (all local packages including `//`), `...` (all workspace packages), and `group:<name>`.
  - **Evaluation**: checked per active unit on post-`FilterDeps` direct edges (normalizing `AddRequires*`, `AddDeps`, `AddPrivateDeps`, `AddObjectInputs`, `UseRequires`, `UseTargetOutput`, cross-unit outputs, and `SetTest(true)` edges to `from -> to` package pairs; same-package edges exempt). With zero matching rules, local sources use `default` and remote sources are exempt; with matching rules, **every** matching rule must pass (`deny` beats `allow`; omitted `allow` checks `deny` only, while `allow: []` denies all).
  - **Enforcement & preflight order**: `build`, `rebuild`, `test`, `check-symbols`, `deps check`, and `config check` fail pre-compile with `VMAKE_E_VISIBILITY`; `inspect` (and `inspect --batch`) exits 0 with sorted `VMAKE_E_VISIBILITY` `error` diagnostics (`deps graph` omits visibility checks). Package-level edges are checked before source fetch/patches/lockfile/`build/` creation, and target-level edges right after `OnBuild` — a visibility rejection never writes `vmake.lock`, `build/compile_commands.json`, or build/test reports.

## Package Edges vs Target Edges & Architecture Boundaries

Declare unconditional or conditional package edges in `Main` (pure canonical package IDs only — never inline versions):

```go
p.AddRequires("//shell", "official/cjson")
p.AddRequiresIf(api.Any(api.Enabled("http"), api.Enabled("ws")), "//webclient")
p.AddRequiresBy("board", api.Case("evb", "//board/evb"), api.Case("sim"), api.Default("//board/common"))
```

- `AddRequires*` discovers and configures packages (visiting every branch during `Require`, then pruning per unit in `FilterDeps`), creating **no** target build edge; `AddSourceRequires*` materializes `SetGit` trees for `DepSourceDir` without activating the package's config or targets.
- Wire target build edges in `OnBuild` via `AddDeps`, `AddPrivateDeps`, `AddObjectInputs`, `UseRequires()`, or `UseTargetOutput` (`"helper"` = same-package target; `"//shell:lib"` or `"//shell"` = cross-package).
- Builds and `vmake deps check` (`--json`, `--unit`, `--locked`, `--offline`, `-s`) reject:
  1. Package-level and target-level cycles (including cross-package reverse target cycles).
  2. Go-style `internal/` violations outside `internal`'s parent subtree.
  3. Non-test dependencies on `SetTest(true)` targets and invalid `AddObjectInputs` targets/platforms/missing direct `AddRequires`.
  4. Cross-package `../` file paths, headers outside reachable `AddPublicIncludes` / `StagingDir()/include` (`AddPrivateDeps` cuts off Hop-2+ headers; `AddObjectInputs` grants none), and direct `#include`s from transitive-only dependencies.
  5. Root `vmake.json` `visibility` violations.

## Version Constraints, `vmake.lock` (v2) & `pkg link`

- **Semver operators**: `>=`, `>`, `<=`, `<`, `=`, `~`, `"*"` (`>=`/`>` major-lock when major > 0; bare version means `>=`; prereleases match only same-`major.minor.patch` prerelease constraints). Diamond constraints intersect and pick the highest tag; versionless `SetGit`/registry packages lock default-branch `HEAD`.
- **Incremental multi-SKU lock (`lockfileVersion: 2`)**: `.vmake/vmake.lock` separates `containers` and `sources`. Normal builds, `deps sync`, and `deps update` retain entries for inactive SKU configs (and `--locked` tolerates them); prune unused entries explicitly with `vmake deps prune` (or `--prune`). Incompatible `lockfileVersion` files are never overwritten automatically. Pin exact versions/40-hex commits in `.vmake/project.json` via `vmake deps pin <pkg>@<ver|commit>` (`deps unpin` removes).
- **Local source links (`vmake pkg link <target> <path>`)**: `<path>` must be an independent Git worktree root. Stored in `.vmake/local.json` (gitignored); ignores lock/pins/tags/constraints and compiles uncommitted edits directly without commits, tags, or `deps update` (rejects `AddPatches` and explicit `deps update <pkg>` / `deps pin <pkg>` while linked). `vmake pkg unlink <target>` restores `vmake.lock` resolution on the next build.

## Catalog Discovery & Repository Trust

```bash
vmake pkg search tls --details              # Search trusted repos (--for-project adds cached/locked/installed state)
vmake pkg show official/zlib                # Metadata, versions, dependencies, AddRequires snippet
vmake repo add [--native] <name> <url>      # Register registry or native ({name} template) repo
vmake repo trust <name> [--url <url>]       # Bind trust to exact repo/template URL in $VMAKE_HOME/trust.json (v2)
vmake ext add <name> <url> && vmake ext trust <name>
vmake ext provision <name>                  # Pre-install current-host toolchains declared in trusted extension
```

- `pkg search` / `pkg show` are strictly read-only; for native repos they inspect containers already cached in the project (including `vmake.json`-only containers without a root `build.go`).
- **Fail-closed URL trust (`trust.json` v2)**: script and plugin execution require an exact non-empty URL match (`repo:<name>` or `extension:<name>`). Missing/unreadable `origin` URLs or mismatched URLs fail closed. `VMAKE_TRUST_ALL=1` works only with an existing absolute `VMAKE_HOME` distinct from `$HOME/.vmake` (printing a stderr warning) and errors otherwise. Credentialed URLs are redacted in logs, errors, and `cache list`, while `.vmake/vmake.lock` and `install/manifest.json` retain raw URLs for restoration.
