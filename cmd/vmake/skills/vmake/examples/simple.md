# Simple C Project

The most minimal VMake build script - builds a single C binary from source files.

## Prerequisites

- `vmake` is installed. The built-in `host` toolchain uses `gcc`/`g++` on Linux and `cc`/`c++` on macOS; run `vmake doctor` to check it. Do not add compiler paths to `PATH`; select a `toolchain.json` for any other compiler.
- VMake searches upward from the current directory for `vmake.json` or `build.go` (an ancestor carrying `.vmake/` together with `vmake.json` or `build.go` takes priority over nested `build.go` subdirectories; a directory carrying `.vmake/` alone only counts when it is the starting directory). The output commands below assume you are at the project root; from elsewhere use `vmake -C <project> build` and absolute output paths.

## build.go

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("hello").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c")
	})
}
```

## What This Demonstrates

- **`package main`** with `func Main(p *api.Package)` - required entry point
- **`p.OnBuild`** - Build phase hook (Phase 4)
- **`ctx.Target("hello")`** - Create a target named "hello"
- **`SetKind(api.TargetBinary)`** - Target produces an executable
- **`AddFiles("src/*.c")`** - Source files with glob pattern

## Project Structure

```
myproject/
├── build.go
└── src/
    └── main.c
```

Minimal `src/main.c`:

```c
#include <stdio.h>

int main(void) {
    puts("hello from vmake");
    return 0;
}
```

## Running

```bash
vmake doctor               # verify the host C toolchain once
vmake toolchain show host  # show resolved compiler paths
vmake build
./build/*/hello            # <keyDir> is the first 16 hex of the SHA-256 build key
ls build/                  # list variants if the glob is ambiguous
# Windows: .\build\<keyDir>\hello.exe
```

## Key Points

- No `OnConfig` needed if no build options
- No `AddRequires` needed if no third-party dependencies
- Glob patterns (`src/*.c`) match multiple files and resolve against `RecipeDir()` (the directory containing `build.go` across local, native, and registry packages); for any `SetGit` or registry upstream checkout use `ctx.SourcePath(...)` / `ctx.SourceDir()` paths
- A glob that matches nothing is not an error: a binary target fails later at link time with no inputs, while a static target produces an empty archive
- For local packages (including local `SetGit`), root `"//"` writes `<projectRoot>/build/<keyDir>/<target>` and non-root local packages `"//<rel>"` write `<projectRoot>/build/_pkgs/<slug-12hex>/<keyDir>/<target>`; remote registry and native packages build under `.vmake_deps/out/<canonical-key>/<keyDir>/build/`
- The full build key hashes the build format version, toolchain, build axes, options, the global-flags hash (plus a `default-visibility=hidden` marker when active), and any `SetBuildConfigPath` Kconfig hash; local `SetGit` packages add their source commit, remote packages add version/commit/patch hash, and a `pkg link`ed package adds the link path (host packages use the host axes and toolchain-global flags; see [BuildKey](../references/dirs.md#buildkey--layout-locations) for tool identity)

## See Also

- references/api.md - Target setters and TargetKind constants
- references/dirs.md - RecipeDir vs SourceDir, BuildKey naming
- examples/config-and-conditional.md - Adding build options and conditional dependencies