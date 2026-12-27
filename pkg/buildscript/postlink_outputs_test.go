package buildscript

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestPostLinkOutputDeclarations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "build.go")
	script := `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).
			AddPostLink("objcopy", "--only-keep-debug", "{output}", "{output}.debug").
			AddOutputs("{output}.debug").AddPostLinkHex()
	})
}
`
	if err := os.WriteFile(path, []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	pkg, err := LoadBuildScript(&Source{Name: "postlink-test", Path: path, Dir: dir, Remote: false}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := api.BindEvalBuild(api.BindBuildInput{WorkDir: dir, Facts: testBuildFacts(t, pkg, "postlink-test", dir)})
	if err != nil {
		t.Fatal(err)
	}
	got := api.BindTargetPostLinkOutputs(res.Targets["app"])
	want := []string{"{output}.debug", "{output}.hex"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("outputs=%v, want %v", got, want)
	}
}
