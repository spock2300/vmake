package pipeline

import (
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/repo"
)

func TestSourceSpecProjectionLocalSetGitUsesLocalURLRefresh(t *testing.T) {
	s := sessionFixture(t)
	node := s.ctx.DepGraph.Packages["//app"]
	upstream := initGitRepo(t, map[string]string{"build.go": "package main\n"})
	node.Pkg.SetGit(upstream)

	spec, err := s.sourceStage.sourceSpecFor("//app", node)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Kind != repo.SourceSpecGit || spec.Key != "//app" {
		t.Errorf("spec = %+v, want Git key //app", spec)
	}
	if !spec.Refresh {
		t.Error("a versionless local Git request must refresh like Materialize does")
	}
	if spec.Ref != "" || spec.Commit != "" {
		t.Errorf("ref/commit = %q/%q, want empty", spec.Ref, spec.Commit)
	}
}

func TestSourceSpecProjectionKeepsTargetCommitRef(t *testing.T) {
	s := sessionFixture(t)
	node := s.ctx.DepGraph.Packages["//app"]
	upstream := initGitRepo(t, map[string]string{"build.go": "package main\n"})
	node.Pkg.SetGit(upstream)
	commit := strings.Repeat("a", 40)
	s.ctx.LockPolicy.Targets = map[string]string{"//app": commit}

	spec, err := s.sourceStage.sourceSpecFor("//app", node)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Ref != commit || spec.Commit != commit {
		t.Errorf("ref/commit = %q/%q, want %q", spec.Ref, spec.Commit, commit)
	}
	if !spec.Refresh {
		t.Error("a target pin must refresh the tree, matching Materialize")
	}
}

func TestSourceSpecProjectionPinnedVersion(t *testing.T) {
	s := sessionFixture(t)
	node := s.ctx.DepGraph.Packages["//app"]
	upstream := initGitRepo(t, map[string]string{"build.go": "package main\n"})
	node.Pkg.SetGit(upstream).AddVersion("1.0.0", "v1.0.0")
	node.Constraints = []string{"=1.0.0"}

	spec, err := s.sourceStage.sourceSpecFor("//app", node)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Version != "1.0.0" || spec.Ref != "v1.0.0" || spec.Commit != "" {
		t.Errorf("version/ref/commit = %q/%q/%q", spec.Version, spec.Ref, spec.Commit)
	}
	if spec.Refresh {
		t.Error("a pinned version request must not refresh")
	}
}
