# Toolchain Resolution and Compiler Paths

VMake selects one toolchain per package and resolves its tools internally. Do not add cross-compiler directories to `PATH` or set `CC`/`CXX`/`AR`/`LD` in the shell or `build.go`. Toolchains with an `InstallPath` resolve tools strictly under `<InstallPath>/bin` without consulting `PATH`; manifests without `installations` (or not yet installed) and the built-in `host` toolchain resolve relative tool names from `PATH`. `git` uses the process `PATH`, `cmake` uses the toolchain-augmented command `PATH`, and `make` uses the selected toolchain's `tools.make` (falling back to `PATH` when unset).

## Resolution Precedence (Highest to Lowest)

1. **Ephemeral package `-s [@unit:]<pkg>:toolchain=<name>`**: accepts local or external canonical `<pkg>`; requires `<pkg>` to declare a package `toolchain` option (e.g. `ctx.ToolchainOption()`).
2. **Saved package `entries.<pkg>.options.toolchain`**: works on any package in `configs/*.json` without declaring `ToolchainOption()`.
3. **`OnConfigureDeps` derived `toolchain`**: `ctx.SetDefault(depPkg, "toolchain", name)`.
4. **Package-declared `Option("toolchain")` default**: e.g. `ctx.ToolchainOption()` defaults to `"host"` unless overridden.
5. **Host package (`ctx.SetHostPackage(true)`)**: binds to `"host"` (not overridden by project/CLI `--toolchain`).
6. **CLI `--toolchain <name>`**: supported on `build`, `rebuild`, `test`, `doctor`, and `check-symbols` (`inspect` rejects `--toolchain` and uses `-s` only).
7. **Ephemeral global `-s [@unit:]toolchain=<name>`**: last `-s` wins.
8. **Configuration `global.toolchain`**: set via `vmake config --set [@unit:]toolchain=<name>`.
9. **Active `ChipProfile.PreferredToolchain`**: declared via `ctx.SetChipProfile(...)` on needed chip packages surviving `FilterDeps` (conflicting active chip profiles error rather than falling back to `host`; explicit toolchain settings bypass conflict checks).
10. **Built-in `host` fallback**.

```bash
vmake build -i -s toolchain=arm-gcc
vmake inspect --no-targets --toolchain-readiness -s toolchain=arm-gcc
vmake build -i --toolchain=arm-gcc -s //chip:toolchain=host   # requires ctx.ToolchainOption() in //chip
```

- `vmake build` auto-installs a registered manifest toolchain on first use; `inspect`, `deps graph|check`, `clean`, and `doctor` never download toolchains (`vmake ext provision <repo>` pre-installs all current-host toolchains in a trusted extension without running plugin code).
- Fingerprinting: `cc`/`cxx` are version-probed; the package `BuildKey` hashes `cc`, `cxx`, `ar`, `objcopy`, `size`, `objdump`, `nm`, and `strip`, while non-host incremental `TargetVoid` action signatures additionally hash configured `ld`, `ranlib`, and `make`.

## Built-in `host` Toolchain

| Host | CC | CXX | AR | LD | Extra Required Tools |
| --- | --- | --- | --- | --- | --- |
| Linux / Windows | `gcc` | `g++` | `ar` | `ld` | `strip`, `ranlib`, `objcopy`, `size`, `objdump`, `nm` |
| macOS | `cc` | `c++` | `ar` | `ld` | `strip`, `ranlib`, `size`, `nm` (`objcopy`/`objdump` unset) |

`ValidateToolchain` requires every configured tool to resolve (a Linux machine with only `clang` must declare a `toolchain.json` naming `clang`/`clang++`).

## Declarative `toolchain.json` (Extension Repositories)

VMake scans immediate subdirectories of trusted extension repositories (`$VMAKE_HOME/extensions/<repo>/<subpkg>/toolchain.json`; requires a readable non-empty `origin` URL matching `trust.json` v2):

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

