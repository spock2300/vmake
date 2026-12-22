# vmake inspect

`vmake inspect` prints the resolved project model as one JSON document
(schemaVersion 1) on stdout. It runs dependency resolution, `OnConfig`, and
`OnBuild` target declaration only: it never compiles, links, installs, or writes
`build/`, `install/`, or `configs/*.json` itself. With `--no-targets`, `OnBuild`
target declaration is skipped entirely. This mode reads trusted local definitions,
matching checkouts and explicit links. It restricts script I/O, skips extension
code and loads only trusted static toolchain definitions.
It acquires a shared lock on an existing project lock file, creates no lock
files and skips the shared cache. A required dependency
without a matching local source yields `VMAKE_E_SOURCE_REQUIRED`. Prepare it
separately. Use trusted projects, as these restrictions do not provide OS
isolation. With target declaration enabled, resolution may still extend
`.gitignore` with `.vmake_deps/`.

All query commands (`inspect`, `inspect --no-targets`, `query`, `query targets`,
`query config` config phase, `deps graph|why|check`, `check-symbols`) run script
phases with the restricted read-only interpreter. Pure Go data, reads via
ScriptFS or absolute paths, read-only env queries, pure `api` helpers and
declarations are allowed. File writes/deletes/mkdir/symlink/rename, `os/exec`,
`net/http`, `os.Chdir`/`os.File.Chdir`, `os.Exit`/`syscall`, side-effecting
`api` helpers and `reflect` calls fail with a `read-only inspection` error
(non-zero exit; `inspect` emits `VMAKE_E_INSPECT`). `os.Process` signal/wait
methods (including `exec.Cmd.Process` populated through JSON), host writes via
`net/http` `Request`/`Response`/`Header` (`ParseMultipartForm`, `Write`,
`WriteProxy`) or template `Execute`/`Parse*`, all `toolchain.Manager` methods
(including `RegisterRepo`/`SelectToolchain`, which cannot install or extract),
`log.Logger` fatal methods, API host execution/writes from zero-value contexts
or a `BuildContext` saved after `OnBuild` returns (including background
goroutines) are rejected the same way. Pure HTTP data methods match standard
`net/http` semantics (`Header` canonicalization/Clone, BasicAuth, cookies,
memory form parsing, `Method*`/`Status*` constants, `Request.Clone(ctx)`/
`WithContext(ctx)`, pure interfaces and concrete `http.Transport`/`cookiejar`
assignments; Transport network methods like `RoundTrip` stay rejected); pure template functions
(`HTMLEscape*`/`JSEscape*`/`IsTrue`), safe string/error types and template
metadata methods remain available, while template `Execute`/`ExecuteTemplate`/
`Parse*`/`AddParseTree` stay rejected. Pure stdlib constants and safe pure
data/parsing/formatting packages remain available; side-effecting entry points
are wrapped. A violation in a background goroutine can end the process with a
Go panic stack trace (non-zero, containing `read-only inspection`). Query-time trust checks are read-only:
`--yes` cannot write `trust.json`; run `vmake repo trust` separately. This is an
interpreter capability limit, not an OS sandbox; query only trusted projects,
and move side effects into `SetBuildFunc`, deferred generators, `OnInstall` or
`OnClean` for real builds. `OnBuild` must stay pure: declare targets and deferred actions
(`ctx.WriteBuildFile`, `ctx.GenerateFile`, `ctx.Generate`, `SetBuildFunc`)
instead of writing files or running commands directly. A host package with non-void targets can have its `OnBuild` called twice: once with the compiler-independent layout, then with the installed compiler's layout if the directory changes. Use the reported named outputs; they come from the final declaration. Neither pass executes `SetBuildFunc`. The model is a
declaration-time view, not a build plan: the target `files` field keeps the
declared patterns, and `cFlags`/`cxxFlags`/`ldFlags` keep the declared flag
strings without merged globals or action signatures. Project-wide
`AddGlobalCFlags`/`AddGlobalCxxFlags`/`AddGlobalLdFlags`/`AddGlobalLinks`
declarations from needed packages and auto-exported global-option macros are
reported once at the top level in `globalCFlags`/`globalCxxFlags`/
`globalLdFlags`/`globalLinks`/`globalDefines`; on a multi-unit configuration
they are instead reported per unit (`units[].globalCFlags` etc.) and the
top-level copies are omitted. Inspect also warns about needed
packages whose source tree is not on disk; the missing-source check itself does
not fetch or materialize it, but with targets enabled native remote resolution may materialize a
tree. `DeclareTargets` does not populate `ctx.GlobalCFlags()`/`ctx.GlobalCxxFlags()`
during declaration, but cross-package option reads (`ctx.Bool("//pkg:option")`) do
resolve from the config stage; target kinds and files therefore reflect the
configured options. It reports the install plan declared by `OnBuild` without
reading or creating `install/`. Presence fields report whether the compile database, build report
and test report currently exist, and each needed package carries its active
build directory when known; they do not verify action or output freshness.

