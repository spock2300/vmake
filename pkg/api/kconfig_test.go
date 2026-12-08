package api

import "testing"

func TestEnsureConfigDelegatesToRuntimeCallback(t *testing.T) {
	ctx := NewBuildContext("fw", nil)
	if ctx.EnsureConfig(t.TempDir()) {
		t.Fatal("nil callback should return false")
	}

	calledDir := ""
	testBindBuildRuntime(ctx, BindRuntimeConfig{
		EnsureConfig: func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
			calledDir = srcDir
			return true, nil
		},
	})
	dir := t.TempDir()
	if !ctx.EnsureConfig(dir) {
		t.Fatal("expected EnsureConfig to return true from callback")
	}
	if calledDir != dir {
		t.Fatalf("calledDir = %q, want %q", calledDir, dir)
	}
}
