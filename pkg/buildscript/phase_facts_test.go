package buildscript

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func testBuildFacts(t *testing.T, pkg *api.Package, name, workDir string) api.BindPhaseFacts {
	t.Helper()
	srcDir := workDir
	if srcDir == "" {
		srcDir = pkg.RecipeDir()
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
