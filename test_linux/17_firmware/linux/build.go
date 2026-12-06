package main

import (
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
		ctx.Target("linux").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error {
			srcDir := ctx.SourceDir()
			ctx.EnsureConfig(srcDir)
			const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
			if err := ctx.Make("-C", srcDir, "--eval", ownFlags); err != nil {
				return err
			}
			return ctx.Make("-C", srcDir, "--eval", ownFlags, "DESTDIR="+ctx.BuildDir(), "install")
		})
	})
}