```
vmake inspect [-c <profile>] [--no-targets] [--toolchain-readiness] [--set [package:]option=value ...] [-C <dir>]
vmake inspect --batch <requests.jsonl|-> [--toolchain-readiness] [-C <dir>]
```

`--batch <requests.jsonl|->` runs multiple inspect requests serially in one
process, reading one JSON object per line (`id` required/non-empty/unique,
optional `config`, `set`, `units`, `noTargets`, `toolchainReadiness`) and
flushing one compact JSON envelope per line in strict input order with
`"batch": true` and `"id"`. The token immediately after `--batch` is the file
path or `-` for stdin: use `vmake inspect --batch - --toolchain-readiness < requests.jsonl`
or `vmake inspect --batch requests.jsonl --toolchain-readiness`; writing
`--batch --toolchain-readiness` makes `--toolchain-readiness` the batch file
path. `--toolchain-readiness` enables readiness for every
batch request; otherwise only requests with `"toolchainReadiness": true`
include `data.toolchainReadiness`. It is
mutually exclusive with `-c`/`--config`, `-s`/`--set`, `--unit`, and
`--no-targets` (exit 2), strictly read-only and offline (never writes `.vmake/`,
`.gitignore`, lock, or trust files, and never fetches or materializes missing
sources), isolates script stdout and per-request panics, and never shares
mutable Yaegi or configuration state across requests. Batch never executes
extension plugin code (`Main` or hooks): it loads only trusted static extension
definitions (such as `toolchain.json` files), so toolchains and global flags
registered dynamically by a plugin are unsupported. `buildDir` and `buildKey`
in batch results are therefore computed from static definitions only; if a
plugin relies on dynamic registration, batch can differ from single `inspect`
(declare the needed definitions statically or use single `inspect`). This
boundary adds no batch-only warnings and keeps single/batch diagnostics equal
when static definitions suffice. Exit codes: 0 when all requests succeed, 1
when any request returns `status: "error"` (subsequent requests still run), and
2 on CLI, JSON, protocol, or duplicate-`id` errors.

`--no-targets` skips `OnBuild` target declaration for every package. On multi-unit configs without `--unit`, default target-aware inspection evaluates the active unit closure rooted at `install: true` units plus upstream producers transitively referenced via active cross-unit `UseTargetOutput` edges, listing unreferenced `install: false` units in `data.inactiveUnits`; under `--no-targets`, cross-unit `OnBuild` edges are not evaluated, so `data.units` returns all declared units in declaration order and `data.inactiveUnits` is omitted. With `--unit`, the named units (including `install: false` units) are inspected; omit `--no-targets` to include upstream artifact producers. An unknown option key in any evaluated unit fails inspection. A missing optional output does not pull that producer into the selection.
`data.packages[].targets` is omitted and no `VMAKE_W_TARGET_DECLARE`
diagnostics are produced; package, option, graph, source-presence and directory
data are still reported.

