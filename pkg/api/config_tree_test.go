package api

import (
	"os"
	"strings"
	"testing"
)

func TestKConfigTreeBuildAndBind(t *testing.T) {
	tree := NewKConfigTree()
	general := tree.AddMenu("General setup")
	general.AddConfig("LOCALVERSION").SetType(KConfigString).SetDefault("-vmake")
	drivers := tree.AddMenu("Device Drivers")
	net := drivers.AddConfig("NET").SetType(KConfigBool).SetDefault("y")
	net.SetHelp("Networking support")
	choice := drivers.AddChoice("Compression").SetID("choice:compression")
	choice.AddConfig("GZIP").SetType(KConfigBool)
	choice.AddConfig("XZ").SetType(KConfigBool)
	drivers.AddComment("module support disabled")

	entry := (&KConfigEntry{}).SetTree(tree).
		OnEval(func(values map[string]string) EvalResult { return EvalResult{} }).
		OnRender(func(values map[string]string) RenderResult { return RenderResult{Text: "CONFIG_NET=y\n"} }).
		OnLoad(func(text string) LoadResult { return LoadResult{Values: map[string]string{"NET": "y"}} })

	b := BindKConfigHooks(entry)
	if b.Tree != tree || b.Eval == nil || b.Render == nil || b.Load == nil {
		t.Fatalf("binding did not expose tree and callbacks: %+v", b)
	}
	root := b.Tree.Root()
	if len(root.Children()) != 2 {
		t.Fatalf("root children = %d, want 2", len(root.Children()))
	}
	got := root.Children()[1]
	if got.Kind() != KConfigKindMenu || got.Prompt() != "Device Drivers" {
		t.Fatalf("unexpected menu node: %+v", got)
	}
	kids := got.Children()
	if len(kids) != 3 {
		t.Fatalf("menu children = %d, want 3", len(kids))
	}
	if kids[0].ID() != "NET" || kids[0].Type() != KConfigBool || kids[0].Default() != "y" || kids[0].Help() != "Networking support" {
		t.Fatalf("unexpected symbol node: %+v", kids[0])
	}
	if kids[1].Kind() != KConfigKindChoice || kids[1].ID() != "choice:compression" || len(kids[1].Children()) != 2 {
		t.Fatalf("unexpected choice node: %+v", kids[1])
	}
	if kids[2].Kind() != KConfigKindComment {
		t.Fatalf("unexpected comment node: %+v", kids[2])
	}
}

func TestKConfigNodeChildrenReturnsCopy(t *testing.T) {
	tree := NewKConfigTree()
	tree.AddConfig("A")
	cp := tree.Root().Children()
	cp[0] = nil
	if tree.Root().Children()[0] == nil {
		t.Fatal("Children exposed internal slice")
	}
}

func TestBindKConfigHooksNilEntry(t *testing.T) {
	if b := BindKConfigHooks(nil); b.Tree != nil || b.Eval != nil {
		t.Fatalf("nil entry binding = %+v", b)
	}
}

func TestBindKConfigHooksRecoverPanics(t *testing.T) {
	boom := func() { panic("hook exploded") }
	entry := (&KConfigEntry{}).
		OnEval(func(map[string]string) EvalResult { boom(); return EvalResult{} }).
		OnRender(func(map[string]string) RenderResult { boom(); return RenderResult{} }).
		OnLoad(func(string) LoadResult { boom(); return LoadResult{} }).
		OnRenderText(func(map[string]string, string) RenderResult { boom(); return RenderResult{} })
	b := BindKConfigHooks(entry)
	for name, got := range map[string][]Diagnostic{
		"eval":       b.Eval(nil).Diagnostics,
		"render":     b.Render(nil).Diagnostics,
		"load":       b.Load("").Diagnostics,
		"renderText": b.RenderText(nil, "").Diagnostics,
	} {
		if len(got) != 1 || !strings.Contains(got[0].Message, "hook exploded") {
			t.Errorf("%s diagnostics = %+v", name, got)
		}
	}
	if err := b.HookError(); err == nil || !strings.Contains(err.Error(), "hook exploded") {
		t.Errorf("HookError = %v", err)
	}
}

func TestBindKConfigHooksRunInRecipeDirAndRestore(t *testing.T) {
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(before); err != nil {
			t.Errorf("restore working dir: %v", err)
		}
	})
	dir := t.TempDir()
	seen := map[string]string{}
	record := func(name string) {
		wd, err := os.Getwd()
		if err != nil {
			t.Fatalf("%s Getwd: %v", name, err)
		}
		seen[name] = wd
	}
	entry := (&KConfigEntry{owner: "//app", name: "cfg", recipeDir: dir}).
		OnEval(func(map[string]string) EvalResult {
			record("eval")
			return EvalResult{}
		}).
		OnRender(func(map[string]string) RenderResult {
			record("render")
			return RenderResult{}
		}).
		OnLoad(func(string) LoadResult {
			record("load")
			return LoadResult{}
		}).
		OnRenderText(func(map[string]string, string) RenderResult {
			record("renderText")
			return RenderResult{}
		})
	b := BindKConfigHooks(entry)
	b.Eval(nil)
	b.Render(nil)
	b.Load("")
	b.RenderText(nil, "")
	if len(seen) != 4 {
		t.Fatalf("hooks executed = %v, want 4", seen)
	}
	sameDir := func(got, want string) bool {
		gotInfo, gotErr := os.Stat(got)
		wantInfo, wantErr := os.Stat(want)
		return gotErr == nil && wantErr == nil && os.SameFile(gotInfo, wantInfo)
	}
	for name, wd := range seen {
		if !sameDir(wd, dir) {
			t.Errorf("%s working dir = %q, want %q", name, wd, dir)
		}
	}
	after, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if !sameDir(after, before) {
		t.Fatalf("working dir after hooks = %q, want %q", after, before)
	}

	panicEntry := (&KConfigEntry{owner: "//app", name: "panic", recipeDir: dir}).
		OnEval(func(map[string]string) EvalResult {
			record("panicEval")
			panic("hook panic")
		})
	panicBinding := BindKConfigHooks(panicEntry)
	if diagnostics := panicBinding.Eval(nil).Diagnostics; len(diagnostics) != 1 || !strings.Contains(diagnostics[0].Message, "hook panic") {
		t.Fatalf("panic diagnostics = %+v", diagnostics)
	}
	if !sameDir(seen["panicEval"], dir) {
		t.Errorf("panic hook working dir = %q, want %q", seen["panicEval"], dir)
	}
	afterPanic, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if !sameDir(afterPanic, before) {
		t.Fatalf("working dir after hook panic = %q, want %q", afterPanic, before)
	}
}

func TestKConfigTypeStrings(t *testing.T) {
	cases := map[KConfigType]string{
		KConfigBool: "bool", KConfigTristate: "tristate", KConfigString: "string",
		KConfigInt: "int", KConfigHex: "hex", KConfigType(99): "unknown",
	}
	for typ, want := range cases {
		if got := typ.String(); got != want {
			t.Errorf("%d.String() = %q, want %q", int(typ), got, want)
		}
	}
}

func TestKConfigKindStrings(t *testing.T) {
	cases := map[KConfigKind]string{
		KConfigKindMenu: "menu", KConfigKindSymbol: "config", KConfigKindChoice: "choice",
		KConfigKindComment: "comment", KConfigKind(99): "unknown",
	}
	for kind, want := range cases {
		if got := kind.String(); got != want {
			t.Errorf("%d.String() = %q, want %q", int(kind), got, want)
		}
	}
}
