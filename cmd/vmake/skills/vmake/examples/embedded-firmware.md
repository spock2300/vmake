# Example: Embedded RTOS & KConfig Firmware

Demonstrates two embedded patterns: (1) bare-metal/RTOS firmware with `ChipProfile`, dependency linker scripts, global section flags, post-link HEX/BIN/Size, and `AddBinHeader`; and (2) KBuild/KConfig firmware components (U-Boot/Linux/BusyBox) using `ctx.EnsureConfig` and `ctx.Make`.

## 1. Chip BSP Package (`chip/build.go`)

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{
			Name:               "sim_v1",
			PreferredToolchain: "arm-none-eabi",
			TargetOS:           "none",
			TargetTriple:       "arm-none-eabi",
		})
		ctx.Option("chip_model").
			SetDefault("sim_v1").
			SetValues("sim_v1", "sim_v2").
			SetOnApply(func(ctx *api.ConfigContext, val any) {
				ctx.AddGlobalCFlags("-ffunction-sections", "-fdata-sections")
				ctx.AddGlobalLdFlags("-Wl,--gc-sections")
				ctx.SetProvidedLinkerScript("linker/sim.ld")
			})
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("chip").
			SetKind(api.TargetStatic).
			AddFiles("src/*.c").
			AddPublicIncludes("include")
	})
}
```

## 2. Bare-Metal / RTOS Application (`firmware/build.go`)

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//chip")

	p.OnBuild(func(ctx *api.BuildContext) {
		// Declarative codegen into BuildDir() (deferred to build execution)
		verHdr := ctx.WriteBuildFile("generated/version.h", "#define FW_VER \"1.0.0\"\n")
		_ = verHdr

		ctx.Target("firmware").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c", "src/*.S").
			AddIncludes("include", ctx.BuildPath("generated")).
			AddDeps("//chip:*").
			UseDependencyLinkerScript().
			AddBinHeader("assets/logo.bin").
			AddPostLinkHex().
			AddPostLinkBin().
			AddPostLinkSize()
	})
}
```

## 3. KConfig / KBuild Component (`packages/uboot/build.go`)

```go
package main

import (
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.KConfig("u-boot").
			AddPreset("sandbox_defconfig").
			AddPreset("rk3568_defconfig").
			SetDefaultPreset("sandbox_defconfig").
			SetMenuconfigCmd("make", "menuconfig")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("uboot").
			SetKind(api.TargetVoid).
			SetBuildFunc(func(pkg *api.Package) error {
				srcDir := ctx.SourceDir()
				ctx.EnsureConfig(srcDir)
				if err := ctx.Make("-C", filepath.ToSlash(srcDir)); err != nil {
					return err
				}
				return ctx.Make("-C", filepath.ToSlash(srcDir), "DESTDIR="+filepath.ToSlash(ctx.BuildDir()), "install")
			})
	})
}
```

## Commands

```bash
vmake doctor --toolchain arm-none-eabi
vmake build --toolchain arm-none-eabi
vmake build --tests --toolchain arm-none-eabi   # Cross test binaries compile without running
```

## Key Points

- **`ChipProfile`**: Only chip packages surviving `FilterDeps` participate in toolchain/target selection; declare CPU flags (`-mcpu`, `-mthumb`, `--specs`) in `OnConfig`/`SetOnApply` because toolchain manifests never carry CPU flags.
- **Section GC**: Put `-ffunction-sections`/`-fdata-sections` in global flags so dependency static archives are also compiled with section splitting before `--gc-sections` links them.
- **Linker scripts & post-link**: `UseDependencyLinkerScript()` resolves from own package first, then dependencies (same-depth ambiguity is an error). `AddPostLinkBin`/`AddPostLinkHex` auto-register named outputs `"bin"`/`"hex"` for downstream `UseTargetOutput(...)`.
- **KConfig**: Presets are make target names; call `ctx.EnsureConfig(ctx.SourceDir())` inside `SetBuildFunc` before `ctx.Make(...)` (pass forward-slash absolute paths via `filepath.ToSlash`). `SetConfigPath` must stay inside `SrcDir()` after symlink resolution (escapes/loops are rejected); for built-in `SetRoot` trees, the root `Kconfig` and `source` files must also stay inside the Repo root, and `$(shell,...)` is disabled until `SetAllowShell(true)` and defaults to a 30s `SetShellTimeout(d)` with minimal child env.
- **Unreferenced archive symbols (ISRs/init hooks)**: See `references/gotchas.md` for static archive pull-in behavior.

## See Also

- `references/advanced-build.md` — Cross-compiling, embedded post-link, KConfig, and `UseTargetOutput`
- `references/toolchains.md` — Toolchain resolution and `toolchain.json`
- `references/gotchas.md` — Static library archive pull-in patterns
- `examples/symbol-management.md` — Symbol visibility and auditing
