package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectRejectsUnknownVmakeJSONTopLevelKey(t *testing.T) {
	buildGo := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}`

	t.Run("existing state unchanged", func(t *testing.T) {
		root := canonicalTempDir(t)
		project := filepath.Join(root, "project")
		writeProjectFile(t, filepath.Join(project, "build.go"), buildGo)
		writeProjectFile(t, filepath.Join(project, ".vmake", "local.json"), `{"version":"1","links":{}}`)
		writeProjectFile(t, filepath.Join(project, ".vmake", "vmake.lock"), `{"lockfileVersion":2,"containers":{},"sources":{}}`)
		writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//"],"unknownTopKey":{"x":1}}`)
		doc := inspectWithoutChanges(t, root, "VMAKE_E_INSPECT")
		message := doc.Diagnostics[0].Message
		for _, want := range []string{`unknown top-level field "unknownTopKey"`, "allowed: script, roots, dev_roots, repos, modules, exports, sources, visibility"} {
			if !strings.Contains(message, want) {
				t.Fatalf("diagnostic %q missing %q", message, want)
			}
		}
		writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//"]}`)
		inspectWithoutChanges(t, root, "")
	})

	t.Run("no state created", func(t *testing.T) {
		root := canonicalTempDir(t)
		project := filepath.Join(root, "project")
		writeProjectFile(t, filepath.Join(project, "build.go"), buildGo)
		writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//"],"unknownTopKey":true}`)
		inspectWithoutChanges(t, root, "VMAKE_E_INSPECT")
	})
}
