package main

import (
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.KConfig("linux").
			SetDescription("Linux kernel configuration").
			AddPreset("x86_64_defconfig").
			AddPreset("rk3568_defconfig").
			AddPreset("stm32_defconfig").
			SetDefaultPreset("x86_64_defconfig").
			SetMenuconfigCmd("make", "menuconfig")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("linux").SetKind(api.TargetVoid).
			AddOutputs("zImage").
			SetBuildFunc(func(act *api.ActionContext) error {
				srcDir := act.SourceDir()
				act.EnsureConfig(srcDir)
				slashedSrc := filepath.ToSlash(srcDir)
				const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
				act.Make("-C", slashedSrc, "--eval", ownFlags)
				act.Make("-C", slashedSrc, "--eval", ownFlags, "DESTDIR="+filepath.ToSlash(act.BuildDir()), "install")
				return nil
			})
	})
}
