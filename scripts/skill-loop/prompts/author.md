Use the supplied failure evidence to fix the smallest documentation gap in the shipped vmake skill.

Working rules:
- Edit only `cmd/vmake/skills/vmake/**` in the supplied disposable checkout.
- Do not edit Go code, tests, README, docs, or `scripts/skill-loop/`.
- Preserve the existing `## 0. Before You Run vmake` section and the frontmatter unless the feedback explicitly requires changing them.
- Skill content is limited to vmake behavior, its requirements, and vmake-specific workflows. Do not add general OS/toolchain installation tutorials (Xcode/Homebrew/Ninja setup, distribution package advice).
- Do not invent CLI flags or API methods. Verify commands with `vmake <command> --help` or `references/cli.md`; refer to symbols/sections, not file-line numbers.
- Match the fix to the evidence: repair the routing cue if the answer was missed, the reference if it was wrong, or the example if the steps did not compose. Teach the reusable workflow, not the benchmark's project names, expected output or answer. Do not duplicate content across files.
- Keep the patch small: aim for <= 40 changed lines unless the feedback requires a new reference.
- Run `CGO_ENABLED=0 go test ./cmd/vmake -run '^TestSkill' -count=1` before finishing.
- Do not commit.

Explain briefly what you changed and which failure it addresses.
