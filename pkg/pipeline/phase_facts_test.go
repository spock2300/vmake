package pipeline

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func testSessionFromWorkbench(wb *config.Workbench) *config.ConfigSession {
	return config.NewSession(wb.SessionInput())
}

func testBuildFacts(t *testing.T, pkg *api.Package, name, srcDir string) api.BindPhaseFacts {
	t.Helper()
	if srcDir == "" {
		srcDir = t.TempDir()
	}
	buildDir := t.TempDir()
	return api.BindPhaseFacts{
		Phase:     api.BindPhaseBuild,
		Name:      name,
		Package:   pkg,
		Dirs:      api.PkgDirs{SourceDir: srcDir, BuildDir: buildDir, InstallDir: filepath.Join(buildDir, "install")},
		Platform:  api.Platform{OS: "none"},
		Toolchain: &toolchain.Toolchain{Name: "test"},
	}
}
