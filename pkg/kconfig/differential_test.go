package kconfig

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestDifferentialSyntheticTree runs kconfiglib over testdata/synth, which
// exercises constructs the kernel tree does not use. Each case is a .config
// seed; kconfiglib and this package must emit the same bytes.
func TestDifferentialSyntheticTree(t *testing.T) {
	if _, err := exec.LookPath("genconfig"); err != nil {
		t.Skip("genconfig (kconfiglib) is not installed")
	}
	root := mustAbs(t, filepath.Join("testdata", "synth"))
	cases := map[string]string{
		"defaults":    "",
		"values":      "CONFIG_HEXY=0x2000\nCONFIG_NUM=7\n",
		"expressions": "CONFIG_QUOTED_OTHER=y\nCONFIG_QUOTED_BOOL=n\n",
		"imply":       "CONFIG_IMPLIER=y\nCONFIG_IMPLIER_GATED=y\nCONFIG_QUOTED_OTHER=y\n",
		"imply-plain": "CONFIG_IMPLIER_PLAIN=y\nCONFIG_QUOTED_OTHER=y\n",
		"choice-if":   "CONFIG_COND=y\n",
		"string-cmp":  "CONFIG_S2=\"1\"\n",
	}
	for name, seed := range cases {
		t.Run(name, func(t *testing.T) {
			stage := t.TempDir()
			cfg := filepath.Join(stage, "config")
			if err := os.WriteFile(cfg, []byte(seed), 0o644); err != nil {
				t.Fatal(err)
			}
			header := filepath.Join(stage, "config.h")
			configOut := filepath.Join(stage, "config.gni")
			cmd := exec.Command("genconfig", "--header-path", header, "--config-out", configOut,
				filepath.Join(root, "Kconfig"))
			cmd.Env = append(os.Environ(),
				"srctree="+root,
				"CONFIG_="+configPrefix,
				"KCONFIG_CONFIG="+cfg,
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("genconfig: %v\n%s", err, out)
			}
			m := loadSynth(t, seed)
			if got, want := m.Config(), readFile(t, configOut); got != want {
				t.Errorf("config.gni differs from kconfiglib: %s", firstDiff(got, want))
			}
			if got, want := m.Autoconf(), readFile(t, header); got != want {
				t.Errorf("config.h differs from kconfiglib: %s", firstDiff(got, want))
			}
		})
	}
}

func mustAbs(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}
