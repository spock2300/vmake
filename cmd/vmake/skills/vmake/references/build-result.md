# Build & Test Result Reports

`vmake build` (including bare `vmake`) and `vmake rebuild` atomically publish `build/vmake-build.json` (`schemaVersion: 2`), while `vmake test` publishes `build/vmake-test.json` (`command: "test"`, same schema). Neither command overwrites the other's report, and both are distinct from `install/manifest.json`. `clean`, `distclean`, and `pkg clean` remove both reports (`clean` also removes stale `build/compile_commands.json` and notes remaining other-configuration `<keyDir>`s).

## Lifecycle, Preflight & Provenance Boundaries

- **Visibility preflight**: configuration identity (`configFile`, `configSha256`, `toolchain`, `global`, axes) is staged in memory before preflight callbacks so timeouts or SIGINT during preflight still finalize with config metadata, while a `VMAKE_E_VISIBILITY` rejection returns before `Bind`/`Finish`, creating neither `build/` nor a report and leaving previous reports and `build/compile_commands.json` untouched (`rebuild` still runs `RunCleanUnits` with report/compdb preservation before preflight).
- **Panics, timeouts & signals**: script panics, rejected `os.Exit`, `--script-timeout` (`VMAKE_E_SCRIPT_TIMEOUT`), or SIGINT/SIGTERM finalize the active report as `failed` or `cancelled` and clear `artifacts` (external `SIGKILL` or host crashes may leave a stale `running` file).
- **Install manifest provenance (`install/manifest.json`)**: local packages without a Git commit inside the project boundary record `version: "unknown", ref: "unknown"`; non-Git/unborn-HEAD path modules record `ref: "local-path"`, whereas corrupt `.git` metadata or non-1 Git errors fail explicitly. `build --manifest` and `manifest checkout` never borrow an enclosing parent repository's commits.

## Report Schema (`schemaVersion: 2`)

| Field | Meaning |
|-------|---------|
| `schemaVersion`, `buildId`, `root` | `2`, unique invocation ID, absolute project root |
| `command`, `status` | `"build"` \| `"rebuild"` \| `"test"`; `"running"` \| `"succeeded"` \| `"failed"` \| `"cancelled"` |
| `started`, `finished`, `durationMs` | UTC timestamps and wall-clock duration (`0` while `running`) |
| `error` | Concise one-line failure summary (~300 chars max); empty on success |
| `diagnostics` | Parsed error array (`[]` on success): `{severity, code, message, file?, line?, column?, package?, target?, unit?}` (`VMAKE_E_COMPILE`, `VMAKE_E_LINK`, `VMAKE_E_BUILD`, `VMAKE_E_SCRIPT`, `VMAKE_E_SCRIPT_TIMEOUT`, `VMAKE_E_TEST`) |
| `summary` | Per-invocation counts (present whenever the scheduler produced full/partial results or tests ran; omitted on pre-schedule or post-build install failures) |
| `scriptTimings` | Workspace script loading & callback durations (omitted if no workspace loaded): `{packagesLoaded, resolveMs, importCheckMs, digestMs, compileMs, mainMs, onConfigMs, onConfigureDepsMs, onBuildMs, slowest?: [{phase, unit?, package, durationMs}]}` (`phase` is `"compile"` \| `"Main"` \| `"OnConfig"` \| `"OnConfigureDeps"` \| `"OnBuild"`, top 15 `>= 1ms`) |
| `configFile`, `configSha256` | Active config path relative to `root` and SHA-256 of exact config bytes |
| `toolchain`, `optimization`, `debugInfo`, `assertions` | Single-unit resolved toolchain and build axes (`debugInfo`/`assertions` omitted at top level when `false`); cleared in favor of `units[]` when a multi-unit build completes |
| `global`, `packages` | Single-unit effective global and package options (omitted when empty); cleared in favor of `units[]` when a multi-unit build completes (staged/partial multi-unit failures before `Complete` emit top-level fields without `units`) |
| `units` | Multi-unit completed build phase: topologically ordered `{name, install, roots?, dependsOn?, toolchain, optimization, debugInfo, assertions, global?, packages?, targets}` (`debugInfo`/`assertions` always present per unit) |
| `vmakeVersion`, `vmakeCommit` | Embedded binary version and short commit (`"dev"`/`"unknown"` when unset) |
| `compileDatabase` | Absolute path to `build/compile_commands.json` when present on disk (`""` otherwise; always serialized) |
| `targets` | Completed active targets: `{package, target, kind, outputs, status ("built"\|"up-to-date"\|"skipped"), skipReason?, durationMs, size?: {text, data, bss, total}, unit?}` (failed/partial targets omitted) |
| `tests` | Always an array (`vmake test` entries for started/skipped default test targets): `{name, package, target, passed, elapsedMs, exitCode, signal?, output?, notRun?, skipReason?, unit?}` |
| `artifacts` | Files installed by this invocation (`[]` without `--install` or on `test`): `{package, target, buildPath, installPath, size, sha256, unit?}` |

