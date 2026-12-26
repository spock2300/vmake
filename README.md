# VMake

> [中文文档 🇨🇳](README.zh.md)

VMake is an agent-first C/C++ build system written in Go. Builds are declared with fluent Go scripts, and the resolved model is inspectable before anything compiles. A bundled skill lets an AI coding agent build, test, and install projects without PATH or toolchain exports.

## Features

- **Simple API Design**: Declarative build configuration via Fluent API
- **Flexible Option System**: Supports configuration options of boolean, string, integer, and enum types
- **Conditional Build Support**: Declarative `api.Condition` rules (`AddRequiresIf`, `ConfigContext.When` / `RejectIf`, `Option.SetShowIf`) and strict read-only option evaluation (`ctx.Bool`, `ctx.String`, `ctx.Int`, `ctx.Matches`)
- **Multi-Module Support**: Native support for managing builds of multi-module projects
- **Third-Party Package Management**: Supports Registry (wrapping CMake/Autotools) and Native (vmake native packages) repository types, declare dependencies via AddRequires, automatic download, version matching, and build. Prefer `CMakeConfigure` / `CMakeBuild` / `CMakeInstall` for CMake projects; the API manages tools, directories, global flags, and parallelism.
- **Extension Plugin System**: CLI command extensions and cross-compilation toolchain management
- **Incremental Builds**: Per-action success records compare ordered commands, tools, environment, and input/output content; objects are isolated by target and source. Targets execute serially; `-j` bounds compilation and Make/CMake helper parallelism within a target. External build callbacks run once per session and delegate incremental work to their build system
- **TUI Configuration Interface**: Interactive terminal user interface for project configuration
- **Toolchain Management**: Flexible switching between multiple compiler toolchains, supports cross-compilation
- **Semantic Versioning**: Built-in semver parsing and constraint matching
- **Symbol Management**: Five layers — `SetDefaultVisibilityHidden` + `SetVersionScript` + link policy (`AddExcludeLibs`/`SetSymbolBinding`) + `SetSymbolPrefix` + `vmake check-symbols` — control exported symbols to prevent conflicts and leaks in complex dependency graphs. Default hidden visibility applies only to the declaring package; dependencies keep their own export rules.

## Quick Start

### Installation

```bash
go install github.com/spock2300/vmake/cmd/vmake@latest
```

`go install` writes the binary to `$GOBIN` when set, otherwise to
`$(go env GOPATH)/bin` (default `~/go/bin`); on Windows the file is `vmake.exe`.

### Windows

vmake runs natively on Windows and supports Windows-hosted ARM bare-metal builds.

1. **Git for Windows** — install the *full* installer, not MinGit. vmake locates the
   bundled MSYS userland (`sh`, coreutils, `sed`/`awk`/`grep`/`find`, `tar`, `unzip`,
   `curl`) and prepends it to its own `PATH`. vmake also forces
   `core.autocrlf=false`/`core.eol=lf` on every git invocation, so cached checkouts
   stay byte-identical to their repositories regardless of the installer's answer to
   the "Checkout Windows-style, commit Unix-style" question.
2. **A toolchain for the target** — select the ARM GNU toolchain for bare-metal
   firmware, or MinGW-w64 for native Windows binaries. An ARM build does not need
   a native MinGW C compiler. Install the host tools used by the build scripts:
   CMake uses Ninja by default on Windows. `act.Make()`, preset generation and the
   default menuconfig need the selected toolchain's `make` program. Ordinary C/C++
   builds and custom menuconfig programs with an existing config do not require
   default make. An explicitly configured MAKE is still validated. Git for Windows
   supplies neither C compilers nor make.

Run `vmake doctor` to check the Git userland, `make` and the selected C toolchain.
It also reports whether the current account can create symbolic links. This capability
is optional. A local `SetGit` package uses `ctx.SourceDir()` to access its managed
checkout directly, without a `src` symlink. Use `vmake doctor --toolchain NAME`
to diagnose a specific toolchain. `vmake toolchain show NAME` prints each configured
tool and its resolved absolute path. Compilers are resolved by the selected toolchain;
do not add compiler directories to `PATH`.

