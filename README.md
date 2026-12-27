# VMake

> [中文文档](README.zh.md)

VMake is an agent-first C/C++ build system written in Go. Builds are declared with pure, phase-scoped Go scripts (`build.go`) interpreted by Yaegi, and the resolved two-level dependency graph is inspectable as JSON before anything compiles. A bundled skill lets AI coding agents and developers build, configure, test, and install projects without mutating `PATH` or exporting compiler environment variables.

## Highlights

- **Closed-Loop Five-Phase Script Model**: Deterministic `Main` → `OnConfig` → `OnConfigureDeps` → `OnBuild` → `ActionContext` / `CleanContext` lifecycle with read-only inspection (`vmake inspect`).
- **Two-Level Module & Target DAG**: Strict separation between module containers (`vmake.json`) and build packages (`build.go`), enforcing Go-style `internal/` visibility, workspace `visibility` rules, and `.d`-verified cross-package `#include` boundaries.
- **Explicit Toolchains & Multi-Unit Builds**: Cross-compile bare-metal firmware, host tools, bootloaders, and applications in one invocation (`units`) with `ChipProfile` and `toolchain.json` auto-provisioning—never relying on ambient `CC`/`CFLAGS`.
- **Action-Signature Incremental Builds & Kconfig**: Content-addressed compile/link/post-link records (`--explain`), built-in Linux-family Kconfig evaluation (`pkg/kconfig`) alongside external `menuconfig`/defconfig support, and five-layer ELF symbol auditing (`vmake check-symbols`).

## Installation & Setup

### Prerequisites

- **Go 1.26+** (to install `vmake` from source)
- **Target C/C++ Toolchain**:
  - **Linux**: GCC/G++ (`gcc`/`g++` for the builtin `host` toolchain, or declare a custom `toolchain.json`).
  - **macOS**: Xcode Command Line Tools (`xcode-select --install`; Apple `cc`/`c++`, Mach-O `@rpath` linking, no GNU binutils required for native builds; install GNU Make 3.82+ via `gmake` only if running Linux/U-Boot Kconfig Makefiles).
  - **Windows**: Full **Git for Windows** installer (not MinGit—VMake automatically locates its bundled MSYS userland and enforces `core.autocrlf=false`/`core.eol=lf`) plus your target toolchain (e.g., ARM GNU Toolchain + Ninja for firmware/CMake, or MinGW-w64 for native Windows binaries).

> **Toolchain Rule**: Add `$(go env GOPATH)/bin` (or `$GOBIN`) to `PATH` so your shell finds `vmake`, **never** to expose cross-compilers. VMake resolves compilers from the selected toolchain (`--toolchain` / `ChipProfile` / `toolchain.json`) per command.

### 4-Step Setup

```bash
# 1. Install vmake
go install github.com/spock2300/vmake/cmd/vmake@latest

# 2. Install shell tab-completion (bash, zsh, or fish; use `vmake completion powershell` on PowerShell)
vmake completion install

# 3. Install the bundled AI agent skill (~/.agents/skills/vmake & ~/.gemini/config/skills/vmake)
#    Pass `--project .` to also install under the current repo's .agents/skills/vmake/
vmake skill install

# 4. Verify host prerequisites and resolved tool paths
vmake doctor
vmake toolchain show host
```

Re-run `vmake skill install` after upgrading `vmake` (`vmake doctor` flags stale installed skills).

## Minimal Project

Create `vmake.json` and `build.go`:

