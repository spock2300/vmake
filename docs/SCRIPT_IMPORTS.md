# Local and Cross-Container Go Imports in Build Scripts

Build scripts can import ordinary pure Go packages from the same module
container or, when explicitly exported and imported, from direct external module
containers. All imported helper packages are interpreted by yaegi; vmake does
not run `go build` and does not create `.so` files.

## Module declaration

vmake reads the script module declaration from, in order:

1. `vmake.json` at the container root;
2. `.vmake/script.json` (same schema);
3. the `module` line of `go.mod` (local same-container imports only).

`vmake.json`:

```json
{
  "modules": {
    "acme/hl-mcu-sdk": ">=1.4.0"
  },
  "script": {
    "module": "my-sensor-fw",
    "root": ".",
    "exports": ["buildlib/common"],
    "imports": ["acme/hl-mcu-sdk"]
  }
}
```

- `module` is the Go module path prefix for this container's script helpers.
- `root` is relative to the file and defaults to `.`. It must stay inside the
  current project or container checkout.
- `exports` (optional) is an exact whitelist of package paths relative to
  `root` that external containers may import (`"."` exports the root package;
  no wildcards or recursive matching; omitted/empty means all helpers are
  private). Non-empty `exports` requires a non-empty `module` and rejects `..`,
  leading/trailing `/`, duplicates, `vendor`, `internal`, and `<x>/<x>` paths.
- `imports` (optional) lists direct external module container IDs (declared in
  the same container's `modules`) whose exported script helpers this container
  may import.

Without a module declaration and without `script.imports`, script helper imports
are disabled and vmake behaves as before.

## Cross-container imports and boundary enforcement

Consumers import exported helpers using the provider's declared `script.module`
path (for example `"hl-mcu-sdk/buildlib/pack"`), keeping one canonical import
path across `go test`, `gopls`, container self-tests, and external consumers.

vmake enforces container boundaries at two layers before and during evaluation:

1. **Static AST check**: Before `i.Eval`, vmake scans `build.go` and every
   transitively imported helper with `go/parser` (`ImportsOnly`), filtering
   `.go` files for the host platform via `go/build` (`//go:build` constraints
   and OS/Arch suffixes; `_test.go`, cgo, and `package main` are rejected).
   - Cross-container edges must target a container listed in the caller
     container's `script.imports`, pass the `repo:<name>` trust gate, and hit
     an exact entry in the target container's `script.exports`.
   - Same-container edges enforce Go's `internal/` visibility rules.
   - Conflicting or prefix-overlapping `script.module` paths are rejected when
     actually imported by an interpreter.
2. **Runtime `moduleFS` whitelist**: Only the packages and files authorized by
   the static check are mounted into the virtual read-only `fs.FS`, blocking
   `vendor/` probes and symlink escapes outside the module root.

External containers listed in `script.imports` are pre-resolved on demand only
when a script has unresolved non-stdlib imports. Every actually imported
external container (including pure-helper containers without any `build.go`) is
tracked in `NeededContainers`, `.vmake/vmake.lock` (schema v2 `containers`),
container-level `vmake pkg link`, `install/manifest.json`, and `vmake inspect --json` (`containers[].scriptModule` and
`containers[].usages`).

## Locating helper assets and canonical package IDs

Because imported helpers execute inside the consumer's `scriptfs` (whose
relative base is the consumer package's `RecipeDir()`), `*api.Package` (and every phase context) provides
two phase-wide helpers (available in `Main` and all later phases,
including declaration):

- `p.ScriptModuleDir(modulePath)` — absolute root directory of a mounted script
  module (to locate schemas, templates, or other static assets inside the
  helper's container).
- `p.ScriptModulePackage(modulePath, relPkg)` — canonical package ID for a
  build package inside that container (`"//<relPkg>"` for the local root
  container or `"<containerID>/<relPkg>"` for an external container), avoiding
  hardcoded consumer repository aliases.

## Action-level invalidation (`ScriptDigest`)

Editing `build.go` or an imported script helper never rotates `BuildDir` and
does not recompile unaffected C/C++ targets. For incremental `TargetVoid`
actions, vmake computes a comment-stripped canonical AST SHA-256
(`ScriptDigest`) over the package's selected Go script files and transitively
imported helpers (stored in `actionRecord` v5). Comment-only edits stay
`up-to-date`, while logic changes trigger a rerun reported by
`vmake build --explain` as `build script or imported helper changed`. Non-Go
assets read by helpers must still be declared via `AddInputs`.

## Usage

A build script can import a package under the declared module path (note that `github.com/spock2300/vmake/pkg/toolchain` is reserved for extension plugins and rejected in both `build.go` and `script.module` helpers):

```go
package main

import (
    "github.com/spock2300/vmake/pkg/api"
    "hl-mcu-sdk/buildlib/layout"
)

func Main(p *api.Package) {
    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.GenerateFile("generated/layout.h", func() ([]byte, error) {
            return layout.RenderHeader(partitionFile, policyFile, templateFile)
        })
    })
}
```

The package is a normal Go package (not `package main`) and should be pure Go:
cgo and `go:embed` are not supported by the interpreted source importer.

## How paths are resolved

vmake gives the interpreter a virtual GOPATH:

```text
<virtual GOPATH>/src/hl-mcu-sdk/...  ->  <module root>/...
```

The mapping is a read-only `fs.FS` implemented by vmake. No symlinks, temporary
GOPATH directories, or source copies are created, so the same path works on
Linux, macOS and Windows.

Local package imports are bound to one `buildscript.Source`:

- a local project uses the project root;
- a remote package uses its own checkout root;
- a remote package can never resolve the consuming project's `vmake.json` or
  source packages.

The search for `vmake.json`/`go.mod` starts at the build script directory and
stops at the owning project/checkout root. This also supports build scripts in
subdirectories and monorepos. For a vmake registry package the stop root is the
repository checkout, so a module declaration at the repository root is visible
while the consuming project's configuration is not.

## Script IO semantics

Imported packages run in the build script's interpreter. vmake's script-relative
`os`/`filepath` wrappers therefore apply to them too: relative file paths resolve
against the directory of the build script that started the interpreter. Pass
absolute paths, or paths relative to that build script, when a helper needs
project files.

## Remote packages

A remote package must include its module declaration (`vmake.json` or `go.mod`)
and any imported helper packages in its checkout. The module path is internal to
that package; consumers do not need to add it to their own configuration.

If a remote package imports a path outside its checkout, the import fails. A
remote package cannot import a helper from the consuming project, and two remote
packages may use the same module path without interfering with each other.
