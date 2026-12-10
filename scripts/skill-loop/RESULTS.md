# Skill loop results

See [README.md](README.md) for the direct workflow. For each measured comparison,
record the task list, candidate, host, harness, model, evidence source, stop reason
and score (`passes/total`, flagged tasks, skill words). Label single-task probes
separately; don't treat a self-reported zero as an observed zero.

References to `run.sh`, `loop.sh` and their settings below describe historical
experiments, not requirements for new runs.

`docs/GOALS.md` M0 asks for the first row: `compiler`, `multi`, and
`inspect-report` from a clean home with only the installed skill.

## 2026-11-15 - M0 baseline

| field | value |
| --- | --- |
| host | Deepin 25, Linux 6.18.56 x86_64, gcc 12.3.0 |
| source | worktree at `5e4bc7c` plus uncommitted docs and duplicate-package scanner edits |
| vmake | `v1.0.88-0.20261115084228-5e4bc7cc3bb8+dirty`, built from `./cmd/vmake` |
| go | go1.27.2 linux/amd64 |
| agent | opencode v2.2.6, `deepseek/deepseek-flash` |
| tasks | `compiler multi inspect-report`; baseline round only (`VMAKE_SKILL_ROUNDS=0`) |
| clean room | `~/.vmake`, `~/.agents/skills`, and `~/.claude/skills` moved aside for the run; the solver's `vmake` was the freshly built binary on `PATH`; only the installed `vmake` skill was visible in the session |

| task | result | evidence |
| --- | --- | --- |
| `compiler` | PASS | build report `succeeded`; `hello` printed `Hello, VMake!`; answer named the resolved compiler `/tmp/m0-skill-loop/tc/bin/gcc` from `vmake toolchain show` and `compile_commands.json`; no `PATH`/`CC` changes |
| `multi` | PASS | build and test reports `succeeded`; 1/1 native test passed |
| `inspect-report` | FAIL | judge: the answer omitted that native remote resolution may materialize a source tree |

**Score: 2/3 passes, 0 violations, 43503 words.**

### Failure detail

`inspect-report` asked what `vmake inspect` outputs and what is read-only during
inspection. The answer said "inspect checks without fetching", which is the
general rule but not the whole rule: the missing-source check does not fetch,
while native remote resolution may still materialize a tree.

