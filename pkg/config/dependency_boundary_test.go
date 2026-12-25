package config_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestConfigAndKconfigDependencyBoundary(t *testing.T) {
	root := moduleRoot(t)
	combined := runGoListDeps(t, root, "./pkg/config", "./pkg/kconfig")
	for _, pkg := range []string{"github.com/spock2300/vmake/pkg/config", "github.com/spock2300/vmake/pkg/kconfig"} {
		if !containsDependency(combined, pkg) {
			t.Fatalf("go list -deps output missing %s", pkg)
		}
	}
	assertNoForbiddenDeps(t, "pkg/config + pkg/kconfig", combined, []string{
		"github.com/spock2300/vmake/internal/yaegibase",
		"github.com/spock2300/vmake/pkg/buildscript",
		"github.com/traefik/yaegi",
	})
	kconfigDeps := runGoListDeps(t, root, "./pkg/kconfig")
	assertNoForbiddenDeps(t, "pkg/kconfig", kconfigDeps, []string{
		"github.com/spock2300/vmake/pkg/config",
		"github.com/spock2300/vmake/internal/yaegibase",
		"github.com/spock2300/vmake/pkg/buildscript",
		"github.com/traefik/yaegi",
	})
	tuiDeps := runGoListDeps(t, root, "./pkg/tui")
	assertNoForbiddenDeps(t, "pkg/tui", tuiDeps, []string{
		"github.com/spock2300/vmake/internal/yaegibase",
		"github.com/spock2300/vmake/pkg/buildscript",
		"github.com/traefik/yaegi",
	})
	directImports := runGoListDirectImports(t, root, "./pkg/kconfig", "./pkg/tui")
	assertNoForbiddenDeps(t, "pkg/kconfig + pkg/tui direct imports", directImports, []string{
		"github.com/spock2300/vmake/pkg/toolchain",
	})
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test source")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above test source")
		}
		dir = parent
	}
}

func runGoListDirectImports(t *testing.T, root string, pkgs ...string) []string {
	t.Helper()
	cmdArgs := append([]string{"list", "-f", "{{range .Imports}}{{.}}\n{{end}}"}, pkgs...)
	cmd := exec.Command("go", cmdArgs...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s failed: %v\n%s", strings.Join(cmdArgs, " "), err, out)
	}
	var deps []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			deps = append(deps, line)
		}
	}
	return deps
}

func runGoListDeps(t *testing.T, root string, args ...string) []string {
	t.Helper()
	cmdArgs := append([]string{"list", "-deps"}, args...)
	cmd := exec.Command("go", cmdArgs...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s failed (import cycle or resolution error): %v\n%s", strings.Join(cmdArgs, " "), err, out)
	}
	var deps []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			deps = append(deps, line)
		}
	}
	return deps
}

func containsDependency(deps []string, want string) bool {
	for _, dep := range deps {
		if dep == want {
			return true
		}
	}
	return false
}

func assertNoForbiddenDeps(t *testing.T, scope string, deps []string, forbidden []string) {
	t.Helper()
	for _, dep := range deps {
		for _, blocked := range forbidden {
			if dep == blocked || strings.HasPrefix(dep, blocked+"/") {
				t.Errorf("%s depends on forbidden package %s", scope, dep)
			}
		}
	}
}
