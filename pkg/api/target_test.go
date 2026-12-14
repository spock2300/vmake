package api

import (
	"reflect"
	"runtime"
	"testing"
)

func TestTargetKindExt(t *testing.T) {
	tests := []struct {
		kind     TargetKind
		targetOS string
		want     string
	}{
		{TargetBinary, "linux", ""},
		{TargetBinary, "windows", ".exe"},
		{TargetStatic, "linux", ".a"},
		{TargetStatic, "windows", ".a"},
		{TargetShared, "linux", ".so"},
		{TargetShared, "windows", ".dll"},
		{TargetShared, "darwin", ".dylib"},
		{TargetObject, "linux", ".o"},
		{TargetObject, "windows", ".o"},
		{TargetVoid, "linux", ""},
	}
	for _, tt := range tests {
		if got := tt.kind.ExtFor(tt.targetOS); got != tt.want {
			t.Errorf("TargetKind(%q).ExtFor(%q) = %q, want %q", tt.kind, tt.targetOS, got, tt.want)
		}
	}

	// Ext() is the host-OS convenience wrapper around ExtFor.
	for _, kind := range []TargetKind{TargetBinary, TargetStatic, TargetShared, TargetObject, TargetVoid} {
		if got, want := kind.Ext(), kind.ExtFor(runtime.GOOS); got != want {
			t.Errorf("TargetKind(%q).Ext() = %q, want ExtFor(%q) = %q", kind, got, runtime.GOOS, want)
		}
	}
}

func TestTargetKindPrefix(t *testing.T) {
	tests := []struct {
		kind TargetKind
		want string
	}{
		{TargetBinary, ""},
		{TargetStatic, "lib"},
		{TargetShared, "lib"},
		{TargetObject, ""},
		{TargetVoid, ""},
	}
	for _, tt := range tests {
		if got := tt.kind.Prefix(); got != tt.want {
			t.Errorf("TargetKind(%q).Prefix() = %q, want %q", tt.kind, got, tt.want)
		}
	}
}

func TestTargetKindInstallDir(t *testing.T) {
	tests := []struct {
		kind TargetKind
		want string
	}{
		{TargetBinary, "bin"},
		{TargetStatic, "lib"},
		{TargetShared, "lib"},
		{TargetObject, ""},
		{TargetVoid, ""},
	}
	for _, tt := range tests {
		if got := tt.kind.InstallDir(); got != tt.want {
			t.Errorf("TargetKind(%q).InstallDir() = %q, want %q", tt.kind, got, tt.want)
		}
	}
}

func TestTargetDefaults(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("app")
	if tgt.Name() != "app" {
		t.Errorf("Name = %q, want app", tgt.Name())
	}
	if tgt.Kind() != TargetBinary {
		t.Errorf("Kind = %q, want binary", tgt.Kind())
	}
	if !tgt.IsDefault() {
		t.Error("IsDefault should be true for new target")
	}
	if tgt.IsTest() {
		t.Error("IsTest should be false for new target")
	}
}

func TestTargetRegistryIdempotent(t *testing.T) {
	tr := NewTargetRegistry()
	a := tr.Target("foo")
	b := tr.Target("foo")
	if a != b {
		t.Error("Target(name) should return same pointer for same name")
	}
	if len(tr.GetTargets()) != 1 {
		t.Errorf("got %d targets, want 1", len(tr.GetTargets()))
	}
}

func TestTargetSetKind(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("lib").SetKind(TargetStatic)
	if tgt.Kind() != TargetStatic {
		t.Errorf("Kind = %q, want static", tgt.Kind())
	}
}

