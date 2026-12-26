package api

import (
	"reflect"
	"testing"
)

func TestConditionDeclarationIsImmutable(t *testing.T) {
	vals := []any{"a", "b"}
	group := []Condition{In("board", vals...), Not(Enabled("off"))}
	deps := []string{"//a"}
	branch := Case("a", deps...)
	p := NewPackage().AddRequiresIf(All(group...), deps...).AddRequiresBy("board", branch)
	vals[0] = "x"
	group[0] = Ne("board", "a")
	deps[0] = "//wrong"
	BindPackageRequiresObject(p).Get()[0].Name = "//wrong"
	want := []RequireInfo{{Name: "//a"}, {Name: "//a"}}
	if got, err := BindActiveRequires(p, map[string]any{"board": "a", "off": false}, nil); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
func TestInvalidDependencyConditions(t *testing.T) {
	p := NewPackage()
	for _, tc := range []struct {
		op  string
		run func()
	}{
		{"AddRequiresIf", func() { p.AddRequiresIf(Condition{}, "//a") }},
		{"AddRequiresIf", func() { p.AddRequiresIf(Eq("//dep:flag", true), "//a") }},
		{"AddRequiresBy", func() { p.AddRequiresBy("x") }},
		{"AddRequiresBy", func() { p.AddRequiresBy("x", Case("a"), Case("a")) }},
		{"AddRequiresBy", func() { p.AddRequiresBy("x", Default(), Default()) }},
		{"AddRequiresBy", func() { p.AddRequiresBy("x", RequireCase{}) }},
		{"not", func() { Not(Condition{}) }}, {"all", func() { All() }}, {"any", func() { Any() }},
		{"in", func() { In("x") }}, {"eq", func() { Eq("bad::flag", true) }}, {"eq", func() { Eq("x", 1.0) }},
	} {
		expectBuildScriptError(t, func() { RunScriptSafe("strictpkg", tc.run) }, tc.op)
	}
}
