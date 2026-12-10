# Improve the installed vmake skill

**Start here when asked to improve the vmake skill.** The goal is for a fresh agent to complete a user's task with the installed skill and CLI, without consulting VMake's implementation. The agent may read and work on the *user's project*. Judge the result, not whether it recited the expected API. Use the driving session's todo list if the work is long; no controller script or particular agent CLI is required.

## One improvement cycle

1. **Choose an outcome before editing.** Start with the user's failed workflow. If none was supplied, take an unresolved operator failure from [RESULTS.md](RESULTS.md); otherwise pick a high-impact untested workflow from [COVERAGE.md](COVERAGE.md). If you need a known end-to-end baseline, use [libwave](#libwave-integration). Name one related, previously working task as a regression check, and write down the observable pass conditions for both. A new task should say what to deliver, not which command or API to use.
2. **Observe the baseline.** Give a fresh solver a clean project outside this checkout, the matching binary and installed skill, the [solver rules](prompts/rules.md) and **only the chosen task brief**. Build with `CGO_ENABLED=0 go build -o vmake ./cmd/vmake` and use that binary for `skill install` and the task; give vmake a private `HOME`, not the harness. Run both tasks separately on clean inputs. Keep the solver's first wrong turn or blocking question, the skill section it used (if known), and the report, artifact or raw verdict that shows the outcome. Don't rescue the solver or count a coached retry. If both pass, record the evidence and stop: no edit is a valid result.
3. **Find the cause of the failure.** The maintainer, unlike the solver, can check the CLI and implementation. If a prerequisite or permission is missing, report the blocker. If the requested operation isn't supported, record the product gap; don't teach a fictitious workaround. If a skill claim is wrong, correct it; if the answer exists but the solver never found it, fix the routing cue; if the steps don't compose, fix the relevant example. An unstable judge or an incorrect rubric is an evaluation problem: fix that before attributing a failure to the skill and establish a new baseline if the criterion changed.
4. **Make one candidate.** Give the [author brief](prompts/author.md) the observed failure and verified behavior. Work in a disposable copy of the baseline tree (including any current skill edits). Change the smallest relevant part of `cmd/vmake/skills/vmake/`, not the task, fixture or rubric. Inspect the candidate diff against that baseline and run `CGO_ENABLED=0 go test ./cmd/vmake -run '^TestSkill' -count=1`. No skill change, an out-of-scope edit or a failed static check stops the candidate before measurement.
5. **Rerun, decide, record.** Rebuild and privately install the candidate. Repeat the same briefs and checks on fresh copies with new sessions, unchanged model, permissions and prerequisites. Keep the skill-only diff **only if the observed failure is fixed and the regression stays passing**; otherwise discard the candidate without reverting the operator's work. No commit. In [RESULTS.md](RESULTS.md), record task and fixture revision, harness/model, skill revision or digest, baseline evidence → first failure and cause → changed section (or none) → rerun evidence and decision. Distinguish session claims from tool records and artifact checks; an unavailable trace isn't proof of zero violations. Remove temporary copies after retaining the evidence needed for review.

## Choose evidence to match the task

- **Run an existing project.** For [multi](prompts/multi-target.md), copy `test_data/03_multi_target` without outputs. Require fresh `build/vmake-build.json` and `build/vmake-test.json` with `status: succeeded`, a nonempty test list including `//:tests`, and every test passed. For [compiler](prompts/compiler.md), use `test_data/01_simple_c` with a preselected compiler outside `PATH`. Run the built `hello` (exit 0, `Hello, VMake!`) and match the answer's absolute compiler path to the selected toolchain and `build/compile_commands.json`.
- **Switch tracked configurations.** For [configs](prompts/configs.md), copy [fixtures/configs/](fixtures/configs/) to a fresh directory outside this checkout; it starts with only `build.go` and `src/main.c`. Check both tracked configs with `config check --all`. Verify that debug is the default on a copy without `.vmake/local.json` (not just the current machine's selection). Save `build/compile_commands.json` and `build/vmake-build.json` after each build before the next overwrites them. Run both reported artifacts: debug must print `hello` with `-O0 -g` and no `-DNDEBUG`; release must print `bonjour` with optimization enabled and `-DNDEBUG`. Check that plain builds select release and then debug on the local switch and restore, with unchanged tracked configs. Compare `build.go` and `src/` with the pristine fixture.
- **Explain a documented rule.** Give a fresh judge the installed skill, the matching `judge-<task>.md` from [prompts/](prompts/) and the verbatim answer between `<<<ANSWER>>>` and `<<<END>>>`. Only the first line can pass: `head -n 1 reply.txt | grep -Eq '^PASS([:[:space:]]|$)'`. A rubric pass is not a successful build.
- **Audit a claim.** A read-only `factcheck-*` session compares the candidate Markdown with its source tree and CLI. Verify each reported discrepancy before editing. Keep source access out of solver sessions.

### libwave integration

For a fresh CMake integration, give the solver a clean checkout of [brglng/libwave](https://github.com/brglng/libwave) at `8d285a7cc45dc782a147bbb9e2a4530839ecc8d7` with no `build.go` or outputs, on a host with a working C/C++ toolchain and CMake. Send the [libwave brief](prompts/libwave.md), **not** the previous answer, wrapper or these acceptance checks. Keep report snapshots before a later invocation replaces them.

| Pass condition (all required) | Independent check |
| --- | --- |
| Uses the existing CMake build | Inspect the integration diff and initial build log for the upstream library and `tests/write_f32/main.c`; upstream tracked files stay unchanged. |
| Runs the upstream test | Check that VMake ran the CMake-built `write-f32` successfully and produced a fresh `out.wav` with the expected mono 44.1 kHz float WAVE format. A successful CTest invocation with zero tests does not count. |
| Installs a usable SDK | Compare the library and public `wave.h` under the actual project install prefix against their built/source counterparts and `artifacts[].sha256` in the install build report. `install/manifest.json` identifies packages, not file hashes. |
| Explains a real build state | Compare the solver's explanation of the unchanged build against its log and report. Do not require a particular cache strategy; an up-to-date library alone does not prove the whole invocation was a no-op. |

This is an internal rehearsal, not external-adopter M2 acceptance. Pair it with a smaller task such as `multi` when changing CMake or test guidance.

## Only for a scored comparison

Fix the task set, host, model, harness, command-evidence source and round limit **before** the baseline. Retain each task's verdict and command evidence; a solver breaking the rules fails and counts as one flagged task. Label independent tool records versus self-reports. No score for a partial run or missing required evidence; don't compare different evidence modes. For release gates, use the task set in [GOALS.md](../../docs/GOALS.md).

Require strict improvement of the complete tuple `(passes, -flagged tasks, -skill words)`, in that order. Count words in each source tree with `find cmd/vmake/skills/vmake -type f -name '*.md' -exec cat {} + | wc -w`. For raw counts such as `baseline='[2,0,430]'` and `candidate='[2,0,425]'`, compare mechanically:

```sh
jq -en --argjson old "$baseline" --argjson new "$candidate" 'def score: [.[0], -(.[1]), -(.[2])]; ($new|score) > ($old|score)'
```

Only exit 0 passes the score gate. Stop on all pass with no flagged tasks, the first non-improvement or the round limit. A single direct task is not a scored round.
