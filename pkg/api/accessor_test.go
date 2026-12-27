package api

import (
	"reflect"
	"testing"
)

func expectBuildScriptError(t *testing.T, fn func(), wantOp string) {
	t.Helper()
	defer func() {
		r := recover()
		bse, ok := r.(*BuildScriptError)
		if !ok {
			t.Fatalf("expected *BuildScriptError, got %v", r)
		}
		if bse.Package != "strictpkg" {
			t.Errorf("package = %q, want strictpkg", bse.Package)
		}
		if wantOp != "" && bse.Op != wantOp {
			t.Errorf("op = %q, want %q", bse.Op, wantOp)
		}
	}()
	fn()
	t.Fatal("expected fatalScript panic")
}

func newStrictAccessor() *configReader {
	a := newConfigReader(nil, nil)
	a.setStrictOwner("strictpkg")
	return &a
}

func TestStrictAccessorUnknownOption(t *testing.T) {
	a := newStrictAccessor()
	expectBuildScriptError(t, func() { a.Bool("dbgu_enbaled") }, "Bool")
}

func TestStrictAccessorUnknownOptionString(t *testing.T) {
	a := newStrictAccessor()
	expectBuildScriptError(t, func() { a.String("nope") }, "String")
}

func TestStrictAccessorTypeMismatchOnValue(t *testing.T) {
	a := newStrictAccessor()
	declareOptionInMap(a.owner, a.options, "shared_lib").SetType(OptionBool).SetDefault(false)
	a.cfgVals["shared_lib"] = true
	expectBuildScriptError(t, func() { a.String("shared_lib") }, "String")
}

func TestStrictAccessorTypeMismatchEvenWithoutValue(t *testing.T) {
	a := newStrictAccessor()
	declareOptionInMap(a.owner, a.options, "shared_lib").SetType(OptionBool).SetDefault(false)
	expectBuildScriptError(t, func() { a.String("shared_lib") }, "String")
}

func TestStrictAccessorValueTypeMismatch(t *testing.T) {
	a := newStrictAccessor()
	declareOptionInMap(a.owner, a.options, "name").SetType(OptionString).SetDefault("x")
	a.cfgVals["name"] = 42
	expectBuildScriptError(t, func() { a.String("name") }, "String")
}

func TestStrictAccessorIntAcceptsFloat64(t *testing.T) {
	a := newStrictAccessor()
	declareOptionInMap(a.owner, a.options, "n").SetType(OptionInt).SetDefault(4)
	a.cfgVals["n"] = float64(7)
	if got := a.Int("n"); got != 7 {
		t.Errorf("Int = %d, want 7", got)
	}
}

func TestStrictAccessorMatchesNumericCoercion(t *testing.T) {
	a := newStrictAccessor()
	declareOptionInMap(a.owner, a.options, "count").SetType(OptionInt).SetDefault(4)
	a.cfgVals["count"] = float64(4)
	if !a.Matches(Eq("count", 4)) {
		t.Error("Matches(Eq(float64 4, int 4)) should be true after numeric normalization")
	}
	if a.Matches(Eq("count", 5)) {
		t.Error("Matches(Eq(4, 5)) should be false")
	}
}

func TestNonStrictAccessorLenient(t *testing.T) {
	a := newConfigReader(nil, nil)
	if a.Bool("unknown") {
		t.Error("non-strict Bool(unknown) should silently return false")
	}
	if a.String("unknown") != "" {
		t.Error("non-strict String(unknown) should silently return empty")
	}
}

func TestValidateOptionDefaultTypeMismatch(t *testing.T) {
	o := &Option{name: "x"}
	o.SetType(OptionBool).SetDefault("hello")
	if err := ValidateOption(o); err == nil {
		t.Error("string default on bool option should fail validation")
	}

	o2 := &Option{name: "y"}
	o2.SetType(OptionChoice).SetDefault("beta").SetValues("alpha")
	if err := ValidateOption(o2); err == nil {
		t.Error("choice default outside SetValues should fail validation")
	}

	o3 := &Option{name: "z"}
	o3.SetType(OptionInt).SetDefault(3)
	if err := ValidateOption(o3); err != nil {
		t.Errorf("valid int default should pass: %v", err)
	}
}

