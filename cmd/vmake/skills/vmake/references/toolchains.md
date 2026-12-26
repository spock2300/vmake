# Toolchain Resolution and Compiler Paths

vmake selects one toolchain per package and resolves its tools itself; one
invocation can use different toolchains when package entries override the
project selection. Do not add compiler directories to `PATH`, and do not set
`CC`/`CXX`/`AR`/`LD` in the shell or in `build.go`. Non-host toolchains with an
`InstallPath` resolve without PATH; manifests without `installations` or with an
uninstalled archive can still resolve relative names from PATH. The built-in
`host` toolchain uses PATH. `git` is taken from the process PATH (vmake's git
invocations do not use the toolchain PATH); `cmake` is resolved by name from the
toolchain-augmented PATH and is not a `toolchain.json` field; `make` resolves
through the selected toolchain and falls back to PATH when unconfigured.
Hand-run tools and host test scripts are different: they may need the toolchain
on PATH, so use the absolute paths from `act.Env()` or prepend it only for that
command.

## Resolution Order

1. A package override: `entries.<pkg>.options.toolchain` or the ephemeral
   `-s [@unit:]//<pkg>:toolchain=<name>` / `-s [@unit:]<pkg>:toolchain=<name>`
   expression. Package overrides beat every project/flag selection below.
2. `--toolchain <name>` on `build`/`test`/`rebuild`/`doctor`/`check-symbols`.
   `inspect` intentionally has no `--toolchain` flag (it rejects
   it) and only accepts `-s`/`--set`.
3. `-s [@unit:]toolchain=<name>` / `--set [@unit:]toolchain=<name>` for the
   invoked build or inspect run. Repeating `-s toolchain=` uses the last value.
4. The project `toolchain` option in the active configuration:
   `vmake config --set toolchain=<name>`.
5. The `PreferredToolchain` of the active chip profile. A chip package declares
   it with `ctx.SetChipProfile(api.ChipProfile{...})`; only chip packages in the
   `FilterDeps` needed set participate across builds, `vmake config` (including
   per-unit TUI previews), and `vmake doctor`. Duplicate declarations of the
   same chip name must match exactly or configuration fails. Projects may select
   chip packages via an optional global `chip` choice (vmake appends discovered
   profile names to it without creating the option) or via package options such
   as `board` with `AddRequiresIf`/`AddRequiresBy`; the TUI derives and
   updates the toolchain/target preview from the active packages without
   persisting derived defaults. Conflicting chip profiles in the active set fail
   builds, show a conflict state in the TUI and an error in `vmake doctor`
   instead of falling back to `host`; explicit `--toolchain`, `-s toolchain=`,
   or `global.toolchain` bypasses chip-profile conflict checks.
6. The built-in `host` toolchain.

The effective precedence is **package override > `--toolchain` > `-s` global >
config**. Express overrides consistently with `-s` for both builds and
readiness/inspect:

```sh
vmake build -i -s toolchain=arm-gcc
vmake inspect --no-targets --toolchain-readiness -s toolchain=arm-gcc
vmake build -i -s @app:toolchain=arm-gcc
vmake inspect --no-targets --toolchain-readiness -s @app:toolchain=arm-gcc
vmake build -i --toolchain=arm-gcc -s //chip:toolchain=host
vmake inspect --no-targets --toolchain-readiness -s toolchain=arm-gcc -s //chip:toolchain=host
```

When migrating an existing `build --toolchain=<name>` invocation to `inspect`,
translate it to a single global `-s toolchain=<name>` (or
`-s @unit:toolchain=<name>` per unit) and keep package overrides as
`-s [@unit:]//<pkg>:toolchain=<name>`. Do not leave a conflicting
`-s [@unit:]toolchain=` alongside that translation: in `build`, `--toolchain`
outranks the global `-s` value, while `inspect` has no `--toolchain` flag and
the last `-s` value wins. Package overrides outrank both in every command.

A renamed toolchain whose manifest target triple matches the active chip profile
still uses the chip's `target_os`/`target_triple`; a host or different-architecture
toolchain override does not.