`--toolchain-readiness` adds a static, read-only readiness report at
`data.toolchainReadiness` (additive; top-level `schemaVersion` stays 1). It
never executes compilers/tools (no `--version` or `OnMissing`), installs or
downloads toolchains, reads archives, fetches, runs plugin code or writes
state/locks. It combines with `-c`, `-s`, `--unit`, `--no-targets`, `-C` and
`--batch`. Without the flag/field the field is absent and default
output/behavior is unchanged. The report has `schemaVersion: 1`,
`mode: "static"`, `config`, `preSelection`, and `units[]` (in inspect order;
single-unit name is `default`). `preSelection` has `status`, optional `reason`
and `checks[]` covering every evaluated unit before active-unit selection; each
check has `unit`, `selected`, `toolchain`, `demand`, `status`, optional
`reason`, and `tools[]`. Checks reuse the build's default-toolchain binding and
target-graph demand calculation (package demand plus target-kind upgrade, unit
aggregate and graph limit): binding executables yields `executables` with
`requiredTools` and static tool checks; definition-only binding (including
compiler-independent roots) yields `definition` and does not report unbound
tools. A host package with non-void targets upgrades to `CompilerTools` and is
checked as executables; host bindings with only void targets stay
loadable/definition-only. When a needed host package's target declaration is
unavailable (`--no-targets`, failed declaration, or unavailable sources), the
check is `indeterminate` with a stable reason. Preflight renders the build's
binding gates statically: pre-bound `CompilerTools` validates required fields
and configured/required executables (`ValidateToolchain`), `NoCompilerTools`
validates required definition fields (`ValidateToolchainDefinition`), and
`HostCompilerOptional` only requires the toolchain to be loadable (host void
packages do not report missing required fields such as `ld`). A default binding
upgraded to `CompilerTools` by the target graph is checked with build
`ResolveTools`' tool set (`CC`/`CXX`/`AR` plus configured `OBJCOPY`/`SIZE`/
`OBJDUMP`/`NM`/`STRIP`; `LD`/`RANLIB`/`MAKE` are not resolved by `ResolveTools`,
so an unconfigured `ld` does not block while a configured missing `OBJCOPY` is
`missing`). Ordinary non-host `CompilerTools` and non-void host packages keep
the bound toolchain gate, so missing required `ld` or configured tools are
`missing`. `preSelection.status` aggregates `missing` > `indeterminate` >
`available` with the first failing unit attributed in `reason`. Selected-unit
checks merge into `units[].status` using the same priority, while
`units[].demand` stays the package-demand aggregate (default binding is
authoritative in `preSelection.checks[]`). Unselected units appear only in
`preSelection.checks[]` (`selected: false`) and are never target-declared or
option-key validated. `units[]` entries have `toolchain`, `demand`, `status`,
optional `reason`, and `packages[]` sorted by name (`name`, `needed`,
`toolchain`, `demand`, `status`, optional `reason`, `tools[]`, and optional
`ifCompilerRequired`). Toolchain object: `name`, `source` (`builtin`;
`extension` with `repo` and repo-relative slash `path` to `toolchain.json`;
`plugin`; or `unknown` only if undeterminable), `targetOs`, `targetTriple`,
and optional `installation` (`state` installed/required/indeterminate, static
`method` lfs/http when known, optional `reason`). For static manifest toolchains
the exact host/version installation directory is re-statted read-only per
request (installation state and tool path checks share the refreshed path), so
`--batch` requests see directories created or removed between requests just
like a fresh single inspect; toolchain definitions, trust records and manifest
contents remain the process-start snapshot (restart after editing them), and
the global registry is never mutated. An installation is `installed` when the
exact version directory exists (empty directory tools stay missing), `required`
when the host manifest declares an installation whose exact directory is
absent, and `indeterminate` when an installation handler has no static metadata
(dynamic/plugin). `required` with executable demand keeps status `indeterminate`
and marks demanded tools `state: "indeterminate"`, `source: "install"`, empty
`programPath` and `reason: "installation required"` (never PATH availability);
`required` with definition-only demand stays `available`. An `indeterminate`
installation state is treated like `required` for executable demand (status
`indeterminate`, tools `state: "indeterminate"`, `source: "install"`, reason
`installation state indeterminate`). Demand kinds: `definition` (unneeded
package, no-compiler/compiler-independent demand, or host package whose
declared targets are all void; empty tools), `executables` (`requiredTools` and
`tools[]` in `Tools.Entries()` order for the active gate: required CC/CXX/AR/LD
plus configured optional entries for `ValidateToolchain`-gated demand, or
CC/CXX/AR plus configured `STRIP`/`OBJCOPY`/`SIZE`/`OBJDUMP`/`NM` for the
target-upgraded `ResolveTools` gate; entries carry `program`, `state`
available/missing/indeterminate, `source` install/absolute/PATH, `programPath`,
`reason`), or `indeterminate` (static uncertainty with `reason`, e.g. host
package compiler demand under `--no-targets` or unavailable dynamic/plugin
toolchain). `ifCompilerRequired` is an advisory conditional check on host
packages only while compiler demand is `indeterminate` because target
declaration is unavailable (`--no-targets` or declaration failure); it reports
`demand` (executables), `status`, optional `reason`, and `tools[]` for the
package's effective toolchain, does not change the primary
`demand`/`status`/`tools`, never participates in package/unit/preSelection
aggregation, and is not a build gate. Status: `available` (definition valid and
all demanded executables resolve statically, or loadable-only host binding),
`missing` (required definition/executable absent/invalid, with `reason`), or
`indeterminate` (cannot decide statically; never downgraded to missing). Unit
status reflects needed packages plus the selected unit's pre-selection check
(`missing` > `indeterminate` > `available`); unit demand aggregates needed
package demand (`executables` > `indeterminate` > `definition`); non-needed
packages report `needed: false` and definition demand. Readiness adds no tool
probes even with targets; target-mode fields that cannot be rendered statically
are `indeterminate` with a reason. Toolchain registration/load errors already
failing inspect remain error envelopes; readiness adds no fatal errors for
missing executables or incomplete required tool fields. See `docs/INSPECT.md`
for the full schema and status matrix.

