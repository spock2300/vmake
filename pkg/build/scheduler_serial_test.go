package build

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func newTestScheduler(t *testing.T, targets map[string]map[string]*api.Target) (*Scheduler, *BuildGraph) {
	t.Helper()
	meta := map[string]PkgBuildMeta{}
	for pkgName := range targets {
		if api.IsLocalPackageID(pkgName) {
			meta[pkgName] = PkgBuildMeta{Container: api.LocalContainerID}
		}
	}
	graph, err := NewBuildGraph(targets, meta)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	tools := &ResolvedTools{CC: "cc", CXX: "c++", AR: "ar"}
	specs := make(map[string]PackageSpec, len(targets))
	for pkgName := range targets {
		dir := filepath.Join(root, pkgName)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		specs[pkgName] = PackageSpec{
			Pkg:  api.BindNewTestPackage(pkgName, ""),
			Info: &PkgInfo{PkgDirs: api.PkgDirs{RecipeDir: dir, BuildDir: filepath.Join(dir, "build")}},
		}
	}
	s := &Scheduler{
		ctx:   context.Background(),
		graph: graph,
		defaultProfile: &toolProfile{
			compiler: NewCompiler(tools),
			linker:   NewLinker(tools),
		},
		packages: specs,
		ccWriter: NewCompileCommandsWriter(),
		rootDir:  root,
	}
	return s, graph
}

func TestBuildAllSerialInterleavedPackages(t *testing.T) {
	var built []string
	rec := func(fullName string) func(*api.ActionContext) error {
		return func(*api.ActionContext) error {
			built = append(built, fullName)
			return nil
		}
	}
	targets := map[string]map[string]*api.Target{
		"//a": {
			"a0": makeTargetWithDeps("a0").SetKind(api.TargetVoid).SetBuildFunc(rec("//a:a0")),
			"a1": makeTargetWithDeps("a1", "//b:b0").SetKind(api.TargetVoid).SetBuildFunc(rec("//a:a1")),
		},
		"//b": {"b0": makeTargetWithDeps("b0", "//c:c0").SetKind(api.TargetVoid).SetBuildFunc(rec("//b:b0"))},
		"//c": {"c0": makeTargetWithDeps("c0").SetKind(api.TargetVoid).SetBuildFunc(rec("//c:c0"))},
	}
	s, graph := newTestScheduler(t, targets)
	if err := s.BuildAll(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(built, graph.Order) {
		t.Fatalf("built %v, want target order %v", built, graph.Order)
	}
}

func TestBuildAllFailureCascade(t *testing.T) {
	for _, keepGoing := range []bool{false, true} {
		t.Run(map[bool]string{false: "stop", true: "keep-going"}[keepGoing], func(t *testing.T) {
			var built []string
			rec := func(name string, fail bool) func(*api.ActionContext) error {
				return func(*api.ActionContext) error {
					built = append(built, name)
					if fail {
						return errors.New("compile failed")
					}
					return nil
				}
			}
			s, _ := newTestScheduler(t, makeTargets("p",
				makeTargetWithDeps("a").SetKind(api.TargetVoid).SetBuildFunc(rec("p:a", true)),
				makeTargetWithDeps("b", "a").SetKind(api.TargetVoid).SetBuildFunc(rec("p:b", false)),
				makeTargetWithDeps("z").SetKind(api.TargetVoid).SetBuildFunc(rec("p:z", false))))
			s.keepGoing = keepGoing
			if err := s.BuildAll(); err == nil {
				t.Fatal("expected failure")
			}
			want := []string{"p:a"}
			if keepGoing {
				want = append(want, "p:z")
			}
			if !slices.Equal(built, want) {
				t.Fatalf("built %v, want %v", built, want)
			}
		})
	}
}

func TestVoidBuildIgnoresOldStampsAndPartialInstall(t *testing.T) {
	count := 0
	target := makeTargetWithDeps("external").SetKind(api.TargetVoid).SetBuildFunc(func(*api.ActionContext) error {
		count++
		return nil
	})
	s, _ := newTestScheduler(t, makeTargets("p", target))
	dirs := s.pkgInfo("p").PkgDirs
	dirs.StagingDir = filepath.Join(dirs.BuildDir, "install")
	for _, path := range []string{filepath.Join(dirs.BuildDir, ".vmake_stamp"), filepath.Join(dirs.StagingDir, "partial")} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("old state"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := s.Build("p:external"); err != nil {
			t.Fatal(err)
		}
	}
	if count != 2 {
		t.Fatalf("external callback ran %d times, want 2", count)
	}
}

func TestPkgInfoOfMissingPkg(t *testing.T) {
	s := &Scheduler{ctx: context.Background(), packages: map[string]PackageSpec{}}
	if _, err := s.pkgInfoOf("missing"); err == nil {
		t.Fatal("missing package dirs accepted")
	}
}

func saveTestLinkRecord(t *testing.T, scheduler *Scheduler, resolved *ResolvedTarget, objects []string) {
	t.Helper()
	action, err := scheduler.planLink(resolved, objects)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := action.signature()
	if err != nil {
		t.Fatal(err)
	}
	if err := saveActionRecord(nil, action.RecordPath, signature, action.ScriptDigest, action.ActionInputsDigest, scheduler.pkgInfo(resolved.Node.PkgName).RecipeDir, actionFiles{Inputs: action.Inputs, StatInputs: action.StatInputs, Outputs: action.Outputs}); err != nil {
		t.Fatal(err)
	}
}

func testNeedRelink(t *testing.T, scheduler *Scheduler, resolved *ResolvedTarget, objects []string) bool {
	t.Helper()
	action, err := scheduler.planLink(resolved, objects)
	if err != nil {
		return true
	}
	signature, err := action.signature()
	if err != nil {
		return true
	}
	return !checkAction(scheduler.hashes, action.RecordPath, signature, action.ScriptDigest, action.ActionInputsDigest, scheduler.pkgInfo(resolved.Node.PkgName).RecipeDir, actionFiles{Inputs: action.Inputs, StatInputs: action.StatInputs, Outputs: action.Outputs}).UpToDate
}
