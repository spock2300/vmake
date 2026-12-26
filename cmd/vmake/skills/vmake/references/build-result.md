# Build Results

`vmake build` (including bare `vmake`) and `vmake rebuild` atomically publish
`build/vmake-build.json` in the project root. `vmake test` publishes its own
`build/vmake-test.json` with `command: "test"` and the same schemaVersion 2
shape. Each file records the latest invocation of its own command only, so a
test run never rewrites the build report and vice versa. They are separate from
the installation manifest (`install/manifest.json`). `clean`, `distclean`, and
`pkg clean` remove both reports.

In the install manifest, a local package with no Git commit inside the selected
project records `unknown` for both `version` and `ref`. A path module without
such a commit records `ref: "local-path"`; non-Git/nested directories and expected
no-commit states (unborn HEAD or Git exit 1) stay `local-path`, while corrupt
repositories/objects, unreadable metadata and unexpected Git failures error with
the target path, exit code and bounded stderr summary. Neither value requests a checkout.
`build --manifest` and `manifest checkout` never use an enclosing repository.
If an old manifest names an enclosing commit, regenerate it with `vmake build -i`
or select the project that owns the commit. Save edits before restoring a known
local ref: restoration can overwrite tracked changes in the selected worktree.

A script panic, rejected `os.Exit`, `--script-timeout` expiry, or SIGINT/SIGTERM finalizes the active build/test report on supported paths as `failed` or `cancelled` (timeouts carry diagnostic `VMAKE_E_SCRIPT_TIMEOUT`) and clears artifacts. Configuration identity (`configFile`, `configSha256`, `toolchain`, `global`, axes) is staged in memory once configuration resolves, before preflight `OnConfigureDeps`/`OnBuild`, so a timeout or SIGINT during preflight still finalizes with the attempted configuration. `Bind` persists the running record once the visibility check can no longer reject the run; a visibility rejection (`VMAKE_E_VISIBILITY`) returns before `Bind`/`Finish`, creates neither `build/` nor a report, and leaves previous reports and `build/compile_commands.json` unchanged. Invalid `--prefix` targets are rejected read-only before preflight (before source materialization/`OnBuild`); visibility rejection skips full install-prefix recovery, and `rebuild` still runs clean before preflight. `clean` writes no report; external SIGKILL, host crashes, or a failed first report write can still leave an older or `running` record, which is not proof of a live process.

## Report fields