`-C`/`--project` is the global project-root override. It is resolved against
the process cwd, must be an existing project directory (`vmake.json`, `.vmake/`,
`build.go`, or an immediate child with `build.go`), and does not change the
process cwd. An invalid selection exits 2.

Buildscript stdout is discarded while the model is resolved, so stdout always
contains exactly one JSON document even when `build.go` prints. On success
stderr normally carries only one `Warning: ...` line per warning diagnostic, but
an `OnBuild` callback writing to `os.Stderr` directly is not wrapped, so
its output can appear too; on failure stderr carries one `Error: ...` line plus
any such script output.

## Envelope

Success:

```json
{
  "schemaVersion": 1,
  "command": "inspect",
  "status": "ok",
  "data": { "...": "..." },
  "diagnostics": []
}
```

Failure (no `data`, exit 1):

```json
{
  "schemaVersion": 1,
  "command": "inspect",
  "status": "error",
  "diagnostics": [
    {
      "severity": "error",
      "code": "VMAKE_E_OPTION",
      "message": "//:flag: invalid bool value: \"maybe\" (use true/false, on/off, or 1/0)"
    }
  ]
}
```

`diagnostics` is always an array. Error codes:

- `VMAKE_E_SOURCE_REQUIRED` — a required dependency has no matching local
  definition or checkout for read-only inspection. Resolve it separately.
- `VMAKE_E_VISIBILITY_CONFIG` — invalid `visibility` schema/pattern/group in
  the workspace root `vmake.json` (fail-closed across all commands; `status` is
  `"error"`, exit 1).
- `VMAKE_E_VISIBILITY` — root `vmake.json` `visibility` policy violation on an
  active post-`FilterDeps` package or normalized target edge (`severity: "error"`,
  with `unit`, `from`, `to`, `rule`, `package`, sorted by `(unit, from, to, rule)`).
  Query commands (`inspect`, `inspect --batch`, `query`) preserve complete `data`
  and exit 0; blocking commands (`build`, `rebuild`, `test`, `check-symbols`,
  `deps check`, `config check`) fail non-zero before compile/install.
  With `--no-targets`, only package-level edges are checked.
- `VMAKE_E_INSPECT` — the model could not be produced (load, `Require`,
  `Configure`, inspection failure, or a `read-only inspection` violation).
- `VMAKE_E_OPTION` — invalid `--set` key, unknown package/option, wrong value
  type, or an invalid choice.
- `VMAKE_W_TARGET_DECLARE` — warning: one package's `OnBuild` failed while
  targets were declared. Its `targets` are omitted, `status` stays `"ok"`, exit
  is 0, and a `fix` field is present. `vmake check-symbols` treats the same
  failure as fatal because it audits the declared targets.
  Declaration is skipped when the package's source tree is missing, so that
  state reports only `VMAKE_W_SOURCE_MISSING` instead of a misleading
  declaration failure.
