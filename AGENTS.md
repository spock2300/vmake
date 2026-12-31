# VMake Agent Guide

VMake builds C/C++ projects from declarative Go scripts (`build.go`) interpreted at runtime by yaegi. Maintain strict separation between building the `vmake` Go binary and building the C/C++ projects it orchestrates.

## Build and Verify

Requires Go 1.26+ (`go.mod`) with CGO disabled on every host and cross-build. Run scoped Go commands from the repository root (fixture directories under `test_data/` and `test_linux/` hold interpreted scripts and C sources):

```bash
CGO_ENABLED=0 go build -o vmake ./cmd/vmake
CGO_ENABLED=0 go vet ./cmd/vmake/... ./pkg/... ./internal/...
CGO_ENABLED=0 go test ./cmd/vmake/... ./pkg/... ./internal/...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o vmake.exe ./cmd/vmake && rm -f vmake.exe
```

### Mandatory Test Isolation & Git Boundary

1. **Outside-worktree sandbox**: Place `HOME`, `USERPROFILE`, `VMAKE_HOME`, `VMAKE_CACHE`, `TMPDIR`, `TMP`, `TEMP`, and `GOCACHE` inside a fresh temporary root outside every Git worktree so live `~/.vmake` is untouched.
2. **Git ceiling preflight**: Unset inherited Git locator variables (`internal/gitboundary.LocatorEnv`) and `GIT_CEILING_DIRECTORIES`, verify `git rev-parse --show-toplevel` fails inside the temporary root, then export `GIT_CEILING_DIRECTORIES` to that root. Use `internal/testgit` for Git-backed Go tests.
3. **Trust isolation**: `VMAKE_HOME` is re-read per invocation. `VMAKE_TRUST_ALL=1` is honored only when `VMAKE_HOME` points to an existing absolute directory distinct from `$HOME/.vmake` (printing a warning); otherwise trust checks fail closed.
4. **Source checkout guard & CI gates**: Compare source checkout branch/HEAD, index, and tracked diff before and after test runs (`scripts/ci_preflight.py`, `scripts/ci_checkout_guard.py`). All 15 Git-boundary regressions in `scripts/ci-required-tests.txt` must run and pass without skips (`scripts/ci_required_tests.py`).
5. **Coverage gate**: Run `sh scripts/coverage.sh` to enforce atomic statement coverage across the total weighted baseline and per-package/file gates (`pkg/kconfig`, `internal/scriptfs`, `pkg/pipeline/{install*.go,clean.go,test_runner.go,manifest.go}`, `cmd/vmake/{cache_cmd,completion,update}.go`). Keep committed baselines intact.

### Pre-Commit Snapshot & Integration Gate

Before every commit on Linux, verify the final change against `test_data/` and `test_linux/` from an isolated outside-repo `HOME`/`VMAKE_HOME` without `-update`:

```bash
set -e
CGO_ENABLED=0 go build -o vmake ./cmd/vmake
sh test_data/25_subpackage/setup.sh
(cd test_data/_snapshot && CGO_ENABLED=0 go test -count=1 -v)
for project in 07_subbuild_codegen 08_with_package 09_with_curl 10_local_repo; do
  (cd "test_data/$project" && ../../vmake deps sync && ../../vmake build -i && ../../vmake build --locked --offline -i)
done
```

Completion criterion: `TestSnapshotsTestData`, `TestSnapshotsTestLinux/17_firmware`, and both cold and `--locked --offline` incremental builds of `07`–`10` all run and pass. Run individual integration fixtures from their own project directory (`(cd test_data/01_simple_c && ../../vmake build)`). Refresh intentional snapshot changes with `go test -update` inside `test_data/_snapshot`, inspect the diff, then rerun the full gate above without `-update`.

### Regeneration Triggers

- **Interpreted symbol tables (`pkg/api`, `pkg/plugin`, `pkg/toolchain`)**: Rebuild `./vmake` before running integration projects or CLI subprocess tests; scripts and plugins bind against symbols compiled into the running binary.
- **CLI commands, flags, or `Short` descriptions**: Update the CLI reference snapshot with `CGO_ENABLED=0 go test ./cmd/vmake -run '^TestSkillCLISnapshot$' -update-skill-ref`, then run `CGO_ENABLED=0 go test ./cmd/vmake -run '^TestSkill' -count=1`.
- **Embedded skill (`cmd/vmake/skills/vmake/**`)**: Rebuild `./vmake`, run `./vmake skill install`, and verify `./vmake doctor` reports a matching skill digest.
- **Cobra or pflag dependency upgrades**: Run `go generate ./internal/yaegisym/` with matching `yaegi` on `PATH`.

## Package Boundaries & Core Invariants

