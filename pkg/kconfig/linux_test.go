package kconfig

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func linuxTree(t *testing.T) string {
	t.Helper()
	tree := os.Getenv("KCONFIG_LINUX_TREE")
	if tree == "" {
		t.Skip("set KCONFIG_LINUX_TREE to a Linux source tree to run this test")
	}
	return tree
}

func linuxEnv(tree, arch, srcarch string) map[string]string {
	return map[string]string{
		"ARCH":          arch,
		"SRCARCH":       srcarch,
		"SUBARCH":       srcarch,
		"srctree":       tree,
		"KERNELVERSION": "6.9.4",
		"CC":            "cc",
		"LD":            "ld",
		"AR":            "ar",
		"NM":            "nm",
		"OBJCOPY":       "objcopy",
		"OBJDUMP":       "objdump",
		"READELF":       "readelf",
		"PAHOLE":        "pahole",
		"RUSTC":         "rustc",
		"BINDGEN":       "bindgen",
		"CLANG_FLAGS":   "",
	}
}

func TestLinuxTreeLoads(t *testing.T) {
	tree := linuxTree(t)
	seed, err := os.ReadFile(filepath.Join(tree, "arch", "x86", "configs", "x86_64_defconfig"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	m, err := Load(Inputs{Repo: tree, Env: linuxEnv(tree, "x86_64", "x86"), Seed: seed, Prefix: "CONFIG_", AllowShell: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("symbols=%d warnings=%d in %s", len(m.defs), len(m.Warnings()), time.Since(start))
	for i, w := range m.Warnings() {
		if i == 10 {
			t.Logf("... %d more warnings", len(m.Warnings())-i)
			break
		}
		t.Logf("warning: %s", w)
	}
}

func TestLinuxTreeMatchesKconfiglib(t *testing.T) {
	tree := linuxTree(t)
	if _, err := exec.LookPath("genconfig"); err != nil {
		t.Skip("genconfig (kconfiglib) is not installed")
	}
	cases := []struct{ name, arch, srcarch, seed string }{
		{"x86_64", "x86_64", "x86", "arch/x86/configs/x86_64_defconfig"},
		{"arm64", "arm64", "arm64", "arch/arm64/configs/defconfig"},
		{"x86_64-empty", "x86_64", "x86", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			linuxDiff(t, tree, tc.arch, tc.srcarch, tc.seed)
		})
	}
}

func linuxDiff(t *testing.T, tree, arch, srcarch, seedName string) {
	var seed []byte
	if seedName != "" {
		var err error
		seed, err = os.ReadFile(filepath.Join(tree, seedName))
		if err != nil {
			t.Fatal(err)
		}
	}
	env := linuxEnv(tree, arch, srcarch)
	start := time.Now()
	m, err := Load(Inputs{Repo: tree, Env: env, Seed: seed, Prefix: "CONFIG_", AllowShell: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("resolved %d symbols in %s", len(m.defs), time.Since(start))

	stage := t.TempDir()
	cfg := filepath.Join(stage, "config")
	if err := os.WriteFile(cfg, seed, 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(stage, "dotconfig")
	cmd := exec.Command("genconfig", "--header-path", filepath.Join(stage, "autoconf.h"),
		"--config-out", out, filepath.Join(tree, "Kconfig"))
	cmd.Env = append(os.Environ(), "CONFIG_=CONFIG_", "KCONFIG_CONFIG="+cfg, "CLANG_FLAGS=")
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("genconfig: %v\n%s", err, msg)
	}
	ref := ValuesPrefix(readFile(t, out), "CONFIG_")

	checked, diffs := 0, 0
	defined := map[string]bool{}
	for _, i := range m.defs {
		s := m.syms[i]
		defined[s.name] = true
		want, ok := ref[s.name]
		if !ok {
			want = defaultText(s.typ)
		}
		got := s.str
		if got == "" {
			got = defaultText(s.typ)
		}
		checked++
		if sameValue(s.typ, got, want) {
			continue
		}
		diffs++
		if diffs <= 25 {
			t.Errorf("%s: got %q, kconfiglib %q", s.name, got, want)
		}
	}
	for name := range ref {
		if !defined[name] {
			diffs++
			if diffs <= 25 {
				t.Errorf("%s: kconfiglib defines it, we do not", name)
			}
		}
	}
	t.Logf("checked %d symbols, %d differences", checked, diffs)
	if diffs != 0 {
		t.Fatalf("%d of %d symbols differ", diffs, checked)
	}
}

func TestLinuxResetApplyMatchesLoad(t *testing.T) {
	tree := linuxTree(t)
	seed, err := os.ReadFile(filepath.Join(tree, "arch", "x86", "configs", "x86_64_defconfig"))
	if err != nil {
		t.Fatal(err)
	}
	env := linuxEnv(tree, "x86_64", "x86")
	m, err := Load(Inputs{Repo: tree, Env: env, Seed: seed, Prefix: "CONFIG_", AllowShell: true})
	if err != nil {
		t.Fatal(err)
	}
	want := m.Config()
	values := ValuesPrefix(want, "CONFIG_")
	m.Reset()
	m.Apply(values)
	if got := m.Config(); got != want {
		t.Error("Reset+Apply does not reproduce the Load result")
	}
}

func defaultText(t Type) string {
	switch t {
	case Bool, Tristate:
		return "n"
	}
	return ""
}

func sameValue(t Type, got, want string) bool {
	if got == want {
		return true
	}
	if got == "" || want == "" {
		return false
	}
	switch t {
	case Int:
		gn, gerr := strconv.ParseInt(got, 10, 64)
		wn, werr := strconv.ParseInt(want, 10, 64)
		return gerr == nil && werr == nil && gn == wn
	case Hex:
		gn, gerr := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(got, "0x"), "0X"), 16, 64)
		wn, werr := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(want, "0x"), "0X"), 16, 64)
		return gerr == nil && werr == nil && gn == wn
	}
	return false
}
