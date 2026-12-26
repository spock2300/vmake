package main

import (
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.SetGit("https://git.busybox.net/busybox")

	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.KConfig("busybox").
			SetDescription("BusyBox applet configuration").
			AddPreset("defconfig").
			SetDefaultPreset("defconfig").
			SetKConfigPatches(map[string]string{
				"CONFIG_TC=y": "# CONFIG_TC is not set",
			})
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("busybox").SetKind(api.TargetVoid).
			AddOutputs("_install").
			SetBuildFunc(func(act *api.ActionContext) error {
				srcDir := act.SourceDir()
				act.EnsureConfig(srcDir)
				slashedSrc := filepath.ToSlash(srcDir)
				const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
				act.Make("-C", slashedSrc, "--eval", ownFlags)
				installDir := filepath.ToSlash(act.BuildPath("_install"))
				act.Make("-C", slashedSrc, "--eval", ownFlags, "CONFIG_PREFIX="+installDir, "install")
				return nil
			})
	})

	p.OnClean(func(ctx *api.CleanContext) {
		ctx.Cmd("make", "clean").Dir(ctx.SourceDir()).Run()
	})
}
