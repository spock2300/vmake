package api

import (
	"reflect"
	"testing"
)

func TestRequiresAddIgnoresEmpty(t *testing.T) {
	var r Requires
	r.Add("", "//a", "", "//b")
	if len(r.Get()) != 2 {
		t.Errorf("got %d requires, want 2", len(r.Get()))
	}
}

func TestRequiresReset(t *testing.T) {
	var r Requires
	r.Add("//a", "//b")
	r.Reset()
	if len(r.Get()) != 0 {
		t.Errorf("after Reset, got %d requires, want 0", len(r.Get()))
	}
}

func TestPackageRequires(t *testing.T) {
	ctx := NewPackage().setName("strictpkg")
	ctx.AddRequires("//foo", "hl/sdk/bar")
	got := BindPackageRequiresObject(ctx).Get()
	want := []RequireInfo{
		{Name: "//foo"},
		{Name: "hl/sdk/bar"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GetRequires() = %v, want %v", got, want)
	}
	expectBuildScriptError(t, func() { ctx.AddRequires("hl/sdk/bar >=1.0") }, "AddRequires")
	expectBuildScriptError(t, func() { ctx.AddRequires("bare") }, "AddRequires")
}
