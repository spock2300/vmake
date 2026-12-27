# Advanced Gotchas

## 1. Static Library Deps Whose Symbols Are Only Referenced by Post-Group Driver Libraries

On ELF and PE `TargetBinary` links, VMake places `AddDeps` archives inside `-Wl,--start-group` / `-Wl,--end-group` and wraps `.a`/`.so` dependency artifacts in `-Wl,--whole-archive` (excluding PE `.dll.a` import libs; Mach-O binaries use `-force_load`, while `TargetShared` links pass archives as plain inputs on all platforms). Target `-l`/`-L` flags sit inside the group without `--whole-archive`, whereas libraries appended automatically by the compiler driver (such as `libc` / `libnosys` from `-specs=nano.specs`) land **after** `--end-group`. If a plain `-l` library's symbols are only referenced by post-group `libc`/`crt` startup code, group scanning finishes before seeing the reference (`undefined reference to ...`).

- **Preferred fix**: disable implicit driver libraries and pull them inside the linker group via `OnConfig` (or per-target `AddLdFlags`/`AddLinks`):

```go
ctx.When(api.Eq("mcu", "stm32f405"), func(ctx *api.ConfigContext) {
    ctx.AddGlobalLdFlags("-nostdlib", "-nostartfiles")
    ctx.AddGlobalLinks("c_nano", "gcc", "nosys")
})
```

- **Alternative**: declare `EXTERN(symbol ...)` in the linker script so the symbol is undefined before archive scanning begins.

## 2. Script Lifecycle, Fixed `RecipeDir()` CWD & Watchdog Cancellation

- **Controlled stdlib & fixed CWD**: every callback (`Main`, `OnConfig`, `OnConfigureDeps`, `OnBuild`, `GenerateFile`, `SetBuildFunc`, `OnClean`, and Kconfig `SetSeed`/`OnRenderText`) executes with CWD fixed at **`RecipeDir()`** and restores CWD on exit. `os.Exit`, `syscall`, `flag`, `testing`, `log` Fatal calls, `os.Chdir`, and `os.File.Chdir` raise a script error; return errors from callbacks and run child processes via `act.Run` / `act.Cmd` (which default to `act.BuildDir()` with toolchain-prepended `PATH` — override with `act.Cmd(...).Dir(dir).Env(act.Env())`). Never leave background goroutines running after a callback returns.
- **Timeouts & signals**: `--script-timeout 30s` bounds each single callback (including child processes, Kconfig hooks, and plugin Cobra hooks; `0` disables). SIGINT/SIGTERM terminates child process groups first and writes a terminal `cancelled` build/test report if a callback does not exit within the grace period; timeouts finalize as `failed` with `VMAKE_E_SCRIPT_TIMEOUT`. External `SIGKILL` or power loss can leave a stale `running` report on disk.

## 3. Cross-Package Option Reads Inside Incremental `TargetVoid`

Do not scan `ctx.GlobalCFlags()` or `-D` flags to guess another package's options; read `ctx.Bool("//owner:option")` / `String` / `Int` / `Matches` directly in `OnConfigureDeps`, `OnBuild`, or `SetBuildFunc`.

However, cross-package option reads performed *inside* `SetBuildFunc` are **not** automatically tracked in an incremental `TargetVoid` (`AddInputs`/`UseTargetOutput` + `AddOutputs`) signature. Always bind cross-package decisions into the target's signature during `OnBuild` via `t.AddActionInput(key, val)`:

```go
useFast := ctx.Bool("//chip:fast_clock")
ctx.Target("gen_tbl").SetKind(api.TargetVoid).
    AddInputs("gen.py").
    AddOutputs(ctx.BuildPath("clock_tbl.h")).
    AddActionInput("fast_clock", useFast).
    SetBuildFunc(func(act *api.ActionContext) error {
        // Re-runs whenever //chip:fast_clock changes
        return nil
    })
```

## 4. Patching Upstream Sources: `AddPatches` vs In-Place Action Edits

- **Prefer `p.AddPatches("patches/fix.patch")` in `Main`**: applies `git apply --3way` in declaration order to managed `.vmake_deps/src/<canonical-key>/src` checkouts before `OnBuild` (ordinary local packages without `SetGit` and `pkg link`ed packages are user-managed and reject `AddPatches`; pair with `p.SetSubmodules(true)` when patches touch submodules). Remote patch bytes enter the remote `BuildKey`; changing a patch set resets the managed checkout (`git checkout --force --detach` + `git clean -fdx`) and re-applies cleanly without re-fetching objects.
- **In-place header edits inside `SetBuildFunc`**: `.vmake_deps/src/<canonical-key>/src` is shared across all configurations of the project, and raw `os.WriteFile` mutations inside `act.SourceDir()` are not part of `BuildKey`. Only rewrite files in `act.SourceDir()` idempotently (or write generated config headers into `act.BuildDir()` instead) so switching configurations cannot inherit stale source mutations.