Toolchains describe which programs to run; they may also declare `target_os`
(bare metal: `none`) and `target_triple` (e.g. `arm-none-eabi`) defaults. The
project declares those global options when it wants to see or override them, and
owns the matching CPU/ABI flags; explicit project values always win over the
toolchain defaults. A chip package can declare its compiler and platform with
`ctx.SetChipProfile(...)`; vmake uses the profile of the chip package needed by
the filtered build, so multiple chips can use the same or different compilers.
The target OS controls output naming, linker flags and CMake settings
independently of the host OS.
`vmake test` runs native test binaries; use `vmake build --tests` for cross-compiled
test targets. `vmake check-symbols` can inspect ELF dynamic symbols on either host
using the selected toolchain's `nm`; PE files and ELF files without a dynamic
symbol table report that the audit is not applicable.

GCC and Clang assembly inputs track both assembler `.include` files and `.S`
preprocessor headers. Clang requires an external GNU assembler supported by its
driver; configure the target and assembler search path through the toolchain flags
(`--target` and `-B` as needed). On macOS Apple's assembler has no dependency-file
option, so `.s`/`.S` tracking there is limited to `.S` preprocessor headers.
Clang bare-metal support is outside this validation;
use GNU ARM GCC for Windows ARM firmware builds.

Build the Windows executable from Linux with CGO disabled:

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o vmake.exe ./cmd/vmake
```

### macOS

vmake runs natively on macOS with the Xcode Command Line Tools
(`xcode-select --install`), which provide Apple clang (`cc`/`c++`), `ar`, `ld`,
`strip`, `ranlib`, `nm` and `size`. Ordinary builds need no GNU binutils: the
host toolchain leaves `objcopy`/`objdump` unset and shared libraries are emitted
as `.dylib`. The macOS target OS name is `darwin`; `target_os` values are not
aliased.

- Mach-O linking has no GNU linker group: dependency archives are force-loaded
  (`-force_load`), and `TargetShared` links with `-dynamiclib` plus a
  relocatable `@rpath/<name>` install name. Binary consumers of `.dylib`
  dependencies get `-rpath` entries for the dependency directories,
  `@loader_path` and `@loader_path/../lib`; shared-library consumers get the
  dependency directories and `@loader_path` only. In-tree runs and the default
  `install/bin` + `install/lib` layout therefore resolve the libraries.
- `SetVersionScript`, `AddExcludeLibs` and `SetSymbolBinding` are ELF-only and
  fail with a clear error on a macOS target; `vmake check-symbols` reports
  native Mach-O artifacts as not applicable (it audits ELF artifacts only).
- Post-link helpers that require `objcopy` (`AddPostLinkHex`, `AddPostLinkBin`,
  `SetSymbolPrefix`) need a selected toolchain that declares `objcopy`: the
  builtin macOS host does not, because Apple ships no objcopy and GNU objcopy
  cannot rewrite Mach-O (so `SetSymbolPrefix` is effectively ELF-only). Use a
  cross toolchain such as the ARM GNU Toolchain — its macOS arm64 archive ships
  with the vmake-tools extension — for ELF firmware post-link steps.
  `AddPostLinkSize` and `AddPostLinkStrip` use the system `size`/`strip`.
- The Xcode toolchain ships GNU Make 3.81. Simple `act.Make()` projects work, but
  Kconfig/kernel/U-Boot builds need GNU Make 3.82 or newer: install it with
  `brew install make` and point the selected toolchain's `make` at `gmake`.
  `vmake doctor` reports the resolved make path and warns when the Make found
  on macOS is older than 3.82.

### Debug Mode

Buildscripts are interpreted by yaegi directly — no plugin compilation needed.
The interpreter uses the API symbol table compiled into the running binary, so
rebuild `vmake` after changing `pkg/api`; extension plugins are cloned to
`~/.vmake/extensions/` and interpreted from there:

```bash
cd /path/to/vmake
go build -o vmake ./cmd/vmake
./vmake build
```

### Basic Usage

Create a `build.go` file:

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.Option("debug").
            SetType(api.OptionBool).
            SetDefault(true).
            SetDescription("Enable debug mode")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        t := ctx.Target("app").
            SetKind(api.TargetBinary).
            AddFiles("src/main.c")
        if ctx.Bool("debug") {
            t.AddDefines("DEBUG")
        }
    })
}
```

