# vmake inspect

`vmake inspect` prints the resolved project model as a single JSON document (`schemaVersion: 2`) on stdout. It runs dependency resolution, `OnConfig`, `OnConfigureDeps`, and `OnBuild` target declaration without compiling, linking, installing, or modifying `build/`, `install/`, or `configs/*.json`.

```text
vmake inspect [-c <profile>] [--no-targets] [--toolchain-readiness] [--unit <name> ...] [--set [@unit:][pkg:]opt=val ...] [-C <dir>]
vmake inspect --batch <requests.jsonl|-> [--toolchain-readiness] [-C <dir>]
```

Buildscript stdout is silenced while evaluating the model so stdout always carries exactly one JSON document. `-C`/`--project` overrides the project root (resolved against process cwd; must contain `vmake.json`, `.vmake/`, or `build.go`; invalid selection exits 2).

## Read-Only Interpreter Boundary

All query commands (`inspect`, `inspect --no-targets`, `inspect --batch`, `deps graph|check`, `check-symbols`) execute scripts with the restricted read-only interpreter:

- **Allowed**: pure Go computation, relative `ScriptFS` or absolute file reads, environment reads, and declarative `pkg/api` calls.
- **Rejected (`read-only inspection` error, non-zero exit; `VMAKE_E_INSPECT` in `inspect`)**: file/directory writes, deletes, renames, symlinks, `os/exec`, `net/http` network/body-write calls (`RoundTrip`, `ParseMultipartForm`, `Write`, `WriteProxy`), template `Execute`/`Parse*`, `os.Chdir`/`os.File.Chdir`, `os.Exit`/`syscall`, `os.Process` signal/wait methods, `log.Logger` fatal methods, `reflect`, side-effecting `api` helpers, and using zero-value contexts or a saved `BuildContext` after `OnBuild` returns (including background goroutines).
- **Trust & locks**: query-time trust checks never write `trust.json` (even with `--yes`; run `vmake repo trust` separately). `--no-targets`, `--batch`, and `--toolchain-readiness` acquire only shared locks on existing lock files, create no locks or `.gitignore` entries, execute no extension plugin code, and never fetch or materialize sources (missing required local definition/checkout yields `VMAKE_E_SOURCE_REQUIRED`). With targets enabled and without `--toolchain-readiness`, single `inspect` may resolve native containers during `Require`.
- **Declaration purity**: keep `OnBuild` purely declarative (`ctx.WriteBuildFile`, `ctx.GenerateFile`, `ctx.BuildPath`, `SetBuildFunc`). A host package (`SetHostPackage(true)`) with non-void targets may run `OnBuild` twice (once with compiler-independent layout, then once with its resolved host compiler layout if directories change); only the final declaration is emitted, and `SetBuildFunc` never runs.

## Modes: `--no-targets`, `--batch`, `--toolchain-readiness`

### `--no-targets`
- Skips `OnBuild` for every package (`packages[].targets` is omitted and no `VMAKE_W_TARGET_DECLARE` warnings are emitted).
- On multi-unit configs without `--unit`, default target-aware `inspect` evaluates the active unit closure rooted at `install: true` units plus upstream producers transitively referenced via `OnConfig`/`OnConfigureDeps` `RequireUnit` or active cross-unit `UseTargetOutput` edges, listing unreferenced `install: false` units in `data.inactiveUnits`. Under `--no-targets`, cross-unit `OnBuild` edges are skipped, so `data.units` uses the `RequireUnit` closure when declared (populating `data.inactiveUnits`) and otherwise lists all declared units in declaration order.
- `--unit <name>` selects named units (including `install: false` units; passing `--unit` on a single-unit config exits 2).
- Under `--no-targets` or `--toolchain-readiness`, `buildDir` and `buildKey` appear only on `SetCompilerIndependent(true)` packages when no skipped enabled plugin could contribute global flags.