- Unknown JSON fields (including `default_flags`) are rejected. `version` is required when `installations` is present.
- `installations` maps host `GOOS/GOARCH` to `method` (`"lfs"` from `assets/toolchains/<file>` with no wildcards/commas, or `"http"` with `https://` `url` + 64-hex `sha256`), `file`, `root_dir` (`.` for archive root), and optional `format` (`tar.gz`, `tar.xz`, `tar.bz2`, `zip`). Archives install atomically to `$VMAKE_HOME/toolchains/<os>/<arch>/<name>/<version>/` (`InstallPath`).
- `InstallPath` must be empty or a clean absolute path; when set, relative `tools` names resolve **only** under `<InstallPath>/bin` (no `PATH` fallback). `prefix` must end with `-` when non-empty and sets `CROSS_COMPILE` only (`tools` must still name full executables).

## Compiler Outside `PATH` (Local Extension Pattern)

When a compiler exists on disk outside `PATH`, register a local extension repo with absolute `tools` paths instead of mutating `PATH`:

```bash
mkdir -p ~/my-toolchain/mytc
# Write ~/my-toolchain/mytc/toolchain.json with absolute tools.cc/cxx/ar/ld
git -C ~/my-toolchain init && git -C ~/my-toolchain add .
git -C ~/my-toolchain -c user.email=dev@local -c user.name=dev commit -m "add my-gcc"
git -C ~/my-toolchain remote add origin ~/my-toolchain

vmake -y ext add my-toolchain ~/my-toolchain
vmake toolchain show my-gcc
vmake build --toolchain my-gcc
```

## Accessing Toolchain Paths Inside `build.go` & Plugins

`github.com/spock2300/vmake/pkg/toolchain` is unmounted from `build.go` and `script.module` helpers. Extension plugins receive `toolchain.Toolchain`/`ToolPaths` and `ValidateToolchain`/`ResolveToolchainTools` (without `Manager`/`GetManager`), registering and querying toolchains through `*plugin.Context` (`ctx.RegisterToolchain`, `ctx.GetToolchains`, `ctx.SetOnMissing`; plugin `ScriptFS` CWD is the caller's process CWD, so plugins must use `ctx.PluginDir`/`ctx.RepoDir` for their own files). Inside `build.go`, use context methods:

| Need | Method |
| --- | --- |
| Toolchain name (`OnBuild` / `SetBuildFunc` / `OnClean`) | `ctx.ToolchainName()` / `act.ToolchainName()` |
| Absolute tool path & prefix (`SetBuildFunc`) | `act.CC()`, `act.CXX()`, `act.AR()`, `act.ObjCopy()`, `act.ObjDump()`, `act.NM()`, `act.Size()`, `act.ToolPrefix()` |
| Subprocess environment (`SetBuildFunc`) | `act.Env()` (sets `CC`/`CXX`/`AR`/`LD`/`MAKE`, optional `CROSS_COMPILE`/binutils, merged `CFLAGS`/`CXXFLAGS`/`LDFLAGS`, and toolchain-prepended `PATH`) |
| Managed external builds (`SetBuildFunc`) | `act.CMakeConfigure(...)`, `act.CMakeBuild(...)`, `act.CMakeInstall(...)`, `act.Make(...)` |

## Missing Compiler Decision Tree

1. Inspect registered toolchains and diagnostics: `vmake toolchain list`, `vmake toolchain show <name>`, `vmake doctor --toolchain <name>`.
2. Declared with `installations` for this host, not yet installed → run `vmake ext provision <repo>` or `vmake build --toolchain <name>`.
3. Not declared → `vmake ext add <name> <url> && vmake ext trust <name>`, or register a local `toolchain.json` repo with absolute `tools` paths.
4. Built-in `host` missing `gcc`/`g++` → install host compiler or select an explicit `toolchain.json`.