func TestTargetSetTestKeepsDefault(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t")
	if !tgt.IsDefault() {
		t.Fatal("default should be true initially")
	}
	tgt.SetTest(true)
	if !tgt.IsTest() {
		t.Fatal("IsTest should be true after SetTest(true)")
	}
	if !tgt.IsDefault() {
		t.Fatal("SetTest(true) must not touch IsDefault (ordering-independent; vmake build skips tests via the scheduler)")
	}
	tgt.SetTest(false)
	if !tgt.IsDefault() {
		t.Error("IsDefault should remain true")
	}
	if tgt.IsTest() {
		t.Error("IsTest should be false after SetTest(false)")
	}
}

func TestTargetAddFiles(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t")

	tgt.AddFiles("a.c", "b.c")
	if !reflect.DeepEqual(tgt.Files(), []string{"a.c", "b.c"}) {
		t.Errorf("Files = %v, want [a.c b.c]", tgt.Files())
	}

	tgt.AddFiles([]string{"c.c", "d.c"})
	want := []string{"a.c", "b.c", "c.c", "d.c"}
	if !reflect.DeepEqual(tgt.Files(), want) {
		t.Errorf("Files = %v, want %v", tgt.Files(), want)
	}

	tgt.AddFiles("", "e.c", "")
	if !reflect.DeepEqual(tgt.Files(), append(want, "e.c")) {
		t.Errorf("empty strings should be filtered, got %v", tgt.Files())
	}
}

func TestTargetRemoveFiles(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t").AddFiles("a.c", "b.c", "c.c")
	tgt.RemoveFiles("b.c")
	if !reflect.DeepEqual(tgt.Files(), []string{"a.c", "b.c", "c.c"}) {
		t.Errorf("Files still contains all entries: %v (actual filter happens at glob time)", tgt.Files())
	}
	if !reflect.DeepEqual(tgt.ExcludedFiles(), []string{"b.c"}) {
		t.Errorf("ExcludedFiles = %v, want [b.c]", tgt.ExcludedFiles())
	}
}

func TestTargetFlagsChains(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t").
		AddCFlags("-Wall", "-O2").
		AddCxxFlags("-std=c++17").
		AddLdFlags("-lm")

	if !reflect.DeepEqual(tgt.CFlags(), []string{"-Wall", "-O2"}) {
		t.Errorf("CFlags = %v", tgt.CFlags())
	}
	if !reflect.DeepEqual(tgt.CxxFlags(), []string{"-std=c++17"}) {
		t.Errorf("CxxFlags = %v", tgt.CxxFlags())
	}
	if !reflect.DeepEqual(tgt.LdFlags(), []string{"-lm"}) {
		t.Errorf("LdFlags = %v", tgt.LdFlags())
	}
}

func TestTargetRemoveFlags(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t").
		AddCFlags("-Wall", "-O2", "-g").
		AddDefines("A", "B", "C").
		AddLinks("m", "z", "pthread").
		AddDeps("//x:a", "//y:b", "//z:c")

	tgt.RemoveCFlags("-g").
		RemoveDefines("B").
		RemoveLinks("z").
		RemoveDeps("//y:b")

	if !reflect.DeepEqual(tgt.CFlags(), []string{"-Wall", "-O2"}) {
		t.Errorf("CFlags = %v", tgt.CFlags())
	}
	if !reflect.DeepEqual(tgt.Defines(), []string{"A", "C"}) {
		t.Errorf("Defines = %v", tgt.Defines())
	}
	if !reflect.DeepEqual(tgt.Links(), []string{"m", "pthread"}) {
		t.Errorf("Links = %v", tgt.Links())
	}
	if !reflect.DeepEqual(tgt.Deps(), []string{"//x:a", "//z:c"}) {
		t.Errorf("Deps = %v", tgt.Deps())
	}
}

func TestTargetAddDepsIgnoresEmpty(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t").AddDeps("//a:b", "", "//c:d", "")
	if !reflect.DeepEqual(tgt.Deps(), []string{"//a:b", "//c:d"}) {
		t.Errorf("Deps = %v, want [//a:b //c:d]", tgt.Deps())
	}
}