Run the build:

```bash
vmake build
```

## Project Structure

```
vmake/
├── cmd/vmake/           # CLI command entry
├── pkg/
│   ├── api/             # Core build API (importable from build scripts)
│   ├── plugin/          # Extension plugin system (importable from plugins)
│   ├── build/           # Compilation, linking, and cache management
│   ├── buildscript/     # Build script scan, interpret, load
│   ├── externalplan/    # External build plan schema, token lowering and action specs
│   ├── pipeline/        # Phase orchestration (require/configure/build)
│   ├── config/          # Configuration storage
│   ├── kconfig/         # Kconfig preset handling for firmware builds
│   ├── lockfile/        # .vmake/vmake.lock read/write (pinned versions)
│   ├── resolver/        # Dependency resolution
│   ├── repo/            # Package repository management
│   ├── toolchain/       # Toolchain management
│   ├── log/             # Logging
│   ├── tui/             # Terminal user interface
│   └── version/         # Version info
├── internal/
│   ├── assets/          # Toolchain asset download/extract (HTTP, Git LFS)
│   ├── buildruntime/    # Jobs budget for make/CMake helpers
│   ├── cmake/           # CMake configure/build engine
│   ├── exec/            # Command execution
│   ├── flock/           # File locking (cross-project sync)
│   ├── fs/              # Filesystem utilities
│   ├── gitcmd/          # git arguments with vmake's required config
│   ├── gitstore/        # Git repo store (shared infra)
│   ├── gitusr/          # Git for Windows userland discovery
│   ├── glob/            # File matching
│   ├── gosrc/           # Go source merging (buildscript + plugin)
│   ├── jsonio/          # JSON serialization
│   ├── scriptcall/      # Panic recovery for interpreted callbacks
│   ├── scriptfs/        # Script-relative file IO for interpreted code
│   ├── storage/         # Project/cache lock sessions
│   ├── toposort/        # Topological sort
│   ├── yaegibase/       # yaegi interpreter init helper
│   └── yaegisym/        # cobra/pflag yaegi symbols (go generate)
└── docs/                # Design documentation
```

## Package Repository

VMake supports two types of package repositories:

**Registry Repository**: Wraps third-party C/C++ libraries (such as zlib, curl). `build.go` acts as a wrapper that calls CMake/Autotools to build source code. Versions are manually mapped via `AddVersion()`.

**Native Repository**: VMake native packages, for sharing across projects. Each package is an independent Git repository, with `build.go` at the repository root. Versions are automatically recognized via git tags.

| | Registry Repository | Native Repository |
|--|--|--|
| **Purpose** | Wrapping third-party C/C++ libraries | VMake native packages, cross-project sharing |
| **build.go** | Wrapper (calls CMake, etc.) | Actual build description |
| **Version Source** | `AddVersion()` manual mapping | git tag (auto-detected semver) |
| **Add Command** | `vmake repo add name url` | `vmake repo add --native name "https://..../{name}.git"` |

### Usage Flow

1. Add a repository:

```bash
vmake repo add official https://github.com/user/vmake-packages    # Registry
vmake repo add --native myorg https://git.example.com/{name}.git   # Native
```

2. Declare dependencies in `build.go`:

```go
p.AddRequires("official/zlib")
```

3. Use in a Target:

```go
ctx.Target("app").
    SetKind(api.TargetBinary).
    AddFiles("src/*.c").
    AddDeps("official/zlib")
```

## API Overview

### Option Types

| Type | Description |
|------|-------------|
| `OptionBool` | Boolean type |
| `OptionString` | String type |
| `OptionInt` | Integer type |
| `OptionChoice` | Enum type |

### Target Types

| Type | Description |
|------|-------------|
| `TargetBinary` | Executable |
| `TargetStatic` | Static library |
| `TargetShared` | Shared library |
| `TargetObject` | Object file |
| `TargetVoid` | Third-party package build (with `SetBuildFunc`) |

