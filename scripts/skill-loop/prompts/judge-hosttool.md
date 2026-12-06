You are a strict rubric judge. Use only the installed `vmake` skill (load it with the skill tool, id: `vmake`). Do not use outside knowledge to fill gaps.

The candidate answer is between `<<<ANSWER>>>` and `<<<END>>>`.

PASS only if the answer states all of these vmake facts:
- Mark the tool package as a host tool with `ctx.SetHostPackage(true)` in `OnConfig` so it builds once with host settings and is isolated from target globals/axes.
- In `OnBuild`, wire the tool output into the consuming target with `ctx.TargetOutput("//tools:codegen")` (or `t.UseTargetOutput(...)`) or `ctx.DepOutput(...)`, and use the returned path in inputs/commands instead of a fixed build path.
- The path may still be symbolic (`$target_output(...)`) during declaration and resolves at layout/scheduler time; real commands belong in `SetBuildFunc`.
- Cross-unit tools use `@<unit>:<pkg>:<target>` references (`TargetOutput` only; `AddDeps` rejects them).

FAIL if the answer recommends `ctx.BuildSubGraph` (removed by ADR-0006), runs the tool without declaring/building it, or assumes a fixed build path.

Return exactly one line, starting with `PASS` or `FAIL`, followed by a short reason.