func TestTargetHasDep(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t").AddDeps("//a:b", "//c:d")
	if !tgt.HasDep("//a:b") {
		t.Error("HasDep(//a:b) should be true")
	}
	if tgt.HasDep("//x:y") {
		t.Error("HasDep(//x:y) should be false")
	}
}

func TestTargetPrivateDepsAndObjectInputs(t *testing.T) {
	tr := newOwnedTargetRegistry("//app")
	tgt := tr.Target("lib").SetKind(TargetObject).
		AddPrivateDeps("//priv:a", "", []string{"//priv:b", ":local"}).
		AddObjectInputs("sub_a", "", []string{"//other:obj_b"})

	if !reflect.DeepEqual(tgt.PrivateDeps(), []string{"//priv:a", "//priv:b", ":local"}) {
		t.Fatalf("PrivateDeps = %v", tgt.PrivateDeps())
	}
	if !tgt.HasPrivateDep("//priv:b") || tgt.HasPrivateDep("//priv:missing") {
		t.Fatalf("HasPrivateDep unexpected result")
	}
	if !reflect.DeepEqual(tgt.ObjectInputs(), []string{"sub_a", "//other:obj_b"}) {
		t.Fatalf("ObjectInputs = %v", tgt.ObjectInputs())
	}

	snap := SnapshotTarget(tgt)
	tgt.RemovePrivateDeps("//priv:b").RemoveObjectInputs("sub_a")
	if !reflect.DeepEqual(tgt.PrivateDeps(), []string{"//priv:a", ":local"}) {
		t.Fatalf("PrivateDeps after remove = %v", tgt.PrivateDeps())
	}
	if !reflect.DeepEqual(tgt.ObjectInputs(), []string{"//other:obj_b"}) {
		t.Fatalf("ObjectInputs after remove = %v", tgt.ObjectInputs())
	}
	if !reflect.DeepEqual(snap.PrivateDeps(), []string{"//priv:a", "//priv:b", ":local"}) {
		t.Fatalf("SnapshotTarget mutated PrivateDeps: %v", snap.PrivateDeps())
	}
	if !reflect.DeepEqual(snap.ObjectInputs(), []string{"sub_a", "//other:obj_b"}) {
		t.Fatalf("SnapshotTarget mutated ObjectInputs: %v", snap.ObjectInputs())
	}
}

func TestTargetPrivateDepsAndObjectInputsRejectCrossUnit(t *testing.T) {
	for _, tc := range []struct {
		name string
		fn   func(*Target)
	}{
		{"AddPrivateDeps cross-unit", func(tgt *Target) { tgt.AddPrivateDeps("@boot://boot:boot") }},
		{"AddObjectInputs cross-unit", func(tgt *Target) { tgt.AddObjectInputs("@boot://boot:boot") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				r := recover()
				if _, ok := r.(*BuildScriptError); !ok {
					t.Fatalf("expected *BuildScriptError, got %T (%v)", r, r)
				}
			}()
			tgt := newOwnedTargetRegistry("//app").Target("lib").SetKind(TargetObject)
			tc.fn(tgt)
			t.Fatal("expected *BuildScriptError")
		})
	}
}

func TestTargetAddPublicIncludesPlain(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t").AddPublicIncludes("include", "third_party/foo/include")
	want := []string{"include", "third_party/foo/include"}
	if !reflect.DeepEqual(tgt.PublicIncludes(), want) {
		t.Errorf("PublicIncludes = %v, want %v", tgt.PublicIncludes(), want)
	}
}

func TestTargetAddPublicIncludesWithRule(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t").AddPublicIncludes("include", "@*.h")
	if !reflect.DeepEqual(tgt.PublicIncludes(), []string{"include"}) {
		t.Errorf("PublicIncludes = %v, want [include]", tgt.PublicIncludes())
	}
	rules := tgt.IncludeRule("include")
	if !reflect.DeepEqual(rules, []string{"*.h"}) {
		t.Errorf("IncludeRule(include) = %v, want [*.h]", rules)
	}
}

