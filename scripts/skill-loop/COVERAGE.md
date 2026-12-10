# Skill coverage map

This map answers "do the optimization targets cover the whole skill?".
There are three levels:

- **static** - deterministic test over the shipped Markdown/Go/CLI text.
- **behavior** - a solver task with a judge or a build assertion.
- **gap** - not exercised yet.

Static coverage is broad: every Go block is parsed and method-checked, every
fenced `vmake` command is checked against the Cobra tree, links and removed
flags are checked, and `api.*` symbols are checked.

Behavior coverage is cluster-based, not sentence-by-sentence. The task briefs
and matching rubrics live in [prompts/](prompts/); one task can cover several sections.
A rubric pass shows the solver could **explain** the topic, not that it performed the operation. Execution tasks are `compiler`, `multi` and [libwave integration](README.md#libwave-integration). The [libwave rehearsal](RESULTS.md#2026-12-10--internal-m2-rehearsal-integrate-libwave-one-session-unscored) checked all four outcomes together: author a CMake integration, run the upstream test, install an SDK and explain a repeat build. External-adopter M2 is separate.

A separate **detail audit** checks the Markdown against code/CLI rather than
behavior: `factcheck-skill`, `factcheck-api`, `factcheck-refs`, and
`factcheck-examples`. These tasks have repository access and return `PASS` or a
numbered discrepancy list. All current skill files have been through this
audit; the factcheck tasks keep it repeatable.

## SKILL.md

| Section | Covered by | Level |
| --- | --- | --- |
| 0. Before You Run vmake | compiler, public, buildkey, dryrun | behavior |
| Lifecycle & Dependency-Graph Model | onrequire, options, install, clean | partial |
| Minimal `build.go` | TestSkillGoBlocksParse, TestSkillMethodReferences, TestSkillAPISymbols | static |
| Quick Commands | TestSkillCLIExamples, TestSkillRemovedCLIFlags, TestSkillCLISnapshot, inspect-report | behavior |
| Directory Layout | buildkey | behavior |
| Core Invariants | buildscope, compiler, onrequire, public, dryrun | behavior |
| Task Routing (References & Examples) | TestSkillCrossReferences; all behavior tasks | static + behavior |

## References

| File | Covered by | Level |
| --- | --- | --- |
| advanced-build.md | targets, prebuilt, symbols, install, cmake, firmware, clean | behavior |
| api.md | TestSkillAPISymbols, TestSkillMethodReferences; behavior subset | static + partial behavior |
| build-result.md | multi, inspect-report | behavior |
| cli.md | TestSkillCLISnapshot, TestSkillCLIExamples | static |
| containers-and-deps.md | onrequire, packages | behavior |
| dirs.md | buildkey; path accessors partial | partial |
| gotchas.md | onrequire, public, dryrun; patching and `[]string` gaps | partial |
| inspect.md | inspect-report | behavior |
| options-and-flags.md | options, mode, buildkey | behavior |
| platforms.md | platform | behavior |
| toolchains.md | compiler, install-manifest, platform | behavior |

## Examples

| Example | Covered by | Level |
| --- | --- | --- |
| complete.md | composite of many tasks | partial |
| config-and-conditional.md | onrequire, options | partial |
| embedded-firmware.md | firmware | behavior |
| lifecycle-hooks.md | install, clean | behavior |
| multi-package.md | multi, targets | behavior |
| simple.md | compiler, multi | behavior |
| symbol-management.md | symbols | behavior |
| third-party.md | cmake, prebuilt, packages | behavior |

## Remaining gaps

These are not covered behaviorally yet:

- Multiple tracked configurations (`configs/*.json`, `config copy/use/check`, `-c`, `.vmake/project.json`, `.vmake/local.json`) and
  per-configuration build keys.
- Multi-module workspace roots, local package dependency graphs, and `vmake.json` `exports`/`dev_roots`.
- `AddPatches`/`SetPatches` source patching, including the `[]string` spread
  gotcha.
- KConfig editor modes (`SetTree`/`OnEval`/`OnRender`/`OnLoad`), the built-in
  resolver (`SetRoot` and friends), and `KConfigResult`: `references/api.md`
  lists the surface, but no behavior task exercises it. `firmware` covers only
  the preset/`EnsureConfig` path.
- Full lifecycle callback ordering across `OnPackage`/`OnConfig`/`OnBuild`/
  `OnInstall`/`OnClean`.
- Actual `check-symbols`, manifest, cache, and lockfile command behavior.
- Windows/macOS builds (the loop runs on the host; platform knowledge is
  covered, native execution is not).
- Every example file as a standalone fixture; the examples are covered by
  clusters, not one task per file.

To cover a gap, add a task brief under [prompts/](prompts/) with a matching judge rubric or a check against actual build artifacts. Update this map when the task has been exercised.