- **CLI Seam (`cmd/vmake`)**: `NewApp` constructs a fresh Cobra command tree and I/O streams per invocation without package-level command/flag globals or `os.Exit` outside `Execute()`. `inspect`, `inspect --batch`, `check-symbols`, and `deps graph|check` share one stateless read-only 1..N inspection pipeline. Drive CLI tests in-process via `NewApp`; reserve subprocess execution for process-scoped plugin, trust, or signal tests.
- **Workspace & 1..N Pipeline (`pkg/pipeline`)**: `LoadWorkspace` runs `Require` and `CollectStaticConfig` once into an immutable `LoadedWorkspace` (never mutating or cloning `DepGraph`). `RunBuild` executes 1..N build units uniformly through `RunMultiUnitBuild` / `BuildMultiUnitPlan`, sharing one `repo.SourceStore` workspace and one `build.Session`. `ComputeNeeded` owns root selection (`configs/*.json` `"roots"` → `vmake.json` `"roots"` → local `dev_roots` → `"//"`). `ActivatePackage` is the single package activation path.
- **Configuration Engine & Session (`pkg/config`, `pkg/tui`)**: `ConfigEngine` computes effective values, 8-value provenance, active `ChipProfile`, toolchain/platform, and build axes (`optimization`, `debug_info`, `assertions` — three orthogonal global options with no combined mode preset) in one topological pass. `ConfigSession` owns 1..N headless and TUI editing, `ExplanationView`, `TogglePackage`, and sparse diff commits; `pkg/tui` renders pure `ConfigSession` state without shadow provenance. `configs/*.json` strictly rejects unknown fields and uses `"roots": ["//..."]`.
- **Two-Level Graph, Scheduling & Install (`pkg/build`)**: `AddRequires*` declares package resolution edges; `AddDeps` / `AddPrivateDeps` / `AddObjectInputs` / `UseRequires` / `UseTargetOutput` declare target edges (`BuildTargetGraph` shares one graph builder across strict build and `AuditBuildGraph` modes, enforcing DAG acyclicity, `internal/`, root `visibility`, and `.d`/source header boundaries). Targets execute serially in active-closure order (ADR-0015) while `-j` parallelizes compilation and Make/CMake helpers within a target. Action records cover incremental compile, link, and opt-in `TargetVoid` signatures; `PlacementFor` owns artifact and staging paths; `RunInstall` atomically replaces the prefix reusing frozen `BuildContext`s without replaying `OnBuild`.
- **Orthogonal Directories, SourceStore & Security (`pkg/repo`, `internal/gitboundary`, `internal/truststore`)**: `RecipeDir` (`build.go` directory, fixed callback CWD and base for bare relative inputs) is orthogonal to `SourceSpec` (`InPlace` vs `Git`, materialized by `repo.SourceStore` under `.vmake_deps/src/<canonical-key>/src` with remote outputs under `.vmake_deps/out/<canonical-key>/<keyDir>/`, local root `//` outputs under `<project>/build/<keyDir>/`, non-root local `//<rel>` outputs under `<project>/build/_pkgs/<slug-12hex>/<keyDir>/`, and shared bare object cache `<VMAKE_CACHE>/git/<urlhash>.git`). `internal/gitboundary` bounds Git discovery to the project root and independent worktree roots. Remote scripts and extensions require exact origin-URL trust in `<VMAKE_HOME>/trust.json` (version 2, fail-closed); logs, errors, and cache metadata redact credentials via `repo.RedactURL`.
- **5-Phase Script Contract (`pkg/api`)**: Positive Yaegi symbol and method allowlists (`YaegiSymbols()`, `BindReadOnlyYaegiSymbols()`), evaluated through host-only `api.BindEval*` (`Main` → `OnConfig` → `OnConfigureDeps` → pure frozen `OnBuild` → `SetBuildFunc(*api.ActionContext)` / `OnClean`). All inspection commands enforce `LockPolicy.ReadOnlyScripts`. `pkg/toolchain` is unmounted from build scripts and exposed only to extension plugins via `plugin.Context.RegisterToolchain`.

## Context Pointers

- Domain terminology (implementation-free canonical terms): `GLOSSARY.md`
- System invariants, storage/lock hierarchy, and phase dataflow: `docs/ARCHITECTURE.md`
- Project north star, adopter/operator split, and milestones: `docs/GOALS.md`
- Architectural trade-off ledger (sole decision record): `docs/adr/` (`0001`–`0018`)
- Kconfig language & evaluator reference: `docs/KCONFIG_SYNTAX.md`
- Extension plugins & `toolchain.json` authoring: `docs/EXTENSION_PLUGIN.md`
- Shipped AI operator manual (`build.go` API, CLI, `inspect` v2, `vmake-build.json` v2, dirs, toolchains, examples): `cmd/vmake/skills/vmake/SKILL.md`
- Outcome-based skill improvement workflow: `scripts/skill-loop/README.md`
