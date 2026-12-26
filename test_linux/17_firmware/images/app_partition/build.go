package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.AddRequires("//libs/libcore", "//libs/libnet", "//apps/webapp", "//apps/sensordaemon", "//apps/controlpanel")

	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("app_partition").SetKind(api.TargetVoid).
			AddInputs("overlay").
			AddOutputs("app_partition.sqsh").
			AddDeps(
				"//libs/libcore:core", "//libs/libnet:net",
				"//apps/webapp:webapp", "//apps/sensordaemon:sensordaemon", "//apps/controlpanel:controlpanel",
			)
		webappOut := t.UseTargetOutput("//apps/webapp:webapp")
		sensorOut := t.UseTargetOutput("//apps/sensordaemon:sensordaemon")
		panelOut := t.UseTargetOutput("//apps/controlpanel:controlpanel")
		libcoreSo := t.UseTargetOutput("//libs/libcore:core")
		libnetSo := t.UseTargetOutput("//libs/libnet:net")

		t.SetBuildFunc(func(act *api.ActionContext) error {
			staging := act.BuildPath("staging")
			imageFile := act.BuildPath("app_partition.sqsh")
			os.RemoveAll(staging)

			if err := api.CopyDir(act.RecipePath("overlay"), staging); err != nil {
				return err
			}

			copyOne(staging, "apps/webapp", webappOut)
			copyOne(staging, "apps/sensordaemon", sensorOut)
			copyOne(staging, "apps/controlpanel", panelOut)
			copyOne(staging, "lib", libcoreSo)
			copyOne(staging, "lib", libnetSo)

			os.Remove(imageFile)
			act.Run("mksquashfs", staging, imageFile, "-noappend")
			return nil
		})
	})
}

func copyOne(staging, subdir, src string) {
	if src == "" {
		return
	}
	dest := filepath.Join(staging, subdir, filepath.Base(src))
	os.MkdirAll(filepath.Dir(dest), 0755)
	api.CopyFile(src, dest)
}