- `VMAKE_W_SOURCE_MISSING` — warning: a needed package's expected source tree
  is missing or empty. `message` names the package and the URL/version to fetch
  when known (a native member with its own repository reports its own repository
  URL/version); `package` carries the package name. `status` stays `"ok"` and exit
  is 0. Inspect checks the tree without fetching, linking, or writing
  `.vmake_deps`, though with targets enabled native resolution may still
  materialize a tree. All materialized Git sources (local `SetGit`, registry,
  native containers, and native `SetGit` members) live under
  `.vmake_deps/src/<canonical-key>/src`; linked packages use their link path;
  plain local packages use their package directory. `vmake query` and `vmake query targets`
  print the same `Warning: ...` lines to stderr for missing needed packages
  while their tree or target list stays unchanged on stdout and they exit 0.
  Query also leaves such packages untargeted without running their
  `OnBuild`; a target-declaration failure in a package whose source is present
  prints one `Warning: cannot declare targets for <package>: <error>` and does
  not stop the command. `vmake query targets` lists every needed package with a
  materialized source tree, including local and remote packages; the tree
  labels those same packages by their primary target.

## `data` fields

| Field | Meaning |
|-------|---------|
| `root` | Absolute project root (the directory containing `.vmake/`) |
| `configFile`, `configSha256` | Active config file path relative to project root (e.g. `configs/default.json`) and SHA-256; hash of empty content when absent |
| `toolchain` | Effective project toolchain name; on multi-unit configurations the top-level value is empty and the real value is per unit in `units[]` |
| `optimization`, `debugInfo`, `assertions` | Resolved mode axes: `-O` level (`0`–`3`, `s`), `-g` emission, and whether `assert()` stays enabled; on multi-unit configurations the top-level values are empty/false and the real values are per unit |
| `toolchainInfo` | `{name, targetOs?, targetTriple?, installPath?, cc?, cxx?, ar?, ld?}`; omitted on multi-unit configurations (per unit) |
| `global` | Effective global option values, including the mode axes and `toolchain`; on multi-unit configurations global values are per unit and the top-level field is omitted |
| `globalOptionDefs` | Object keyed by option name; each value is `{type, default?, description?, values?, group?, advanced?}`; omitted when none. Effective values are in `global`. On multi-unit configurations the definitions are per unit (`units[].globalOptionDefs`) and the top-level field is omitted |
| `globalCFlags`, `globalCxxFlags`, `globalLdFlags`, `globalLinks` | Global `AddGlobal*` declarations from needed packages in package/declaration order; duplicates preserved; omitted when empty. On multi-unit configurations these arrays are per unit |
| `globalDefines` | Auto-exported global-option macros as `NAME=value`, sorted, without `-D`; omitted when empty. On multi-unit configurations this array is per unit |
| `overrides` | Typed `--set` values keyed `[package:]option`; omitted when unused. On multi-unit configurations keys are `[@unit:][package:]option` (the `@unit:` prefix is present only when the flag carried one) and values are JSON `null`, because the ephemeral override is not folded back into the typed single-unit config |
| `roots` | Omitted on multi-unit configurations (per unit); active configuration `"root"`/`"roots"` when set, else `vmake.json` `"roots"` (or `"dev_roots"` when local and `roots` is omitted, or `"//"` when root `build.go` exists), otherwise needed local packages that no needed package depends on, sorted |
| `containers` | Resolved module containers (`{id, kind, repo?, version?, commit?, url?, dir?, linked?, linkPath?, scriptModule?, usages?}`), sorted by ID; `usages` is a sorted subset of `["packages", "scripts"]` |
| `packages` | Resolved package entries, sorted by name (each carries `container` identifying its owning container); on multi-unit configurations packages are per unit and the top-level field is omitted |
| `graph` | On multi-unit configurations the top-level value is `null` and each unit carries its own graph. Package dependency edges `{from, to}`, sorted (merges `AddRequires` and cross-package target `AddDeps`/`AddPrivateDeps`/`AddObjectInputs`/`UseRequires` edges; `--no-targets` reports `AddRequires` edges only). Edges may also carry `kinds` and `via`, matching `vmake deps graph` |
| `units` | Present only on multi-unit configs: topologically ordered active-closure per-unit `{name, install, roots, dependsOn, optimization, debugInfo, assertions, toolchain, toolchainInfo?, global, globalOptionDefs?, globalCFlags?, globalCxxFlags?, globalLdFlags?, globalLinks?, globalDefines?, packages, graph}` entries (`dependsOn` omitted when empty; each target may carry `unitDeps`) |
| `inactiveUnits` | Present only on multi-unit configs when one or more declared `install: false` units are outside the active unit closure: sorted array of skipped unit names (omitted when all declared units are active) |
| `compileDatabase` | `<root>/build/compile_commands.json` (expected path, even before a build) |
| `compileDatabasePresent` | Whether that file currently exists (presence only) |
| `buildReport` | `<root>/build/vmake-build.json` (expected path, even before a build) |
| `buildReportPresent` | Whether that file currently exists |
| `testReport` | `<root>/build/vmake-test.json` |
| `testReportPresent` | Whether that file currently exists |
| `installPrefix` | `<root>/install` (default `--prefix`, even before an install) |
| `installManifest` | `<root>/install/manifest.json` (expected default manifest path, even before an install) |