### Core Methods

```go
// Declare options & conditional rules in OnConfig(ctx *api.ConfigContext)
ctx.Option(name string) *api.Option
ctx.GlobalOption(name string) *api.Option
ctx.When(cond api.Condition, fn func(ctx *api.ConfigContext)) *api.ConfigContext

// Read resolved options & declare targets in OnBuild(ctx *api.BuildContext)
ctx.Bool(name string) bool
ctx.String(name string) string
ctx.Int(name string) int
ctx.Matches(cond api.Condition) bool
ctx.Target(name string) *api.Target
```

## Extension Plugins

Extension plugins are dynamically loaded by the yaegi Go interpreter — no `.so` compilation. Each extension repository is a Git repository, where each subdirectory (containing a `plugin.json`) at the repository root is an independent plugin.

### Capabilities

- **CLI Command Extension**: Add custom subcommands via `AddSubCommand`
- **Toolchain Management**: VMake registers `toolchain.json` definitions from trusted extensions and installs toolchains on first use (Git LFS or HTTP). No plugin is required.
- **Global Build/Link Flags**: Inject C/CXX/linker flags into all builds via `AddGlobalCFlags`, `AddGlobalCxxFlags`, and `AddGlobalLdFlags`. `CMakeConfigure()` inherits them automatically; use `MergedCFlags()` when adding project flags to an explicit override.

### Usage Flow

1. Add an extension repository:

```bash
vmake ext add <name> <git-url>
```

2. Plugins are auto-discovered and interpreted on the next run. Restart vmake to use new commands.

Toolchain definitions load independently. Invalid manifests and definitions
without an installation for the current host are reported by `vmake toolchain list`;
healthy toolchains remain available. Selecting an invalid toolchain fails with its
original error and never switches to the host toolchain. The built-in `vmake ext`
commands skip plugin execution so a broken extension can still be updated or removed.

See the [Extension Plugin Guide](docs/EXTENSION_PLUGIN.md) for the complete plugin authoring tutorial, all interface references, and practical examples.

## Command-Line Usage

### Build Commands

```bash
vmake build [--toolchain <name>] [--set <option>=<value>] [-i|--install] [-p|--prefix <dir>] [--install-type <type>] [--manifest <file>] [--tests] [--jobs/-j <n>] [--keep-going/-k] [--explain] [--locked] [--offline]
vmake test [--toolchain <name>] [--set <option>=<value>] [--manifest <file>] [--unit <name>] [--jobs/-j <n>] [--keep-going/-k] [--explain] [--locked] [--offline]
vmake clean [--all]
vmake distclean [--purge-sources]
vmake rebuild [build/install flags]
```

Running `vmake` with no subcommand builds with default options. `vmake build` and
`vmake rebuild` accept `--package` and `--target` filters. `vmake test` selects
test targets automatically and supports `--unit` for multi-unit projects.

### Configuration Commands

```bash
vmake config [--set [@unit:][pkg:]option=value]             # Interactive TUI, or apply options non-interactively
vmake config list                                     # List configuration files and the active selection
vmake config explain //lib                            # Show dependency conditions and reachability
vmake config explain //lib --goal active --check      # Preview and validate suggestions without saving
vmake config use <file.json>                          # Select an existing configuration
vmake config copy <file.json>                         # Copy the active configuration without switching
vmake config describe [text]                          # Print or set the active configuration's description
vmake config check --all                              # Validate tracked configs and target declarations
```

Configuration JSON rejects unknown object fields. Unknown option keys in active package entries or `global.options` fail `build` and `inspect`; global options must be stored under `global.options`, while inactive shared entries remain unit-filtered. To migrate older configs, remove obsolete `entries.<pkg>.version`, correct renamed fields/options, and move ordinary package-level global overrides into `global.options` (supported package `toolchain` and project-target option scopes are unchanged) before rebuilding. Use `vmake deps pin`/`vmake deps update` for dependency versions. Run `vmake config check --all` to find issues across tracked profiles.

### Toolchain Management

```bash
vmake toolchain list
vmake toolchain show [name]
```