func TestTargetAddPostLinkHelpers(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t").
		AddPostLinkHex().
		AddPostLinkBin().
		AddPostLinkSize().
		AddPostLinkStrip()

	steps := tgt.PostLinkSteps()
	if len(steps) != 4 {
		t.Fatalf("got %d PostLinkSteps, want 4", len(steps))
	}
	if steps[0].Tool != "objcopy" {
		t.Errorf("step 0 tool = %q, want objcopy", steps[0].Tool)
	}
	if steps[1].Tool != "objcopy" {
		t.Errorf("step 1 tool = %q, want objcopy", steps[1].Tool)
	}
	if steps[2].Tool != "size" {
		t.Errorf("step 2 tool = %q, want size", steps[2].Tool)
	}
	if steps[3].Tool != "strip" {
		t.Errorf("step 3 tool = %q, want strip", steps[3].Tool)
	}
}

func TestTargetAddPostLinkDeps(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t").
		AddPostLinkDeps("include/chip_public.sym")
	if !reflect.DeepEqual(tgt.PostLinkDeps(), []string{"include/chip_public.sym"}) {
		t.Fatalf("PostLinkDeps = %v, want [include/chip_public.sym]", tgt.PostLinkDeps())
	}
	tgt.AddPostLinkDeps("wrappers/hostap_public.sym", "include/lwip_public.sym")
	want := []string{"include/chip_public.sym", "wrappers/hostap_public.sym", "include/lwip_public.sym"}
	if !reflect.DeepEqual(tgt.PostLinkDeps(), want) {
		t.Errorf("PostLinkDeps = %v, want %v", tgt.PostLinkDeps(), want)
	}
}

func TestTargetPostLinkOutputs(t *testing.T) {
	target := NewTargetRegistry().Target("app").
		AddPostLink("objcopy", "--add-gnu-debuglink={output}.debug", "{output}")
	if len(target.PostLinkOutputs()) != 0 {
		t.Fatalf("command arguments inferred as outputs: %v", target.PostLinkOutputs())
	}
	target.AddPostLinkOutputs("{output}.debug").
		AddPostLinkHex().AddPostLinkBin().AddPostLinkStrip().AddPostLinkSize().SetSymbolPrefix("pfx_")
	want := []string{"{output}.debug", "{output}.hex", "{output}.bin", "{output}.stripped"}
	if !reflect.DeepEqual(target.PostLinkOutputs(), want) {
		t.Errorf("PostLinkOutputs = %v, want %v", target.PostLinkOutputs(), want)
	}
}

func TestTargetNamedOutputs(t *testing.T) {
	tgt := NewTargetRegistry().Target("app")
	tgt.AddNamedOutput("manifest", "$builddir/app.manifest.json")
	tgt.AddNamedPostLinkOutput("custom", "{output}.custom")
	tgt.AddPostLinkBin().AddPostLinkHex()

	if !reflect.DeepEqual(tgt.Outputs(), []string{"$builddir/app.manifest.json"}) {
		t.Errorf("Outputs = %v, want [$builddir/app.manifest.json]", tgt.Outputs())
	}
	if !reflect.DeepEqual(tgt.PostLinkOutputs(), []string{"{output}.custom", "{output}.bin", "{output}.hex"}) {
		t.Errorf("PostLinkOutputs = %v", tgt.PostLinkOutputs())
	}
	wantNamed := map[string]string{
		"manifest": "$builddir/app.manifest.json",
		"custom":   "{output}.custom",
		"bin":      "{output}.bin",
		"hex":      "{output}.hex",
	}
	gotNamed := tgt.NamedOutputs()
	if !reflect.DeepEqual(gotNamed, wantNamed) {
		t.Errorf("NamedOutputs = %v, want %v", gotNamed, wantNamed)
	}
	// Mutating returned map must not mutate target state.
	gotNamed["extra"] = "bad"
	if _, exists := tgt.NamedOutputs()["extra"]; exists {
		t.Fatal("NamedOutputs returned mutable map")
	}

	snap := SnapshotTarget(tgt)
	if !reflect.DeepEqual(snap.NamedOutputs(), wantNamed) {
		t.Errorf("SnapshotTarget NamedOutputs = %v, want %v", snap.NamedOutputs(), wantNamed)
	}
}