func TestOptionTypeInference(t *testing.T) {
	b := (&Option{name: "b"}).SetDefault(true)
	if b.Type() != OptionBool {
		t.Errorf("SetDefault(true) type = %v, want OptionBool", b.Type())
	}
	n := (&Option{name: "n"}).SetDefault(42)
	if n.Type() != OptionInt {
		t.Errorf("SetDefault(42) type = %v, want OptionInt", n.Type())
	}
	s := (&Option{name: "s"}).SetDefault("abc")
	if s.Type() != OptionString {
		t.Errorf("SetDefault(\"abc\") type = %v, want OptionString", s.Type())
	}
	c := (&Option{name: "c"}).SetDefault("a").SetValues("a", "b")
	if c.Type() != OptionChoice {
		t.Errorf("SetDefault+SetValues type = %v, want OptionChoice", c.Type())
	}
	c2 := (&Option{name: "c2"}).SetValues("a", "b").SetDefault("a")
	if c2.Type() != OptionChoice {
		t.Errorf("SetValues+SetDefault type = %v, want OptionChoice", c2.Type())
	}
}

func TestNormalizeOptionValueFloat64ToInt(t *testing.T) {
	o := &Option{name: "n"}
	o.SetType(OptionInt)
	got := NormalizeOptionValue(o, float64(9))
	if !reflect.DeepEqual(got, 9) {
		t.Errorf("NormalizeOptionValue = %#v, want int 9", got)
	}
}

func TestConfigContextDoesNotImplementOptionReadersAndAccessorOmitsOption(t *testing.T) {
	var cfgAny any = NewConfigContext("p")
	if _, ok := cfgAny.(interface{ Bool(string) bool }); ok {
		t.Error("ConfigContext must not implement Bool")
	}
	if _, ok := cfgAny.(interface{ String(string) string }); ok {
		t.Error("ConfigContext must not implement String")
	}
	if _, ok := cfgAny.(interface{ Int(string) int }); ok {
		t.Error("ConfigContext must not implement Int")
	}
	if _, ok := cfgAny.(interface{ Matches(Condition) bool }); ok {
		t.Error("ConfigContext must not implement Matches")
	}

	cfgType := reflect.TypeFor[*ConfigContext]()
	for _, forbidden := range []string{
		"Bool", "BoolStr", "String", "Int", "If", "Select",
		"WhenAny", "WhenNot", "Matches", "SetConfigValue", "GetOptions",
		"SetCfgVals", "SetOptions", "MergeGlobals",
	} {
		if _, exists := cfgType.MethodByName(forbidden); exists {
			t.Errorf("*ConfigContext unexpectedly exposes %s", forbidden)
		}
	}

	accType := reflect.TypeFor[*configReader]()
	for _, removed := range []string{"BoolStr", "If", "Select", "When", "WhenNot", "WhenAny"} {
		if _, exists := accType.MethodByName(removed); exists {
			t.Errorf("*configReader unexpectedly exposes removed helper %s", removed)
		}
	}

	for name, typ := range map[string]reflect.Type{
		"*configReader":     accType,
		"*BuildContext":     reflect.TypeFor[*BuildContext](),
		"*DepConfigContext": reflect.TypeFor[*DepConfigContext](),
		"*CleanContext":     reflect.TypeFor[*CleanContext](),
		"*ActionContext":    reflect.TypeFor[*ActionContext](),
	} {
		for _, decl := range []string{"Option", "GlobalOption"} {
			if _, exists := typ.MethodByName(decl); exists {
				t.Errorf("%s unexpectedly exposes %s outside ConfigContext", name, decl)
			}
		}
	}
}