### Global flags

`globalCFlags`, `globalCxxFlags`, `globalLdFlags`, `globalLinks` and
`globalDefines` are additive schemaVersion 1 arrays and are omitted when empty.
The four flag arrays concatenate the matching `AddGlobal*` calls from needed
packages in package resolution order; within one package, `OnConfig`
declarations precede its `OnApply` declarations. Values are copied verbatim and
in declaration order: not sorted, shell-split, variable-expanded or
de-duplicated, so a flag declared twice appears twice. Packages pruned by
`FilterDeps` contribute nothing, matching the build.

`globalDefines` lists the macros auto-exported from global options
(`CONFIG_<NAME>...` or a `SetMacroName` replacement) as `NAME=value` without the
`-D` prefix. It is sorted, de-duplicated by macro name, and project-wide for the
needed packages: declarations from packages pruned by `FilterDeps` contribute
nothing. The build appends each entry as `-D<entry>` to both the C and C++
project flags after the package-declared globals; a `false` boolean emits no
define.

Each `packages` entry has `name`, `kind` (`local`/`native`/`registry`; a `local`
package is spelled `git` under `vmake deps status --json`),
`needed`, optional `host` (true for `SetHostPackage(true)` host packages), `sourcePresent`, `deps`, optional remote
`repo`/`version`/`commit`/`url`, local `path`, absolute `sourceDir` (the
inspected source root: the layout checkout for materialized registry/native
packages, the link path for linked packages, and the package/wrapper directory
only when the expected tree is missing), `packageDir` (the layout package root: `RecipeDir()` for local/native
packages, the materialized or linked checkout for registry packages), `srcDir`
(the materialized or linked source tree `ctx.SourceDir()`),
optional `linked`/`linkPath` for `pkg link` packages (version is then
`0.0.0-local` and commit is the linked tree HEAD), `description`, `toolchain`, `platform` (`{targetOs, targetTriple}` resolved for that package; `targetOs` is the host OS when unset), `options` (effective values), `optionDefs`
(object keyed by option name with `{type, default?, description?,
values?, group?, internal?, advanced?}`), and `targets` (needed packages that declare targets;
omitted for every package with `--no-targets`). `sourcePresent` is false when
the expected source tree is missing or empty; that package also gets a
`VMAKE_W_SOURCE_MISSING` warning when it is needed.

With `--no-targets`, expect `buildDir` and `buildKey` only for packages declaring
`SetCompilerIndependent(true)` with known layout inputs. A skipped enabled
plugin may add global flags, so both fields are then omitted for all packages.
Use plain `vmake inspect` when you need the complete layout.

Needed packages with a known layout carry `buildDir`, the absolute build-key directory from
the same layout the next build would use, and `buildKey`, the resolved layout
build key (both local and remote packages); `buildDir` may not exist yet (before
a first build or after `clean`). Both fields are omitted when the layout cannot be computed: a local `SetGit` or
remote package's expected source tree is absent, or a remote package's
version/commit cannot be resolved (no lock/pin/native decision, or an empty
commit) even though `sourcePresent` is true. A native member with its own
repository also requires its nested source tree to exist and expose a commit,
unless it is linked directly (`pkg link`), where the link commit supplies the
key; otherwise both fields are omitted.