### `summary` Counts & `noOp` Semantics

`summary` includes `durationMs`, `targetsTotal`, `targetsBuilt`, `targetsUpToDate`, optional `targetsSkipped`, `targetsFailed`, `testsFound`, `testsPassed`, `testsFailed`, `filesCompiled`, `filesLinked`, `actionsUpToDate`, `artifactsInstalled`, `changedFiles` (sorted `package:rel/path` of compiled sources), `callbacks` (`TargetVoid` `SetBuildFunc` calls), `externalStages` (`CMake*`/`Make` helper calls), and `noOp`.

- `noOp` is `true` when target builds completed with `filesCompiled == 0`, `filesLinked == 0`, `len(changedFiles) == 0`, and `externalStages == 0` and the report did not end as `"failed"` (plain Go `TargetVoid` callbacks may still have run and counted in `targetsBuilt`/`callbacks`; a `"failed"` run always clears `noOp: false`, whereas a `vmake test` run cancelled during test execution after a no-op build retains `noOp: true`).

## Diagnostic Extraction & Console Output

- **GNU diagnostics**: compiler `file:line[:column]: severity: message` and GNU ld `undefined reference` / `multiple definition` lines are attributed to `target` and `package` (falling back to the last linker/error line or a 1000-char output tail). Full failing commands print only under `-V`.
- **Console lines**: default stdout shows compile/link/generate/install action lines plus one terminal `Build succeeded: ...` (and `Install succeeded!` with `-i`) or `Build failed: <error>` (plus one concise `Error:` line on stderr); per-target `[pkg:target]` headers print under `-v`. `[script-timings]` phase summaries (`resolve`, `OnConfig`, `OnConfigureDeps`, `OnBuild`, including top slow packages/callbacks) print under `-v` and automatically in default output whenever a phase spends `>= 1s` in interpreted script execution. `CMakeConfigure`/`CMakeBuild`/`CMakeInstall` summarize progress (`cmake configure (cached): <dir>`, step/install counts, and a 10s stderr heartbeat on long stages), streaming warnings/errors to stderr and full CMake logs under `-v`.

## `vmake test` Execution & Report Rules

- **Platform preflight**: single-unit `vmake test` preflights before compiling that at least one active root/filtered package is host-runnable (refusing cross-only targets with `use 'vmake build --tests'` and writing a `failed` `VMAKE_E_TEST` report without compiling); multi-unit `vmake test` builds active units first and then checks each active default `SetTest(true)` `TargetBinary` (or `SetSkip` `TargetVoid`) platform post-build (`0` runnable test targets succeeds with `Tests succeeded: no test targets`).
- **Execution**: test binaries run in their package's `BuildDir()` (concurrently up to `-j` unless `SetTestSerial(true)`), capturing up to 4096 bytes of combined output tail (`...[truncated]` prefix when trimmed). Declarative `SetSkip(reason)` skips compile/run (`exitCode: 0`, `notRun: true`, `skipReason: reason`), and runtime exit code `77` records `notRun: true`, `skipReason: "skipped (exit 77)"` without failing the suite.