func TestRemoveOutputsReleasesOnlyMatchingOrdinaryNames(t *testing.T) {
	tgt := NewTargetRegistry().Target("rom").SetKind(TargetVoid).
		AddNamedOutput("first", "app.bin").AddNamedOutput("second", "app.bin").
		AddNamedOutput("other", "./app.bin").AddNamedPostLinkOutput("post", "app.bin").
		RemoveOutputs("app.bin")
	want := map[string]string{"other": "./app.bin", "post": "app.bin"}
	if !reflect.DeepEqual(tgt.NamedOutputs(), want) || !reflect.DeepEqual(tgt.Outputs(), []string{"./app.bin"}) {
		t.Fatalf("remaining names %v, outputs %v", tgt.NamedOutputs(), tgt.Outputs())
	}
	snapshot := SnapshotTarget(tgt)
	tgt.AddNamedOutput("first", "new.bin")
	if tgt.NamedOutputs()["first"] != "new.bin" || !reflect.DeepEqual(snapshot.NamedOutputs(), want) {
		t.Fatalf("unexpected name reuse: %v, snapshot %v", tgt.NamedOutputs(), snapshot.NamedOutputs())
	}
}

func TestTargetNamedOutputsValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		fn   func(*Target)
	}{
		{
			name: "empty name in AddNamedOutput",
			fn:   func(tgt *Target) { tgt.AddNamedOutput("", "$builddir/a") },
		},
		{
			name: "empty path in AddNamedOutput",
			fn:   func(tgt *Target) { tgt.AddNamedOutput("a", "") },
		},
		{
			name: "empty name in AddNamedPostLinkOutput",
			fn:   func(tgt *Target) { tgt.AddNamedPostLinkOutput(" ", "{output}.x") },
		},
		{
			name: "empty path in AddNamedPostLinkOutput",
			fn:   func(tgt *Target) { tgt.AddNamedPostLinkOutput("x", "") },
		},
		{
			name: "duplicate name in AddNamedOutput",
			fn: func(tgt *Target) {
				tgt.AddNamedOutput("a", "$builddir/a")
				tgt.AddNamedOutput("a", "$builddir/b")
			},
		},
		{
			name: "duplicate name across normal and post-link outputs",
			fn: func(tgt *Target) {
				tgt.AddNamedOutput("bin", "$builddir/a.bin")
				tgt.AddPostLinkBin()
			},
		},
		{
			name: "duplicate name in AddNamedPostLinkOutput",
			fn: func(tgt *Target) {
				tgt.AddPostLinkHex()
				tgt.AddNamedPostLinkOutput("hex", "{output}.hex2")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				r := recover()
				if _, ok := r.(*BuildScriptError); !ok {
					t.Fatalf("expected *BuildScriptError, got %T (%v)", r, r)
				}
			}()
			tgt := newOwnedTargetRegistry("//app").Target("app")
			tc.fn(tgt)
			t.Fatal("expected *BuildScriptError")
		})
	}
}

func TestTargetSetSymbolBindingValidation(t *testing.T) {
	tr := NewTargetRegistry()
	tgt := tr.Target("t")
	tgt.SetSymbolBinding("static")
	if tgt.SymbolBinding() != "static" {
		t.Errorf("got %q", tgt.SymbolBinding())
	}
	tgt.SetSymbolBinding("static-functions")
	if tgt.SymbolBinding() != "static-functions" {
		t.Errorf("got %q", tgt.SymbolBinding())
	}
	tgt.SetSymbolBinding("")
	if tgt.SymbolBinding() != "" {
		t.Errorf("got %q", tgt.SymbolBinding())
	}
}

