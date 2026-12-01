# Third-Party Package Dependencies

Demonstrates depending on and consuming remote packages - the core package management workflow.

## vmake.json

```json
{
  "modules": {
    "official": "*"
  },
  "sources": {
    "official/zlib": ">=1.2"
  }
}
```

## build.go

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("official/zlib")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("zlib_test").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddDeps("official/zlib")
	})
}
```

## What This Demonstrates

- **`vmake.json` `modules` & `sources`** - Declare external containers and version constraints
- **`p.OnRequire`** - Require phase hook (Phase 1 and Phase 3 FilterDeps)
- **`ctx.AddRequires("repo/name")`** - Declare pure package ID dependency (no inline version string)
- **`ctx.Target(...).AddDeps("repo/name")`** - Link against package in target

## Prerequisites

- Git on PATH for the registry clone and package source checkout
- Network access for the first clone (later builds reuse the downloaded working trees and `.vmake/vmake.lock`)
- The package repository registered and trusted. Repositories are **not** built in — a fresh install has none (`vmake repo list` prints `No repositories found`). The repo name in `AddRequires("official/zlib")` must match the name you registered:

```bash
# Could be any name; "official" is the convention used by this example.
vmake repo add official <your-registry-url>    # `official` is the local name you choose

# Confirm trust if you skipped the interactive prompt; records the repository identity in ~/.vmake/trust.json.
vmake repo trust official
```

`vmake repo add` clones the registry and, on a TTY, offers to trust its `build.go` scripts (they run with full system access). On a non-TTY stdin (CI, piped input) the prompt is skipped and trust is not recorded; the first build then fails with `its build.go scripts are not trusted; run 'vmake repo trust official' after reviewing the repository`. Use `--yes`/`-y` or `VMAKE_TRUST_ALL=1` in CI. Trust is per repository: `vmake repo update` and new commits keep the existing trust.

## How It Works

1. **Phase 1 (OnRequire)**: `AddRequires` registers `"official/zlib"` (a pure package ID; the `>=1.2` constraint lives in `vmake.json` `sources`) for graph discovery. Top-level packages (registry and native) are resolved eagerly; native sub-packages load only when depended on.
2. **Phase 2 (OnConfig)**: Build options are defined and resolved via `OnConfig` callbacks.
3. **Phase 3 (FilterDeps)**: After config is resolved, `OnRequire` runs **again** with this package's `entries.<pkg>.options` values plus resolved global option values, recomputing the dependency list. This enables option-conditional dependencies.
4. **Phase 4 (OnBuild)**: Targets create the build-graph edge with `AddDeps("official/zlib")` or `UseRequires()`; `AddRequires` alone does not create the target edge. The scheduler links the library and propagates public includes automatically.

## Version Constraint Syntax

| Syntax | Meaning |
|--------|---------|
| `>=1.2` | Version 1.2 or higher, same major (major-locked when major > 0) |
| `<=1.2` | Version 1.2 or lower |
| `>1.0` | Higher than 1.0, same major |
| `<2.0` | Lower than 2.0 |
| `~1.2.0` | Pessimistic (>=1.2.0, <1.3.0) |
| `=1.2.0` | Exact match |

Constraints are parsed by `ParseConstraint` in `pkg/api/semver.go`: **one operator plus one version**, where missing minor/patch components default to 0 (`1.2` parses as `1.2.0`). Compound ranges such as `>=1.2 <2.0` are not supported — use one constraint per `vmake.json` entry. Constraints belong in `vmake.json` (`modules`/`sources`), never in `AddRequires`: adding a version there fails as an invalid package reference. A bare version in a constraint is `>=`; exact selection requires `=`. Prereleases still need a pinned prerelease, as described below.

The **highest satisfying version** is selected. For package-declared version maps, all constraints must match (`SelectVersionMulti`). Native tag selection also evaluates every constraint and picks the highest satisfying tag, so a lower tag that satisfies the intersection is not rejected in favor of an earlier constraint. Prereleases are excluded unless a constraint pins that same `major.minor.patch` prerelease — a `>=1.2.0-rc1` constraint admits `1.2.0-rc2`, but not `1.2.1-rc1`.

Project-wide version or commit pins in `.vmake/project.json` (`pins.<pkg>`, set via `vmake deps pin <pkg>@<ver|commit>`) take precedence over latest matching tags and are shared across all project configurations. `.vmake/vmake.lock` records the resolved versions and commits and survives until `vmake deps update`.

## Package Repository

```bash
# List available repositories
vmake repo list

# Add custom package repo (offers to trust its build.go scripts at add time)
vmake repo add mylib https://github.com/user/mylib.git

# Trust management (remote build.go runs with full system access; updates stay trusted)
vmake repo trust mylib
vmake repo untrust mylib
```

Resolved versions and commits are pinned into `.vmake/vmake.lock` — commit it for reproducible builds; `vmake deps update` re-resolves.

## Consuming a Package

After adding to `OnRequire`:
- `AddDeps("official/zlib")` on target links against it
- Auto-includes include dirs
- Auto-links libraries
- Works for static and shared builds

## Third-Party Package Definition

A package must define metadata:

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) {
		p.SetGit("https://github.com/madler/zlib.git")
		p.AddVersion("1.2.13", "v1.2.13")
		p.SetDescription("A massively multi-threaded portable C library")
		p.SetLicense("Zlib")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("zlib").
			SetKind(api.TargetVoid).
			AddProvidedLibs("z").
			SetBuildFunc(func(p *api.Package) error {
				p.CMakeConfigure()
				p.CMakeBuild()
				p.CMakeInstall()
				return nil
			})
	})
}
```