| Field | Meaning |
|-------|---------|
| `schemaVersion`, `buildId`, `root` | Report schema (2), unique invocation ID, absolute project root |
| `command` | `build` for a build, `rebuild` for `vmake rebuild`, `test` for `vmake test` (the test report lives in `build/vmake-test.json`) |
| `status` | `running`, `succeeded`, `failed`, or `cancelled`; for test, `succeeded` after a successful preflight (when applicable) and build if all default binary test targets passed or none exist |
| `started`, `finished`, `durationMs` | UTC timestamps and wall-clock duration; `durationMs` is 0 while running |
| `error` | Concise one-line failure summary (about 300 characters at most); empty on success |
| `diagnostics` | Always an array. Empty on success; failure entries are parsed errors. Each has `severity`, `code`, `message`, and optional `file`, `line`, `column`, `package`, `target`, `unit`. Codes include `VMAKE_E_COMPILE`, `VMAKE_E_LINK`, `VMAKE_E_BUILD`, `VMAKE_E_SCRIPT`, `VMAKE_E_SCRIPT_TIMEOUT`, and `VMAKE_E_TEST` |
| `summary` | Per-invocation counts (see below); present on success, on a failure whose scheduler produced a partial result, and for a test failure after the build phase. Omitted whenever `complete`/`partial` did not run: before the scheduler produced results, or when a later step after a successful build (installation, report finalization) fails |
| `configFile`, `configSha256` | Active configuration path relative to project root (for example `configs/default.json`) and SHA-256 of the exact configuration bytes used |
| `global`, `packages` | Effective global and per-package values for a single-unit build; omitted on multi-unit builds, where each `units[]` entry carries its own `global`/`packages`. Pre-build reports omit unknown global options and invalid type/choice values. Valid option values remain visible. |
| `toolchain` | Effective main build toolchain; omitted on multi-unit builds (per unit) |
| `optimization`, `debugInfo`, `assertions` | Resolved mode axes: `-O` level (`0`–`3`, `s`), whether `-g` was emitted, and whether `NDEBUG` was left undefined; omitted on multi-unit builds (per unit) |
| `units` | Present only for multi-unit builds: topologically ordered `{name, install, roots?, dependsOn?, toolchain, optimization, debugInfo, assertions, global?, packages?, targets}` entries. `dependsOn` is omitted when empty |
| `vmakeVersion`, `vmakeCommit` | Version and abbreviated VCS commit embedded in the running vmake binary (`dev`/`unknown` when unavailable); captured when the report begins and preserved by finish/partial writes |
| `compileDatabase` | Absolute path to the compilation database, or empty |
| `targets` | Executed active targets: `package`, `target`, `kind`, `outputs` (including declared post-link outputs and declared `TargetVoid` `Outputs`), `status`, `durationMs`, optional `size` (`text`/`data`/`bss`/`total` from `AddPostLinkSize`), and `unit` on multi-unit builds. On failure the failing/partial target is omitted; with `--keep-going`, later independent targets that completed may still be listed. A failure outside target execution (for example a package-level `OnBuild` CMake configure failure) has no target attribution: `diagnostics[].target` stays empty and `targets[]` may stay empty. A failure after the build phase (for example installing) returns before the report is completed, so the file can have no `summary` and empty `targets`/`packages` even though targets were built |
| `tests` | Always an array. For `vmake test`, one entry per test target that passed validation and started; targets not reached (for example after an interruption) are omitted: `name`, `package`, `target`, `passed`, `elapsedMs`, `exitCode`, optional `signal` (set when a signal terminated the process), `output`, `unit` on multi-unit builds, and on interruption `notRun`/`skipReason` (for example `skipReason: "interrupted"`) |
| `artifacts` | Files installed by this invocation only: `package`, `target`, `buildPath`, `installPath`, `size`, `sha256`, and `unit` on multi-unit builds |

A target's `status` is `built` when it compiled or linked something in this
invocation or executed a `void` action, `up-to-date` when an incremental target is unchanged, and `skipped` (with `skipReason`) when a test target declared `SetSkip(reason)`. A plain void target runs once per invocation.
An incremental void target with unchanged declared inputs and outputs reports
`up-to-date` when its action is skipped. `durationMs` is nonnegative and 0 when too fast to
measure. On-demand targets (`SetDefault(false)`) execute and appear here only when
explicitly referenced by an active target (intra-unit or cross-unit); unreferenced
on-demand targets are never executed or recorded. Test targets (and test-only on-demand
helpers) appear for `vmake build --tests`, `vmake rebuild --tests`, and `vmake test`,
and are never installed.

## Summary counts

`summary` repeats `durationMs` and carries `targetsTotal`, `targetsBuilt`,
`targetsUpToDate`, optional `targetsSkipped`, `targetsFailed`, `testsFound`, `testsPassed`, `testsFailed`,
`filesCompiled`, `filesLinked`, `actionsUpToDate`, `artifactsInstalled`, and
`changedFiles`, plus `callbacks` (calls to a void target’s build function), `externalStages`
(executed CMake/Make helper stages) and `noOp`.

`targetsBuilt` counts target records with status `built`, including `void`
targets with executed actions; `noOp` can be
true while `targetsBuilt` is nonzero (for example eight callback targets) but
requires `externalStages == 0`; CMake/Make helper work makes it false.

