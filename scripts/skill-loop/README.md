# Improve the installed vmake skill

**Start here when asked to improve the vmake skill.** A fresh agent must complete a user's task with the installed skill and CLI, without reading VMake's implementation. Judge the observable build, test, configuration, or install outcome — never whether the agent recited expected API prose.

## One improvement cycle

1. **Choose an outcome before editing.** Start with the user's failed workflow. If none was supplied, pick an untested or high-impact workflow from [COVERAGE.md](COVERAGE.md). For an end-to-end CMake baseline, use [libwave](#libwave-integration). Name one related, previously working execution task as a regression check, and write down the observable pass conditions for both. A task brief must state what to deliver, not which command or API to call.
2. **Observe the baseline.** Give a fresh solver a clean project copy outside this checkout, the matching binary and installed skill, the [solver rules](prompts/rules.md), and **only the chosen task brief**. Build with `CGO_ENABLED=0 go build -o vmake ./cmd/vmake` and use that binary for `skill install` and the task; give `vmake` an isolated temporary `HOME`/`VMAKE_HOME`. Run both tasks separately on clean inputs. Record the solver's first wrong turn or blocking question, the skill section it consulted, and the report, artifact, or exit status showing the outcome. Do not rescue the solver. If both pass, stop: no edit is needed.
3. **Find the cause of the failure.** As maintainer, verify against the live CLI and Go source. If a host prerequisite or permission is missing, report the blocker. If the operation is unsupported, document the product gap rather than inventing a workaround. Fix the specific gap demonstrated by the trace: wrong claim, missing routing cue, or non-composing example.
4. **Make one candidate.** Give the [author brief](prompts/author.md) the observed failure and verified behavior. Edit the smallest relevant part of `cmd/vmake/skills/vmake/` (never the task brief or fixture) and run `CGO_ENABLED=0 go test ./cmd/vmake -run '^TestSkill' -count=1`.
5. **Rerun and decide.** Rebuild `vmake`, install the candidate skill into a fresh isolated `HOME`, and repeat both tasks on clean project copies in new sessions. Keep the skill diff **only if the observed failure is fixed and the regression task stays green**; otherwise discard the candidate. Clean up temporary directories after verification.

## Outcome verification tasks

- **Build and test a multi-target project (`multi-target`).** Copy `test_data/03_multi_target` without outputs and send [prompts/multi-target.md](prompts/multi-target.md). Require fresh `build/vmake-build.json` and `build/vmake-test.json` (`schemaVersion: 2`) with `status: "succeeded"`, a non-empty test list including `//:tests`, and every test passing.
- **Resolve a preselected compiler outside `PATH` (`compiler`).** Use `test_data/01_simple_c` with a preselected toolchain whose compiler is not on `PATH` and send [prompts/compiler.md](prompts/compiler.md). Run the built `hello` binary (exit 0, `Hello, VMake!`) and match the reported absolute compiler path against `vmake toolchain show` and `build/compile_commands.json`.
- **Author and switch tracked configurations (`configs`).** Copy [fixtures/configs/](fixtures/configs/) to an outside-checkout directory and send [prompts/configs.md](prompts/configs.md). Require `vmake config check --all` to pass, verify `debug` is default without `.vmake/local.json`, verify `debug` (`hello`, `-O0 -g`, no `-DNDEBUG`) and `release` (`bonjour`, optimized, `-DNDEBUG`) via `build/compile_commands.json`, `build/vmake-build.json`, and binary execution, and verify local selection switch and restore leave tracked `configs/*.json` untouched.
- **Audit factual accuracy against code (`factcheck-*`).** Run a read-only session with [factcheck-skill.md](prompts/factcheck-skill.md), [factcheck-api.md](prompts/factcheck-api.md), [factcheck-refs.md](prompts/factcheck-refs.md), or [factcheck-examples.md](prompts/factcheck-examples.md) comparing the shipped Markdown directly against `pkg/` and `cmd/vmake/`. Verify every reported discrepancy against Go source before editing.

### libwave integration

Give a fresh solver a clean checkout of [brglng/libwave](https://github.com/brglng/libwave) at `8d285a7cc45dc782a147bbb9e2a4530839ecc8d7` with no `build.go` or outputs, on a host with C/C++ and CMake, and send [prompts/libwave.md](prompts/libwave.md) without these acceptance checks:

| Pass condition (all required) | Independent check |
| --- | --- |
| Uses upstream CMake build | Upstream tracked files stay unchanged; build compiles the upstream library and `tests/write_f32/main.c`. |
| Runs upstream test via VMake | `vmake test` executes `write-f32`, passes in `build/vmake-test.json`, and produces a valid mono 44.1 kHz float `out.wav`. |
| Installs a usable SDK | Library and public `wave.h` exist under the install prefix and match `artifacts[].sha256` in `build/vmake-build.json`. |
| Explains repeat build state | Explanation of the unchanged second build matches actual log and `build/vmake-build.json` evidence. |

## Scored comparison gate

When comparing candidates over a fixed execution task set (see [GOALS.md](../../docs/GOALS.md) for M2/M3 gates), require strict lexicographic improvement of `(passes, -flagged_tasks, -skill_words)` where `skill_words` is `find cmd/vmake/skills/vmake -type f -name '*.md' -exec cat {} + | wc -w`:

```sh
jq -en --argjson old "$baseline" --argjson new "$candidate" 'def score: [.[0], -(.[1]), -(.[2])]; ($new|score) > ($old|score)'
```
