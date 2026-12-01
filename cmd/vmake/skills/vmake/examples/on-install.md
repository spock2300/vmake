# OnInstall Lifecycle

Demonstrates registering extra install entries with `OnInstall`. This phase runs during `vmake build --install` (there is no standalone `vmake install` command), after all builds succeed but BEFORE any files are copied into the prefix. `InstallContext` exposes only option reads and install registration; it has no `Run`/`RunIn`/`Exec`/`Make`/`SrcDir`, but the callback is ordinary Go and can capture `p` or use `os/exec`. The registered entries are copied together with the target outputs.

## Prerequisites

- A project that builds successfully; installation runs only after the build phase succeeds.
- Toolchain and remote dependencies available in the current configuration.

## build.go

```go
package main

import (
	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("src/*.c")

		ctx.AddInstalls("config/default.conf", "etc/app/default.conf")
	})

	p.OnInstall(func(ctx *api.InstallContext) {
		ctx.AddInstalls("docs/README.md", "share/doc/app/README.md")
		ctx.AddInstalls("LICENSE", "share/licenses/app/LICENSE")
	})
}
```

## What This Demonstrates

- **`p.OnInstall(func(ctx *api.InstallContext))`** — Install-declaration hook (runs after builds, before any copy)
- **`ctx.AddInstalls(source, dest)`** — Queue a file (or directory) to copy from `source` (package SourceDir-relative) to `dest` (prefix-relative)
- **`ctx.SetInstallFilter(func(path string, isTargetOutput bool) bool)`** — Filter which entries are copied

## Key Points

- `OnInstall` runs during `vmake build --install` (or `vmake rebuild --install`), right after all targets are compiled and linked, BEFORE files are copied — its `AddInstalls` items are copied together with target outputs
- `AddInstalls` in both `OnBuild` (via `BuildContext`) and `OnInstall` (via `InstallContext`) accept the same `(source, dest)` signature; `source` resolves against the package `SourceDir()`, `dest` is relative to the prefix
- Use `OnInstall` for entries that don't belong to any specific target (docs, licenses, config templates)
- `InstallContext` exposes option reads plus install registration only: there is no `Run`/`RunIn`/`Exec`/`Make`/`SrcDir`. If you need shell work, capture `p` and use `p.Run`/`os/exec`, or do it in `OnBuild`/a post-link step
- `ctx.SetPrefix(dir)` sets a per-package install prefix for this package's target outputs and extra entries, applied only when the `--prefix` flag is omitted; per-package prefixes are not validated or cleared. An explicit `--prefix` wins for every package, and that CLI/default prefix is validated and replaced on successful installation; a custom prefix outside the default `<project>/install` tree is also marked with `.vmake-install` (the default `install/` and its descendants are not marked). Prefer an absolute path: a custom `--prefix` must be the default `install/` tree or outside the project root, must not overlap vmake storage, and a non-empty prefix outside the default tree must carry `.vmake-install` or the build refuses before touching it. Without `--prefix`, the default `<project>/install` directory is replaced while a per-package custom prefix is left in place, so files from earlier installs can survive there and are not listed in the build report. `manifest.json` is still written only to the CLI/default prefix
- Filter precedence: the `InstallContext` filter wins; when it is not set, the `BuildContext` filter is used. For target artifacts it receives the built output path and `isTargetOutput=true`. For extra `AddInstalls` items it receives `item.Src` and `false`; for a directory item the same filter is also used as a `CopyFilter` for every walked entry, with the absolute walked path and `info.IsDir()` as the second argument. `item.Src` may be SourceDir-relative, absolute, or a `$builddir` token
- `AddInstalls` entries registered from `OnInstall` are installed regardless of `--install-type`; the type filter only applies to target outputs:

| `--install-type` | Installed target outputs |
|---|---|
| `runtime` (default) | binaries + shared libraries; static libraries are skipped (`use --install-type sdk`) |
| `sdk` | binaries + shared + static libraries + **public includes** (`AddPublicIncludes`) |

- Test targets are never installed; on Windows the `.dll.a` import library is installed next to a shared library

## Running / Verifying

```bash
vmake build --install                    # default prefix: <project>/install
vmake build --install -p /opt/myapp      # explicit prefix
vmake build --install --install-type sdk # also static libs + public headers
```

- After prefix validation, vmake preserves the previous CLI/default installation while it fills the new directory at its normal path (following directory symlinks to their real target). A failed hook, copy, cancellation or manifest write restores the previous installation, and the next install recovers an interrupted writer (`distclean` discards interrupted project install state). Project installs keep transient recovery metadata under `.vmake/_install/` and locks under `.vmake/_locks/install-*.lock`; destinations outside the project keep a hidden `.<base>.vmake-install.lock` and transient `.<base>.vmake-installing/` beside the target directory to serialize independent projects. The final `manifest.json` records the vmake version, toolchain, build axes, generation time, and package versions/refs. Installed artifact paths/sizes/hashes are in `build/vmake-build.json`, not the manifest. Installation reuses the invocation's `BuildContext`s without replaying `OnBuild`. A per-package `SetPrefix` outside the CLI/default prefix is updated in place. Its files and other writes performed by a script outside the managed prefix are outside the rollback scope.
- Expected output: `Installing...`, `INSTALL <file> -> <prefix>/...` lines, then `Install succeeded!`.
- A missing source file is only reported as `SKIP <source> (not found)` and does **not** fail the install. A stat error other than "not found" does fail.

## When to Use OnInstall

- Copying documentation, license files, or READMEs into the install tree
- Installing configuration templates that don't belong to any specific target
- Filtering install entries with `ctx.SetInstallFilter(func(path string, isTargetOutput bool) bool)`

## See Also

- SKILL.md - Install
- SKILL.md - OnInstall Lifecycle
- examples/third-party-wrapper.md — `CMakeInstall` pattern (automatic install)
- examples/firmware.md — Custom install via `api.CopyFile` in `SetBuildFunc`