### `--batch <requests.jsonl|->`
- Evaluates multiple requests serially in one process, reading one JSON line per request (`{"id": "r1", "config"?: "...", "set"?: ["..."], "units"?: ["..."], "noTargets"?: true, "toolchainReadiness"?: true}`) and streaming one compact JSON envelope per line in input order with `"batch": true` and `"id"`.
- Pass `-` immediately after `--batch` to read stdin: `vmake inspect --batch - --toolchain-readiness < requests.jsonl`.
- Mutually exclusive with `-c`, `-s`, `--unit`, and `--no-targets` (exit 2). Strictly offline/read-only, skips plugin Go code (loads static `toolchain.json` definitions only), and isolates per-request state and panics. Exits 0 if all requests return `"status": "ok"`, 1 if any request returns `"status": "error"`, and 2 on protocol/JSON/duplicate-`id` errors.

### `--toolchain-readiness`
- Adds `data.toolchainReadiness` (`schemaVersion: 1`, `mode: "static"`, `config`, `preSelection`, `units[]`) without executing compilers, running `OnMissing`, reading archives, or downloading toolchains.
- `preSelection` (`{status, reason?, checks[]}`) checks every evaluated unit before active-unit selection (`{unit, selected, toolchain, demand, status, reason?, tools[]}`), reproducing the build's binding gates (`ValidateToolchain` for pre-bound compiler demand, `ResolveTools` for target-upgraded default bindings, `ValidateToolchainDefinition` for `NoCompilerTools`, loadable-only for void-only host bindings).
- `units[]` (`{name, toolchain, demand, status, reason?, packages[]}`) reports each selected unit (`default` on single-unit configs). Each `packages[]` entry carries `{name, needed, toolchain, demand, status, reason?, tools[], ifCompilerRequired?}`:
  - `toolchain`: `{name, source: {kind ("builtin"|"extension"|"plugin"|"unknown"), repo?, path?}, targetOs, targetTriple, installation?: {state ("installed"|"required"|"indeterminate"), method?, reason?}}` (installation directories are re-statted per request).
  - `demand`: `{kind ("definition"|"executables"|"indeterminate"), requiredTools?, reason?}` (`"definition"` for unneeded, `SetCompilerIndependent(true)`, or void-only host packages with a known/invalid static toolchain definition; `"executables"` with `requiredTools` + `tools[]` `{name, program, state, source ("install"|"absolute"|"PATH"), programPath, reason}`, including uninstalled `"required"` archives whose `status` is `"indeterminate"` or `"missing"`; `"indeterminate"` when host target declaration was skipped/failed or when the referenced toolchain is unavailable in static readiness, such as an unknown or plugin-registered toolchain).
  - `status`: `"available"`, `"indeterminate"`, or `"missing"` (aggregated with priority `missing > indeterminate > available`). `ifCompilerRequired` (`{demand, status, reason?, tools[]}`) is advisory-only on host packages while primary demand is `"indeterminate"` (under `--no-targets` or when `OnBuild` failed).

## Envelope & Diagnostics

```json
{
  "schemaVersion": 2,
  "command": "inspect",
  "status": "ok",
  "data": { "...": "..." },
  "diagnostics": []
}
```

On failure, `"status"` is `"error"`, `data` is omitted, and exit code is 1. Each `diagnostics[]` entry has `{severity, code, message, fix?, package?, unit?, from?, to?, rule?}`:

- `VMAKE_E_SOURCE_REQUIRED` — required dependency lacks a local definition/checkout during read-only offline inspection.
- `VMAKE_E_VISIBILITY_CONFIG` — invalid `visibility` schema in workspace root `vmake.json` (status `"error"`, exit 1).
- `VMAKE_E_VISIBILITY` — root `vmake.json` `visibility` policy violation (`severity: "error"`, with `unit`, `from`, `to`, `rule`, sorted by `(unit, from, to, rule)`). `inspect` preserves complete `data` and exits 0; build/audit commands fail non-zero.
- `VMAKE_E_INSPECT` — model evaluation or `read-only inspection` failure.
- `VMAKE_E_OPTION` — invalid `--set` key, unknown package/option, type mismatch, or invalid choice.
- `VMAKE_W_TARGET_DECLARE` — warning: one package's `OnBuild` failed; its `targets` are omitted, `fix` is populated, and `status` stays `"ok"` (skipped when `sourcePresent` is false so only `VMAKE_W_SOURCE_MISSING` is emitted).
- `VMAKE_W_SOURCE_MISSING` — warning: a needed or source-only (`AddSourceRequires*`) package's `sourceDir` is absent or empty (`status` stays `"ok"`, exit 0).

