# VMake Integration Test Fixtures

Each numbered directory under `test_data/` (and `test_linux/17_firmware` on Linux) is an isolated VMake 2.0 project. Always invoke `vmake` from inside the individual fixture directory—never from `test_data/` itself:

```bash
(cd test_data/01_simple_c && ../../vmake build)
```

## Full Snapshot & Standalone Verification

From an isolated outside-worktree `HOME`/`VMAKE_HOME` at the repository root (see [AGENTS.md](../AGENTS.md#pre-commit-snapshot--integration-gate)):

```bash
set -e
CGO_ENABLED=0 go build -o vmake ./cmd/vmake
sh test_data/25_subpackage/setup.sh
(cd test_data/_snapshot && CGO_ENABLED=0 go test -count=1 -v)
for project in 07_subbuild_codegen 08_with_package 09_with_curl 10_local_repo; do
  (cd "test_data/$project" && ../../vmake deps sync && ../../vmake build -i && ../../vmake build --locked --offline -i)
done
```

- `test_data/_snapshot` automatically discovers every top-level `test_data/*` fixture (excluding standalone `07`–`10`, and ELF-only `12`/`22`–`24` on `darwin`) plus `test_linux/17_firmware` on Linux, comparing installed artifacts, normalized manifests, `build/compile_commands.json`, and `source_tree_hash`. See [_snapshot/README.md](_snapshot/README.md).
- `test_data/25_subpackage/setup.sh` registers and trusts the local `subtest` native repository inside the active isolated `VMAKE_HOME`.
