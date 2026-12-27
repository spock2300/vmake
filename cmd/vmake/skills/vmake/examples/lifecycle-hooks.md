# Example: Install Staging & `OnClean` Lifecycle Hook

Controlling staged installation layout in `p.OnBuild` (`AddInstalls`, `SetInstallDir`, `SetInstall`) and cleaning package-local side effects outside `BuildDir()` with `p.OnClean`.

## `build.go`

```go
package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/main.c").
			AddDeps("core", "codegen_tool")

		ctx.Target("core").
			SetKind(api.TargetShared).
			AddFiles("src/core.c").
			AddPublicIncludes("include")

		// Internal helper: built but never installed
		ctx.Target("codegen_tool").
			SetKind(api.TargetBinary).
			SetInstall(false).
			SetLinkable(false).
			AddFiles("tools/codegen.c")

		// Plugin installed into a custom subdirectory
		ctx.Target("myplugin").
			SetKind(api.TargetShared).
			SetInstallDir("lib/plugins").
			AddFiles("src/plugin.c").
			AddDeps("core")

		ctx.AddInstalls("include", "include")
		ctx.AddInstalls("configs/app.conf.example", "etc/app.conf")
	})

	p.OnClean(func(ctx *api.CleanContext) {
		// Remove package-specific files outside VMake's managed BuildDir()
		_ = os.RemoveAll(filepath.Join(ctx.RecipeDir(), "generated_cache"))
	})
}
```

## Commands

```bash
vmake build --install                      # Installs app, core, myplugin + AddInstalls items
vmake build --install --install-type sdk   # Also installs TargetStatic libraries & PublicIncludes headers
vmake build --install --prefix /tmp/stage  # Custom prefix outside project root (gets .vmake-install marker)
vmake clean                                # Runs OnClean + removes active BuildDir & compile_commands.json
vmake clean --all                          # Removes all configs' BuildDirs & .vmake_deps/out/ (keeps install/ & .vmake_deps/src/)
vmake distclean                            # Also removes install/ (--purge-sources removes .vmake_deps/)
```

## Key Points

- **`AddInstalls` & `SetInstallFilter`**: Declared in `OnBuild`; installation runs only with `--install`/`-i` after targets finish, reusing the build's `BuildContext`s without replaying `OnBuild`.
- **Install defaults**: `TargetBinary` → `bin/`, `TargetShared` → `lib/`, `TargetStatic` (and `PublicIncludes` headers) → `--install-type sdk` only; `TargetVoid` and host targets default to not installing (`t.SetInstall(true)` opts a `TargetVoid` in).
- **Layout**: Use `SetInstallDir("lib/plugins")` for a target and `AddInstalls("configs/app.conf.example", "etc/app.conf")` to rename a file. Destinations are prefix-relative `/` paths, with no `..` components, drive letters, UNC paths, backslashes, colons or control characters. Use `"."` for the prefix root. Use real directories and files below the prefix, not symlinks.
- **Custom `--prefix`**: Redirects the unified atomic installation transaction from `<project>/install` to a new, empty, or `.vmake-install`-marked directory outside the project root (refusing destructive targets such as `/`, `$HOME`, the project root/source tree, or VMake storage directories).
- **`OnClean`**: VMake already removes `BuildDir()`, `build/compile_commands.json`, `build/vmake-build.json`, and `build/vmake-test.json`. Use `OnClean` only for side effects outside `BuildDir()`. `CleanContext` also exposes `Run`, `Cmd` (with `.Dir(dir)` / `.Env(env)`), and void `Make`.

## See Also

- `references/advanced-build.md` — Install & Clean semantics
- `references/dirs.md` — `RecipeDir()` vs `SourceDir()`, `BuildDir()`
- `references/build-result.md` — SHA-256 installed artifacts in `build/vmake-build.json`
