# Skill coverage map

`cmd/vmake/skills/vmake/` is verified through three mechanisms (no prose-policing regex tests):

- **derivation & real execution** (`cmd/vmake/skill_docs_test.go`, `cmd/vmake/script_examples_test.go`): `TestSkillCLISnapshot` (derives `references/cli.md` from Cobra), `TestSkillFrontmatter` (YAML frontmatter & install copy), `TestSkillCLIExamples` (validates fenced `vmake` commands against Cobra), and `TestSkillBuildScriptExamples` (runs complete `package main` examples through `go/types`, Yaegi, `BindEvalConfig`, and `BindEvalBuild`).
- **source fact-checks** (`prompts/factcheck-{skill,api,refs,examples}.md`): read-only audits comparing skill claims directly against `pkg/` and `cmd/vmake/`.
- **outcome execution tasks** (`prompts/{compiler,configs,multi-target,libwave}.md`): fresh solver sessions judged by exit codes, built binaries, `compile_commands.json`, `vmake-{build,test}.json`, and installed artifacts.

## Current coverage

| Area | Files | Verification |
| --- | --- | --- |
| Entrypoint & routing | `SKILL.md` | `TestSkillFrontmatter`, `TestSkillCLIExamples`, `factcheck-skill`, `compiler`, `configs`, `multi-target`, `libwave` |
| CLI reference | `references/cli.md` | `TestSkillCLISnapshot` (code-generated) |
| Script API surface | `references/api.md` | `factcheck-api` |
| Toolchains & platforms | `references/toolchains.md`, `references/platforms.md` | `factcheck-refs`, `compiler` |
| Configs, options & build axes | `references/options-and-flags.md` | `factcheck-refs`, `configs` |
| Targets, CMake, tests & SDK install | `references/advanced-build.md`, `references/build-result.md` | `factcheck-refs`, `multi-target`, `libwave` |
| Directories, containers & inspection | `references/dirs.md`, `references/containers-and-deps.md`, `references/inspect.md`, `references/gotchas.md` | `factcheck-refs` |
| Runnable examples | `examples/*.md` | `TestSkillBuildScriptExamples`, `factcheck-examples` |

## Remaining outcome-task gaps

Prioritize new solver tasks under [prompts/](prompts/) verified by real build/install artifacts:

- Multi-package workspace (`vmake.json` `roots`, `exports`, `visibility`, `vmake deps check`, `vmake inspect` v2).
- Multi-unit firmware + host-tool build (`units`, `SetHostPackage`, cross-unit `UseTargetOutput("@unit:pkg:target")`).
- Built-in Kconfig pipeline (`ConfigContext.KConfig`, `SetRoot`, `SetForcedValues`, `KConfigResult` + `WriteBuildFile`).
- Cross-container Go helpers (`script.{module,exports,imports}`) and `AddPatches` on managed `SetGit` sources.
- ELF symbol hiding, version scripts, and `vmake check-symbols --strict`.
