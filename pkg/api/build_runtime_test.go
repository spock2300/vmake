package api

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/buildruntime"
)

func TestBuildRuntimeBindingCopiesBudget(t *testing.T) {
	ctx := NewBuildContext("demo", nil)
	budget := &buildruntime.Budget{Jobs: 2}
	if err := BindBuildContextRuntimeBudget(ctx, budget, nil); err != nil {
		t.Fatal(err)
	}
	budget.Jobs = 20
	if ctx.env.executionBudget().Jobs != 2 {
		t.Fatal("caller changed a build context's bound budget")
	}
	for _, invalid := range []*buildruntime.Budget{nil, {}, {Jobs: -1}} {
		if err := BindBuildContextRuntimeBudget(ctx, invalid, nil); err == nil {
			t.Fatalf("accepted invalid budget %+v", invalid)
		}
	}
	if err := BindBuildContextRuntimeBudget(nil, budget, nil); err == nil {
		t.Fatal("accepted nil build context")
	}
}

func TestMakeExecutesWithBoundBudget(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip(err)
	}
	if runtime.GOOS == "darwin" {
		t.Skip("Apple GNU make 3.81 reports jobserver MAKEFLAGS without the job count")
	}
	for _, key := range []string{"MAKEFLAGS", "MFLAGS", "GNUMAKEFLAGS"} {
		t.Setenv(key, "")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("all:\n\t@echo \"$(MAKEFLAGS)\" > parallel.txt\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ctx := NewBuildContext("demo", nil)
	BindBuildContextRuntime(ctx, BindRuntimeConfig{
		Dirs:   PkgDirs{BuildDir: dir},
		Budget: &buildruntime.Budget{Jobs: 3},
	})
	for _, args := range [][]string{nil, {"-j2"}} {
		if err := ctx.Make(args...); err != nil {
			t.Fatal(err)
		}
		want := "-j3"
		if len(args) > 0 {
			want = "-j2"
		}
		data, err := os.ReadFile(filepath.Join(dir, "parallel.txt"))
		if err != nil || !strings.Contains(string(data), want) {
			t.Fatalf("MAKEFLAGS = %q, %v; want %s", data, err, want)
		}
	}
	t.Setenv("MAKEFLAGS", "-j2")
	if err := ctx.Make(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "parallel.txt"))
	if err != nil || !strings.Contains(string(data), "-j2") || strings.Contains(string(data), "-j3") {
		t.Fatalf("MAKEFLAGS = %q, %v; want -j2", data, err)
	}
	if os.Getenv("MAKEFLAGS") != "-j2" {
		t.Fatal("helper changed process environment")
	}
}