### Package Repository Management

```bash
vmake repo add <name> <url>                # Registry repo
vmake repo add --native <name> <url>       # Native repo (URL template with {name})
vmake repo remove <name>
vmake repo list
vmake repo update <name>
vmake repo trust <name>                    # Trust a repository and its future updates
vmake repo untrust <name>                  # Revoke trust
```

`repo trust` works for registry and native repositories; native trust does not require a resolved package or commit.

### Package & Dependency Management

```bash
vmake pkg list
vmake pkg search <keyword>                     # names only; --details also matches description/license
vmake pkg show <repo/name>[@version]           # metadata, versions, dependencies, AddRequires snippet
vmake pkg clean <repo/name> [-a]              # -a also removes the package working tree
vmake pkg link <repo/name> <path>              # build from a local git working tree
vmake pkg unlink <repo/name>                   # next build uses the locked source

vmake deps status [--json]                                         # audit lockfile, pins, constraints, and working trees
vmake deps sync [--json]                                           # reconcile working trees and vmake.lock without floating locked packages
vmake deps update [pkg[@ver|commit]...] [--dry-run] [--refresh-repos] [--json]  # upgrade dependencies within constraints and update vmake.lock
vmake deps pin <pkg>@<ver|commit> [--dry-run] [--json]             # pin package in .vmake/project.json and update vmake.lock
vmake deps unpin <pkg> [--json]                                    # remove pin from .vmake/project.json (keeps current lock entry)
vmake deps fetch [pkg...] [--all] [--offline] [--json]             # materialize locked dependency sources and populate shared git cache
```

### Extension Management

```bash
vmake ext add <name> <url>
vmake ext remove <name>
vmake ext list
vmake ext update [name]
vmake ext provision <name>                  # Install toolchains declared for this host
vmake ext trust <name>                      # Trust the repository and its future updates
vmake ext untrust <name>                    # Revoke trust
```

### Other Commands

```bash
vmake git tag [version] [--minor|--major] [--no-push] [-m|--message <msg>]   # Version tagging
vmake inspect [--no-targets] [--set [@unit:][pkg:]option=value]  # Print the machine-readable project model (JSON)
vmake check-symbols [--strict]                        # Audit ELF dynamic symbols of local default targets
vmake cache list                                      # List cached upstream repositories
vmake cache remove <url>                              # Remove one cache namespace
vmake init-editor [--local <path>] [--remove]         # Generate editor support (go.mod) for build.go
vmake doctor [--toolchain <name>]                      # Diagnose host capabilities and build.go patterns
vmake toolchain list                                   # List available toolchains
vmake toolchain show [name]                            # Show toolchain details and resolved tool paths
vmake manifest show <path>                            # Show manifest contents
vmake manifest checkout <path> [name]                 # Checkout packages to recorded versions
vmake completion <shell>                              # Print completion script (bash|zsh|fish|powershell)
vmake completion install [--shell bash|zsh|fish]      # Auto-install completion (no PowerShell installer)
vmake update [version]                                # Self-update
vmake version                                         # Version info
vmake skill install [--project <dir>]                 # Install AI skill (also under <dir>/.agents/skills)
vmake skill uninstall                                 # Uninstall AI skill
vmake skill path                                      # Show skill paths
```

Global flags: `-v` (verbose), `-V` (very verbose), `-q` (quiet), `-y` (assume yes
for interactive prompts). `--version` is a root-only flag; `-h`/`--help` is
available on every command.

