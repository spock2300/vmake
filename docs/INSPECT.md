# vmake inspect

`vmake inspect` prints the resolved project model as a single JSON document on
stdout: it performs
resolution and `OnConfig`/`OnBuild` declaration only, so it never compiles,
links, installs, or writes `build/`, `install/`, or `configs/*.json` itself.
With `--no-targets`, `OnBuild` target declaration is skipped entirely,
so the package, option, graph, source-presence and directory model is available
without executing build callbacks.

When inspecting targets, a host package first declares them with its compiler-independent build directory. If it declares a non-void target and binding the installed compiler changes that directory, inspect declares that package again with the final layout. Only the final targets and their named outputs are reported. Neither pass executes `SetBuildFunc`.

## Read-only script contract

Every query command — `inspect` (with or without `--no-targets`), `deps graph|check`
and `check-symbols` — loads and runs build scripts with the restricted read-only
interpreter during all phases (`Main`, `OnPackage`, `OnConfig`, `OnApply`,
seed hooks and `OnBuild`). Allowed capabilities are pure Go data and
computation, reading files relative to ScriptFS or absolute paths (for example
`os.ReadFile`/`os.ReadDir`/`os.Stat` and `filepath`), read-only environment
queries (`os.Getenv`/`LookupEnv`/`Environ`), pure `api` helpers
(`ConfigToDefines`/`ConfigToHeader`) and declaration APIs (targets, dependencies,
installs and deferred generators).

Writes, deletes, directory or symlink creation, rename, path `open`/`create`
entry points (`os.WriteFile`/`OpenFile`/`Create`/`Mkdir`/`Remove`/`Rename`/
`Symlink` and related `os` helpers), `os/exec` command execution, `net/http`
clients and other network entry points, `os.Chdir` and `(*os.File).Chdir`,
`os.Exit`/`syscall`, `os.Process` signal/wait/release/with-handle methods
(including `exec.Cmd.Process` populated through `encoding/json`),
`log.Logger` fatal/exit methods, side-effecting `api` helpers (`CopyFile`,
`CopyDir*`, `WriteConfigHeader`, `ApplyKConfigPatches`, `NewBuildContext`,
`NewCleanContext`) and `reflect` calls are rejected with a `read-only
inspection` error. API host execution and immediate generator writes are also
rejected for read-only script phases, including zero-value or uninitialized
`BuildContext`/`CleanContext` values and a saved `BuildContext` used after its
`OnBuild` callback returns (for example from a background goroutine). Query
commands exit non-zero on a read-only violation; for `inspect` the envelope
reports `status: "error"` with a `VMAKE_E_INSPECT` diagnostic. A read-only
violation during `OnBuild` is not downgraded to a target-declaration warning.
`syscall` imports and `os.File.Chdir` selectors are also rejected before
evaluation. Read-only bindings expose explicit data-only wrappers for
`exec.Cmd`, `os.Process`, `net/http` request/response/header/cookie/client and
`text/template`/`html/template`; host-type methods that write, execute, parse
multipart temp files or render to a writer (`Request.ParseMultipartForm`,
`Request.Write`/`WriteProxy`, `Response.Write`, `Header.Write`, template
`Execute`/`ExecuteTemplate`/`Parse*`/`AddParseTree`) fail with `read-only
inspection` without touching `TMPDIR` or the project tree. Pure template
functions (`HTMLEscape`, `HTMLEscapeString`, `HTMLEscaper`, `JSEscape`,
`JSEscapeString`, `JSEscaper`, `URLQueryEscaper`, `IsTrue`) and pure template
metadata/creation methods plus `html/template` safe-string/error types and
`text/template.ExecError` are available with standard semantics; writers passed
to escaping helpers are limited to the read-only constrained writer surface. `toolchain.Manager` is replaced by a deny-all wrapper:
`RegisterRepo`, `SelectToolchain`, `GetToolchain`, `ListToolchains`,
`RegisterToolchain`, `ResolveToolPath` and all other Manager methods fail with
`read-only inspection`, so read-only queries cannot trigger toolchain
installation, archive extraction, git-lfs, subprocesses or network downloads;
pure toolchain data/read helpers (`Toolchain`, `ToolchainDef`, `Tools`,
`LoadToolchainDef`, `ScanRepoToolchains`, `ValidateToolchain`,
`ResolveToolPath`, `GetBuiltinHost`) remain available. The HTTP data wrappers
match standard `net/http` pure semantics (`Header` canonicalization and
`Get`/`Set`/`Add`/`Values`/`Del`/`Clone`; `BasicAuth`/`SetBasicAuth`;
`Cookie`/`Cookies`/`CookiesNamed`/`AddCookie`, `Cookie.String`/`Valid`,
`Response.Cookies`/`Location`; `ParseCookie`/`ParseSetCookie`,
`CanonicalHeaderKey`, `NewRequest`/`NewRequestWithContext`, preserved
`Method*`/`Status*` constants, `Request.Clone(ctx)`/`WithContext(ctx)` with
standard nil-context panics, `TLS`/`Cancel`/`Response` fields,
`RoundTripper`/`CookieJar` interfaces (concrete interpreted implementations,
`http.Transport`/`http.DefaultTransport`, and `net/http/cookiejar` jars can be
assigned safely; Transport network methods such as `RoundTrip` remain rejected
with `read-only inspection`, while cookiejar `Cookies`/`SetCookies` are
in-memory); and in-memory
`ParseForm`/`FormValue`/`PostFormValue`, which parses multipart value parts
without creating temporary files). Pure stdlib constants (including Yaegi
pointer-wrapped string constants such as `http.Method*`/`Status*`) are
preserved, and pure data/parsing/formatting functions from safe packages
(`html`, `mime` except `AddExtensionType`, `mime/quotedprintable`, `net/mail`,
`net/netip`, `net/textproto` except `Dial`/`NewConn`, `regexp/syntax`,
`text/scanner` (Scanner wrapped so default errors never reach host stderr while
custom `Error` callbacks still work), `text/tabwriter`,
`go/ast`/`build/constraint`/`constant`/`format`/`parser`/`scanner`/`token`/
`version`, and pure HTTP helpers such as `StatusText`/`ParseTime`/
`ParseHTTPVersion`/`DetectContentType`/`ReadRequest`/`ReadResponse`/
`ProxyURL`/`ProxyFromEnvironment`) remain available; `go/ast.Print` and
`go/format.Node` are rejected as `read-only inspection`, `go/parser`
`ParseFile`/`ParseExprFrom`/`ParseDir` reject the `Trace` mode, and `go/printer`
is excluded because its internal error paths write host stderr/stdout.
Writer-consuming functions only receive the constrained writer surface. All other exposed `api`, `toolchain` and stdlib types were audited:
declaration/data methods stay in-memory or read-only, while host
execution/write methods are gated or wrapped. In ordinary trusted
builds `log.Logger.Fatal*` still fails with the generic script-disallowed error
rather than the read-only wording. A read-only violation inside a background
goroutine terminates the process with a Go panic stack trace (non-zero and
containing `read-only inspection`) rather than a clean diagnostic.