On a failed build or build phase, `summary` describes the work attempted before
the failure: `targetsFailed` counts distinct failed target names from the
diagnostics (or 1 when a target failure is known without a name),
`artifactsInstalled` is 0, and no installation runs. A failed report never says
`noOp: true`: when a failure would otherwise look like no work (for example a
failed `void` callback or CMake configure error before any compilation),
`noOp` is false even when `targetsFailed` is 0 because no target name is
known. A failure before any target is scheduled (for example a buildscript
error) omits `summary` entirely, so it makes no no-op claim either.

Test counts are 0 for build/rebuild. `testsFound` counts `tests[]` entries (validated and started targets), not every discovered test target, while `testsPassed` and `testsFailed` count executed tests. Compile/link counts cover
compile and link actions only, not post-link steps, void callbacks, or
installation. A no-op
build therefore has `filesCompiled: 0`, `filesLinked: 0`, `changedFiles: []`,
and `noOp: true` (only when `externalStages == 0`); it may still have run callbacks and installed artifacts.
`changedFiles` is the sorted, unique list of compiled source paths written as
`package:relative/path` (slash-separated; already absolute or qualified paths
keep their form), and `[]` when nothing compiled.
Counts describe this invocation's work, not repository state.

## Failure diagnostics

Compiler output is parsed from the GNU `file:line[:column]: severity: message`
form; GNU ld's `file:line: undefined reference to ...` / `multiple definition of
...` lines are also recognized. Each diagnostic is attributed to the failing
target and stage; a package-scoped failure outside target execution has an
empty `target`. `error`
repeats the first parsed error. A command failure with
no parseable location produces one fallback entry: the last
`undefined reference`/`multiple definition` line, then the last `error:` line,
then the trimmed output tail (up to 1000 characters). Buildscript/API errors use
`VMAKE_E_SCRIPT` and carry the package name. A `vmake test` failure that has no
build diagnostic (a failed test or a test platform preflight refusal) gets
exactly one `VMAKE_E_TEST` error entry whose message is the same concise summary
carried by `error`; per-test details stay in `tests[]`. Raw compiler/linker
output streams to stderr on failure. The full failing command is logged only at
debug verbosity (`-V`, on stdout) and is not stored in the report.

## Console output

The default console view is action lines plus the final summary. Per-target
`[package:target]` headers are verbose detail: they print only with `-v`, while
compile/link/generate/install actions and buildscript prints still appear at
default. The report and `summary.changedFiles` carry package/target context.

A successful build/rebuild ends with exactly one `Build succeeded: ...` summary
line; the separate `Build succeeded!` progress line no longer exists.
`vmake build --install` still prints `Install succeeded!` after the build phase.
On failure the console prints one `Build failed: <error>` line to stdout and one
concise `Error:` summary line to stderr. A multi-violation visibility rejection
keeps that single stderr summary line (naming the violation count); per-violation
details are available from structured output such as `inspect` and
`deps check --json`.

`Downloading package sources...` appears only when a needed source actually needs materialization or a remote resolve; no-op builds omit the heading. CMake helper output is captured. `CMakeConfigure` prints one
`cmake configure: done` line (or `cmake configure (cached): <dir>` when its
fingerprint is unchanged); `CMakeBuild`/`CMakeInstall` print step and
installed/up-to-date counts. CMake `-- ...` configure scaffolding, Ninja
progress and `-- Up-to-date` install lines are hidden from default output
(Ninja steps and installed counts are summarized), and the full captured log is
printed with `-v`. CMake warning/error lines, including compiler
`file:line: warning:` lines from the build stage, stream to stderr instead of
stdout.
With `-q`, a successful configure prints nothing on stdout; warnings and errors
still stream to stderr. A CMake stage running longer than 10 seconds prints
`  cmake <stage>: still running (Ns)` to stderr every 10 seconds, including
under `-q`; fast stages print no heartbeat.

## Test report

A visibility rejection (`VMAKE_E_VISIBILITY`) during preflight returns before report persistence, creating neither `build/` nor a report and leaving any previous build/test reports and `build/compile_commands.json` unchanged. Otherwise `vmake test` writes `build/vmake-test.json` with `command: "test"`: it builds
test targets, then runs every `IsTest()` + `IsDefault()` `TargetBinary` (and records declaratively skipped `IsTest()` + `IsDefault()` `TargetBinary` or `TargetVoid` targets that called `SetSkip(reason)`). `artifacts` is empty because test runs never install. The build
report from an earlier `vmake build` is left byte-for-byte intact for every test
outcome.

- Single-unit preflight requires a host-runnable root (or project platform if there are no roots). Multi-unit builds skip project preflight. In both cases each default test target must be host-runnable; if the build succeeds with none, the test count is zero and `status` is `succeeded`.
- Each `tests[]` entry carries `exitCode` (0 on success or declarative `SetSkip(reason)`, 77 when skipped at runtime with
  `notRun: true` and `skipReason: "skipped (exit 77)"`, the process exit code
  on failure, -1 when a signal terminated it, 1 when unavailable), `signal`
  (omitted unless a signal terminated the process; platform wording such as
  `segmentation fault` or `killed`), and `output`: the combined stdout/stderr
  tail captured for that test, trimmed and bounded to 4096 bytes. Longer output
  starts with `...[truncated]`. `output` is omitted when empty, and entries never
  include vmake's own `PASS`/`FAIL`/`SKIP` progress lines. `PASS`/`FAIL`/`SKIP`
  and child output keep streaming to the console as before.
- Test binaries execute with their working directory set to the package's
  `BuildDir()` (the directory containing the test executable), so relative paths
  in a test program resolve there.
- `vmake test` also prints one overall stdout line: `Tests succeeded: N/M
  passed [(K skipped)] in <duration> (buildId=...)`, `Tests succeeded: no test targets
  (buildId=...)`, or `Tests failed: <error>`. Per-test `PASS`/`FAIL`/`SKIP` lines remain.
- A failing test makes `status` `failed` with `error: "N test(s) failed"` and a
  non-zero exit; the report keeps `summary` test counts because the build phase
  completed. A test-stage failure with no build diagnostic (failed test or
  preflight refusal) also records one `VMAKE_E_TEST` error diagnostic.
- In a single-unit project, before building, preflight checks the effective root platform. If it
  cannot execute tests (`target_os` is `none`, differs from the host, or
  `target_triple` is non-empty), the run exits 1 with the
  `cannot run tests for project target ... use 'vmake build --tests'` message;
  writes a failed test report, and does not compile anything or create the
  compilation database. `vmake build --tests` is still a build: zero test
  targets are not an error there and test counts stay 0.
- If the build phase itself fails, the report keeps the completed build targets
  and partial `summary` (unless the failure happened before scheduling) along
  with configuration identity and `compileDatabase`, and runs no tests (`tests`
  is empty). `artifacts` stays empty.
- A running test record replaces the previous test report when reports are
  persisted (a visibility rejection returns before persistence and leaves the
  previous report untouched); later test runs overwrite it with a new
  `buildId`. The build report keeps its own build ID.
- `vmake inspect` exposes the two documents separately: `buildReport`/
  `buildReportPresent` read `build/vmake-build.json`, and
  `testReport`/`testReportPresent` read
  `build/vmake-test.json` (see `references/inspect.md`).

Cross/bare-metal targets cannot be executed by `vmake test`; build them with
`vmake build --tests` instead.

## Clean and stale reports

`vmake clean` removes `build/vmake-build.json`, `build/vmake-test.json`, and the
stale `build/compile_commands.json`. When build-key directories for other
configurations remain, it prints one note with their count and suggests
`vmake clean --all` or `vmake distclean`, which remove them. `distclean` and
`pkg clean` also remove both reports.

Until a later command overwrites it or clean removes it, an existing file is
only the last report, not proof of a current successful build. Consumers should
require `status: "succeeded"`, check the project root and `configSha256`, and
verify artifact SHA-256 values before executing installed files.