Environment variables: `VMAKE_HOME` (storage root, default `~/.vmake`, re-read on
each invocation), `VMAKE_CACHE` (shared cache root), `VMAKE_GIT_CACHE=off`
(disable the shared git object cache), `VMAKE_GIT_TIMEOUT` (network git timeout
in seconds), `VMAKE_GIT_NONINTERACTIVE=1` (opt-in: run every git child
non-interactively, neutralizing credential helpers/askpass and terminal prompts;
see [Directory Structure](docs/VMAKE_HOME.md#git-非交互契约)),
`VMAKE_ENV_EXTRA` (comma-separated extra environment variables
included in compile/link/CMake fingerprints), and `VMAKE_TRUST_ALL=1` (CI/test
only; honored only with an existing absolute isolated `VMAKE_HOME` different
from `$HOME/.vmake`, otherwise trust checks fail closed). See
[Directory Structure](docs/VMAKE_HOME.md) for the storage details.

## Troubleshooting

### Nested `.vmake` markers

A `.vmake/` directory inside a package shadows the enclosing project. Without
`-C`/`--project`, vmake resolves the invocation directory itself as the project
root, so sibling packages and the enclosing configuration are not found. Commands
that need a project root (`build`, `inspect`, `deps`, ...) now reject that case
before doing any work: they exit 2 and print

```
current directory <package> has a .vmake marker shadowing the enclosing project <root>; run vmake -C <root> ... or remove <package>/.vmake
```

Run `vmake -C <enclosing-project-root> ...` from the package directory, or remove
`<package>/.vmake` if the directory is a package of the enclosing project. A nested
project that intentionally has its own `.vmake/` and `build.go` inside such a
workspace must be selected explicitly with `-C <nested-root>`; the shadow check is
skipped whenever `-C` is set. `vmake doctor` stays diagnostic: from the package
directory it reports `nestedProjectMarker` as a warning. It never removes the
marker or switches roots automatically.

## Documentation

Detailed design documents are available in the [docs](docs/) directory:

- [Build Script API](docs/BUILD_SCRIPT_API.md) - Build script and third-party package API
- [Extension Plugin Guide](docs/EXTENSION_PLUGIN.md) - CLI extension and toolchain repository authoring
- [Architecture](docs/ARCHITECTURE.md) - System architecture and execution flow
- [Directory Structure](docs/VMAKE_HOME.md) - ~/.vmake directory structure
- [AI Install Guide](docs/AI_INSTALL_GUIDE.md) - AI assistant skill installation
- [Firmware Build Design](docs/FIRMWARE_BUILD_DESIGN.md) - Firmware build system design
- [Kconfig Syntax](docs/KCONFIG_SYNTAX.md) - Kconfig language and `.config` file syntax reference

## Test Cases

| Directory | Description |
|-----------|-------------|
| `test_data/01_simple_c` | Simple C project |
| `test_data/02_with_config` | Project with configuration options |
| `test_data/03_multi_target` | Multi-target project |
| `test_data/04_multi_module` | Multi-module project |
| `test_data/05_conditional` | Conditional compilation project |
| `test_data/06_complete_api` | Complete API test |
| `test_data/07_subbuild_codegen` | Sub-build / code generation |
| `test_data/08_with_package` | Third-party package dependency |
| `test_data/09_with_curl` | Package requiring curl download |
| `test_data/10_local_repo` | Local repository test |
| `test_data/11_with_tinyexpr` | Package with tinyexpr dependency |
| `test_data/12_rtos_simulate` | RTOS simulation project |
| `test_data/13_with_prefix_repo` | Native repository dependencies |
| `test_data/14_bin_header` | Binary header embedding |
| `test_data/15_multi_unit_build` | Boot and app units sharing an SDK and using cross-unit outputs |
| `test_data/18_config_header` | Generated config header (GenerateConfigHeader) |
| `test_data/19_config_defines` | Generated config defines (GenerateConfigDefines) |
| `test_data/20_config_propagate` | Cross-package config propagation (`GenerateConfigDefines` / `GenerateConfigHeader`) |
| `test_data/21_root_package` | Root package selection (`vmake.json` selects `//app`) |
| `test_data/22_version_script` | Version script linker integration |
| `test_data/23_link_strategy` | Link strategy tests |
| `test_data/24_symbol_prefix` | Symbol prefix (objcopy --prefix-symbols) |
| `test_data/25_subpackage` | Native remote sub-package resolution (register/trust the local `subtest` repo) |
| `test_linux/17_firmware` | Full firmware build (Linux, U-Boot, BusyBox, App, RootFS, Firmware) |

## License

This project is licensed under the MIT License. See the [LICENSE](LICENSE) file for details.

## Contact

- Project URL: https://github.com/spock2300/vmake
