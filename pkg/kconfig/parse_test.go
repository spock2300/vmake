package kconfig

import (
	"path/filepath"
	"testing"
)

func TestExpressions(t *testing.T) {
	m := &Model{byName: map[string]int{}}
	for name, tri := range map[string]int{"A": 2, "B": 0, "C": 2, "N": 0} {
		m.byName[name] = len(m.syms)
		m.syms = append(m.syms, Symbol{Name: name, Type: Bool, tri: tri, str: itoa(tri), defined: true, choice: -1})
	}
	cases := []struct {
		expr string
		want int
	}{
		{"A", 2},
		{"N", 0},
		{"!N", 2},
		{"! A", 0},
		{"A && C", 2},
		{"A && B", 0},
		{"B || C", 2},
		{"A || B", 2},
		{"A && !B", 2},
		{"!(A && B)", 2},
		{"A = y", 2},
		{"A != y", 0},
		{"N != y", 2},
		{"UNDEFINED", 0},
		{"UNDEFINED || A", 2},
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

// symOf returns the internal symbol record for a name, for white-box assertions.
func symOf(t *testing.T, m *Model, name string) *Symbol {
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
