package pipeline

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/buildscript"
)

func TestSourceTreeProjections(t *testing.T) {
	s := sessionFixture(t)
	linkTarget := filepath.Join(t.TempDir(), "linked-app")
	appNode := s.ctx.DepGraph.Packages["//app"]
	appNode.Pkg.SetGit("https://example.invalid/app.git")
	appNode.Source.Link = &buildscript.SourceLink{Path: linkTarget, LocalSource: true}

	if got := workspacePackageDirs(s.ctx)["//app"]; got != linkTarget {
		t.Fatalf("workspace dir = %q, want %q", got, linkTarget)
	}
	if got := packageSourceDirs(s.ctx)["//app"]; got == nil || got.SourceDir != appNode.Source.Dir {
		t.Fatalf("source dirs = %+v, want the package root %q", got, appNode.Source.Dir)
	}
	depNode := s.ctx.DepGraph.Packages["//dep"]
	if got := workspacePackageDirs(s.ctx)["//dep"]; got != depNode.Source.Dir {
		t.Fatalf("dep workspace dir = %q, want %q", got, depNode.Source.Dir)
	}
}
