---
status: accepted
---

# Kconfig is a vmake package, not build-script code

> **Refined by [ADR-0017](0017-v2-closed-loop-script-contract-and-positive-allowlist.md):** VMake 2.0 unifies declaration on `ConfigContext.KConfig(name)` and retires the 1.x `AddKConfig` alias and `SetTree`/`OnEval`/`OnLoad` script-callback escape hatch.

## Context

ADR-0004 (in `liteos-m-vmake`) moved that project's configuration pipeline
from python/kconfiglib into a Go package under its `internal/` tree, then
ADR-0005 extended it to the full Linux Kconfig language. The package works on a
real Linux 6.9 tree (17k symbols, zero differences against kconfiglib), but it
lives in one project's module. Another project cannot import it, so every
`build.go` that wants Kconfig would either copy the parser or keep driving an
external `menuconfig`/`genconfig`.

The host already had the other half: `AddKConfig`, the render tree, the profile
text and the TUI. What was missing was the decision about where the parser
lives and what the script's contract is.

## Decision

1. **`pkg/kconfig` is the single implementation.** Parser, resolver, writers and
   menu projection live in vmake's public package. It imports only the standard
   library and knows nothing about vmake. A project consumes it through vmake;
   it is not copied into the project's module.
2. **The script declares; the host resolves.** `KConfigEntry` gains
   `SetRoot` (the directory whose `Kconfig` is the entry point), `SetPrefix`,
   `SetSeed`, `SetEnv`, `SetHiddenSymbols`, `SetForcedValues` and
   `OnRenderText`. When no `SetTree`/`OnEval`/`OnLoad` callback is present, the
   pipeline builds the `api.KConfigTree` from `Items()` and installs the
   load/eval/render callbacks. The old callbacks remain as an escape hatch and
   take precedence when present.
3. **The build gets plain data.** After the profile `.config` is restored and
   before `OnBuild`, the host resolves the tree and attaches
   `api.KConfigResult{Values, Types, Config, Autoconf, Warnings}` to the
   `BuildContext`, keyed by the entry name (`BuildContext.KConfigResult(name)`).
   The parser's types never enter the yaegi symbol table; `pkg/api` does not
   import `pkg/kconfig`.
4. **Version control symbols are forced, not text-rewritten.** Kconfig ignores
   user values on invisible symbols, and upstream hides
   `COMPILE_OPTIMIZE_SIZE` behind `if COMPILE_OPTIMIZE`. `Model.Force` pins
   values after resolution (still feeding dependents), and the script passes
   `SetForcedValues`; a text rewrite cannot express that.
5. **The seed runs once.** `SetSeed` is called in `collectAllOptionsAndKConfigs`
   only when the profile has no `.config` text, while the `OnConfig` context
   the closure captures is alive.
6. **One entry per package.** `AddKConfig` already enforced it, and the profile
   stores one `kconfig` string per package; the built-in pipeline keeps that
   shape.

## Considered options

- **Export the parser to yaegi and hand scripts a `*kconfig.Model`.** Expressive,
  but the whole model becomes part of the script ABI, and the existing
  `scriptMethodAllowlist`/`YaegiSymbols` completeness tests would have to grow
  with it. Rejected: `KConfigResult` covers what a build needs.
- **Let vmake write `config.h`/`config.gni`.** Removes the last lines from the
  script, but hard-codes one project's file formats. Rejected: the script keeps
  the writers, the host keeps the values.
- **Keep the callbacks as the only interface.** Every project would keep
  reimplementing `Items()` projection and the three callbacks. Rejected: that is
  the duplication this decision removes.

## Consequences

- vmake carries a ~2k-line package and two new tests that need external tools
  (`KCONFIG_LINUX_TREE`, `genconfig`); both are opt-in, so the normal build stays
  python-free.
- `lint`/`go vet` now cover the parser; the `pkg/api` symbol-table tests force
  every new script-visible type/method to be registered or allowlisted.
- A Linux tree costs ~0.9s and 100 MB to load. The editor caches the parsed
  model and reloads values with `Reset`+`Apply` (46 ms on Linux); a build loads
  once.
- `liteos-m-vmake` depends on this module through a `replace` until vmake is
  tagged; the tag is deliberately deferred, so the require remains a local
  development pin.
