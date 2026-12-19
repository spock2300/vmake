package resolver

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlyScriptsPolicyRejectsSideEffects(t *testing.T) {
	project := canonicalTempDir(t)
	writeProjectFiles(t, project, map[string]string{
		"build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	_ = os.WriteFile("side-effect", []byte("changed"), 0644)
}`,
	})
	r := NewResolver(nil, filepath.Join(project, ".vmake_deps"))
	r.SetLockPolicy(LockPolicy{ReadOnlyScripts: true})
	err := r.ResolveProject(project, nil)
	if err == nil || !strings.Contains(err.Error(), "read-only inspection") {
		t.Fatalf("ResolveProject error = %v, want read-only inspection rejection", err)
	}
	if _, statErr := os.Stat(filepath.Join(project, "side-effect")); !os.IsNotExist(statErr) {
		t.Fatalf("read-only resolution created side-effect: %v", statErr)
	}
}

func TestReadOnlyScriptsPolicyKeepsNormalSourceResolution(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	bare := writeContainerRepo(t, map[string]string{"sub_a/build.go": emptyPackageMain})
	project := writeLocalProject(t, map[string]string{"testnative/mother": ">=1.0.0"}, nil, "testnative/mother/sub_a")

	r := newContainerTestResolver(t, bare)
	r.SetLockPolicy(LockPolicy{ReadOnlyScripts: true})
	if err := r.ResolveProject(project, nil); err != nil {
		t.Fatalf("read-only scripts must keep normal source resolution: %v", err)
	}
	node := r.Graph().Packages["testnative/mother/sub_a"]
	if node == nil || node.Source == nil {
		t.Fatalf("package not resolved: %+v", r.Graph().Order)
	}
	if _, err := os.Stat(filepath.Join(node.Source.Dir, "build.go")); err != nil {
		t.Fatalf("normal source resolution did not materialize tree: %v", err)
	}
	r.Close()

	readOnly := newContainerTestResolver(t, bare)
	readOnly.SetLockPolicy(LockPolicy{ReadOnly: true, ReadOnlyScripts: true})
	err := readOnly.ResolveProject(project, nil)
	if !errors.Is(err, ErrSourceRequired) {
		t.Fatalf("source read-only policy error = %v, want ErrSourceRequired", err)
	}
}
