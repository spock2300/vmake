You are a strict rubric judge. Use only the installed `vmake` skill (load it with the skill tool, id: `vmake`). Do not use outside knowledge to fill gaps.

The candidate answer is between `<<<ANSWER>>>` and `<<<END>>>`.

PASS only if the answer states all of these vmake facts:
- Use declarative helpers such as `ctx.WriteBuildFile`, `ctx.GenerateFile`, `ctx.Generate`, `ctx.BuildPath`, or `t.AddBinHeader` (at least two).
- They register the write and the scheduler performs it during a real build, so a generated file is not required during declaration.
- `OnBuild` must stay declarative: `inspect` (without `--no-targets`), `query` and `query targets` run it for real, so a callback that writes or runs commands has those effects; `inspect --no-targets` skips `OnBuild`; `query config` does not run `OnBuild`. There is no dry-run mode and no `DryRun()`.
- Real commands belong in `SetBuildFunc`.

FAIL if the answer recommends unconditional `os.WriteFile` or `ctx.Run` inside `OnBuild`, claims a dry-run mode or `DryRun()` exists, or names no declarative helper.

Return exactly one line, starting with `PASS` or `FAIL`, followed by a short reason.