## `data` Fields (`schemaVersion: 2`)

Top-level single-unit environment and graph fields (`toolchain`, `optimization`, `debugInfo`, `assertions`, `toolchainInfo`, `global`, `globalOptionDefs`, `globalCFlags`, `globalCxxFlags`, `globalLdFlags`, `globalLinks`, `globalDefines`, `roots`, `packages`, `graph`) are emitted at `data.*` on single-unit configurations (preserving `debugInfo: false`, `assertions: false`, and `graph: []`) and **omitted** at the top level on multi-unit configurations, where each `data.units[]` entry carries its own copy.

| Field | Scope | Meaning |
|-------|-------|---------|
| `root` | Always | Absolute project root |
| `configFile`, `configSha256` | Always | Active config path relative to `root` and SHA-256 (empty-bytes hash when absent) |
| `overrides` | Optional | `--set` overrides (`[@unit:][pkg:]opt -> typedVal` on single-unit and multi-unit configs) |
| `containers` | Always | Sorted module containers `{id, kind, repo?, version?, commit?, url?, dir?, linked?, linkPath?, scriptModule?, usages?}` (`usages` subset of `["packages", "scripts"]`) |
| `toolchain`, `toolchainInfo` | Single-unit or `units[]` | Effective toolchain name and `{name, targetOs?, targetTriple?, installPath?, cc?, cxx?, ar?, ld?}` |
| `optimization`, `debugInfo`, `assertions` | Single-unit or `units[]` | Resolved build axes (`"0"`–`"3"`/`"s"`, bool, bool) |
| `global`, `globalOptionDefs` | Single-unit or `units[]` | Effective global values and `{type, default?, min?, max?, showIf?, description?, values?, group?, internal?, advanced?}` definitions |
| `globalCFlags`, `globalCxxFlags`, `globalLdFlags`, `globalLinks` | Single-unit or `units[]` | Verbatim `AddGlobal*` values from needed packages in package/declaration order (duplicates preserved; omitted when empty) |
| `globalDefines` | Single-unit or `units[]` | Sorted, deduplicated auto-exported global-option macros (`NAME=val` without `-D`; omitted when empty) |
| `roots` | Single-unit or `units[]` | Effective entry package IDs (`configs` `"roots"` → `vmake.json` `"roots"` / `"dev_roots"` → `["//"]`) |
| `packages` | Single-unit or `units[]` | Sorted package objects (see below) |
| `graph` | Single-unit or `units[]` | Sorted package dependency edges `{from, to, kinds?, via?}` (`kinds: ["require"]` uses `via: ["AddRequires"]`; cross-package `"target"` edges use `via: ["<fromPkg>:<fromTarget> -> <toPkg>:<toTarget>"]` or `-> <toPkg>[:*]`) |
| `units`, `inactiveUnits` | Multi-unit only | Topologically ordered active `units[]` (`{name, install, roots, dependsOn?, ...}`) and optional sorted `inactiveUnits` list |
| `compileDatabase`, `compileDatabasePresent` | Always | `<root>/build/compile_commands.json` path and current disk existence |
| `buildReport`, `buildReportPresent` | Always | `<root>/build/vmake-build.json` path and current disk existence |
| `testReport`, `testReportPresent` | Always | `<root>/build/vmake-test.json` path and current disk existence |
| `installPrefix`, `installManifest` | Always | Default `<root>/install` and `<root>/install/manifest.json` paths |
| `toolchainReadiness` | `--toolchain-readiness` | Static readiness report (`schemaVersion: 1`) |

