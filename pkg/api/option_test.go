package api

import (
	"reflect"
	"testing"
)

func TestOptionDefaults(t *testing.T) {
	o := &Option{name: "feature"}
	if o.Name() != "feature" {
		t.Errorf("Name = %q", o.Name())
	}
	if o.IsGlobal() {
		t.Error("new option should not be global")
	}
}

func TestOptionFluent(t *testing.T) {
	o := (&Option{name: "opt"}).
		SetType(OptionBool).
		SetDefault(true).
		SetDescription("desc").
		SetValues("a", "b").
		SetGroup("Global")

	if o.Type() != OptionBool {
		t.Errorf("Type = %v, want OptionBool", o.Type())
	}
	if o.Default() != true {
		t.Errorf("Default = %v, want true", o.Default())
	}
	if o.Description() != "desc" {
		t.Errorf("Description = %q", o.Description())
	}
	if !reflect.DeepEqual(o.Values(), []string{"a", "b"}) {
		t.Errorf("Values = %v", o.Values())
	}
	if !o.IsGlobal() {
		t.Error("option should be global after SetGroup(Global)")
	}
}

func TestOptionOnApplyStored(t *testing.T) {
	called := false
	fn := func(ctx *ConfigContext, val any) {
		called = true
	}
	o := (&Option{name: "x"}).SetOnApply(fn)
	if o.OnApply() == nil {
		t.Fatal("OnApply should not be nil")
	}
	o.OnApply()(nil, true)
	if !called {
		t.Error("OnApply callback not invoked")
	}
}

func TestOptionShowIfAndRange(t *testing.T) {
	o := (&Option{name: "x"}).SetShowIf(Enabled("flag"))
	cond, ok := o.ShowIf()
	if !ok {
		t.Fatal("ShowIf should report ok=true")
	}
	res, err := BindCondition(cond, map[string]any{"flag": true}, nil)
	if err != nil || !res.Matched {
		t.Fatalf("BindCondition(ShowIf) = (%+v, %v), want matched=true", res, err)
	}

	r := (&Option{name: "volumes"}).SetDefault(1).SetRange(1, 8)
	if r.Type() != OptionInt {
		t.Fatalf("SetRange option type = %v, want int", r.Type())
	}
	if min, max, ok := r.Range(); !ok || min != 1 || max != 8 {
		t.Fatalf("Range() = (%d, %d, %v), want (1, 8, true)", min, max, ok)
	}
	if err := ValidateOption(r); err != nil {
		t.Fatalf("ValidateOption(valid range): %v", err)
	}
	if err := ValidateOptionValue(r, 8); err != nil {
		t.Fatalf("ValidateOptionValue(8): %v", err)
	}
	if err := ValidateOptionValue(r, 0); err == nil {
		t.Fatal("ValidateOptionValue(0) should fail for range [1, 8]")
	}
	if err := ValidateOptionValue(r, 9); err == nil {
		t.Fatal("ValidateOptionValue(9) should fail for range [1, 8]")
	}
	badDefault := (&Option{name: "bad"}).SetDefault(16).SetRange(1, 8)
	if err := ValidateOption(badDefault); err == nil {
		t.Fatal("ValidateOption should reject out-of-range default")
	}
}

func TestOptionTypeString(t *testing.T) {
	tests := []struct {
		t    OptionType
		want string
	}{
		{OptionBool, "bool"},
		{OptionString, "string"},
		{OptionInt, "int"},
		{OptionChoice, "choice"},
		{OptionType(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.t.String(); got != tt.want {
			t.Errorf("OptionType(%d).String() = %q, want %q", tt.t, got, tt.want)
		}
	}
}
