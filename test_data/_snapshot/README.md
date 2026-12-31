# VMake Snapshot Tests

Golden snapshot tests for vmake build behavior. Each `test_data/*` project is
built from clean, and its `install/` tree + `build/compile_commands.json` are
hashed and compared against a baseline.

## Isolation

Each project run creates an outside-worktree temporary root with isolated `HOME`, `VMAKE_HOME`, `VMAKE_CACHE`, `TMPDIR`/`TMP`/`TEMP`, and `GOCACHE`, sets `VMAKE_TRUST_ALL=1` under that isolated `VMAKE_HOME`, clears inherited Git locators, and verifies the caller's `$HOME/.vmake` is untouched.

Baselines are checkout-path and compiler-metadata independent: text artifacts normalize `<ROOT>` and `<HOME>`; ELF artifacts use canonical semantic fingerprints (class/type/machine, program headers, non-debug sections, normalized `NEEDED`/`SONAME`, and non-local symbols, ignoring DWARF, `.comment`, and build-id); each snapshot also records `source_tree_hash` over project sources so source edits always drift while local and CI checkouts match without `-update`.

Full runs copy `$VMAKE_HOME/repos/*` (such as `official` and `test_build`) from an isolated outer `VMAKE_HOME` into each subtest's storage root and run `test_data/25_subpackage/setup.sh` inside that isolated root.

## Usage

```bash
# From this directory:
go test                                    # compare against baselines
go test -update                            # regenerate baselines
go test -run 'TestSnapshotsTestData/01_simple_c'   # single project
VMAKE_SNAPSHOT_UPDATE=1 go test            # regenerate via env var

# PR/CI deterministic subset (no remote/external fixtures):
go test -run 'TestSnapshotsTestData/(01_simple_c|02_with_config|03_multi_target|05_conditional|18_config_header|19_config_defines|21_root_package)$' -count=1

# From repo root:
CGO_ENABLED=0 go build -o vmake ./cmd/vmake  # rebuild vmake first
(cd test_data/_snapshot && go test)
```

Baselines are per host OS: `baseline/` (Linux), `baseline-windows/`, and
`baseline-darwin/`. Generate the macOS baselines on a Mac with `go test -update`;
until they exist, snapshot comparison on macOS fails with a missing-baseline
error.

## What is Snapshotted

Per project (`build --install`):
- `install/manifest.json` — with volatile fields stripped (`vmake`, `generated`,
  and for local packages also `version` and `ref`).
- `install/` tree — every file's SHA256, with absolute paths normalized
  (`<ROOT>` for repo root, `<HOME>` for temp home).
- `build/compile_commands.json` — compile flag drift detector.

## What is NOT Snapshotted

- `build/<keyDir>/obj/<objDir>/*.o`, `build/_pkgs/<slug>/<keyDir>/obj/<objDir>/*.o`, and `*.o.d` — redundant with `compile_commands.json`.
- `manifest.json` itself is captured via the redacted field, not as a file.

## Excluded Projects

- `07_subbuild_codegen`, `08_with_package`, `09_with_curl` and `10_local_repo`
  are skipped by `skipProjects` (subgraph/remote-repo prerequisites).
- On macOS the ELF-only fixtures `12_rtos_simulate`, `22_version_script`,
  `23_link_strategy` and `24_symbol_prefix` are skipped, and the firmware
  snapshot (`TestSnapshotsTestLinux`) is not run, because the builtin host
  toolchain has no GNU ld/binutils and Apple's GNU Make 3.81 is too old for the
  kernel/U-Boot build. On Linux all discovered projects pass when the isolated
  repository prerequisites above are provided.

## Interpreting Failures

```
snapshot drift:
  [install] changed: bin/hello
    want f50ee70e4776
    got  abcd1234ef56
```

Investigate drift before updating:
1. Intended change (modified fixture sources or build outputs) → run `go test -update`, inspect `git diff baseline/`, and rerun the full suite without `-update`.
2. Unintended change (internal refactor changed artifacts or `compile_commands.json`) → fix the regression before committing.
