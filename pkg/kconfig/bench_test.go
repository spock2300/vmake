package kconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func linuxBenchModel(b *testing.B) (*Model, map[string]string) {
	b.Helper()
	tree := os.Getenv("KCONFIG_LINUX_TREE")
	if tree == "" {
		b.Skip("set KCONFIG_LINUX_TREE to a Linux source tree to run this benchmark")
	}
	seed, err := os.ReadFile(filepath.Join(tree, "arch", "x86", "configs", "x86_64_defconfig"))
	if err != nil {
		b.Fatal(err)
	}
	m, err := Load(Inputs{Repo: tree, Env: linuxEnv(tree, "x86_64", "x86"), Seed: seed, Prefix: "CONFIG_", AllowShell: true})
	if err != nil {
		b.Fatal(err)
	}
	return m, ValuesPrefix(m.Config(), "CONFIG_")
}

func BenchmarkLinuxLoad(b *testing.B) {
	tree := os.Getenv("KCONFIG_LINUX_TREE")
	if tree == "" {
		b.Skip("set KCONFIG_LINUX_TREE to a Linux source tree to run this benchmark")
	}
	seed, err := os.ReadFile(filepath.Join(tree, "arch", "x86", "configs", "x86_64_defconfig"))
	if err != nil {
		b.Fatal(err)
	}
	env := linuxEnv(tree, "x86_64", "x86")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Load(Inputs{Repo: tree, Env: env, Seed: seed, Prefix: "CONFIG_", AllowShell: true}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLinuxResetApply(b *testing.B) {
	m, values := linuxBenchModel(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.Reset()
		m.Apply(values)
	}
}

func BenchmarkLinuxApply(b *testing.B) {
	m, values := linuxBenchModel(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.Apply(values)
	}
}

func BenchmarkLinuxItems(b *testing.B) {
	m, _ := linuxBenchModel(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.Items()
	}
}

func BenchmarkLinuxConfig(b *testing.B) {
	m, _ := linuxBenchModel(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.Config()
	}
}