func TestTargetRemovePublicIncludesClearsRules(t *testing.T) {
	tgt := NewTargetRegistry().Target("t").AddPublicIncludes("include", "@*.h")
	tgt.RemovePublicIncludes("include")
	if got := tgt.IncludeRule("include"); len(got) != 0 {
		t.Fatalf("IncludeRule after RemovePublicIncludes = %v, want empty", got)
	}
	tgt.AddPublicIncludes("include", "@a.h")
	tgt.AddPublicIncludes("include")
	if got := tgt.IncludeRule("include"); len(got) != 0 {
		t.Fatalf("IncludeRule after unrestricted AddPublicIncludes = %v, want empty", got)
	}
}

func TestTargetActionInputs(t *testing.T) {
	tgt := NewTargetRegistry().Target("pack")
	if got := tgt.ActionInputs(); got != nil {
		t.Fatalf("initial ActionInputs = %v, want nil", got)
	}
	sliceIn := []string{"a", "b"}
	tgt.AddActionInput("str", "hello").
		AddActionInput("flag", true).
		AddActionInput("num", 42).
		AddActionInput("u64", uint64(7)).
		AddActionInput("flt", 3.5).
		AddActionInput("list", sliceIn)

	// Mutating original slice must not affect stored action input.
	sliceIn[0] = "mutated"

	got := tgt.ActionInputs()
	want := map[string]any{
		"str":  "hello",
		"flag": true,
		"num":  42,
		"u64":  uint64(7),
		"flt":  3.5,
		"list": []string{"a", "b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ActionInputs = %#v, want %#v", got, want)
	}
	// Mutating returned map and slice must not affect target state.
	got["extra"] = "bad"
	got["list"].([]string)[1] = "bad"
	if !reflect.DeepEqual(tgt.ActionInputs(), want) {
		t.Fatalf("ActionInputs mutated through returned copy: %#v", tgt.ActionInputs())
	}

	snap := SnapshotTarget(tgt)
	if !reflect.DeepEqual(snap.ActionInputs(), want) {
		t.Fatalf("SnapshotTarget ActionInputs = %#v, want %#v", snap.ActionInputs(), want)
	}
}

func TestTargetActionInputsValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		fn   func(*Target)
	}{
		{
			name: "empty key",
			fn:   func(tgt *Target) { tgt.AddActionInput("", "v") },
		},
		{
			name: "whitespace key",
			fn:   func(tgt *Target) { tgt.AddActionInput("   ", "v") },
		},
		{
			name: "duplicate key",
			fn: func(tgt *Target) {
				tgt.AddActionInput("ver", "1")
				tgt.AddActionInput("ver", "2")
			},
		},
		{
			name: "nil value",
			fn:   func(tgt *Target) { tgt.AddActionInput("bad", nil) },
		},
		{
			name: "unsupported map value",
			fn:   func(tgt *Target) { tgt.AddActionInput("bad", map[string]string{"a": "b"}) },
		},
		{
			name: "unsupported int slice",
			fn:   func(tgt *Target) { tgt.AddActionInput("bad", []int{1, 2}) },
		},
		{
			name: "unsupported struct",
			fn:   func(tgt *Target) { tgt.AddActionInput("bad", struct{ A int }{1}) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				r := recover()
				if _, ok := r.(*BuildScriptError); !ok {
					t.Fatalf("expected *BuildScriptError, got %T (%v)", r, r)
				}
			}()
			tgt := newOwnedTargetRegistry("//app").Target("pack")
			tc.fn(tgt)
			t.Fatal("expected *BuildScriptError")
		})
	}
}