Query-time repository trust checks are read-only: an already trusted repository
is accepted, but an untrusted remote script fails with the `vmake repo trust`
instructions even when `--yes` is passed; queries do not create or modify
`trust.json` or its lock file. Trust a repository explicitly in a separate
`vmake repo trust` command.

This is an interpreter capability limit, not an OS sandbox. It does not
restrict absolute or project-external reads, direct process-level operations
outside the defined API, or native code, and there is no query-time opt-in to
execute side effects. Run queries only on trusted projects. Put build-time file
writes, code generation and commands in `SetBuildFunc`, deferred generators,
`OnInstall` or `OnClean` so real builds perform them; do not write files or run
commands directly from `OnBuild`.

The declaration step also reports needed packages whose source tree is not on disk
yet, without fetching or materializing them, and the install plan declared by
`OnBuild` (extra `AddInstalls` entries and predicted prefix-relative target
paths) without reading or creating `install/`. The model is a declaration-time
view, not a build plan: the target `files` field keeps the declared patterns,
and `cFlags`/`cxxFlags`/`ldFlags` keep the declared flag strings without merged
globals or action signatures (see [`targets` entries](#targets-entries)).
Project-wide flags declared by needed packages are reported once in the
top-level `globalCFlags`/`globalCxxFlags`/`globalLdFlags`/`globalLinks` arrays,
with auto-exported global-option macros in `globalDefines` (see
[Global flags](#global-flags)).

The model also reports whether `build/compile_commands.json` and the last
`build/vmake-build.json` and `build/vmake-test.json` currently exist, along with
each needed package's active build-key directory when known. Inspect still does not verify
that actions or outputs are fresh, does not read action records, and does not
predict which targets are up to date. It never writes the compile database or
either report.

```
vmake inspect [-c <profile>] [--no-targets] [--toolchain-readiness] [--set [@unit:][package:]option=value ...] [-C <dir>]
vmake inspect --batch <requests.jsonl|-> [--toolchain-readiness] [-C <dir>]
```

`-C`/`--project` is the global project-root override: it resolves against the
process cwd, must be an existing directory with `.vmake/`, `build.go`, or an
immediate child containing `build.go`, and is used as the project root without
changing the process cwd. An invalid selection is a usage error (exit 2).

`--set` may be repeated. Each override applies to this run only: the in-memory
configuration is evaluated as if the project had those values, but nothing is
persisted. The effective overrides are echoed in `data.overrides`, using the
option's natural JSON type.

`[package]` may be a full package name or a trailing path segment that is
unique among resolved packages (for example `kernel/debug` for
`vendor/sdk/kernel`). The same rule applies to `vmake config --set` and every
other command that accepts `--set`; an ambiguous segment is rejected as an
unknown package.

## Toolchain overrides

`inspect` deliberately has no `--toolchain` flag and rejects it. Express
toolchain overrides with `-s`/`--set` in both builds and inspection:

```sh
vmake build -i -s toolchain=<name>
vmake inspect --no-targets --toolchain-readiness -s toolchain=<name>
vmake build -i -s @unit:toolchain=<name>
vmake inspect --no-targets --toolchain-readiness -s @unit:toolchain=<name>
vmake build -i --toolchain=<name> -s //pkg:toolchain=<name>
vmake inspect --no-targets --toolchain-readiness -s toolchain=<name> -s //pkg:toolchain=<name>
```

The effective precedence is **package override > `--toolchain` > `-s` global >
config**:

- Package override: `entries.<pkg>.options.toolchain`, `-s
  [@unit:]//<pkg>:toolchain=<name>`, or `-s [@unit:]<pkg>:toolchain=<name>`.
  This beats `--toolchain` and every global selection below.
- `--toolchain <name>` on `build`/`test`/`rebuild`/`doctor`/`check-symbols`
  (not available on `inspect`/`query`). It beats a global `-s toolchain=` value.
- `-s [@unit:]toolchain=<name>` / `--set [@unit:]toolchain=<name>`. Repeating
  the same global key uses the last value.
- Project `toolchain` option in the active configuration
  (`configs/*.json`, `vmake config --set toolchain=<name>`), then chip-profile
  `PreferredToolchain`, then built-in `host`.

When migrating a build that used `--toolchain=<name>` to `inspect`, translate it
to one global `-s toolchain=<name>` (or `-s @unit:toolchain=<name>` per unit)
and keep package overrides as `-s [@unit:]//<pkg>:toolchain=<name>`. Do not also
pass a conflicting `-s @unit:toolchain=` or `-s toolchain=`: in the build the
`--toolchain` flag outranks the global `-s` value, while `inspect` has no
`--toolchain` flag and the last `-s` value wins.

Values are coerced with the option's declared type during the single resolution
pass once `OnConfig` declarations are collected, matching `vmake config --set`:

- `OptionBool`: `true`/`false`, `on`/`off`, and `1`/`0` (case-insensitive).
- `OptionInt`: numeric text whose value is integral; `42`, `42.0`, and `1e3`
  are accepted, `quick` and `1.5` are rejected.
- `OptionString`: the raw text, so `42`, `true`, and `on` stay strings.
- `OptionChoice`: the raw text, validated against the declared choice set.

Invalid overrides:

- unknown package or unknown option,
- a package-prefixed global option,
- a value whose type does not match the declared option type,
- an `OptionChoice` value outside the declared choice set,

produce a `VMAKE_E_OPTION` diagnostic and exit status 1.

## `--no-targets`

`--no-targets` skips `OnBuild` target declaration for every package. Combined with `--unit`, it reports only the named units: discovering upstream artifact edges requires target declaration. Unknown option keys in the selected units or their active upstream dependencies fail inspection rather than producing target-declaration warnings. Probing a missing optional output does not add its producer to the selection.
`data.packages[].targets` is omitted, and no `VMAKE_W_TARGET_DECLARE`
diagnostics are produced. `vmake check-symbols` shares the declaration step but
treats a declaration failure as fatal. Package metadata, options, dependency edges,
source presence and report presence remain available.

This mode reads trusted local definitions, matching checkouts and explicit source
links. It does not fetch, consult the shared cache, change `.gitignore`, update
trust records or create locks. It takes shared locks only where lock files already
exist. Missing definitions or required checkouts produce `VMAKE_E_SOURCE_REQUIRED`;
prepare those dependencies separately. A missing tree needed only for compilation
still yields `VMAKE_W_SOURCE_MISSING` and a successful model.

Only static toolchain definitions from trusted extensions are loaded. Compiler
probes and plugin execution are skipped; toolchains and global flags registered
dynamically by a plugin's `Main` are unavailable. `buildDir` and `buildKey` are
omitted unless a package declares `SetCompilerIndependent(true)` and all layout
inputs are known. A skipped enabled plugin can contribute global flags, so its
presence makes these fields unavailable even for compiler-independent packages.

Configuration callbacks still run with the same restricted read-only interpreter
used by every query command. The mode skips `OnBuild`, extension plugin
execution, source materialization and compiler probes; it still rejects writes,
process execution, network access, working-directory changes and process exits.
It is a capability limit, not an OS sandbox; inspect only trusted projects.

## `--batch <requests.jsonl|->`

`--batch` evaluates multiple inspect requests serially in one process from a
JSONL file or stdin (`-`). The token immediately after `--batch` is the file
path or `-`: use `vmake inspect --batch - --toolchain-readiness < requests.jsonl`
or `vmake inspect --batch requests.jsonl --toolchain-readiness`. Writing
`--batch --toolchain-readiness` makes `--toolchain-readiness` the batch file
path and fails with exit `2`. Each input line must be a single JSON object with
fields:

- `id` (required, non-empty string, unique within the batch)
- `config` (optional profile name/path; omitted uses the active default config)
- `set` (optional array of `[@unit:][pkg:]option=value` strings)
- `units` (optional array of unit names; omitted evaluates all units)
- `noTargets` (optional bool, default `false`)
- `toolchainReadiness` (optional bool, default `false`; strict boolean type)

Unknown fields, bad types (including `null`), invalid JSON, missing/empty or
duplicate `id`, or combining `--batch` with `-c`/`--config`, `-s`/`--set`,
`--unit`, or `--no-targets` are batch-level protocol/CLI errors and exit `2`
with an error on stderr. `--toolchain-readiness` may be combined with `--batch`
and enables readiness for every request; otherwise only requests with
`"toolchainReadiness": true` include it. Responses include `data.toolchainReadiness`
only when the CLI flag or request field is true, and each request is evaluated
independently with the same read-only, per-request error isolation as batch
without readiness.

Each request is evaluated through the same core inspect pipeline as single
`vmake inspect`, with a fresh Yaegi interpreter and clean config/target state
per request (no result caching and no shared mutable script state across
requests). Each result is written to stdout as one compact JSON line in strict
input order and flushed immediately, reusing the inspect envelope with
`"batch": true` and `"id"`. With toolchain readiness, the existence of each
static manifest's exact host/version installation directory is re-statted
read-only per request, so later requests in the same batch observe directories
created or removed between requests exactly as a fresh single `inspect` would;
toolchain definition, trust and manifest contents remain the process-start
snapshot (restart the process after editing them).

Batch mode is strictly read-only and offline: it never creates or modifies
`.vmake/`, `.gitignore`, lock files, or `trust.json`, never fetches over the
network, and never materializes missing native remote trees (returning
`VMAKE_E_SOURCE_REQUIRED` instead). It never executes extension plugin code
(`Main` or hooks) and only loads trusted static extension definitions (such as
`toolchain.json` files); toolchains and global flags registered dynamically by
a plugin are unsupported. Consequently `buildDir` and `buildKey` in batch
results are computed from static definitions only. When a plugin relies on
dynamic registration, batch results can differ from single `inspect`; declare
the needed toolchain definitions statically for batch use or run single
`inspect`. This is a documented boundary: batch adds no batch-only warnings and
keeps the same diagnostics as single `inspect` when static definitions suffice.
Buildscript stdout/stderr and per-request panics are isolated so stdout stays
pure JSONL; a per-request model/config error or panic emits a
`"status": "error"` line for that request and continues processing subsequent
requests.

Batch exit codes: `0` when every request returns `"status": "ok"`, `1` when one
or more requests return `"status": "error"`, and `2` on CLI, JSON, protocol, or
duplicate-`id` errors.

## `--toolchain-readiness`

`--toolchain-readiness` is an opt-in, additive, static and read-only readiness
report at `data.toolchainReadiness` on successful inspect responses. It never
builds, downloads, installs, fetches, invokes compilers/tools (no `--version`
probes and no `OnMissing` installation handlers), executes plugin code, or
writes state/lock files. It may be combined with `-c`/`--config`, `-s`/`--set`,
`--unit`, `--no-targets`, `-C` and `--batch`. Without the flag or batch request
field, inspect output, behavior and performance are unchanged: the field is
absent and no readiness work or extra tool probes occur.

Readiness is always computed statically from toolchain definitions and
`LookPath`/executable-bit checks. When `--toolchain-readiness` is active
(including target mode without `--no-targets`), inspect uses strict
read-only/offline static loading: it does not execute plugin code, run compiler
or tool probes (no `--version`), install/download toolchains, fetch sources, or
write `.vmake`/`.gitignore`/lock/trust state. Read-only `OnBuild` target
declaration still renders target data that can be determined statically; fields
readiness cannot decide statically are reported as `indeterminate` with a
reason (for example a host package whose compiler demand depends on a target
declaration that failed or is skipped by `--no-targets`, or a dynamic/plugin
toolchain unavailable in static mode). Toolchain registration/load errors such
as platform mismatch remain error envelopes as before; readiness adds no fatal
errors for missing executables or incomplete required tool fields (a required
field missing on a bound definition is reported as `missing` with its reason in
the readiness model).

`data.toolchainReadiness` shape (`schemaVersion` of the inspect envelope stays
`1`):

```json
{
  "schemaVersion": 1,
  "mode": "static",
  "config": "configs/default.json",
  "preSelection": {
    "status": "available",
    "checks": [{
      "unit": "default",
      "selected": true,
      "toolchain": {
        "name": "host",
        "source": {"kind": "builtin"},
        "targetOs": "linux",
        "targetTriple": ""
      },
      "demand": {"kind": "executables", "requiredTools": ["CC", "CXX", "AR", "LD"]},
      "status": "available",
      "tools": [
        {"name": "CC", "program": "gcc", "state": "available", "source": "PATH", "programPath": "/usr/bin/gcc", "reason": ""},
        {"name": "CXX", "program": "g++", "state": "available", "source": "PATH", "programPath": "/usr/bin/g++", "reason": ""},
        {"name": "AR", "program": "ar", "state": "available", "source": "PATH", "programPath": "/usr/bin/ar", "reason": ""},
        {"name": "LD", "program": "ld", "state": "available", "source": "PATH", "programPath": "/usr/bin/ld", "reason": ""}
      ]
    }]
  },
  "units": [{
    "name": "default",
    "toolchain": {
      "name": "host",
      "source": {"kind": "builtin"},
      "targetOs": "linux",
      "targetTriple": ""
    },
    "demand": {"kind": "executables", "requiredTools": ["CC", "CXX", "AR", "LD"]},
    "status": "indeterminate",
    "reason": "toolchain arm-gcc requires installation for linux/amd64 before build; static readiness does not run installation",
    "packages": [{
      "name": "//app",
      "needed": true,
      "toolchain": {
        "name": "arm-gcc",
        "source": {"kind": "extension", "repo": "acme-ext", "path": "arm-gcc/toolchain.json"},
        "targetOs": "none",
        "targetTriple": "arm-none-eabi",
        "installation": {
          "state": "required",
          "method": "http",
          "reason": "host installation directory is absent; build would install before resolving tools"
        }
      },
      "demand": {"kind": "executables", "requiredTools": ["CC", "CXX", "AR", "LD"]},
      "status": "indeterminate",
      "reason": "toolchain arm-gcc requires installation for linux/amd64 before build; static readiness does not run installation",
      "tools": [
        {"name": "CC", "program": "arm-none-eabi-gcc", "state": "indeterminate", "source": "install", "programPath": "", "reason": "installation required"},
        {"name": "CXX", "program": "arm-none-eabi-g++", "state": "indeterminate", "source": "install", "programPath": "", "reason": "installation required"},
        {"name": "AR", "program": "arm-none-eabi-ar", "state": "indeterminate", "source": "install", "programPath": "", "reason": "installation required"},
        {"name": "LD", "program": "arm-none-eabi-ld", "state": "indeterminate", "source": "install", "programPath": "", "reason": "installation required"}
      ]
    }]
  }]
}
```

- `preSelection` covers every evaluated unit before active-unit selection,
  including units excluded by `--unit` (`selected: false`). Each check has
  `unit`, `selected`, `toolchain`, `demand`, `status`, optional `reason` and
  `tools`. Check demand comes from the same default-toolchain binding and
  target-graph demand calculation as the build (package demand plus target-kind
  upgrade, unit aggregate and graph limit): binding executables yields
  `executables` with `requiredTools` and static tool checks; definition-only
  binding (including compiler-independent roots) yields `definition` and does
  not report unbound tools. A host package with non-void targets upgrades
  `HostCompilerOptional` to `CompilerTools`, so the default binding is checked
  as executables; host bindings whose declared targets are all void stay
  definition-only. When a needed host package's target kinds are unavailable
  (`--no-targets`, failed declaration, or an otherwise unavailable declaration),
  the check reports `indeterminate` with a stable reason instead of guessing.
  Preflight renders the same validation gates as the build statically:
  pre-bound `CompilerTools` validates required fields and configured/required
  executables (`ValidateToolchain`), `NoCompilerTools`/compiler-independent
  validates required definition fields (`ValidateToolchainDefinition`), and
  `HostCompilerOptional` only requires the toolchain to be loadable (so a host
  package with only void targets does not report a missing required field such
  as `ld`). A default binding upgraded from `HostCompilerOptional` to
  `CompilerTools` by the target graph is checked with build `ResolveTools`' tool
  set: `CC`, `CXX`, `AR` plus configured `OBJCOPY`/`SIZE`/`OBJDUMP`/`NM`/`STRIP`
  tools; `LD`, `RANLIB` and `MAKE` are not resolved by `ResolveTools`, so an
  unconfigured `ld` does not block and a configured missing optional tool such
  as `OBJCOPY` is reported `missing` with the tool and toolchain named.
  Ordinary non-host `CompilerTools` and non-void host packages validate through
  the bound toolchain gate, so missing required `ld` or configured tools stay
  `missing`. `preSelection` aggregates `missing` > `indeterminate` >
  `available`, and `reason` attributes the first failing unit as `unit
  "<name>": <reason>`. Unselected units are not target-declared, option-key
  validated, or otherwise executed while computing `preSelection`. Selected-unit
  checks are folded into that unit's `status` using the same priority (a missing
  default-binding tool makes the unit `missing` even when all packages resolve
  through overrides). `units[].demand` remains the needed-package demand
  aggregate; default-toolchain binding demand is authoritative in
  `preSelection.checks[]`.
- Units follow inspect unit order (single-unit configs report `default`), and
  each unit's `packages` mirror the inspected packages sorted by name with
  `needed` set from the filtered needed set. Unit and package toolchains are
  resolved under the effective config, unit, chip and option overrides; they
  include `targetOs`/`targetTriple` from the effective platform. `source.kind`
  is `builtin` for the host toolchain, `extension` with `repo` and repo-relative
  slash `path` for trusted static extension `toolchain.json` definitions,
  `plugin` for toolchains registered by plugin/API code (not a static repo),
  and `unknown` only when identity cannot be determined statically.
- `toolchain.installation` is additive and omitted when no installation
  declaration or handler exists. `state` is `installed` when the exact host
  version installation directory exists (tools are still checked statically
  only under `InstallPath/bin`, so an empty directory reports missing tools),
  `required` when the static host manifest declares an installation and that
  exact directory is absent, or `indeterminate` when an installation handler is
  registered without static metadata (dynamic/plugin). For static manifest
  toolchains the exact directory is re-statted read-only on each readiness
  request, and installation state and tool path checks share the refreshed
  path: a `--batch` request sees directories
  created or removed between requests just like a fresh single `inspect`,
  while toolchain definitions, trust records and manifest contents remain the
  process-start snapshot and require a restart after edits. The global
  toolchain registry is never mutated. `method` is `lfs` or `http` only when
  statically known; URLs, credentials and archive contents are never reported
  or read. With `required` and executable demand, the primary `status` is
  `indeterminate` with a reason stating that build would install and static
  readiness does not, and each demanded tool is `state: "indeterminate"`,
  `source: "install"`, empty `programPath`, `reason: "installation required"`
  (PATH tools are never reported available). With `required` and
  definition-only demand, the primary `status` stays `available` while
  `installation.state` remains `required`. `indeterminate` installation state
  is treated the same way for executable demand: status `indeterminate` with
  tools `state: "indeterminate"`, `source: "install"`, empty `programPath` and
  `reason: "installation state indeterminate"`. Static readiness never calls
  `OnMissing`/installers, reads or hashes archives, downloads, creates
  directories/locks, or executes tools; an exact directory left absent by a
  failed build is still `required`.
- `demand.kind` is `definition` when only the toolchain definition is needed
  (unneeded packages, compiler-independent packages, or host packages whose
  declared targets are all void/none), `executables` when real compiler/linker/
  archiver tools are required, or `indeterminate` when static inspection cannot
  decide (reason required). For `executables`, `requiredTools` and `tools[]`
  list the entries checked by that binding gate in `toolchain.Tools.Entries()`
  order. `ValidateToolchain`-gated demand (pre-bound `CompilerTools`, ordinary
  non-host packages, non-void host packages, and `ifCompilerRequired` checks)
  lists required `CC`, `CXX`, `AR`, `LD` plus explicitly configured optional
  entries (`STRIP`, `RANLIB`, `OBJCOPY`, `SIZE`, `OBJDUMP`, `NM`, `MAKE`).
  `ResolveTools`-gated default-binding demand (host target-graph upgrade)
  lists `CC`, `CXX`, `AR` plus configured `STRIP`, `OBJCOPY`, `SIZE`,
  `OBJDUMP` and `NM`; `LD`, `RANLIB` and `MAKE` are omitted. Unconfigured
  optional entries are omitted in both cases. `tools[]` entries carry
  `program`, static `state` (`available`/`missing`/`indeterminate`), lookup
  `source` (`install`, `absolute`, or `PATH`), resolved `programPath`, and
  `reason`. Definition demand emits an empty `tools` array and no
  `requiredTools`.
- `ifCompilerRequired` is additive on `ReadinessPackage` and appears only for
  host packages (`HostCompilerOptional`) whose primary `demand.kind` is
  `indeterminate` because target declaration is unavailable (`--no-targets` or
  declaration failure). It reports `demand` (`executables` with `requiredTools`
  for the package's effective toolchain), `status`, optional `reason`, and
  `tools[]` as a conditional static check of what would be needed if a
  declared target required a compiler. It leaves the package's primary
  `demand`/`status`/`tools` unchanged, does not participate in package, unit or
  `preSelection` status aggregation, and is advisory only—not a build gate or
  permission to run tools, plugins, or installers. It is omitted when target
  demand is known (void targets or compile targets).
- `status` is `available` when the definition is valid and every demanded
  executable resolves statically (or the demand is definition-only/loadable-only
  for a host package without compiler targets), `missing` when a required
  definition/executable is absent or invalid (non-empty `reason` required), or
  `indeterminate` when static mode cannot decide (non-empty `reason` required;
  uncertainty is never downgraded to `missing`). Unit status
  aggregates needed packages plus the selected unit's `preSelection` check:
  `missing` if any needed package or the selected check is missing, else
  `indeterminate` if any needed package, unit demand, or the selected check is
  indeterminate, else `available`. Unit demand aggregates needed package
  demands: `executables` if any needed package needs executables, else
  `indeterminate` if any needed package is indeterminate, else `definition`;
  unit `requiredTools` comes from the unit toolchain's demanded entries.
  Non-needed packages report `needed: false`, definition demand and resolved
  toolchain/source, and do not affect the unit aggregate.

## Visibility diagnostics

When the workspace root `vmake.json` defines a `visibility` section:

- Invalid `visibility` configuration fails closed with
  `VMAKE_E_VISIBILITY_CONFIG` (`status: "error"`, exit `1`).
- Valid `visibility` rules are evaluated per active unit on the post-`FilterDeps`
  graph (package-level edges only when `--no-targets` is set; package-level plus
  normalized target-level and cross-unit target output edges otherwise).
- Visibility violations are attached to `diagnostics` as error entries
  (`severity: "error"`, `code: "VMAKE_E_VISIBILITY"`, with `unit`, `from`, `to`,
  `rule`, `package`, and `message`), sorted deterministically by
  `(unit, from, to, rule)`. Both single and batch `inspect` preserve complete
  `data`, keep `"status": "ok"`, and exit `0` unless another inspection failure
  occurred. Blocking commands (`build`, `rebuild`, `test`, `check-symbols`,
  `deps check`, `config check`) fail non-zero before compile/install.

## Output isolation

Buildscript `fmt.Println`/`os.Stdout` writes cannot corrupt the JSON document.
For the whole resolution and target-declaration phase (`Require`, `Configure`,
inspection, and `OnBuild` declaration), `inspect` points `os.Stdout` at the null
device and restores the real stdout before writing the envelope or warnings. The
same restoration applies to error paths, so a failing run still emits exactly
one JSON document followed by the one-line `Error:` on stderr. Buildscript
stdout is discarded, not forwarded. Stderr is temporarily suppressed while
`Require`/`Configure` run (so interpreter panic traces cannot corrupt the human
error line) and is then restored for the documented `Warning:`/`Error:` lines;
it is not a general buildscript log for `inspect`.

## Envelope

Success:

```json
{
  "schemaVersion": 1,
  "command": "inspect",
  "status": "ok",
  "data": { "...": "..." },
  "diagnostics": []
}
```

Failure (no `data`; one human-readable line is written to stderr):

```json
{
  "schemaVersion": 1,
  "command": "inspect",
  "status": "error",
  "diagnostics": [
    {
      "severity": "error",
      "code": "VMAKE_E_INSPECT",
      "message": "load project: yaegi eval project: ..."
    }
  ]
}
```

`diagnostics` is always an array, never `null`. Exit status is 0 for a model
that could be produced (including models carrying warnings), 1 for inspection
failures, and 2 when `--unit` is used on a single-unit configuration.

A package whose `OnBuild` callback fails while targets are being declared does
not abort the model, except for a `read-only inspection` violation (for example
a denied host or file write), which fails the command with `VMAKE_E_INSPECT`.
For other declaration failures that package's targets are omitted, the command
exits 0, and one warning is appended:

```json
{
  "severity": "warning",
  "code": "VMAKE_W_TARGET_DECLARE",
  "message": "cannot declare targets for <package>: <error>",
  "fix": "Fix the package OnBuild callback, then rerun vmake inspect."
}
```

Target declaration is skipped when a needed package's source tree is missing
(see `VMAKE_W_SOURCE_MISSING` below): the package's targets are omitted and no
`VMAKE_W_TARGET_DECLARE` warning is produced, because an `OnBuild` failure in
that state reflects the absent tree, not a broken callback. Only the
source-missing warning is reported for such a package. `OnBuild` runs for real
during inspection, so it must stay pure: declare targets and deferred actions
instead of writing files or running commands.

A needed package whose expected source tree is missing or empty gets one
warning. Inspect checks the tree without running git, touching the network,
creating `src` links, or writing `.vmake_deps`; a missing tree never
fails the model. Expected paths:

- Local `SetGit` packages use `<root>/.vmake_deps/src/local/<key>/src`. The package IDs `//` and `//root` have different keys.
- Native packages with `SetGit`, including the module root, use a [separate checkout](VMAKE_HOME.md#项目本地目录vmake_deps) from the container. Other native packages use their directory in the container tree.
- Registry packages use `<root>/.vmake_deps/src/<repo>/<pkg>/src`.
- Linked sources use the linked tree. Plain local packages use their package directory.

```json
{
  "severity": "warning",
  "code": "VMAKE_W_SOURCE_MISSING",
  "message": "package hostap source is not materialized; the next build will fetch https://git.w1.fi/hostap.git (version 2.12)",
  "package": "hostap"
}
```

The message includes the resolved URL and version when available. Warnings keep
`status: "ok"` and exit 0, and each diagnostic produces one `Warning:` line on
stderr.

## `data` fields

| Field | Type | Meaning |
|-------|------|---------|
| `root` | string | Absolute project root (the directory containing `.vmake/`) |
| `configFile` | string | Active configuration file path relative to `root` (for example `configs/default.json`) |
| `configSha256` | string | SHA-256 of the active configuration file; the hash of empty content when absent |
| `optimization` | string | Resolved optimization axis: `0`, `1`, `2`, `3` or `s` |
| `debugInfo` | bool | Whether `-g` is emitted |
| `assertions` | bool | Whether `assert()` stays enabled (no `-DNDEBUG`) |
| `toolchain` | string | Effective project toolchain name |
| `toolchainInfo` | object | `{name, targetOs?, targetTriple?, installPath?, cc?, cxx?, ar?, ld?}`; optional fields are omitted when empty |
| `global` | object | Effective global option values, including the mode axes and `toolchain` |
| `globalOptionDefs` | object? | Declared global options keyed by option name, each `{type, default?, min?, max?, showIf?, description?, values?, group?, advanced?}`; omitted when none. Effective values are in `global` |
| `globalCFlags`, `globalCxxFlags`, `globalLdFlags`, `globalLinks` | array? | Global `AddGlobal*` declarations from needed packages in package resolution then declaration order; duplicates preserved (see [Global flags](#global-flags)) |
| `globalDefines` | array? | Auto-exported global-option macros as `NAME=value`, sorted, without the `-D` prefix (see [Global flags](#global-flags)) |
| `overrides` | object | Coerced `--set` values keyed `[@unit:][package:]option`; omitted when no override was given |
| `roots` | array | `root`/`roots` from the active configuration when set, else `vmake.json` `roots` (or `dev_roots` when building locally without `roots`, or `["//"]` when root `build.go` exists), otherwise needed local packages that no needed package depends on, sorted |
| `containers` | array? | Resolved module containers (`{id, kind, repo?, version?, commit?, url?, dir?, linked?, linkPath?, scriptModule?, usages?}`), sorted by ID; `usages` is a sorted subset of `["packages", "scripts"]` (omitted when empty) |
| `packages` | array | One entry per resolved package, sorted by name (each entry carries `container` identifying its owning container); omitted for multi-unit configs, where each unit carries its own `packages` |
| `units` | array? | Multi-unit configs only: topologically ordered per-unit `{name, install, roots, dependsOn, optimization, debugInfo, assertions, toolchain, toolchainInfo?, global, packages, graph}` entries for the active unit closure (rooted at `install: true` units plus transitively referenced `install: false` sub-units via `OnConfig` `RequireUnit`/`RequireUnitIf`, `OnConfigureDeps` `RequireUnit`, or cross-unit `UseTargetOutput`; `--no-targets` uses the `RequireUnit`/`RequireUnitIf` closure when declared and falls back to all declared units otherwise; `--unit` selects named units). Omitted for single-unit configs |
| `inactiveUnits` | array? | Multi-unit configs only: sorted names of `install: false` units skipped because no active unit referenced them via `RequireUnit`/`RequireUnitIf` or cross-unit `UseTargetOutput`. Omitted for single-unit configs or when empty |
| `graph` | array | Package dependency edges `{from, to}`, sorted by `from` then `to` (merges `AddRequires` and target `AddDeps`/`AddPrivateDeps`/`AddObjectInputs`/`UseRequires` edges; `--no-targets` reports `AddRequires` edges only). Each edge also carries optional `kinds` (`require`, `target`) and `via` (the declaring call sites), the same attribution `vmake deps graph --json` reports |
| `compileDatabase` | string | `<root>/build/compile_commands.json` (the expected path, even before a build) |
| `compileDatabasePresent` | bool | Whether `<root>/build/compile_commands.json` currently exists; presence only, not freshness |
| `buildReport` | string | `<root>/build/vmake-build.json` (see `docs/BUILD_RESULT.md`) |
| `buildReportPresent` | bool | Whether `<root>/build/vmake-build.json` currently exists |
| `testReport` | string | `<root>/build/vmake-test.json` |
| `testReportPresent` | bool | Whether `<root>/build/vmake-test.json` currently exists |
| `installPrefix` | string | `<root>/install` (the default `--prefix`, even before an install) |
| `installManifest` | string | `<root>/install/manifest.json` (the expected default manifest path, even before an install) |

## Global flags

`globalCFlags`, `globalCxxFlags`, `globalLdFlags`, `globalLinks` and
`globalDefines` are additive schemaVersion 1 arrays: they expose the
project-wide settings the build merges in, which target `cFlags`/`cxxFlags`/
`ldFlags` deliberately do not repeat. All five are omitted when empty.

The four flag arrays concatenate every `AddGlobalCFlags`,
`AddGlobalCxxFlags`, `AddGlobalLdFlags` and `AddGlobalLinks` declaration from
the needed packages. Packages appear in resolution order, and within one
package all `OnConfig` declarations come before its `OnApply` declarations.
Values are copied verbatim: not sorted, shell-split, variable-expanded or
de-duplicated, so a flag declared twice appears twice. Packages pruned by
`FilterDeps` contribute nothing, matching the build. The arrays exclude mode-axis
flags, toolchain or extension global flags, builtin default build flags, and
per-target flags. They are declarations merged across packages, not the final
compile or link command line, and they are not action signatures.

`globalDefines` lists the macros auto-exported from global options
(`CONFIG_<NAME>...`, or a `SetMacroName` replacement) as `NAME=value` entries
without the `-D` prefix. Unlike the flag arrays it is sorted and de-duplicated
by macro name, and it is project-wide: every global option declaration
contributes regardless of which package declared it. The build appends each
entry as `-D<entry>` to both the C and C++ project flags after the
package-declared global flags. A `false` boolean emits no define.

`compileDatabasePresent`, `buildReportPresent` and `testReportPresent` are
stat-only checks. A clean tree reports all three `false`; a successful build
normally leaves the database and build report behind; a subsequent `vmake test`
adds the test report without changing the build report. `clean` removes both
reports and the database again. Inspect never creates, updates, or repairs any
of these files.

## `packages` entries

| Field | Type | Meaning |
|-------|------|---------|
| `name` | string | Package name |
| `kind` | string | Package source kind: `local` (in-project), `native` (native repository package), or `registry` (registry repository package); `vmake deps status --json` keeps the 1.x spelling `git` for `local` |
| `repo` | string? | Repository name for remote packages |
| `version` | string? | Selected version (project pin, lockfile, or native selection); linked packages report `0.0.0-local` |
| `commit` | string? | Resolved commit for remote packages; linked packages report the link tree HEAD |
| `url` | string? | Resolved source URL for remote packages |
| `path` | string? | Local packages: source directory relative to `root` (slash-separated) |
| `sourceDir` | string? | Absolute source directory; a linked package reports its local working tree |
| `packageDir` | string? | Absolute package root directory (the directory containing `build.go` for local/native packages, the upstream source directory for registry packages) |
| `srcDir` | string? | Absolute active source tree (`ctx.SourceDir()`), including `SetGit` worktrees and linked trees |
| `sourcePresent` | bool | Whether the expected source tree exists and is non-empty (see `VMAKE_W_SOURCE_MISSING`) |
| `linked` | bool? | Present and true when `vmake pkg link` supplies the package source |
| `linkPath` | string? | Absolute linked source path when `linked` is true |
| `buildDir` | string? | Absolute active build-key directory from the resolved layout; present for needed packages with a layout, even before the directory exists |
| `buildKey` | string? | Resolved layout build key for needed packages with a layout (both local and remote); omitted when the layout cannot be computed |
| `needed` | bool | Whether the package is reachable from the build roots |
| `host` | bool? | Present and true when the package declared `ctx.SetHostPackage(true)` in `OnConfig` |
| `description` | string? | `SetDescription` value |
| `toolchain` | string? | Per-package toolchain, present for needed packages |
| `platform` | object | Per-package resolved target platform `{targetOs, targetTriple}`; both keys are always present and `targetOs` is the host OS when no target OS is configured |
| `options` | object? | Declared options of this package with effective values (global declarations included); omitted when none |
| `derivedFrom` | object? | Map `optionName -> upstreamPackage` (or `"@<unit>:<package>"` for cross-unit `OnConfigureDeps` derivation) for non-explicit options whose effective default was derived by an upstream `OnConfigureDeps`; omitted when none |
| `explicitScope` | object? | Map `optionName -> "unit" \| "shared" \| "cli"` for non-global package options explicitly overridden in the unit/extends config, top-level `shared`, or CLI `-s`; omitted when none |
| `optionDefs` | object? | Declared package options keyed by option name with `{type, default?, min?, max?, showIf?, description?, values?, group?, internal?, advanced?}` (`min`/`max` present when `SetRange` is declared; `showIf` is a `{op, option?, values?, children?}` `Condition` tree when `SetShowIf` is declared); omitted when none |
| `rejectRules` | array? | Declarative intra-package `OnConfig` `RejectIf` constraints, each `{condition, reason}`; omitted when none |
| `unitRequires` | array? | Declarative `OnConfig` `RequireUnit` / `RequireUnitIf` cross-unit dependencies, each `{condition?, units}`; omitted when none |
| `deps` | array | Package dependency names, sorted (includes cross-package target edges unless `--no-targets` is set); always present |
| `targets` | array? | Declared targets; present only for needed packages and omitted when the package declares none, its source tree is missing, or inspect runs with `--no-targets` |

## `targets` entries

Targets are sorted by name. Argument lists such as `files`, `deps`, and the
flag arrays keep the order the buildscript declared.

| Field | Type | Meaning |
|-------|------|---------|
| `name`, `kind` | string | Target name and kind (`binary`, `static`, `shared`, `object`, `void`) |
| `default`, `test` | bool | Default build membership and test-target flag |
| `files`, `excludedFiles`, `includes`, `publicIncludes`, `defines`, `publicDefines` | array? | Declared inputs and compile settings; `files`/`excludedFiles` keep the declared glob patterns |
| `cFlags`, `cxxFlags`, `ldFlags`, `publicCFlags`, `publicCxxFlags`, `publicLdFlags` | array? | Declared target compiler and linker flags and public exported flags, raw strings in declaration order; omitted when empty |
| `links`, `publicLinks` | array? | Declared link libraries (`-l`) and public exported link libraries |
| `linkerScript` | string? | Declared linker script path (`SetLinkerScript`); omitted when empty |
| `keepGlobalSymbols` | string? | Symbols preserved by `AddKeepGlobalSymbols`; omitted when empty |
| `deps` | array? | Declared public target dependencies (`AddDeps` / `UseRequires`, as `pkg:target`, `pkg:*`, or bare same-package name) |
| `privateDeps` | array? | Declared private target dependencies (`AddPrivateDeps` and intra-unit `UseTargetOutput`); omitted when empty |
| `objectInputs` | array? | Declared relocatable object inputs (`AddObjectInputs` on `TargetObject`/`TargetStatic`); omitted when empty |
| `unitDeps` | array? | Cross-unit target output edges (`UseTargetOutput("@<unit>:<pkg>:<target>")`); omitted when empty |
| `inputs`, `outputs` | array? | Declared action inputs (including symbolic `$target_output(...)` references from `UseTargetOutput`) and outputs |
| `namedOutputs` | object? | Declared logical output names mapped to paths (from `AddNamedOutput`, `AddNamedPostLinkOutput`, and auto-registered `"bin"`/`"hex"` from `AddPostLinkBin`/`AddPostLinkHex`); omitted when empty |
| `meta` | object? | Declared typed target metadata (`string`/`bool`/`int`) from `Target.SetMeta`; omitted when empty |
| `actionInputs` | object? | Declared structured action parameters from `AddActionInput`; omitted when empty |
| `postLinkOutputs` | array? | Declared post-link output patterns |
| `output` | string? | Artifact name from `api.TargetFilename(kind, name, target_os)`; empty and omitted for `void` |
| `installDir` | string? | Per-target install subdirectory override |
| `noInstall` | bool? | True when the target opts out of installation (including `void` and host-package targets unless `SetInstall(true)` is called) |
| `installs` | array? | Package-level `AddInstalls` entries `{source, dest}` declared by `OnBuild`; omitted when none |
| `installPath` | string? | Predicted prefix-relative, slash-separated install path (`bin/app`, `lib/libfoo.a`); omitted for `void`, `object`, `noInstall`, and test targets |
| `installPaths` | array? | Predicted prefix-relative install paths for `TargetVoid` targets that opted into installation via `SetInstall(true)`; omitted otherwise |

`installs` is package-level: every target of a package that called
`AddInstalls` in `OnBuild` carries the same entries, because the API does not
associate extra install items with a target. `source` is exactly as declared
(usually relative to the package `SourceDir()`), and `dest` is relative to the
install prefix. `OnInstall` is not executed during inspection, so entries
declared there are absent.

`installPath` uses `target.InstallDir` when set and otherwise the kind's
default directory (`bin` for binaries, `lib` for static and shared libraries).
It is relative to the install prefix; `--prefix` and package
`InstallContext.SetPrefix` are not resolved.

Targets are listed only for needed packages; a package pruned by `FilterDeps`
has no `targets`, even though it remains in `packages` and the graph. A needed
package whose source tree is missing also has no `targets`: inspect does not run
its `OnBuild` declaration, and the only warning is
`VMAKE_W_SOURCE_MISSING`. With `--no-targets`, no package has `targets`, and no
target-declaration warning is produced. Inspect does not build or install, so
`output`, `installDir`, and `installPath` are predictions, not evidence that an
artifact exists.

## Determinism

Output is deterministic for the same project, configuration, overrides, and
source trees: packages and roots are sorted by name, graph edges by `(from, to)`,
target `cFlags`/`cxxFlags`/`ldFlags` keep the buildscript's declaration order,
`globalCFlags`/`globalCxxFlags`/`globalLdFlags`/`globalLinks` keep package and
declaration order (duplicates preserved), `globalDefines` is sorted,
target-declaration diagnostics keep package-name order, and JSON object keys
follow Go's `encoding/json` ordering. Consecutive runs are byte-identical.

## Exit status and stderr

| Situation | stdout | exit | stderr |
|-----------|--------|------|--------|
| Model produced | `status: "ok"` envelope | 0 | empty |
| Model produced with warnings or visibility diagnostics | `status: "ok"` envelope with diagnostics | 0 | one `Warning: ...` or `Error: ...` line per diagnostic |
| `Require`/`Configure`/inspection failure | `status: "error"`, no `data` | 1 | one `Error: ...` line |
| Invalid root `vmake.json` `visibility` schema | `status: "error"`, `code: VMAKE_E_VISIBILITY_CONFIG` | 1 | one `Error: ...` line |
| Required local dependency missing with `--no-targets` | `status: "error"`, `code: VMAKE_E_SOURCE_REQUIRED` | 1 | one `Error: ...` line |
| Invalid `--set` | `status: "error"`, `code: VMAKE_E_OPTION` | 1 | one `Error: ...` line |
| `--unit` on a single-unit configuration | `status: "error"`, `code: VMAKE_E_OPTION` | 2 | one `Error: ...` line |
| `--batch` all requests ok / any request error / protocol or flag error | compact JSONL lines (`batch: true`, `id`) | 0 / 1 / 2 | empty on 0; concise error on 1/2 |

Warnings cover target-declaration failures (`VMAKE_W_TARGET_DECLARE`) and
missing source trees (`VMAKE_W_SOURCE_MISSING`). Buildscript stdout is always discarded, including on
failure; stdout contains one JSON document in every row.

## Side effects

With targets enabled, `inspect` performs dependency resolution
without creating project lock files. The missing-source check only reads directories: it does not run git,
touch the network, create `src` symlinks, or write `.vmake_deps`.
Resolution of native remote packages still follows its normal rules and may
materialize that package's tree, except packages linked through
`.vmake/local.json`: those are read from the linked working tree without
materialization and ignore lock/project pins and version constraints.
`inspect` does not read or create `install/`
and does not resolve the install prefix: `installPrefix` and `installManifest`
are the expected default paths, while `installs` and `installPath` come from
`OnBuild` declarations. Inspect stats `build/compile_commands.json`,
`build/vmake-build.json`, and `build/vmake-test.json` to report their presence.
It never writes, updates, or deletes the compile database, reports, or sources
through vmake's own file operations, and it does not inspect action records or
outputs. `OnBuild` runs for real during target declaration, so a script that
writes files or runs commands there has those effects; keep `OnBuild`
declarative. It does not modify the active configuration. At a project root that already has
a `.git` or `.vmake` marker, inspection with targets enabled keeps the existing
root initialization behavior (adding `.gitignore` entries and creating
`.vmake/`); other query commands and `inspect --no-targets` do not initialize
the root. Query-time trust checks never write the trust store.
