package kconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	vlog "github.com/spock2300/vmake/pkg/log"
)

func TestExpressions(t *testing.T) {
	m := &Model{byName: map[string]int{}}
	for name, tri := range map[string]tristate{"A": triY, "B": triN, "C": triY, "N": triN} {
		m.byName[name] = len(m.syms)
		m.syms = append(m.syms, symbol{name: name, typ: Bool, tri: tri, str: tri.String(), defined: true, choice: -1})
	}
	cases := []struct {
		expr string
		want tristate
	}{
		{"A", triY},
		{"N", triN},
		{"!N", triY},
		{"! A", triN},
		{"A && C", triY},
		{"A && B", triN},
		{"B || C", triY},
		{"A || B", triY},
		{"A && !B", triY},
		{"!(A && B)", triY},
		{"A = y", triY},
		{"A != y", triN},
		{"N != y", triY},
		{"UNDEFINED", triN},
		{"UNDEFINED || A", triY},
	}
	for _, tc := range cases {
		e, err := m.parseExpr(tc.expr)
		if err != nil {
			t.Fatalf("%q: %v", tc.expr, err)
		}
		if got := m.evalTri(e); got != tc.want {
			t.Errorf("%q = %d, want %d", tc.expr, got, tc.want)
		}
	}
}

func symOf(t *testing.T, m *Model, name string) *symbol {
	t.Helper()
	i := m.symIdx(name)
	if i < 0 {
		t.Fatalf("symbol %s was not parsed", name)
	}
	return &m.syms[i]
}

func TestLoadRejectsMissingRepo(t *testing.T) {
	if _, err := Load(Inputs{}); err == nil {
		t.Error("Load without a repo should fail")
	}
	if _, err := Load(Inputs{Repo: filepath.Join("testdata", "nope")}); err == nil {
		t.Error("Load on a missing tree should fail")
	}
}

func TestInfoUsesDiagnosticOutput(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Kconfig"), []byte("$(info,progress 50%)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	vlog.SetErrorOutput(&stderr)
	defer vlog.SetErrorOutput(nil)
	if _, err := Load(Inputs{Repo: dir}); err != nil {
		t.Fatal(err)
	}
	if stderr.String() != "progress 50%\n" {
		t.Fatalf("info diagnostic = %q", stderr.String())
	}
}

func TestMissingMandatorySourceFails(t *testing.T) {
	dir := t.TempDir()
	kconfig := "source \"drivers/hdf_core/Kconfig\"\n"
	if err := os.WriteFile(filepath.Join(dir, "Kconfig"), []byte(kconfig), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(Inputs{Repo: dir}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("Load err = %v, want missing source error", err)
	}
	optional := "osource \"drivers/hdf_core/Kconfig\"\n"
	if err := os.WriteFile(filepath.Join(dir, "Kconfig"), []byte(optional), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(Inputs{Repo: dir}); err != nil {
		t.Fatalf("osource err = %v, want nil", err)
	}
}
