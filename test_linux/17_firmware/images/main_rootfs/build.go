package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.AddRequires("//busybox", "//libs/libcore", "//libs/libnet", "//apps/webapp", "//apps/sensordaemon", "//apps/controlpanel", "//configs")

	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("main_rootfs").SetKind(api.TargetVoid).
			AddInputs("overlay").
			AddOutputs("main_rootfs.sqsh").
			AddDeps(
				"//busybox:busybox",
				"//libs/libcore:core", "//libs/libnet:net",
				"//apps/webapp:webapp", "//apps/sensordaemon:sensordaemon", "//apps/controlpanel:controlpanel",
				"//configs:configs",
			)
		busyboxInstall := t.UseTargetOutput("//busybox:busybox")
		webappOut := t.UseTargetOutput("//apps/webapp:webapp")
		sensorOut := t.UseTargetOutput("//apps/sensordaemon:sensordaemon")
		panelOut := t.UseTargetOutput("//apps/controlpanel:controlpanel")
		libcoreSo := t.UseTargetOutput("//libs/libcore:core")
		libnetSo := t.UseTargetOutput("//libs/libnet:net")
		configsStage := t.UseTargetOutput("//configs:configs")

		t.SetBuildFunc(func(act *api.ActionContext) error {
			return buildSquashfs(
				act,
				"main_rootfs.sqsh",
				func(staging string) error {
					if err := api.CopyDir(act.RecipePath("overlay"), staging); err != nil {
						return err
					}
					copyBusybox(staging, busyboxInstall)
					copyFiles(staging, "usr/bin", webappOut, sensorOut, panelOut)
					copyFiles(staging, "usr/lib", libcoreSo, libnetSo)
					copyConfigs(staging, configsStage)
					return nil
				})
		})
	})
}

func copyBusybox(staging, bbInstall string) {
	if bbInstall == "" {
		return
	}
	if _, err := os.Stat(bbInstall); err != nil {
		return
	}
	api.CopyDirIfExists(filepath.Join(bbInstall, "bin"), filepath.Join(staging, "bin"))
	api.CopyDirIfExists(filepath.Join(bbInstall, "sbin"), filepath.Join(staging, "sbin"))
	api.CopyDirIfExists(filepath.Join(bbInstall, "usr"), filepath.Join(staging, "usr"))
}

func copyFiles(staging, subdir string, files ...string) {
	for _, f := range files {
		if f == "" {
			continue
		}
		dest := filepath.Join(staging, subdir, filepath.Base(f))
		os.MkdirAll(filepath.Dir(dest), 0755)
		api.CopyFile(f, dest)
	}
}

func copyConfigs(staging, configsStage string) {
	configsEtc := filepath.Join(configsStage, "etc")
	if _, err := os.Stat(configsEtc); err == nil {
		api.CopyDirIfExists(configsEtc, filepath.Join(staging, "etc"))
	}
}

func buildSquashfs(act *api.ActionContext, imageName string, stage func(staging string) error) error {
	staging := act.BuildPath("staging")
	imageFile := act.BuildPath(imageName)
	os.RemoveAll(staging)
	if err := stage(staging); err != nil {
		return err
	}
	os.Remove(imageFile)
	act.Run("mksquashfs", staging, imageFile, "-noappend")
	return nil
}