```json
{
  "roots": ["//"]
}
```

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.Option("WithBanner").
            SetType(api.OptionBool).
            SetDefault(true).
            SetDescription("Enable startup banner")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        t := ctx.Target("app").
            SetKind(api.TargetBinary).
            AddFiles("src/main.c")
        if ctx.Bool("WithBanner") {
            t.AddDefines("ENABLE_BANNER=1")
        }
    })
}
```

Build, inspect, test, and install:

```bash
vmake build                         # Build default targets (publishes build/vmake-build.json)
vmake build -i -p ./install         # Build and atomically install with <prefix>/manifest.json
vmake test                          # Build and run SetTest(true) targets (publishes build/vmake-test.json)
vmake inspect                       # Emit machine-readable project & target model (schemaVersion 2)
vmake deps check                    # Audit two-level DAG, visibility rules, and header boundaries
```

## Repositories, Extensions & Configurations

- **Configurations (`configs/*.json`)**: Sparse profile files using `"roots": ["//..."]`, `extends`, and optional multi-image `units`. Manage via `vmake config` (interactive TUI or `--set`/`--unset`), `vmake config list|use|copy|describe`, `vmake config explain <pkg> [--goal active --check]`, and `vmake config check --all`.
- **Package Repositories & Dependencies**: Register third-party wrapper registries (`vmake repo add <name> <url>`) or VMake native module repositories (`vmake repo add --native <name> "https://.../{name}.git"`), authorize trusted repositories once with `vmake repo trust <name>`, declare version constraints in `vmake.json` (`modules` / `sources`), and manage `.vmake/vmake.lock` with `vmake deps status|sync|update|pin|unpin|prune|fetch` or local working-tree overrides with `vmake pkg link|unlink`.
- **Extensions & Toolchains**: Clone CLI plugins and declarative `toolchain.json` repositories with `vmake ext add <name> <url>` and `vmake ext trust <name>`. Toolchains download on first build or upfront via `vmake ext provision <name>`.

## Key Environment Variables

| Variable | Purpose |
|----------|---------|
| `VMAKE_HOME` | Global storage root (default `~/.vmake`), re-read on every invocation |
| `VMAKE_CACHE` | Shared cache root override (default `$VMAKE_HOME/cache`) |
| `VMAKE_GIT_CACHE=off` | Disable the shared content-addressed Git object cache |
| `VMAKE_GIT_TIMEOUT` | Network Git operation timeout in seconds (default `1800`) |
| `VMAKE_GIT_NONINTERACTIVE=1` | Force every Git child process non-interactive (neutralizes credential helpers/askpass and strips `GIT_CONFIG*` injection) |
| `VMAKE_ENV_EXTRA` | Comma-separated extra env var names included in compile/link/CMake fingerprints |
| `VMAKE_TRUST_ALL=1` | Isolated CI/test bypass only; requires an existing absolute `VMAKE_HOME` distinct from `$HOME/.vmake` (fails closed otherwise) |

> **Nested `.vmake/` Markers**: A `.vmake/` directory inside a subdirectory shadows an enclosing project root and is rejected with exit code 2 unless `-C <root>` is passed explicitly. Remove the stray `<subdir>/.vmake` or select the intended project with `-C`.

## Documentation

- **Bundled `vmake` Skill** (`cmd/vmake/skills/vmake/`, installed via `vmake skill install`): Complete `build.go` API reference, generated CLI manual, JSON schemas (`inspect` & build/test reports), directory/BuildKey rules, and runnable examples.
- [GLOSSARY.md](GLOSSARY.md) — Canonical domain vocabulary.
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — Five-phase execution pipeline, graph/visibility invariants, `$VMAKE_HOME` / `.vmake*` layout, lock hierarchy, and security boundaries.
- [docs/EXTENSION_PLUGIN.md](docs/EXTENSION_PLUGIN.md) — Authoring CLI extension plugins and `toolchain.json` repositories.
- [docs/KCONFIG_SYNTAX.md](docs/KCONFIG_SYNTAX.md) — Kconfig language, `.config` evaluation, and VMake firmware configuration reference.
- [docs/GOALS.md](docs/GOALS.md) & [docs/adr/](docs/adr/) — Project goals, acceptance bars, and Architecture Decision Records.
- [test_data/README.md](test_data/README.md) — Integration fixtures and golden build-behavior snapshot harness.

## License

MIT License. See [LICENSE](LICENSE).