## Module Container Members

A nested `build.go` inside a **native** module container (`<repo>/<module>`) is a build package named `<repo>/<module>/<rel/path>`, with its own options, targets, and build directories. Declare the container constraint in `vmake.json` (`"modules": {"subtest/mother": ">=1.0.0"}`) and require any member package directly — a native container does **not** need a root `build.go`:

```go
ctx.AddRequires("subtest/mother", "subtest/mother/sub_a")
```

Container members load lazily: their `build.go` is interpreted only when depended on. Inside a native container, member scripts reference sibling packages with `"//<rel/path>"` (`ctx.AddRequires("//sub_b")`, `AddDeps("//sub_b:utils_b")`), which resolves within that same container. A working example lives in `test_data/25_subpackage`. See `SKILL.md - Module Containers & vmake.json`.

## Conditional Dependencies

`OnRequire` can depend on options. This works because `OnRequire` runs twice — the second pass (Phase 3 `FilterDeps`) sees the user's package entry values. During the first pass (nil config) direct reads like `ctx.Bool(...)` are **build errors** — use the discovery-aware `ctx.When(...)` (returns `true` on the first pass):

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.Option("use_ssl").SetType(api.OptionBool).SetDefault(false)
})

p.OnRequire(func(ctx *api.RequireContext) {
    ctx.AddRequires("test_build/mathlib") // always needed (constraint in vmake.json)

    if ctx.When("use_ssl", true) {
        ctx.AddRequires("official/openssl") // only when use_ssl=true
    }
})

p.OnBuild(func(ctx *api.BuildContext) {
    ctx.Target("app").
        SetKind(api.TargetBinary).
        AddFiles("src/*.c").
        AddDeps("test_build/mathlib")
    // AddDeps("official/openssl"), or call UseRequires() to wire all active requires
})
```

**Graph-membership rule:** pass 2's returned list replaces the package's dependency edges. Dropping an edge is fine — the package remains in the resolved graph but becomes unreachable/not needed, so it is excluded from the build unless another root reaches it. Adding one is accepted only when the package is already in the resolved graph (for example because another package requires it); a dependency that first appears in the FilterDeps pass otherwise fails with `dependency ... not found in dependency graph`. Hoist the unconditional `AddRequires` out of the guard. See `SKILL.md - OnRequire Two-Phase Execution`.

## AddDeps After FilterDeps

`AddDeps` uses the **final post-FilterDeps dependency list**. Target edges are expanded at build-graph time over packages that survived `FilterDeps` and the BFS from local roots. If `FilterDeps` pruned a package (or it became unreachable from the roots) while a target still references it, the build fails at build-graph time:

- `AddDeps("official/x")` → `package not found in build graph: official/x`
- `AddDeps("official/x:target")` → `dependency not found: ...`

Keep `OnRequire` and target dependencies consistent.

## Where Files Land

- Registry clone: `~/.vmake/repos/<repo>/`; trust: `~/.vmake/trust.json` (repository-identity records)
- Shared object cache + locks: `~/.vmake/cache/git/<urlhash>.git/` (content-addressed, one bare repo per upstream URL) and `~/.vmake/cache/_locks/` (`VMAKE_CACHE` overrides the cache root; `VMAKE_GIT_CACHE=off` disables the cache)
- Working tree and outputs: `.vmake_deps/<repo>/<pkg>/{src,out/<memberDir>/<keyDir>}` (shallow depth-1 tree)
- Pins: `.vmake/project.json` (`pins`; `.vmake/vmake.lock` records the resolved versions and commits)

## Key Points

- Package refs use `/`: `repo/name`
- Version constraints use semver syntax (`>=`/`>` are major-locked when major > 0); one operator plus one version, no compound ranges
- `AddDeps("official/zlib")` auto-links; no need for manual `-lz`
- `OnRequire` runs twice: first with nil config (Phase 1), then with this package's entry option values plus resolved global option values (Phase 3 `FilterDeps`)
- Option-conditional deps work because FilterDeps has resolved package entry values
- `AddDeps` uses the final dependency list from `FilterDeps`; a pruned package referenced by `AddDeps` fails at build-graph time
- Remote packages are resolved from `.vmake/vmake.lock` entries, with project pins in `.vmake/project.json` taking precedence (run `vmake deps update` to re-resolve)
- Native sub-packages load lazily and use full `parent/sub` names; registry wrappers have none

## Running / Verifying

```bash
vmake repo list    # "Repositories:" with "official (registry, N packages)" after the bootstrap above
vmake build        # resolves + downloads + builds; ends with "Build succeeded: ..." and writes .vmake/vmake.lock
vmake query        # dependency tree including official/zlib (with version for native packages)
vmake deps status  # shows official/zlib version, commit, pin, working tree and cache state
```

## See Also

- references/api.md - RequireContext, Package metadata
- SKILL.md - Dependencies
- SKILL.md - Module Containers & vmake.json
- SKILL.md - OnRequire Two-Phase Execution
- examples/third-party-wrapper.md - Authoring a package that others depend on
