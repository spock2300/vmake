package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.AddRequires("//busybox", "//libs/libcore", "//apps/sensordaemon")

	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("recovery_rootfs").SetKind(api.TargetVoid).
			AddInputs("overlay").
			AddOutputs("recovery_rootfs.sqsh").
			AddDeps("//busybox:busybox", "//libs/libcore:core", "//apps/sensordaemon:sensordaemon")
		bbInstall := t.UseTargetOutput("//busybox:busybox")
		sensorOut := t.UseTargetOutput("//apps/sensordaemon:sensordaemon")
		libcoreSo := t.UseTargetOutput("//libs/libcore:core")

		t.SetBuildFunc(func(act *api.ActionContext) error {
			staging := act.BuildPath("staging")
			imageFile := act.BuildPath("recovery_rootfs.sqsh")
			os.RemoveAll(staging)

			if err := api.CopyDir(act.RecipePath("overlay"), staging); err != nil {
				return err
			}

			if bbInstall != "" {
				if _, err := os.Stat(bbInstall); err == nil {
					api.CopyDirIfExists(filepath.Join(bbInstall, "bin"), filepath.Join(staging, "bin"))
					api.CopyDirIfExists(filepath.Join(bbInstall, "sbin"), filepath.Join(staging, "sbin"))
				}
			}

			if sensorOut != "" {
				dest := filepath.Join(staging, "usr", "bin", filepath.Base(sensorOut))
				os.MkdirAll(filepath.Dir(dest), 0755)
				api.CopyFile(sensorOut, dest)
			}
			if libcoreSo != "" {
				dest := filepath.Join(staging, "usr", "lib", filepath.Base(libcoreSo))
				os.MkdirAll(filepath.Dir(dest), 0755)
				api.CopyFile(libcoreSo, dest)
			}

			os.Remove(imageFile)
			act.Run("mksquashfs", staging, imageFile, "-noappend")
			return nil
		})
	})
}
