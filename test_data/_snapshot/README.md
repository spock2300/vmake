# VMake Snapshot Tests

Golden snapshot tests for vmake build behavior. Each `test_data/*` project is
built from clean, and its `install/` tree + `build/compile_commands.json` are
hashed and compared against a baseline.

## Isolation

Every project run creates a fresh temporary root with its own `HOME`,
`VMAKE_HOME`, `VMAKE_CACHE`, `TMPDIR`/`TMP`/`TEMP`, and Go build cache; the test
process's `TMPDIR` itself must be outside every Git worktree (both `.git`
directories and linked-worktree `.git` files are rejected). The child vmake
processes never read or write the caller's `~/.vmake` or `trust.json`. The test
sets `VMAKE_TRUST_ALL=1` together with that isolated `VMAKE_HOME` (the bypass is
rejected otherwise), clears inherited Git locator variables, and verifies that
the caller's `$HOME/.vmake` tree (when present) is byte-for-byte unchanged.

Baselines are checkout-path and compiler-metadata independent: text artifacts
are normalized for the temporary root/home before hashing; ELF artifacts are
hashed through a canonical semantic view (ELF class/type/machine, program header
kinds/flags, non-debug section descriptors, dynamic `NEEDED`/`SONAME` with root
normalization, and non-local symbols), excluding DWARF, compiler `.comment`,
GNU build-id and local symbol layout. Each snapshot also records a
`source_tree_hash` of project sources (excluding generated build/install/deps
and `.fixture` directories plus Make-generated firmware outputs such as
`.config`, `vmlinux`, `zImage`, `board.dtb` and `u-boot.bin`) so source changes
are still detected when ELF metadata is unchanged and repeated runs or clean
checkouts hash identically. The same baseline therefore passes under the local
checkout path and a GitHub Actions checkout path without `-update`.

Full snapshot runs need repository definitions for `official` and `test_build`.
Prepare them in an isolated storage root and pass it as `VMAKE_HOME`; the
harness copies `$VMAKE_HOME/repos/*` (except the `subtest` fixture) into each
run's temporary storage root. Point Git at local mirrors through an isolated
`HOME`/`GIT_CONFIG_GLOBAL`; snapshot tests never use network fixtures. For
`25_subpackage`, the harness runs `test_data/25_subpackage/setup.sh` with the
temporary `VMAKE_HOME` (`setup.sh` requires an isolated `VMAKE_HOME` and no
longer writes `$HOME/.vmake`).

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

- `build/<keyDir>/object/<objDir>/*.o` and `*.o.d` — redundant with `compile_commands.json`.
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

This means a build artifact differs from the baseline. Investigate:
1. Intended change (you modified build.go / sources) → run `go test -update`.
2. Unintended change (you refactored vmake internals) → fix the regression
   before committing.
3. Compile flag drift shows up as `compile_commands.json` change — inspect
   the actual flag difference with `diff` against the baseline content.

## Baseline Refresh History

- 2026-12-20: binary hashes switched to canonical semantic fingerprints with
  path-normalized dynamic dependencies, and `source_tree_hash` was added. This
  removes checkout-path length, DWARF/build-id and compiler `.comment`
  sensitivity so the PR subset runs on GitHub Actions without `-update`; source
  edits still drift via the source tree hash. Baselines were regenerated once
  with the fixed normalization and verified offline under both `/home/spock/git/vmake`
  and `/home/runner/work/vmake/vmake`.
- 2026-11-15: all `baseline/*.json` hashes/sizes refreshed. The committed
  baselines dated from 2026-10-18 and already drifted at clean `HEAD`
  (`f953b71`); a clean-HEAD binary and the candidate binary produced identical
  got-hashes for all 21 affected projects, so this was stale baseline data, not
  a behavior change. Only `hash`, `size` and `install_tree_hash` values changed;
  no file lists or manifests differ.
