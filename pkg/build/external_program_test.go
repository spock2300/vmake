package build

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/externalplan"
)

func TestExternalActionResolvesProgramBeforeSigning(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "helper.exe")
	if err := os.WriteFile(path, []byte("fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	a := externalplan.Action{Command: []string{"helper.exe"}, Env: map[string]string{"PATH": dir}}
	p, err := prepareExternalAction(nil, PackageSpec{CompilerIndependent: true}, a, dir, dir)
	if err != nil || p.program != path {
		t.Fatalf("prepared = %+v, err=%v", p, err)
	}
}
