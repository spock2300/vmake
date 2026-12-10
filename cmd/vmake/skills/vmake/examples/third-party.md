# Example: Third-Party Wrappers, Prebuilt Libraries & Consuming Packages

Covers wrapping an upstream CMake/C library with `SetGit` + `TargetVoid` / `SetPrebuilt`, consuming external packages via `vmake.json`, and local development with `vmake pkg link`.

## 1. Wrapping a CMake Library (Local or Registry Wrapper)

```go
package main

import (
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) {
		p.SetGit("https://github.com/user/somelib.git").
			AddVersion("1.1.0", "v1.1.0").
			SetDescription("Example third-party CMake library").
			SetLicense("MIT")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.SetCMakeBuildType("MinSizeRel")

		ctx.Target("somelib_build").
			SetKind(api.TargetVoid).
			SetBuildFunc(func(p *api.Package) error {
				ctx.CMakeConfigure("-DBUILD_SHARED_LIBS=OFF", "-DBUILD_TESTS=OFF")
				ctx.CMakeBuild()
				ctx.CMakeInstall()
				return nil
			})

		// Expose the installed static archive to consumers via SetPrebuilt
		ctx.Target("somelib").
			SetKind(api.TargetStatic).
			AddDeps("somelib_build").
			SetPrebuilt(filepath.Join(ctx.CMakeInstallDir(), "lib", "libsomelib.a")).
			AddPublicIncludes(filepath.Join(ctx.CMakeInstallDir(), "include")).
			AddPublicLinks("m")
	})
}
```

For a **registry** wrapper that installs directly into `InstallDir()`, `TargetVoid` can also declare `AddProvidedLibs("somelib")` so consumers link against the installed library automatically. Keep `CMakeBuildDir()` (`BuildDir()/cmake`), `CMakeInstallDir()` (remote `InstallDir()` or local `BuildDir()/staging`), and VMake's `SetPrebuilt` publish path (`BuildDir()/libsomelib.a`) distinct.

## 2. Wrapping a Plain C Source Tree (No CMake)

```go
package main

import (
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) {
		p.SetGit("https://github.com/codeplea/tinyexpr.git").
			AddVersion("1.0.0", "9907207e5def0fabdb60c443517b0d9e9d521393")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		// A local SetGit checkout is ctx.SourceDir(); target paths resolve from RecipeDir(),
		// so point at the checkout explicitly.
		ctx.Target("tinyexpr").
			SetKind(api.TargetStatic).
			AddFiles(filepath.Join(ctx.SourceDir(), "tinyexpr.c")).
			AddPublicIncludes(ctx.SourceDir(), "@tinyexpr.h")
	})
}
```

## 3. Consuming External Packages (`vmake.json` + `build.go`)

```json
{
  "roots": ["//"],
  "modules": {
    "official": "*",
    "myrepo/sdk": ">=1.2.0"
  },
  "sources": {
    "official/zlib": ">=1.2.11"
  }
}
```

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("official/zlib", "myrepo/sdk/hal")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			UseRequires()
	})
}
```

## Commands

```bash
vmake repo add official https://example.com/official-repo.git
vmake repo trust official
vmake deps status
vmake deps update official/zlib
vmake pkg link official/zlib ../zlib-local   # Test local edits without commits/tags
vmake pkg unlink official/zlib               # Restore vmake.lock resolution
```

## Key Points

- **CMake helpers**: `CMakeConfigure`/`CMakeBuild`/`CMakeInstall` manage toolchain paths, build axes, global flags, and jobs automatically, and cache configure in `<CMakeBuildDir>/.vmake_configure.json`.
- **In-source Makefiles**: Call `ctx.Make("-C", filepath.ToSlash(ctx.SourceDir()), "all")`.
- **Path prefixes**: `AddFiles`/`AddPublicIncludes` relative paths resolve from the package build source root (`RecipeDir()` for local/native packages, `SourceDir()` for registry packages). For a local/native `SetGit` checkout, use absolute `filepath.Join(ctx.SourceDir(), ...)` paths; there is no extra `src/` level.
- **Constraints live in `vmake.json`**: `AddRequires` accepts pure package IDs only; version constraints belong in `vmake.json` `modules`/`sources`, and pins in `.vmake/project.json` via `vmake deps pin`.

## See Also

- `references/containers-and-deps.md` — Module containers, `vmake.lock` v2, `pkg link`, and trust
- `references/dirs.md` — `RecipeDir()` vs `SourceDir()`, `CMakeBuildDir()`, `CMakeInstallDir()`
- `references/advanced-build.md` — `TargetVoid`, `SetPrebuilt`, and CMake helpers
- `references/gotchas.md` — Source patching and static archive linking