Each `targets` entry has `name`, `kind` (`binary`/`static`/`shared`/`object`/
`void`), `default`, `test`, declared `files`/`excludedFiles`/`includes`/
`publicIncludes`/`defines`/`publicDefines`/`cFlags`/`cxxFlags`/`ldFlags`/
`publicCFlags`/`publicCxxFlags`/`publicLdFlags`/`links`/`publicLinks`/
`linkerScript`/`keepGlobalSymbols`/`deps`/`privateDeps`/`objectInputs`/`unitDeps`/`inputs`/`outputs`/`namedOutputs`/
`meta`/`actionInputs`/`postLinkOutputs`,
`output` (artifact name; absent for `void` and when empty), `installDir`,
`noInstall`, `installs`, `installPath`, and `installPaths` (predicted install
paths for opted-in `TargetVoid` targets); every optional target field uses
`omitempty`, so an empty string, false boolean, or empty list is absent rather
than emitted as an empty value. Intra-unit `UseTargetOutput` edges appear in
`privateDeps` and `inputs` (as `$target_output(<canonical_pkg>:<target>[#<name>])` tokens); cross-unit `UseTargetOutput` edges appear in `unitDeps`.

`installs` lists the package-level `AddInstalls` entries `{source, dest}`
declared by `OnBuild`; every target of that package carries the
same entries, because the API does not associate extra install items with a
target. `source` is as declared (usually relative to the package build source root; use an absolute `ctx.SourceDir()` path for a local/native `SetGit` checkout) and `dest`
is relative to the install prefix. `OnInstall` does not run during inspection,
so entries declared there are absent.

`installPath` is the predicted prefix-relative slash-separated artifact path
using `installDir` or the kind default (`bin`/`lib`), for example `bin/app` or
`lib/libfoo.a`; it is omitted for `void`, `object`, `noInstall`, and test
targets.

Targets are listed only for needed packages; a package pruned by `FilterDeps`
has none. A needed package whose source tree is missing also has no targets,
because inspect skips its `OnBuild` declaration and warns only with
`VMAKE_W_SOURCE_MISSING`. Inspect does not build or install, so `output`,
`installDir`, and `installPath` are predictions, not evidence that an artifact
exists.

## `--set` overrides

`--set` is repeatable and evaluates a hypothetical configuration for this run
only; nothing is persisted. Unknown packages/options, wrong types, and invalid
choices exit 1 with `VMAKE_E_OPTION`.

`[package]` must be a canonical package ID (`//`, `//app`, `vendor/sdk/kernel`); a trailing path segment is not resolved, even when unique. The same rule applies to `vmake config --set` and every other command that accepts `--set`; an unknown package is rejected.

The value is coerced with the option's declared type during the single
resolution pass once `OnConfig` declarations are collected, matching
`vmake config --set <pkg>:<option>=<value>`:

- bool: `true`/`false`, `on`/`off`, `1`/`0` (case-insensitive)
- int: numeric text with an integral value (`42`, `42.0`, `1e3`); `quick` and
  `1.5` are rejected
- string: raw text, so `42`, `true`, and `on` remain strings
- choice: raw text validated against the declared choices

Examples:

```sh
vmake inspect
vmake inspect --no-targets                 # package/dependency model only
vmake inspect --batch requests.jsonl       # serial read-only JSONL batch inspect
vmake inspect --set optimization=2 --set //:retries=5
vmake inspect --set //:label=42            # string option keeps "42"
vmake inspect --set //:with_dep=on         # bool alias becomes true
vmake inspect --set //dep:dep_mode=slow    # choice validated
```

## Exit status and determinism

Exit 0 means a model was produced (including models with warning diagnostics);
an inspection failure (including an invalid `--set`) exits 1. Passing `--unit`
to a single-unit configuration is a usage error and exits 2. Output is deterministic for the same project,
configuration, overrides, and source trees: consecutive runs are byte-identical,
`globalDefines` is sorted, and `cFlags`/`cxxFlags`/`ldFlags` keep the
buildscript's declaration order while `globalCFlags`/`globalCxxFlags`/
`globalLdFlags`/`globalLinks` keep package and declaration order with duplicates
preserved. Inspect stats the compile database and report files, but never writes
any of those files through vmake's own operations. `OnBuild` runs for real during
target declaration, so a callback that writes files or runs commands has those
effects; keep `OnBuild` declarative.

This reference is self-contained. The full repository documentation set
(including `docs/INSPECT.md`) is not installed with the skill.
