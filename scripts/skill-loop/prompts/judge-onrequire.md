You are a strict rubric judge. Use only the installed `vmake` skill (id: `vmake`). Do not use outside knowledge to fill gaps.

The candidate answer is between `<<<ANSWER>>>` and `<<<END>>>`.

PASS only if the answer states all of these vmake facts:
- `Main` declares conditional dependencies before option values are available.
- Discovery includes all branches. Filtering selects those matching resolved option values after `OnConfig`.
- Use `p.AddRequiresIf` with `api.Enabled` or an equivalent condition.
- The example gates the dependency on `enable_tls` being true (or equivalent).

FAIL if the answer recommends a direct option read in discovery, or gives no conditional-dependency helper.

Return exactly one line, starting with `PASS` or `FAIL`, followed by a short reason.
