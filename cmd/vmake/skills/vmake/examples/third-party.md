# Example: Third-Party Wrappers, Prebuilt Libraries & Consuming Packages

Covers wrapping an upstream CMake/C library with `SetGit` + `TargetVoid` / `SetPrebuilt`, consuming external packages via `vmake.json`, and local development with `vmake pkg link`.

## 1. Wrapping a Local CMake Library (`SetPrebuilt` + SDK Install)

For a **local** package (without `ctx.SetStagingDir`), `act.CMakeInstall()` stages into `BuildDir()/staging`; expose the archive and headers via a `TargetStatic` `SetPrebuilt` so both local consumers and `vmake build -i --install-type sdk` pick them up:

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.SetGit("https://github.com/user/somelib.git").
		AddVersion("1.1.0", "v1.1.0").
		SetDescription("Example third-party CMake library").
		SetLicense("MIT")

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.SetCMakeBuildType("MinSizeRel")

		ctx.Target("somelib_build").
			SetKind(api.TargetVoid).
			SetBuildFunc(func(act *api.ActionContext) error {
				act.CMakeConfigure("-DBUILD_SHARED_LIBS=OFF", "-DBUILD_TESTS=OFF")
				act.CMakeBuild()
				act.CMakeInstall()
				return nil
			})

		// Expose the staged static archive to consumers via SetPrebuilt
		ctx.Target("somelib").
			SetKind(api.TargetStatic).
			AddDeps("somelib_build").
			SetPrebuilt(ctx.StagingPath("lib", "libsomelib.a")).
			AddPublicIncludes(ctx.StagingPath("include")).
			AddPublicLinks("m")
	})
}
```

For a **remote (`registry`/`native`)** wrapper (or a local wrapper calling `ctx.SetStagingDir(...)`), `PkgDirs.StagingDir` is active: use a single `TargetVoid` with `AddProvidedLibs("somelib")` (and `AddPublicLinks("m")`) so `<StagingDir>/include` and `<StagingDir>/lib/libsomelib.a` propagate automatically — do not pass `ctx.StagingPath("include")` to `AddPublicIncludes` on a `TargetStatic` in a remote/`SetStagingDir` package (which would self-copy into `<StagingDir>/include`). Keep `CMakeBuildDir()` (`BuildDir()/cmake`), `StagingDir()`, and `BuildDir()/libsomelib.a` distinct.

## 2. Wrapping a Plain C Source Tree (No CMake)

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.SetGit("https://github.com/codeplea/tinyexpr.git").
		AddVersion("1.0.0", "9907207e5def0fabdb60c443517b0d9e9d521393")

	p.OnBuild(func(ctx *api.BuildContext) {
		// For any SetGit or registry package, upstream sources live at ctx.SourceDir()
		// while relative target paths resolve from RecipeDir().
		ctx.Target("tinyexpr").
			SetKind(api.TargetStatic).
			AddFiles(ctx.SourcePath("tinyexpr.c")).
			AddCFlags("-Wno-error=missing-prototypes", "-Wno-error=array-bounds").
			AddPublicIncludeFiles(ctx.SourceDir(), "tinyexpr.h").
			AddPublicLinks("m")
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
vmake repo add --native myrepo https://example.com/myrepo/{name}.git
vmake repo trust myrepo
vmake deps status
vmake deps update official/zlib
vmake pkg link official/zlib ../zlib-local   # Test local edits without commits/tags
vmake pkg unlink official/zlib               # Restore vmake.lock resolution
```

## Key Points

- **CMake helpers**: `CMakeConfigure`/`CMakeBuild`/`CMakeInstall` manage toolchain paths, build axes, global flags, and jobs automatically, and cache configure in `<CMakeBuildDir>/.vmake_configure.json`.
- **In-source Makefiles**: Call `act.Make("-C", filepath.ToSlash(act.SourceDir()), "all")`.
- **Path prefixes**: `AddFiles`/`AddPublicIncludes`/`AddPublicIncludeFiles` relative paths always resolve from `RecipeDir()` (the directory containing `build.go` across local, native, and registry packages). For any `SetGit` or registry upstream checkout, use `ctx.SourcePath(...)` / `ctx.SourceDir()`; there is no extra `src/` level.
- **Constraints live in `vmake.json`**: `AddRequires` accepts pure package IDs only; version constraints belong in `vmake.json` `modules`/`sources`, and pins in `.vmake/project.json` via `vmake deps pin`.

## See Also

- `references/containers-and-deps.md` — Module containers, `vmake.lock` v2, `pkg link`, and trust
- `references/dirs.md` — `RecipeDir()` vs `SourceDir()`, `StagingDir()`, `CMakeBuildDir()`
- `references/advanced-build.md` — `TargetVoid`, `SetPrebuilt`, and CMake helpers
- `references/gotchas.md` — Source patching and static archive linking
