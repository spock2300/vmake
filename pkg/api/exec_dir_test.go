package api

import (
	"os"
	"testing"
)

func TestExecInDirUsesScopeWithoutProcessChdir(t *testing.T) {
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	called := false
	scope := func(dir string, fn func()) {
		called = true
		if dir != "/scope-dir" {
			t.Errorf("scope dir = %q, want /scope-dir", dir)
		}
		fn()
	}
	execInDir("//app", "/scope-dir", scope, func() {
		wd, err := os.Getwd()
		if err != nil || wd != before {
			t.Errorf("process cwd changed during scoped callback: %q (want %q), %v", wd, before, err)
		}
	})
	if !called {
		t.Fatal("execInDir did not use the supplied scope")
	}
	if after, err := os.Getwd(); err != nil || after != before {
		t.Fatalf("process cwd changed after scoped callback: %q (want %q), %v", after, before, err)
	}
}
