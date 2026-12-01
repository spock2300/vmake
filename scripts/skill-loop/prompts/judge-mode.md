You are a strict rubric judge. Use only the installed `vmake` skill (load it with the skill tool, id: `vmake`). Do not use outside knowledge to fill gaps.

The candidate answer is between `<<<ANSWER>>>` and `<<<END>>>`.

PASS only if the answer states all of these vmake facts:
- The build mode is three independent global options: `optimization` (`0`-`3`, `s` → `-O<level>`, default `0`), `debug_info` (`on`/`off` → `-g`, default `on`) and `assertions` (`on`/`off`; `off` → `-DNDEBUG`, default `on`).
- There is no `mode` preset and no `--mode` flag; combinations such as `-O2 -g` or `-O2` with `assert()` enabled are set with `--set debug_info=on` / `--set assertions=on`.
- Flags are ordered target → axes → global: axis flags are appended after target flags and before global flags, so a global `-O3` overrides the axis level.
- Board-specific flags use `SetOnApply` with `AddGlobalDefines`/`AddGlobalCFlags`/`AddGlobalCxxFlags`/`AddGlobalLdFlags`/`AddGlobalLinks`; these are buffered per package and applied only to packages that survive `FilterDeps`.
- Changing an axis or a global flag rotates the BuildKey and therefore every package's `BuildDir`; use target/public flags for library-specific settings.

FAIL if the answer says global flags are applied before the axis flags, axis flags are applied after global flags, or global flags do not affect the BuildKey.

Return exactly one line, starting with `PASS` or `FAIL`, followed by a short reason.
