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

func TestHostFactsCaptureImmutableOptionSourceSnapshot(t *testing.T) {
	ctx := sessionFixture(t).ctx
	app := ctx.DepGraph.Packages["//app"]
	app.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("flavor").SetDefault("plain") })
	ctx.Config = emptyConfig()
	config.SetEntry(ctx.Config, "//app", &config.EntryConfig{Options: map[string]any{"flavor": "explicit"}})
	if err := Configure(ctx); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	facts := hostFactsFor(ctx, "//app")
	before := facts.OptionSource("flavor")
	if before == "" {
		t.Fatal("OptionSource(flavor) was empty")
	}
	config.SetEntry(ctx.Config, "//app", &config.EntryConfig{})
	ctx.invalidateConfigValues()
	live := ctx.Values().OptionSource("//app", "flavor", func(ref string) string {
		return canonicalPkgRef(ctx, "//app", ref)
	})
	if before == live {
		t.Fatalf("test did not change live provenance: %q", before)
	}
	if got := facts.OptionSource("flavor"); got != before {
		t.Fatalf("captured OptionSource changed from %q to %q after live config changed", before, got)
	}
}
