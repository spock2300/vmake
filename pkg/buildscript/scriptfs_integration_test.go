package buildscript

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func writeScriptPackage(t *testing.T, marker string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "who.txt"), []byte(marker), 0644); err != nil {
		t.Fatal(err)
	}
	script := `package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		data, err := os.ReadFile("who.txt")
		if err != nil {
			panic(err)
		}
		wd, _ := os.Getwd()
		out := filepath.Join(wd, "seen.txt")
		os.WriteFile(out, []byte(string(data)+"|"+wd), 0644)
	})
}
`
	if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runBuildCallbackFromForeignCwd(t *testing.T, dir string) bool {
	// BindEvalBuild runs the callbacks in the package directory, which is a
	// process-wide chdir; two concurrent packages would race it and leave the
	// process in a temp dir that cleanup removes.
	buildCallbackMu.Lock()
	defer buildCallbackMu.Unlock()
	src := Source{Name: "p", Path: filepath.Join(dir, "build.go"), Dir: dir, Origin: api.SourceLocal}
	pkg, err := LoadBuildScript(src)
	if err != nil {
		t.Errorf("LoadBuildScript %s: %v", dir, err)
		return false
	}
	if _, err := api.BindEvalBuild(api.BindBuildInput{Facts: testBuildFacts(t, pkg, "p", "")}); err != nil {
		t.Errorf("BindEvalBuild %s: %v", dir, err)
		return false
	}
	return true
}

var buildCallbackMu sync.Mutex

func TestScriptRelativeFileIOInCallbacks(t *testing.T) {
	dir := writeScriptPackage(t, "pkgA")
	if !runBuildCallbackFromForeignCwd(t, dir) {
		return
	}

	got, err := os.ReadFile(filepath.Join(dir, "seen.txt"))
	if err != nil {
		t.Fatalf("callback did not write seen.txt in script dir: %v", err)
	}
	want := "pkgA|" + dir
	if string(got) != want {
		t.Errorf("seen.txt = %q, want %q", got, want)
	}
}

func TestScriptRelativeFileIOConcurrentPackages(t *testing.T) {
	dirA := writeScriptPackage(t, "pkgA")
	dirB := writeScriptPackage(t, "pkgB")

	var wg sync.WaitGroup
	wg.Add(2)
	for _, dir := range []string{dirA, dirB} {
		go func(d string) {
			defer wg.Done()
			runBuildCallbackFromForeignCwd(t, d)
		}(dir)
	}
	wg.Wait()

	for dir, want := range map[string]string{dirA: "pkgA", dirB: "pkgB"} {
		got, err := os.ReadFile(filepath.Join(dir, "seen.txt"))
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if string(got) != want+"|"+dir {
			t.Errorf("%s: seen.txt = %q, want %q", dir, got, want+"|"+dir)
		}
	}
}

func TestLoadTimeScriptRelativeIO(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "maindata.txt"), []byte("main"), 0644); err != nil {
		t.Fatal(err)
	}
	script := `package main

import (
	"os"

	"github.com/spock2300/vmake/pkg/api"
)

var MainPayload = "none"

func Main(p *api.Package) {
	data, err := os.ReadFile("maindata.txt")
	if err != nil {
		panic(err)
	}
	MainPayload = string(data)
}
`
	if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte(script), 0644); err != nil {
		t.Fatal(err)
	}

	src := Source{Name: "p", Path: filepath.Join(dir, "build.go"), Dir: dir, Origin: api.SourceLocal}
	if _, err := LoadBuildScript(src); err != nil {
		t.Fatalf("LoadBuildScript: %v", err)
	}
}

func TestChdirFieldAndCustomMethodAllowed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "build.go")
	script := `package main
import "github.com/spock2300/vmake/pkg/api"
type Options struct{ Chdir string }
type Custom struct{}
func (c Custom) Chdir() string { return "sub" }
func Main(p *api.Package){ opts:=Options{Chdir:"sub"}; c:=Custom{}; if opts.Chdir!=c.Chdir(){panic("unexpected value")} }`
	if err := os.WriteFile(path, []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBuildScript(Source{Name: "p", Path: path, Dir: dir, Origin: api.SourceLocal}); err != nil {
		t.Fatal(err)
	}
}

func TestChdirRejectedInScript(t *testing.T) {
	dir := t.TempDir()
	script := `package main

import (
	"os"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		if err := os.Chdir("/tmp"); err == nil {
			os.WriteFile(` + strconv.Quote(filepath.Join(dir, "chdir-ok")) + `, []byte("x"), 0644)
		}
	})
}
`
	if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	src := Source{Name: "p", Path: filepath.Join(dir, "build.go"), Dir: dir, Origin: api.SourceLocal}
	pkg, err := LoadBuildScript(src)
	if err != nil {
		t.Fatalf("LoadBuildScript: %v", err)
	}
	if _, err := api.BindEvalBuild(api.BindBuildInput{Facts: testBuildFacts(t, pkg, "p", "")}); err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "chdir-ok")); err == nil {
		t.Error("os.Chdir must be rejected in interpreted scripts")
	}
}

func TestScriptRelativeFileIONestedPackages(t *testing.T) {
	dirA := writeScriptPackage(t, "pkgA")
	dirB := writeScriptPackage(t, "pkgB")
	load := func(name, dir string) *api.Package {
		pkg, err := LoadBuildScript(Source{Name: name, Path: filepath.Join(dir, "build.go"), Dir: dir, Origin: api.SourceLocal})
		if err != nil {
			t.Fatalf("LoadBuildScript %s: %v", dir, err)
		}
		return pkg
	}
	pkgA, pkgB := load("pA", dirA), load("pB", dirB)
	factsA := testBuildFacts(t, pkgA, "pA", "")
	factsB := testBuildFacts(t, pkgB, "pB", "")
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pkgA.OnBuild(func(*api.BuildContext) {
		if _, err := api.BindEvalBuild(api.BindBuildInput{Facts: factsB}); err != nil {
			panic(err)
		}
		if wd, err := os.Getwd(); err != nil || wd != dirA {
			t.Errorf("outer callback cwd=%q: %v", wd, err)
		}
		panic("stop")
	})
	if _, err := api.BindEvalBuild(api.BindBuildInput{Facts: factsA}); err == nil {
		t.Fatal("missing callback error")
	}
	if wd, err := os.Getwd(); err != nil || wd != before {
		t.Fatalf("after panic cwd=%q: %v", wd, err)
	}
	for dir, want := range map[string]string{dirA: "pkgA", dirB: "pkgB"} {
		got, err := os.ReadFile(filepath.Join(dir, "seen.txt"))
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if string(got) != want+"|"+dir {
			t.Errorf("%s: seen.txt = %q, want %q", dir, got, want+"|"+dir)
		}
	}
}