`vmake toolchain list` marks `host` as the built-in fallback. The active
project/chip default may differ; `vmake config` shows it (with derived
chip/toolchain provenance). `vmake build`
auto-installs a registered manifest toolchain on first use, while `inspect` and
`clean` never install: they resolve installed tools (PATH fallback for relative
names) and fingerprint them, failing when a required tool cannot be resolved or
fingerprinted. Only `cc`/`cxx` are version-probed; the file hash covers `cc`,
`cxx`, `ar`, `objcopy`, `size`, `objdump`, `nm`, and `strip`, while `ld`/`ranlib`
are validated but not hashed into the package build key. Except in an [explicitly compiler-independent package](advanced-build.md#packing-upstream-images-without-a-compiler), an ordinary (non-host-package) incremental `TargetVoid` callback additionally fingerprints the contents of configured `ld`, `ranlib`, and `make` for its own action signature. Replacing one reruns the callback without moving the package build directory. An unset `make` is not looked up for this signature. `clean --all` skips inspection and toolchain resolution only when no package declares `OnClean`; with an `OnClean` hook it evaluates it through inspection and may skip it with a warning when the toolchain cannot be resolved.
`deps update` does not resolve the toolchain; `deps graph` and
`deps check` resolve it like `inspect`. `vmake doctor`
resolves the active chip profile's `PreferredToolchain` from filtered active
packages across all build units when `toolchain` is unset and dependencies are
available offline (reporting unit attribution when units use different
toolchains, and reporting an error rather than falling back to `host` on active
chip conflicts); pass `--toolchain <name>` to override or diagnose a single
toolchain.

The top-level `vmake inspect` `toolchainInfo` and `build/vmake-build.json`
`toolchain` report the project selection; per-package names appear in
`packages[].toolchain`.

## Built-in host

The built-in `host` toolchain uses these executable names from `PATH`:

| Host | CC | CXX | AR | LD |
| --- | --- | --- | --- | --- |
| Linux | `gcc` | `g++` | `ar` | `ld` |
| macOS | `cc` | `c++` | `ar` | `ld` |
| Windows | `gcc` | `g++` | `ar` | `ld` |

It also configures `strip`, `ranlib`, `objcopy`, `size`, `objdump`, and `nm`
(macOS leaves `objcopy`/`objdump` unset). `ValidateToolchain` resolves every
configured tool, so a PATH containing only CC/CXX/AR/LD is not a valid `host`.

A Linux machine with only clang does not satisfy the built-in `host`; declare a
toolchain that names the clang executables, or install gcc/g++. On macOS the
built-in `host` intentionally uses Apple clang (`cc`/`c++`) and leaves
`objcopy`/`objdump` unset.

## Extension toolchains

A toolchain is declared by a `toolchain.json` in an immediate subdirectory of a
registered extension repository. The repository must be trusted and have a
readable non-empty origin URL (missing/unreadable origin fails closed; fix the
origin or re-add the extension and run `vmake ext trust <name>`); a
project-local `toolchain.json` alone is not scanned. Plugins can also register
a toolchain dynamically via `RegisterToolchain`. The file can declare
installable archives:

```json
{
  "name": "arm-gcc",
  "version": "12.2.0",
  "display_name": "ARM GCC 12.2.0",
  "prefix": "arm-none-eabi-",
  "target_os": "none",
  "target_triple": "arm-none-eabi",
  "tools": {
    "cc": "arm-none-eabi-gcc",
    "cxx": "arm-none-eabi-g++",
    "ar": "arm-none-eabi-ar",
    "ld": "arm-none-eabi-gcc"
  },
  "installations": {
    "linux/amd64": {
      "method": "http",
      "url": "https://example.com/arm-gcc-12.2.0-x86_64-linux.tar.xz",
      "file": "arm-gcc-12.2.0-x86_64-linux.tar.xz",
      "format": "tar.xz",
      "sha256": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
      "root_dir": "arm-gcc-12.2.0"
    }
  }
}
```

The `url` and `sha256` values above are placeholders; use the archive's real
values.

`installations` is keyed by host `GOOS/GOARCH` (`linux/amd64`,
`darwin/arm64`, `windows/amd64`, ...). Each entry declares `method` (`"lfs"`
or `"http"`), the archive `file`, and `root_dir`, the single directory name
inside the archive that contains `bin`
(`.` for the archive root). `method: "lfs"` reads `assets/toolchains/<file>`
from the extension repository and pulls it through Git LFS when needed;
`method: "http"` additionally requires an absolute HTTPS `url` and the
archive's 64-character `sha256`, and downloads on first use. For `lfs`, `file`
must be a literal filename (no commas, wildcards, or surrounding whitespace);
for `http`, it must still be a single path component. `format` is optional
(`tar.gz`, `tar.xz`, `tar.bz2`, `zip`; auto-detected when empty).
The top-level `version` is required when `installations` is present. Unknown
fields are rejected, including the unsupported `host`/`install` fields and
`default_flags`.

Rules:

- `tools` values are full executable names. Absolute paths are used as-is.
- With an `installations` entry, vmake installs the archive under
  `~/.vmake/toolchains/<host-os>/<host-arch>/<name>/<version>/` and sets that
  directory as `InstallPath`. A manifest without an entry for the current host
  fails instead of falling back.
- `InstallPath` must be empty or a clean absolute path without NUL/control
  characters. Relative paths (`toolchain`, `./tc`, `../tc`, Windows `C:rel`),
  paths containing `..`, and other non-clean forms are rejected by
  `RegisterToolchain`, registration commit, `ValidateToolchainDefinition`,
  `InspectToolPaths`, and `ResolveToolPath`; invalid paths never seed `PATH` or
  resolve a fake `bin/<tool>` from the caller's cwd. Plugin-registered
  toolchains must build absolute `InstallPath` values from `ctx.VMakeDir` or
  another absolute root.
- When `InstallPath` is set, relative tool names resolve **only** under
  `<InstallPath>/bin`. There is no PATH fallback, so a typo fails instead of
  silently using a host compiler.
- `prefix` is for external build systems (`CROSS_COMPILE`); a non-empty prefix
  must end with `-` or validation rejects the manifest. vmake never builds tool
  names by concatenating the prefix with `tools` values.
- `target_os` / `target_triple` are fallback defaults; explicit project values win.

`vmake toolchain list` shows declared toolchains and whether their configured
tools resolve; that label is not an archive-installation check. `vmake toolchain
show <name>` prints the configured name, the resolved absolute path, and whether
it came from an absolute path, `InstallPath`, or `PATH`.

## Compiler outside PATH

If the compiler exists but is not on `PATH`, declare it instead of exporting
PATH. A local git repository with one `toolchain.json` is enough:

```bash
mkdir -p ~/my-toolchain/mytc
# Write ~/my-toolchain/mytc/toolchain.json with absolute tools.cc/cxx/ar/ld.
git -C ~/my-toolchain init
git -C ~/my-toolchain add .
git -C ~/my-toolchain -c user.email=you@example.com -c user.name=you commit -m "add my-gcc"

vmake -y ext add my-toolchain ~/my-toolchain
vmake build --toolchain my-gcc
```

To make it the project default, either declare it in the active chip package's
`ChipProfile` or pin it in the configuration:

```bash
vmake config --set toolchain=my-gcc
vmake build
```

Adding the compiler's directory to `PATH` does not select it: `host` still asks
for `gcc`/`g++`. For a cross compiler such as `arm-none-eabi-gcc`, a PATH export
would not change the configured tool names at all.

## Inspecting the selected tools

```bash
vmake toolchain list
vmake toolchain show host
vmake toolchain show my-gcc
vmake doctor --toolchain my-gcc
```

`vmake doctor` validates that every configured tool resolves. `vmake toolchain
show` prints the absolute path, which is the answer to "where is the compiler?".
`vmake inspect` also exposes `toolchainInfo` with `name`, `installPath`, `cc`,
`cxx`, `ar`, and `ld`.

`vmake toolchain show` does not install a manifest toolchain. If `Install Path`
is absent, either the manifest has no `installations` entry (the absolute-tools
pattern; there is nothing to install) or its archive is not installed yet.
Only manifests with `installations` get an install handler; a build with
`--toolchain <name>` installs those. Until then, relative names may resolve from
PATH and can be host tools rather than the archive's tools. `vmake inspect
--toolchain-readiness` reports this statically in `toolchain.installation`:
`required` means the exact host version directory is absent, and executable
demand is then `indeterminate` with demanded tools marked `source: "install"`
rather than PATH `available`; `installed` checks tools only under the exact
installation directory; definition-only (including compiler-independent) demand
remains `available`. Readiness never installs, reads archives, or contacts the
network.

To install the current host's archives before a build, run
`vmake ext provision <repo>` after trusting the extension. It installs every
declared toolchain that has an `installations` entry for the current host,
reuses already installed directories, and skips entries for other hosts.
`vmake ext add` and `vmake ext update` still do not download archives; they
only fetch Git files and LFS pointers. `ext provision` does not execute plugin
code. `vmake` stores extensions/toolchains under `VMAKE_HOME` (default
`~/.vmake`); tests must isolate it with a temporary directory. `VMAKE_TRUST_ALL=1`
is honored only with an existing absolute non-default `VMAKE_HOME` and warns
once on stderr; otherwise trust checks fail closed.

## Plugin working directory and plugin paths

Plugins use the same controlled ScriptFS bindings as build scripts, with the
base directory set to the **process cwd at invocation time**: `os.Getwd`,
relative file reads/writes, `filepath.Walk`, and `exec.Command` without an
explicit `Dir` resolve against the directory where the user invoked `vmake`,
both during `Main` initialization and during Cobra command callbacks. They do
not resolve against the plugin source directory. Access plugin-owned files
through the absolute `ctx.PluginDir` / `ctx.RepoDir` fields; migrate old
plugins that used relative paths for their own resources to
`filepath.Join(ctx.PluginDir, ...)` (and pass explicit command `Dir` values when
a plugin command should run in a plugin directory).

## Inside build.go

`github.com/spock2300/vmake/pkg/toolchain` is only available to extension plugins (`main.go` in extension repositories) — never import it in `build.go` or `script.module` helpers. Query toolchain facts through the script contexts instead:

| Need | Use |
| --- | --- |
| Selected toolchain name in `OnBuild` / `SetBuildFunc` / `OnClean` | `ctx.ToolchainName()` / `act.ToolchainName()` |
| Resolved absolute executable in `SetBuildFunc` | `act.CC()`, `act.CXX()`, `act.AR()`, `act.Env()["CC"]` |
| Environment for an external command in `SetBuildFunc` | `act.Env()` |
| CMake with the selected toolchain in `SetBuildFunc` | `act.CMakeConfigure()`, `act.CMakeBuild()`, `act.CMakeInstall()` |
| Make with the selected toolchain in `SetBuildFunc` | `act.Make(...)` (void fail-fast) |

`act.Env()` resolves `CC`/`CXX`/`AR`/`LD` and the optional binutils to absolute
paths and includes `CROSS_COMPILE` when the toolchain sets a prefix, `CFLAGS`,
`CXXFLAGS`, `LDFLAGS`, `MAKE` (the resolved path when `tools.make` is
configured, literal `make` when unset), and the optional
`STRIP`/`RANLIB`/`OBJCOPY`/`SIZE`/`OBJDUMP`/`NM` entries. It includes `PATH` when
the toolchain contributes directories (an installed toolchain or absolute
compilers); the built-in `host` leaves `PATH` to the inherited process
environment. When calling a build tool manually, pass `act.Env()` (or use `act.Cmd(...)`) rather than
reconstructing paths from a prefix.

## Missing compiler decision tree

1. Run `vmake toolchain list` and `vmake doctor --toolchain <name>`.
2. If the toolchain is declared but not installed, run a build with
   `--toolchain <name>`; vmake installs a manifest toolchain on first use.
3. If the toolchain is not declared, add its extension repository
   (`vmake ext add` + `vmake ext trust`) or create a local `toolchain.json`.
4. If the compiler is at a known path, use a `toolchain.json` with absolute
   `tools` entries.
5. Only for the built-in `host` should you ensure `gcc`/`g++` are on PATH. For
   any other compiler, PATH is not the selection mechanism.

## Common errors

| Message | Meaning |
| --- | --- |
| `exec: "gcc": executable file not found in $PATH` | Built-in `host` is selected but gcc is not on PATH; install gcc or select another toolchain |
| `cc "arm-none-eabi-gcc": ... not found` | The toolchain's relative tool is missing under `<InstallPath>/bin`; install the toolchain or fix `toolchain.json` |
| `toolchain 'x' not found` | No declared toolchain with that name; check `vmake ext list` and trust |
| Build uses the wrong compiler | Check `vmake toolchain show <name>` and the effective `toolchain` option; `--toolchain` overrides it for one run |
