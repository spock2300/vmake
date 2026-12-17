package api

import "testing"

func TestKConfigResultIsAttachedAndRead(t *testing.T) {
	ctx := NewBuildContext("pkg", nil)
	if _, ok := ctx.KConfigResult("pkg"); ok {
		t.Error("a fresh context already has a result")
	}
	BindBuildContextSetKConfigResult(ctx, "pkg", &KConfigResult{Values: map[string]string{"A": "y"}})
	got, ok := ctx.KConfigResult("pkg")
	if !ok || got.Values["A"] != "y" {
		t.Fatalf("KConfigResult = %+v, %v", got, ok)
	}
}

func TestKConfigRenderTextWithoutHook(t *testing.T) {
	entry := &KConfigEntry{}
	if got := BindKConfigHooks(entry).RenderText(nil, "text"); got.Text != "text" {
		t.Errorf("RenderText = %q, want text", got.Text)
	}
}
