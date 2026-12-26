package api

import "testing"

func TestFrozenPackageDoesNotExposeDeclarationStorage(t *testing.T) {
	p := NewPackage()
	var retained *Requires
	if err := BindInitScriptPackage(p, "//app", t.TempDir(), "", nil, func(p *Package) {
		retained = BindPackageRequiresObject(p)
		retained.Add("//first")
		p.AddRequires("//second")
	}); err != nil {
		t.Fatal(err)
	}
	for _, alias := range []*Requires{retained, BindPackageRequiresObject(p)} {
		*alias = Requires{}
		alias.Add("//late")
		if got := BindPackageRequiresObject(p).Get(); len(got) != 2 || got[0].Name != "//first" || got[1].Name != "//second" {
			t.Errorf("changed declarations: %v", got)
		}
	}
}

func TestCallbackCannotReplaceHostPackage(t *testing.T) {
	p := NewPackage()
	dir := t.TempDir()
	if err := BindInitScriptPackage(p, "//app", dir, "", nil, func(script *Package) {
		script.AddRequires("//a")
		script.OnConfig(func(*ConfigContext) { *script = *NewPackage().AddRequiresIf(Ne("typo", true), "//b") })
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := BindEvalConfig(p, "//app", dir); err != nil {
		t.Fatal(err)
	}
	if got := BindPackageRequiresObject(p).Get(); len(got) != 1 || got[0].Name != "//a" {
		t.Fatal(got)
	}
}
func TestPackageCopiesDeclareIndependently(t *testing.T) {
	p := NewPackage().AddRequires("//first").AddRequires("//second").AddRequires("//third")
	other := *p
	p.AddRequires("//fourth")
	other.AddRequires("//different")
	if got := BindPackageRequiresObject(p).Get(); len(got) != 4 || got[3].Name != "//fourth" {
		t.Fatal(got)
	}
}
func TestPackageCopySurvivesRestoreAndAppend(t *testing.T) {
	p := NewPackage().AddRequires("//a").AddRequires("//b").AddRequires("//c")
	base := *p
	p.AddRequires("//e")
	saved := *p
	*p = base
	p.AddRequires("//f")
	*p = saved
	if got := BindPackageRequiresObject(p).Get(); len(got) != 4 || got[3].Name != "//e" {
		t.Fatal(got)
	}
}
func TestExplicitEmptyValueOutsideChoiceRejected(t *testing.T) {
	c := NewConfigContext("//app")
	opt := c.GlobalOption("mode").SetValues("a", "b")
	p := NewPackage().AddRequiresBy("mode", Case("a", "//a"), Default("//other"))
	if got, err := BindActiveRequires(p, map[string]any{"mode": ""}, map[string]*Option{"mode": opt}); err == nil {
		t.Fatalf("selected %v despite invalid empty value", got)
	}
}
func TestDispatchUnsetAndEmptyDefaults(t *testing.T) {
	for _, tc := range []struct {
		opt    *Option
		key    string
		values map[string]any
		want   string
	}{
		{new(Option).SetValues("", "a"), "", map[string]any{}, "//match"},
		{new(Option).SetValues("a", "b").SetDefault(""), "a", map[string]any{"mode": ""}, "//other"},
	} {
		p := NewPackage().AddRequiresBy("mode", Case(tc.key, "//match"), Default("//other"))
		deps, err := BindActiveRequires(p, tc.values, map[string]*Option{"mode": tc.opt})
		if err != nil || len(deps) != 1 || deps[0].Name != tc.want {
			t.Errorf("deps=%v, err=%v, want %s", deps, err, tc.want)
		}
	}
}
func TestExplicitEmptyDispatchKey(t *testing.T) {
	p := NewPackage().AddRequiresBy("mode", Case("", "//empty"), Default("//fallback"))
	opts := map[string]*Option{"mode": new(Option).SetValues("", "x").SetDefault("")}
	if err := BindValidateRequires(p, opts); err != nil {
		t.Fatal(err)
	}
	if got, err := BindActiveRequires(p, map[string]any{"mode": ""}, opts); err != nil || len(got) != 1 || got[0].Name != "//empty" {
		t.Fatal(got)
	}
}