func TestTargetTriStateInstall(t *testing.T) {
	// Ordinary non-host C/C++ target defaults to install=true (NoInstall=false).
	nonHostPkg := NewPackage().SetName("//app")
	nonHostCtx := NewBuildContext("//app", nil).setPackage(nonHostPkg)

	bin := nonHostCtx.Target("app").SetKind(TargetBinary)
	if state := BindTargetInstallState(bin); state != BindTargetInstallUnset {
		t.Fatalf("ordinary binary installState = %v, want BindTargetInstallUnset", state)
	}
	if bin.NoInstall() {
		t.Fatal("ordinary binary should default to install (NoInstall=false)")
	}
	bin.SetInstall(false)
	if state := BindTargetInstallState(bin); state != BindTargetInstallDisabled {
		t.Fatalf("disabled binary installState = %v, want BindTargetInstallDisabled", state)
	}
	if !bin.NoInstall() {
		t.Fatal("binary with SetInstall(false) should have NoInstall=true")
	}
	bin.SetInstall(true)
	if state := BindTargetInstallState(bin); state != BindTargetInstallEnabled {
		t.Fatalf("enabled binary installState = %v, want BindTargetInstallEnabled", state)
	}
	if bin.NoInstall() {
		t.Fatal("binary with SetInstall(true) should have NoInstall=false")
	}

	// TargetVoid defaults to NoInstall=true unless explicitly SetInstall(true).
	voidTgt := nonHostCtx.Target("pack").SetKind(TargetVoid)
	if state := BindTargetInstallState(voidTgt); state != BindTargetInstallUnset {
		t.Fatalf("void installState = %v, want BindTargetInstallUnset", state)
	}
	if !voidTgt.NoInstall() {
		t.Fatal("TargetVoid should default to NoInstall=true")
	}
	voidTgt.SetInstall(true)
	if voidTgt.NoInstall() {
		t.Fatal("TargetVoid with SetInstall(true) should have NoInstall=false")
	}
	voidTgt.SetInstall(false)
	if !voidTgt.NoInstall() {
		t.Fatal("TargetVoid with SetInstall(false) should have NoInstall=true")
	}

	// Host package targets (binary and void) default to NoInstall=true unless SetInstall(true).
	hostPkg := NewPackage().SetName("//tools/gen")
	hostCtx := NewBuildContext("//tools/gen", nil).setPackage(hostPkg)
	testBindBuildRuntime(hostCtx, BindPhaseFacts{HostPackage: true})

	hostBin := hostCtx.Target("gen").SetKind(TargetBinary)
	if state := BindTargetInstallState(hostBin); state != BindTargetInstallUnset {
		t.Fatalf("host binary installState = %v, want BindTargetInstallUnset", state)
	}
	if !hostBin.NoInstall() {
		t.Fatal("host binary should default to NoInstall=true")
	}
	hostBin.SetInstall(true)
	if hostBin.NoInstall() {
		t.Fatal("host binary with SetInstall(true) should have NoInstall=false")
	}
	hostVoid := hostCtx.Target("run").SetKind(TargetVoid)
	if !hostVoid.NoInstall() {
		t.Fatal("host void should default to NoInstall=true")
	}

	// SnapshotTarget preserves tri-state and resolved NoInstall().
	snapVoid := SnapshotTarget(nonHostCtx.Target("snap_void").SetKind(TargetVoid))
	if BindTargetInstallState(snapVoid) != BindTargetInstallUnset || !snapVoid.NoInstall() {
		t.Fatalf("SnapshotTarget lost unset void install state")
	}
	snapEnabled := SnapshotTarget(nonHostCtx.Target("snap_en").SetKind(TargetVoid).SetInstall(true))
	if BindTargetInstallState(snapEnabled) != BindTargetInstallEnabled || snapEnabled.NoInstall() {
		t.Fatalf("SnapshotTarget lost enabled void install state")
	}
	snapHost := SnapshotTarget(hostCtx.Target("snap_host").SetKind(TargetBinary))
	if BindTargetInstallState(snapHost) != BindTargetInstallUnset || !snapHost.NoInstall() {
		t.Fatalf("SnapshotTarget lost host package default NoInstall")
	}
}
