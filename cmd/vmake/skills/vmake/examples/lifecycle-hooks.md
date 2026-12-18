# Example: `OnInstall` & `OnClean` Lifecycle Hooks

Controlling staged installation layout with `p.OnInstall` and cleaning package-local side effects outside `BuildDir()` with `p.OnClean`.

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
	})

	p.OnInstall(func(ctx *api.InstallContext) {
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
vmake build --install                      # Installs app, core, myplugin + OnInstall items
vmake build --install --install-type sdk   # Also installs TargetStatic libraries
vmake build --install --prefix /tmp/stage  # Custom prefix outside project root (gets .vmake-install marker)
vmake clean                                # Runs OnClean + removes active BuildDir & compile_commands.json
vmake clean --all                          # Removes all configs' BuildDirs (keeps install/ & .vmake_deps/)
vmake distclean                            # Also removes install/ (--purge-sources removes .vmake_deps/)
```

## Key Points

- **`OnInstall`**: Runs only with `--install`/`-i` after targets finish; declaration-only (`AddInstalls`, `SetPrefix`, `SetInstallFilter`), reusing the build's `BuildContext`s without replaying `OnBuild`.
- **Install defaults**: `TargetBinary` → `bin/`, `TargetShared` → `lib/`, `TargetStatic` → `--install-type sdk` only; `TargetVoid` and host targets default to not installing (`t.SetInstall(true)` opts a `TargetVoid` in).
- **Layout**: Use `SetInstallDir("lib/plugins")` for a target and `AddInstalls("configs/app.conf.example", "etc/app.conf")` to rename a file. Destinations are prefix-relative `/` paths, with no `..` components, drive letters, UNC paths, backslashes, colons or control characters. Use `"."` for the prefix root. Use real directories and files below the prefix, not symlinks.
- **Custom `--prefix`**: Overrides every `ctx.SetPrefix`. Without it, multi-unit installs share `<project>/install`; a different package prefix is an error. Only single-unit installs can redirect a package to a separate absolute prefix. VMake validates that prefix but does not clear it or roll it back with the default installation. Use a new or empty directory outside the project; an existing nonempty external directory needs the `.vmake-install` marker from a prior install.
- **`OnClean`**: VMake already removes `BuildDir()`, `build/compile_commands.json`, `build/vmake-build.json`, and `build/vmake-test.json`. Use `OnClean` only for side effects outside `BuildDir()`. `CleanContext` also exposes `Run`, `RunIn`, `RunEnv`, and `Make`.

## See Also

- `references/advanced-build.md` — Install & Clean semantics
- `references/dirs.md` — `RecipeDir()` vs `SourceDir()`, `BuildDir()`
- `references/build-result.md` — SHA-256 installed artifacts in `build/vmake-build.json`