### `packages[]` Fields

- **Identity & provenance**: `name` (canonical ID), `container`, `kind` (`"local"` | `"native"` | `"registry"`), `needed`, optional `host` (`true` for `SetHostPackage(true)`), `deps` (sorted canonical package IDs), optional `path` (local), optional `repo`/`version`/`commit`/`url` (remote/SetGit), optional `linked`/`linkPath` (`version` is `"0.0.0-local"` when linked), optional `description`.
- **Uniform four-directory paths**:
  - `recipeDir`: absolute `RecipeDir()` (directory containing `build.go` across `local`, `native`, and `registry` packages).
  - `sourceDir`: absolute `SourceDir()` (equals `recipeDir` for plain in-place local packages and non-`SetGit` native members under `.vmake_deps/src/<repo>/<module>/src[/<rel/path>]` or path/link container dirs; `linkPath` when directly linked; deterministic `.vmake_deps/src/<canonical-key>/src` for local/native/registry `SetGit` and registry packages even when `sourcePresent` is `false`).
  - `sourcePresent`: whether `sourceDir` currently exists and is non-empty on disk.
  - `buildDir`, `buildKey`: resolved 16-hex directory path and full 64-hex build key for needed packages when layout inputs (toolchain, commit) are available; omitted otherwise.
- **Configuration & installs**: optional `toolchain` (omitted when `!needed`), `platform` (`{targetOs, targetTriple}`), optional `options` (omitted when no package options are declared), optional `derivedFrom` (`opt -> pkg` or `"@unit:pkg"`), optional `explicitScope` (`opt -> "unit"|"cli"`), optional `optionDefs`, optional `rejectRules` (`[{condition, reason}]`), optional `unitRequires` (`[{condition?, units}]`), optional package-level `installs` (`[{source, dest}]` from `ctx.AddInstalls`), and optional `targets` (omitted when `!needed`, `!sourcePresent`, `--no-targets`, `0` targets are declared, or `OnBuild` fails).

### `targets[]` Fields

All optional `targets[]` fields use `omitempty`:
- `name`, `kind` (`"binary"` | `"static"` | `"shared"` | `"object"` | `"void"`), `default`, `test`.
- Declared inputs & flags (unmerged): `files`, `excludedFiles`, `includes`, `publicIncludes`, `defines`, `publicDefines`, `cFlags`, `cxxFlags`, `ldFlags`, `publicCFlags`, `publicCxxFlags`, `publicLdFlags`, `links`, `publicLinks`, `linkerScript`, `keepGlobalSymbols`.
- Dependency edges: `deps`, `privateDeps` (includes intra-unit `UseTargetOutput` edges), `objectInputs`, `unitDeps` (cross-unit `@unit:pkg:target` `UseTargetOutput` edges).
- Outputs & metadata (disjoint): `inputs` (includes `$target_output(...)` tokens), `outputs` (`TargetVoid` primary non-`{output}` declared outputs only), `postLinkOutputs` (`{output}` templates and compiled/linked target extra outputs), `namedOutputs` (`name -> path`), `meta`, `actionInputs`, `output` (primary artifact filename).
- Install predictions: `installDir`, `noInstall`, `installPath` (predicted prefix-relative path for single-artifact targets), `installPaths` (predicted paths for `TargetVoid` with `SetInstall(true)`). Package-level `AddInstalls` live on `packages[].installs`, never on `targets[]`.

## `--set` Coercion

`--set [@unit:][pkg:]option=value` uses canonical package IDs (`//`, `//app`, `vendor/sdk/hal`) and coerces values identically to `vmake config --set`:
- `bool`: `true`/`false`, `on`/`off`, `1`/`0` (case-insensitive)
- `int`: integral numbers (`42`, `42.0`, `1e3`)
- `string`: raw text (`"42"` and `"on"` stay strings)
- `choice`: raw text validated against `SetValues(...)`
