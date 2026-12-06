# ADR-0009: Pure Declarative OnBuild and One Target Graph

- **Status:** Accepted
- **Date:** 2026-12-06
- **Supersedes:** the `DryRun`/declarative-activation split and the dual strict/audit graph entry points

## Context

`OnBuild` was allowed to perform side effects, so inspection commands had to run the same script in a second "dry-run" mode to stay safe:

- `BuildContext.DryRun()` / `SetDryRun(false)` leaked into every consumer, and `hl-mcu-sdk-clean` carried four `!ctx.DryRun()` guards purely to suppress stderr banners.
- `pkg/pipeline` maintained `ActivationBuild` vs `ActivationDeclarative`, with the declarative path installing stub dependency callbacks.
- `internal/scriptfs` intercepted wrapped `os` writes globally, `internal/quiet` toggled that interception process-wide, and diagnostics were rewritten into `VMAKE_W_TARGET_DECLARE` blocked-write findings (`readOnlyTargetsFix = "Guard generated-file work with p.DryRun()."`).
- Paths that were unknown before a real build were encoded as string tokens (`$builddir`, `$target_output(...)`) exported to interpreted scripts.
- `pkg/build` exposed two entry points (`NewBuildGraph` strict, `AuditBuildGraph` infallible) that duplicated node construction and had to be kept in sync by a parity test.

## Decision

1. **`OnBuild` is a pure declaration phase.** It registers targets, compile/link attributes, dependencies, deferred actions (`GenerateFile`, `Generate`, `WriteBuildFile`, `genRule`), install items, and declarative warnings (`ctx.Warn`). Any real command execution belongs in `SetBuildFunc`, which the scheduler runs only for a real build.
2. **Remove the dry-run machinery.** `DryRun`/`SetDryRun` disappear from `Package` and `BuildContext`; `ActivationMode`/`ActivationDeclarative` disappear from `pkg/pipeline`; `internal/scriptfs` keeps only path resolution and the `os.Chdir` ban; `internal/quiet` keeps only log/exec quieting; `VMAKE_W_TARGET_DECLARE` blocked-write findings and their fix text are deleted.
3. **`$builddir` and `$target_output(...)` are internal.** The public `api.BuildDirToken`/`api.TargetOutputTokenPrefix` constants become unexported placeholders with host-only `Bind*` accessors, so interpreted scripts cannot depend on symbolic tokens while layout/scheduler code can still resolve paths lazily.
4. **One graph entry point.** `build.BuildTargetGraph(targets, pkgMeta, GraphOptions{Strict: ...})` shares node construction; strict mode keeps the fail-fast resolution/cycle contract and audit mode keeps collecting `GraphIssue` values. `NewBuildGraph`/`AuditBuildGraph` remain thin wrappers so existing call sites and both error contracts are preserved.
5. **`pkg/kconfig` and `pkg/config` own their own wiring.** KConfig install/attach moved to `pkg/kconfig`; editing state lives in `config.ConfigSession` (ADR-0007/0008 follow-ups).

## Consequences

- **Positive**: inspection commands no longer need a parallel execution mode, blocked-write bookkeeping, or per-process read-only flags; scripts cannot branch on a runtime mode that does not exist; the two graph traversals can no longer drift in node construction.
- **Tradeoff**: a script that writes files or runs commands directly inside `OnBuild` now does so during `inspect`/`query` too. `hl-demo-clean` and `hl-mcu-sdk-clean` were audited: all impure calls sit inside `SetBuildFunc` closures, and remaining warnings use `ctx.Warn`.
