package api

import (
	"errors"
	"strings"
	"testing"
)

func crossOptionAccessor(t *testing.T) *configReader {
	t.Helper()
	a := newStrictAccessor()
	a.setConfigLookup(func(pkg, name string) (any, *Option, error) {
		if pkg != "//firmware" && pkg != "//" {
			return nil, nil, errors.New("unknown package " + pkg)
		}
		switch name {
		case "graphics_accel":
			return true, (&Option{name: "graphics_accel"}).SetType(OptionBool).SetDefault(false), nil
		case "graphics_test":
			return "none", (&Option{name: "graphics_test"}).SetType(OptionChoice).
				SetDefault("none").SetValues("none", "basic"), nil
		case "count":
			return float64(3), (&Option{name: "count"}).SetType(OptionInt).SetDefault(0), nil
		case "global":
			return "x", (&Option{name: "global", isGlobal: true}).SetType(OptionString).SetDefault(""), nil
		}
		return nil, nil, nil
	})
	return a
}

func TestCrossPackageReads(t *testing.T) {
	a := crossOptionAccessor(t)

	if !a.Bool("//firmware:graphics_accel") {
		t.Error("Bool cross read = false, want true")
	}
	if !a.Bool("//:graphics_accel") {
		t.Error("Bool root cross read = false, want true")
	}
	if got := a.String("//firmware:graphics_test"); got != "none" {
		t.Errorf("String cross read = %q, want none", got)
	}
	if got := a.Int("//firmware:count"); got != 3 {
		t.Errorf("Int cross read = %d, want 3", got)
	}
	if got := a.String("//firmware:global"); got != "x" {
		t.Errorf("global cross read = %q, want x", got)
	}
}

func TestCrossPackageRemotePackageName(t *testing.T) {
	a := newStrictAccessor()
	a.setConfigLookup(func(pkg, name string) (any, *Option, error) {
		if pkg != "official/firmware" || name != "graphics_accel" {
			return nil, nil, nil
		}
		return true, (&Option{name: "graphics_accel"}).SetType(OptionBool).SetDefault(false), nil
	})
	if !a.Bool("official/firmware:graphics_accel") {
		t.Error("remote package cross read = false, want true")
	}
}

func TestCrossPackageReadErrors(t *testing.T) {
	t.Run("lookup phases", func(t *testing.T) {
		dir := t.TempDir()
		pkg := NewPackage().setName("//app")
		pkg.OnClean(func(ctx *CleanContext) { ctx.Bool("//firmware:x") })
		err := BindEvalClean(BindLifecycleInput{
			Facts: BindPhaseFacts{
				Phase:    BindPhaseClean,
				Name:     "//app",
				Package:  pkg,
				Dirs:     PkgDirs{SourceDir: dir, BuildDir: dir},
				Platform: Platform{OS: "none"},
			},
		})
		if err == nil || !strings.Contains(err.Error(), "OnConfigureDeps") || !strings.Contains(err.Error(), "OnBuild") {
			t.Fatalf("expected both cross-package read phases, got %v", err)
		}
	})

	t.Run("lookup error", func(t *testing.T) {
		a := newStrictAccessor()
		a.setConfigLookup(func(string, string) (any, *Option, error) {
			return nil, nil, errors.New("boom")
		})
		expectBuildScriptError(t, func() { a.Bool("//firmware:x") }, "Bool")
	})

	t.Run("unknown option", func(t *testing.T) {
		a := newStrictAccessor()
		a.setConfigLookup(func(string, string) (any, *Option, error) {
			return nil, nil, nil
		})
		expectBuildScriptError(t, func() { a.Bool("//firmware:x") }, "Bool")
	})

	t.Run("type mismatch", func(t *testing.T) {
		a := crossOptionAccessor(t)
		expectBuildScriptError(t, func() { a.String("//firmware:graphics_accel") }, "String")
	})

	t.Run("malformed package", func(t *testing.T) {
		a := crossOptionAccessor(t)
		expectBuildScriptError(t, func() { a.Bool(":graphics_accel") }, "Bool")
		expectBuildScriptError(t, func() { a.Bool("bare:graphics_accel") }, "Bool")
	})

	t.Run("malformed option", func(t *testing.T) {
		a := crossOptionAccessor(t)
		expectBuildScriptError(t, func() { a.Bool("//firmware:") }, "Bool")
		expectBuildScriptError(t, func() { a.Bool("//firmware:a:b") }, "Bool")
	})
}

func TestCrossPackageLenientAccessor(t *testing.T) {
	a := newConfigReader(nil, nil)
	a.lenientCross = true
	if a.Bool("//firmware:graphics_accel") {
		t.Error("lenient cross Bool = true, want false")
	}
	if got := a.String("//firmware:graphics_test"); got != "" {
		t.Errorf("lenient cross String = %q, want empty", got)
	}
	if got := a.Int("//firmware:count"); got != 0 {
		t.Errorf("lenient cross Int = %d, want 0", got)
	}
}

func TestCrossPackageSeparatorNameRejected(t *testing.T) {
	a := newStrictAccessor()
	expectBuildScriptError(t, func() { a.declareOption("a/b") }, "Option")
	expectBuildScriptError(t, func() { a.declareOption("a:b") }, "Option")

	ctx := NewConfigContext("strictpkg")
	expectBuildScriptError(t, func() { ctx.Option("a/b") }, "Option")
	expectBuildScriptError(t, func() { ctx.Option("a:b") }, "Option")
	expectBuildScriptError(t, func() { ctx.GlobalOption("a/b") }, "Option")
	expectBuildScriptError(t, func() { ctx.GlobalOption("a:b") }, "Option")
}

func TestValidateOptionRejectsSeparators(t *testing.T) {
	if err := ValidateOption(&Option{name: "a/b"}); err == nil {
		t.Error("ValidateOption should reject option names containing '/'")
	}
	if err := ValidateOption(&Option{name: "a:b"}); err == nil {
		t.Error("ValidateOption should reject option names containing ':'")
	}
}