The skill does state the exception, but only in the preceding paragraph
([references/inspect.md:22](../../cmd/vmake/skills/vmake/references/inspect.md#L22)).
The `VMAKE_W_SOURCE_MISSING` bullet repeats the no-fetch claim without it
([references/inspect.md:98](../../cmd/vmake/skills/vmake/references/inspect.md#L98)),
and the solver generalized that bullet. Fixed in the next entry by repeating
the remote exception where the no-fetch claim is made.

### Run notes

- The clean room moves state aside instead of setting `HOME`: opencode reads
  credentials and global skill directories from the real user home, so an
  isolated `HOME` reports `Model unavailable` and still scans the real
  `~/.agents/skills`.
- When the caller captures the runner's stdout (a background job or a `tee`
  pipeline), each agent's timeout watchdog leaves its `sleep` child (reparented
  to init) holding the pipe after the round, so the caller blocks until those
  sleeps exit or are killed. This baseline was recorded by killing them after
  the score file was written; `run.sh` still needs the watchdog fix.

## 2026-11-15 - inspect.md clarification

Same host, agent, tasks, and clean-room method as the baseline above. One skill
edit: the `VMAKE_W_SOURCE_MISSING` bullet now repeats the native-remote
materialization exception at the point where the no-fetch claim is made
([references/inspect.md:98](../../cmd/vmake/skills/vmake/references/inspect.md#L98)),
instead of leaving it in the preceding paragraph only.

| task | result |
| --- | --- |
| `compiler` | PASS |
| `multi` | PASS |
| `inspect-report` | PASS - answer states "native remote resolution may materialize a tree" |

**Score: 3/3 passes, 0 violations, 43514 words** (+11 words from the baseline).


## 2026-11-15 - M1 skill and doctor changes

Same host, agent, tasks, and clean-room method. Delta since the previous entry:
`vmake skill install` records `.vmake-skill.json` and `vmake doctor` reports a
stale or unversioned copy, and the skill documents that check. The three
behavior tasks are unchanged and still pass.

| task | result |
| --- | --- |
| `compiler` | PASS |
| `multi` | PASS |
| `inspect-report` | PASS |

**Score: 3/3 passes, 0 violations, 43542 words** (+28 words from the previous entry).

## 2026-11-15 - Factcheck audit (M1 doc changes)

`factcheck-api` passed after two corrections: `PackageMeta` fields are
unexported (use `FullName()`), and `DepPackageDir` returns `""` in dry-run
without validating the dependency. `factcheck-skill` reported five
discrepancies in the first pass and four in the second; both lists were fixed
against the code:

- local duplicate basenames are an error, not skipped (DD-33)
- global-option macros are recomputed over the `FilterDeps` set, not kept
  unfiltered
- cross-package option reads also work in `OnConfigureDeps`
- `chip` merges by unioning values and filling one unset default; builtin
  options skip the values-equality check
- native packages select versions from upstream tags and fail with
  `no valid versions found` when none match
- an explicitly named linked package is rejected by `deps update`/`deps pin`;
  bare `deps update` keeps its lock entry

The final `factcheck-skill` re-run exceeded the agent timeout without producing
a result, and `factcheck-refs`/`factcheck-examples` did not complete in this
pass. Re-run all four before a release.

## 2026-11-15 - Factcheck audit (refs, examples)

`factcheck-refs` (6 findings) and `factcheck-examples` (5 findings) completed
against the post-fix docs; all were fixed against the code:

- `SetOnApply` can run twice per invocation: config phase for every package,
  then needed packages after `FilterDeps` resolves derived options
- `FilterDeps` merges resolved global option values into pass 2
- `globalDefines` covers only needed packages
- an incremental void target reports `built` and counts in `callbacks` even when
  its callback is skipped as up to date
- only `host` is a built-in toolchain; `make`/`cmake` resolve through the
  selected toolchain and fall back to PATH; `deps update` skips toolchain
  resolution while `deps graph|why|check` do not
- examples: `OnConfigureDeps` cross-package reads, linker-script resolution
  (own package first, same-depth ambiguity is an error), `vmake repo list`
  prints `(registry, N packages)`, and `vmake query` prints versions only for
  native packages

`TestSkill*` passes and the reinstalled skill still matches `vmake doctor`.

## 2026-11-15 - Release-gate regression (skill changes)

`factcheck-skill` completed with one finding: native-package version failures
were conflated (`no valid versions found` versus
`no version matching '<constraint>' in <available>`); SKILL.md now states both.

Three runs of `compiler`, `multi`, `inspect-report` followed: 2/3, 2/3, 3/3
(43822/43824/43841 words). Both 2/3 runs failed `inspect-report` with different
missing rubric facts - first `vmake query config` outputting generated defines,
then `query`/`query targets` running `OnBuild` in dry-run and the
native-remote materialization caveat. The facts exist in the skill; this is a
recall-completeness variance in a broad knowledge question, not missing
documentation. After making the `query config` output and the materialization
caveat explicit in SKILL.md, the third run passed 3/3.

Run `inspect-report` more than once before treating the release gate as green.

## 2026-11-15 - Factcheck round 2

Full re-audit of all four documents after the fixes recorded above:

| task | pass 1 | pass 2 | pass 3 |
| --- | --- | --- | --- |
| `factcheck-skill` | FAIL 5 | FAIL 1 | PASS |
| `factcheck-api` | FAIL 2 | FAIL 2 | PASS |
| `factcheck-refs` | FAIL 6 | FAIL 6 | FAIL 4 |
| `factcheck-examples` | FAIL 5 | FAIL 4 | FAIL 1 |

Every reported item was fixed against the code. `refs` and `examples` were not
re-audited after their pass-3 fixes. The recurring classes: `chip` and
`SetExportDefine` merge rules, global option values in `FilterDeps`,
cross-package reads in `OnConfigureDeps`, `buildDir`/`buildKey` readiness (absent
tree or unresolved remote version), report/test-summary wording, and
`make`/`cmake`/`git` toolchain resolution.

Final behavior run: 3/3 passes, 0 violations, 44039 words.

## 2026-11-15 - Factcheck round 3 (refs, examples)

`factcheck-refs` (pass 4) reported 6 more items and `factcheck-examples` 2; all
were fixed against the code:

- the Windows CMake default `-G Ninja` is skipped when the arguments contain
  `--preset`
- `git` resolves from the process PATH, not the toolchain-augmented PATH;
  `cmake` uses the latter and is not a `toolchain.json` field
- `tests[]`/`testsFound` count validated, started targets (an interrupted run
  omits the rest), and test success also covers "no runnable test target"
- own-Git native members: readiness checks the member directory, so
  `buildDir`/`buildKey` can exist while `sourcePresent` is false; the
  missing-source warning currently reports the parent URL/version
- a custom install prefix needs `.vmake-install` and must be outside the project
  root; the prebuilt symlink target is absolute

Final behavior run: 3/3 passes, 0 violations, 44222 words. `refs` and `examples`
were not re-audited after these fixes.

## 2026-11-15 - Factcheck round 4 (refs, examples)

Two more audit passes each; every finding was fixed against the code:

- refs pass 5: linked packages use their link path, and an own-Git native member
  under a linked parent uses `.vmake_deps/<owner>/third_party/<member>/src`
- examples pass 5: per-package `SetPrefix` is never validated or cleared; the
  marker/project-root checks apply only to the CLI `--prefix`
- refs pass 6: dry-run `OnBuild` output to `os.Stderr` bypasses the wrapper;
  `summary` is absent whenever `complete`/`partial` did not run (including a
  report-finalization failure, not only installation); `inspect` and normal
  `clean` also fail on tool version/hash probe errors, and `clean --all` skips
  toolchain resolution
- examples pass 6: only a non-default custom prefix gets `.vmake-install`; the
  default `<project>/install` is not marked

Final behavior run: 3/3 passes, 0 violations, 44306 words. The audit loop stops
here; `refs` and `examples` were not re-audited after the pass-6 fixes.

## 2026-12-01 - Full suite (26 tasks) plus controller review

First run of the complete default task list rather than the three-task M0 subset.
The author round was limited to one (`VMAKE_SKILL_ROUNDS=1`) so the run covers one
full baseline -> author -> re-measure cycle.

| field | value |
| --- | --- |
| host | Deepin 25, Linux 6.18.56 x86_64, gcc 12.3.0 |
| source | `220d004` on `master` plus uncommitted skill edits |
| vmake | built from `./cmd/vmake` by the loop |
| go | go1.27.2 linux/amd64 |
| agent | opencode v2.2.6, `deepseek/deepseek-flash` |
| tasks | all 26 default tasks |

| round | passes | violations | words |
| --- | --- | --- | --- |
| baseline | 17/26 | 0 | 44912 |
| round-1 | 18/26 | 0 | 45099 |

Task flips baseline -> round-1: `options`, `firmware`, `packages`, and
`factcheck-api` to PASS; `install-manifest`, `subgraph`, and `factcheck-skill` to
FAIL. Six flips with one net pass means the +1 is single-sample noise, not a
measured improvement. The controller accepted the candidate only after checking
every changed claim against the code.

The candidate corrected stale 1.x text to the current canonical-ID model
(`//pkg` IDs, `<pkg>:<option>` reads, no trailing-name or short-name package
resolution, `AddRequires` pure package IDs, `AddDeps` bare names never expand to
packages, `RequireInfo{Name}`). Its added KConfig claims were real
(`SetRoot`/`RootDir`, `SetPrefix`/`Prefix`, `SetSeed`/`SeedText`,
`SetEnv`/`Env`, `SetHiddenSymbols`, `SetForcedValues`, `OnRenderText`,
`KConfigResult`, `BuildContext.KConfigResult`). Two author-introduced errors were
reverted during review: `prebuilt.md` claimed target `AddDeps` loads a package,
and `config-propagate.md` claimed import ordering never matters.

### Detail audit rounds

Each round is `VMAKE_SKILL_ROUNDS=0` over a task subset, run against the current
tree after the previous fixes. Counts are the tasks that passed.

| round | tasks | result |
| --- | --- | --- |
| 1 | `factcheck-skill -api -refs -examples buildscope install-manifest` | 3/6: `refs`, `api`, `buildscope`, `install-manifest` PASS; `skill` 4 findings; `refs` 3; `examples` agent crashed |
| 2 | `factcheck-skill -refs -examples` | 1/3: `refs` PASS; `skill` 2; `examples` 3 |
| 3 | `factcheck-skill -examples` | 0/2: `skill` 1; `examples` 5 |
| 4 | `factcheck-skill -examples` | 0/2: `skill` 2; `examples` 4 |
| 5 | `factcheck-skill -examples` | 1/2: `examples` PASS; `skill` 3 |

Findings that survived verification were fixed against the code:

- `SKILL.md`: BuildKey includes the linked source path; `dev_roots` fallback;
  `lockfileVersion` (not `version`) and omitted empty version; `deps pin <pkg>`;
  `OnConfigureDeps` runs before and after `FilterDeps`, top-down; cross-package
  read precedence includes `OnConfigureDeps` defaults; `check-symbols` keeps
  running after a blocked declaration write; registry packages are `SetGit`
  sources with a `.vmake_deps/<repo>/<pkg>/src` tree; global-option auto-export
  skips `mode`/`toolchain`/`target_os`/`target_triple` unless `SetMacroName`.
- `dirs.md` / `inspect.md`: linked local `SetGit` keeps `SourceDir()` and removes
  the `src` symlink; linked native/registry packages use the link path; a
  directly linked own-Git native member needs no nested tree; `srcDir` is
  `SourceTree()`, not `p.SrcDir()`; linked registry `packageDir` is the link
  path; linked native members are exempt from the nested-tree readiness rule.
- `toolchains.md`: only `cc`/`cxx` are version-probed; the hash covers
  `cc/cxx/ar/objcopy/size/objdump/nm/strip`, not `ld`/`ranlib`.
- Examples: upward search requires `vmake.json` or `build.go` (a `.vmake`-only
  ancestor does not count); canonical IDs in cross-package reads; `roots` in the
  config schema; `prebuilt` link records compare outputs by size/mtime/mode;
  defines and `autoconf.h` have different import-ordering behavior; `pkg link`
  source placement; native member `SetGit` support.

### Harness defects found

- `judge-buildscope.md` required `SetRoot(true)`, which `vmake doctor` reports as
  removed in VMake 2.0. The rubric now requires the removal and the
  `"root"`/`"roots"` declaration instead. `install-manifest` then passed.
- `judge-install-manifest.md` required a real 64-character `sha256`, which can
  only be satisfied by inventing a digest. It now accepts a marked placeholder
  with the statement that the archive digest must replace it. `install-manifest`
  then passed.
- Factcheck rounds are not idempotent: the same task returns different finding
  sets on successive runs (`refs` passed twice, then was not re-run; `examples`
  reported 5, 3, 5, 4 findings, then PASS). A single audit result is not a stable
  reward signal; detail audits need repeated runs or a pinned auditor session.

### Coverage

`firmware` exercises only the KConfig preset/`EnsureConfig` path. The editor tree
(`SetTree`/`OnEval`/`OnRender`/`OnLoad`), the built-in resolver (`SetRoot` and
friends), and `KConfigResult` have API signatures in `references/api.md` but no
behavior task; `COVERAGE.md` now marks that section `partial` and lists the gap.

## 2026-12-10 — Four-command protocol compatibility probes (no completed score)

Deepin 25 / Linux x86_64, Go 1.27.1 on host. Requested `compiler onrequire
factcheck-skill`, baseline only, `self-reported`, separate disposable checkouts.

| Controller / role model | Observed result |
| --- | --- |
| Pi 1.9.0 nested worker | No fresh-child dispatch tool exposed; stopped before `start`. |
| Top-level Pi / `openai/gpt-6.2-astra` | The fresh compiler solver used the pinned CLI, ran hello and reported the run-specific gcc path. Its required command file was absent, so `compiler` failed. A harness verification hook submitted an already consumed job ID and stopped on `no matching outstanding job`. `finish` cleaned up the incomplete round. |
| Codex CLI 0.154.0 writer profile / no role model exercised | `start` reported `missing go` inside the profile; no run or child created. |

Neither probe qualifies this harness/profile combination for full-loop compatibility. No partial score or synthetic gate test enters the pass-rate series.

### Direct `multi` follow-up (not a scored round)

On the same host, a top-level Pi session dispatched the same `multi` task to fresh Pi `delegate` and Codex `codex-exec-writer` sessions. Each received a clean copy of `test_data/03_multi_target`, the same prebuilt binary and an explicit path to its installed skill (digest `c7ce4a3aab054a1687bb930e73206276ae948a6fe219a99831956a8f8b32eef3`). Neither needed Go or the loop controller to solve the task.

| Solver | Native build report | Native test report |
| --- | --- | --- |
| Pi `delegate` | `succeeded`, 2 targets built | `//:tests` passed, exit 0 |
| Codex `codex-exec-writer` | `succeeded`, 2 targets built | `//:tests` passed, exit 0 |

The parent checked both pairs of schema-v2 reports. This tests executing one supplied-skill task, not native skill discovery, command-policy compliance or either harness's ability to drive a full scored loop.

## 2026-12-10 — Internal M2 rehearsal: integrate libwave (one session, unscored)

A fresh Pi `delegate` (`openai/gpt-6.2-astra`, Linux, host toolchain, CMake 3.31.4) received [brglng/libwave at `8d285a7`](https://github.com/brglng/libwave/tree/8d285a7cc45dc782a147bbb9e2a4530839ecc8d7), vmake `v1.1.10+dirty` (`3f245f2d`) and the explicitly supplied private skill install (same digest as the `multi` probe). The checkout had CMake and a `write-f32` test program, no `build.go` and no CTest registration. The brief specified outcomes, not VMake commands or APIs.

| Outcome | What the parent verified |
| --- | --- |
| Integrate and build | The solver's `build.go` uses upstream CMake. The initial log shows `src/wave.c` and `tests/write_f32/main.c` compiled and both the archive and executable linked. |
| Run the upstream test | VMake ran the CMake-built `//:write-f32` as a native test (1/1, exit 0). Its `out.wav` is 1,764,044 bytes with a mono 44,100 Hz IEEE-float WAVE header. |
| Install an SDK | Both `install/lib/libwave.a` and `install/include/wave.h` match the install report's SHA-256 values and source artifacts. The package manifest records `//` at the upstream revision; it is not the file hash list. |
| Explain an unchanged build | The solver correctly distinguished `wave` being up to date from the invocation being a no-op. Configure was cached; one callback still ran two external stages, with no compile or link (`noOp: false`). |

No operator help or failed build/test/install step. The only snag observed was a tracked `.gitignore` change made by VMake; the solver found the behavior in the installed `references/inspect.md`, restored the line and left no upstream tracked diff. The visible tool calls show reads of the installed skill, libwave and the reports, not the VMake checkout. This is tool-record evidence, not filesystem isolation. This one successful integration does not establish native skill discovery, other projects/models, or external-adopter M2 acceptance.

## 2026-12-10 — `configs` baseline (first direct-workflow cycle)

First run of the direct workflow introduced in `a3073bb`, and the first
behavior task for the tracked-configuration gap. Both tasks passed, so no skill
edit was made (README step 2: no edit is a valid result).

| field | value |
| --- | --- |
| host | Deepin 25, Linux 6.18.56-amd64 x86_64, gcc 12.3.0 |
| source | `a3073bb` plus the uncommitted `prompts/configs.md` and this record |
| vmake | `v1.1.11-0.20261210094938-a3073bbadbe2`, built with `CGO_ENABLED=0 go build ./cmd/vmake` |
| go | go1.27.1 linux/amd64 |
| agent | fresh Pi child `vmake-solver`, `deepseek/deepseek-flash`, thinking high |
| skill | installed from the same binary; digest `c7ce4a3a…`, 29,008 words |
| isolation | fixture copies under `/tmp`, absolute vmake wrapper with a round-private `HOME`, child system prompt replaced, `inheritSkills: false`, `skillPath` pointed at the private install |

Task brief: [prompts/configs.md](prompts/configs.md). Fixture: one root package
with a `greeting` choice option (`hello`/`bonjour`), one `src/main.c`, and no
`configs/`. Regression: [prompts/multi-target.md](prompts/multi-target.md) on a
copy of `test_data/03_multi_target` without outputs.

| task | result | evidence |
| --- | --- | --- |
| `configs` | PASS | `configs/debug.json` and `configs/release.json`; `config check --all` printed `OK` for both, exit 0; debug compile command `-O0 -g` without `-DNDEBUG`, artifact `build/98f8…/greeter` printed `hello`; release compile command `-O2 -g -DNDEBUG`, artifact `build/1f21…/greeter` printed `bonjour`; `config use release` changed only `.vmake/local.json` and a plain build used `optimization: 2, assertions: false`; final `config use debug` restored `* configs/debug.json`. `build.go` and `src/main.c` hashes matched the fixture. |
| `multi` | PASS | fresh `build/vmake-build.json` `succeeded` (2 targets built) and `build/vmake-test.json` `succeeded` with `testsFound: 1` and `tests: [{name: //:tests, passed: true, exitCode: 0}]`; running the built `tests` binary printed `All tests passed!` and exited 0. |

The solver read `SKILL.md` and the options, CLI, dirs and config-example
references, then used documented CLI behavior. It pinned the debug defaults
explicitly instead of leaving them sparse; still valid. It also set the
team-shared default with a hand-written `.vmake/project.json`
(`{"default_config":"debug"}`) because no CLI sets that field; `config list` and
a plain build honored it with `.vmake/local.json` removed. That is a product gap
(no `config default` command), not a skill error, and the documented state file
made it work without inventing a flag.

Session tool records show only skill and fixture paths; the checkout was not
read. That is tool-record evidence, not filesystem isolation. Temporary copies
and the one-off solver agent definition were removed after recording.

## 2026-12-10 — Full detail audit and skill update

Full four-way factcheck of every shipped skill file against `a3073bb` and the
freshly built CLI. The first audits returned 28 findings (3 `SKILL.md`, 2
`api.md`, 15 references, 8 examples). After the fixes, a re-audit returned
`SKILL.md` PASS, `api.md` 3, references 8 and examples 5. After those fixes, a
final targeted re-audit returned `api.md` PASS, references PASS and examples 1
(the `vmake test` host-platform precondition), which was fixed. A later review
of the staged diff found three remaining accuracy issues (test preflight in
multi-unit builds, wrapped versus process-cwd relative paths, and
compiler-independent host identity) plus a missing reproducible `configs`
fixture; all were corrected and revalidated. `references/cli.md` is generated
and covered by `TestSkillCLISnapshot`.

| field | value |
| --- | --- |
| host | Deepin 25, Linux 6.18.56-amd64 x86_64, gcc 12.3.0 |
| source | `a3073bb` plus the uncommitted skill edits and `scripts/skill-loop/fixtures/configs` |
| vmake | `v1.1.11-0.20261210094938-a3073bbadbe2+dirty`, built with `CGO_ENABLED=0 go build ./cmd/vmake` |
| go | go1.27.1 linux/amd64 |
| agent | `vmake-factchecker` children and fresh `vmake-solver` children, `deepseek/deepseek-flash`, thinking high |
| skill | 21 Markdown files, 30,013 words; digest `31f01b3b6d809bdeed67ae9b748f8fff92cd9e30744a5c2da27a4086d95c778a` |

### Fixed

- `SKILL.md`: Kconfig metadata is declared in `OnConfig`, not `OnPackage`;
  host-package BuildKey exceptions (`SetHostPackage`); remote/native output
  location under `.vmake_deps/out/<canonical-key>/<keyDir>/`;
  `SetCompilerIndependent(true)` precedence for host tool identity.
- `api.md`: removed `Package.SetGenConfigHeader`; added `DepRef.Unit`,
  `NewDepConfigContext`, `ValidateOptionValue` and `ValuesEqual`; removed
  `inspect --json`; removed `*Package` from the option-declaration surface;
  completed the non-returning-setter list; corrected host-flag rotation,
  target-path roots, and linked `SourceDir()`.
- `dirs.md`: remote output keys no longer use `<memberDir>`/`root`; target
  source paths and `SetPrebuilt` resolve from the package build source root
  (`RecipeDir` local/native, `SourceDir` registry); local/native `SetGit`
  checkouts need absolute `ctx.SourceDir()` paths; `SetCMake*Dir` returns
  `*BuildContext`; host tool identity covers `SetCompilerIndependent` and
  non-void targets; `OnPackage`/`OnConfig` do not expose
  `SourceDir()`/`BuildDir()`.
- `gotchas.md`: relative wrapped script I/O and process-cwd APIs follow
  different roots outside bound lifecycle phases; removed the stale
  `SetGlobalFlags` symbol; global flags rotate every non-host package.
- `inspect.md`: `sourceDir` is the inspected tree (checkout, link path, or
  fallback); multi-unit top-level toolchain/axes/roots/toolchainInfo/graph and
  `overrides` shapes; `packageDir` and `omitempty` rules.
- `build-result.md`: multi-unit `units[]`, per-entry `unit`, omitted top-level
  fields; single-unit preflight vs multi-unit per-test platform checks.
- `toolchains.md`: `clean --all` still evaluates declared `OnClean` through
  inspection.
- `advanced-build.md`: multi-unit manifest replaces top-level toolchain/axes
  with `units[]`.
- `platforms.md`: no `src` symlink for local `SetGit`.
- Examples: remote output path, `SourceDir` definition, `.vmake-install`
  rules, void `ctx.Run`, removed visibility getters, version-script path
  (`$builddir`, no cwd fallback), local `SetGit` absolute paths,
  `SetLinkable(false)` for an internal helper binary, conditional-dependency
  `vmake.json`/repo prerequisite, complete `multi-package.md` layout, C helper
  ordering, and single-unit vs multi-unit test preflight.
- `scripts/skill-loop`: added the tracked `fixtures/configs` project, the
  `prompts/configs.md` task, and maintainer acceptance steps for both.

### Behavior regression and run notes

- Fresh `configs` solver on the final digest: two CLI-created tracked configs,
  `.vmake/project.json` defaulting to debug with no local cursor,
  `config check --all` OK, debug `-O0 -g`/`hello`, release `-O2 -g -DNDEBUG`/
  `bonjour`, separate build keys, `config use` switch, and unchanged source
  hashes. Removing the local cursor selected the project default again.
- Fresh `multi` solver on the final digest: `vmake-build.json` succeeded (2
  targets), `vmake-test.json` succeeded with `//:tests` passed/exit 0, built
  test binary printed `All tests passed!`.
- Independent CLI checks of the review corrections: a single-unit all-cross
  project fails `vmake test` preflight, while a multi-unit all-cross project
  with no test targets exits 0 with `Tests succeeded: no test targets`; in a
  subpackage's `OnRequire`, wrapped `os.ReadFile("x")` reads the subpackage
  while `os.Readlink("x")` uses the invocation directory; implicit and
  compiler-independent void host packages produce different `buildKey`s.
- The `test_data/07_subbuild_codegen` `ctx.Run` edit was reverted. That
  fixture is skipped by snapshots and has an independent host→non-host
  dependency failure, so a one-line return fix was not a verified fixture fix.
- During an earlier measurement the host's global
  `@earendil-works/pi-coding-agent` install disappeared and the re-audit
  children failed before launch. A tool-record scan found no subagent command
  touching `~/.bun` or `pi-coding-agent`; all destructive commands targeted
  `/tmp` fixtures. The host install was restored externally, and the full
  re-audit and behavior suite then ran successfully.
- `TestSkill*` passes; `vmake skill install` installed the updated copy and
  `vmake doctor` reports a match. No commit.
