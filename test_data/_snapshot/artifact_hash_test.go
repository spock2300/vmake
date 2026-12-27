package snapshot

import (
	"bytes"
	"debug/elf"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func digestIdentity(data []byte) (string, error) {
	digest, _, err := artifactDigest(data, func(raw []byte) []byte { return raw })
	return digest, err
}

func compileFixture(t *testing.T, dir, source string) []byte {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(dir, "main.c")
	if err := os.WriteFile(sourcePath, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "app")
	if out, err := exec.Command("cc", "-O0", "-g", "-o", output, sourcePath).CombinedOutput(); err != nil {
		t.Fatalf("compile fixture: %v\n%s", err, out)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func mutateELFSection(t *testing.T, data []byte, names ...string) ([]byte, bool) {
	t.Helper()
	ef, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		section := ef.Section(name)
		if section == nil || section.Size == 0 || section.Offset == 0 {
			continue
		}
		mutated := append([]byte(nil), data...)
		mutated[section.Offset+(section.Size/2)] ^= 0x01
		return mutated, true
	}
	return data, false
}

func TestCanonicalELFDissectsPathCompilerMetadataAndSymbols(t *testing.T) {
	if _, err := exec.LookPath("cc"); err != nil {
		t.Skip("cc is not available")
	}
	source := "#include <stdio.h>\nint main(void) { puts(\"hello\"); return 0; }\n"
	first := compileFixture(t, filepath.Join(t.TempDir(), "short"), source)
	second := compileFixture(t, filepath.Join(t.TempDir(), strings.Repeat("long-path-", 8)), source)
	firstDigest, err := digestIdentity(first)
	if err != nil {
		t.Fatal(err)
	}
	secondDigest, err := digestIdentity(second)
	if err != nil {
		t.Fatal(err)
	}
	if firstDigest != secondDigest {
		t.Fatalf("canonical ELF digest depends on checkout path: %s != %s", firstDigest, secondDigest)
	}

	mutated, ok := mutateELFSection(t, first, ".debug_str", ".debug_line", ".comment", ".note.gnu.build-id")
	if !ok {
		t.Skip("compiled fixture has no mutable metadata section")
	}
	metadataDigest, err := digestIdentity(mutated)
	if err != nil {
		t.Fatal(err)
	}
	if metadataDigest != firstDigest {
		t.Fatalf("metadata mutation changed canonical digest: %s != %s", metadataDigest, firstDigest)
	}

	withExtraSymbol := compileFixture(t, filepath.Join(t.TempDir(), "extra"), source+"int extra_symbol(void) { return 42; }\n")
	extraDigest, err := digestIdentity(withExtraSymbol)
	if err != nil {
		t.Fatal(err)
	}
	if extraDigest == firstDigest {
		t.Fatal("canonical ELF digest ignored a new exported symbol")
	}

	header := append([]byte(nil), first...)
	header[16] ^= 0x01
	headerDigest, err := digestIdentity(header)
	if err != nil {
		t.Fatal(err)
	}
	if headerDigest == firstDigest {
		t.Fatal("canonical ELF digest ignored the ELF type header")
	}
}

func TestProjectSourceHashTracksSourceChanges(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "build"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "build", "ignored.o"), []byte("generated"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"linux/arch/dts", "uboot"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(rel)), 0755); err != nil {
			t.Fatal(err)
		}
	}
	before := projectSourceHash(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "build", "other.o"), []byte("generated"), 0644); err != nil {
		t.Fatal(err)
	}
	if after := projectSourceHash(t, dir); after != before {
		t.Fatal("source hash changed for generated build output")
	}
	for _, rel := range []string{
		"linux/.config",
		"linux/.config.old",
		"linux/vmlinux",
		"linux/zImage",
		"linux/arch/dts/board.dtb",
		"linux/arch/dts/_gen_dtb",
		"uboot/.config",
		"uboot/u-boot.bin",
	} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("generated"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if after := projectSourceHash(t, dir); after != before {
		t.Fatal("source hash changed for generated firmware output")
	}
	if err := os.WriteFile(filepath.Join(dir, "build.go"), []byte("package main\n// edited\n"), 0644); err != nil {
		t.Fatal(err)
	}
	after := projectSourceHash(t, dir)
	if after == before {
		t.Fatal("source hash ignored a source edit")
	}
	if len(after) != len(hex.EncodeToString(make([]byte, 32))) {
		t.Fatalf("unexpected source hash length %d", len(after))
	}
}

func TestProjectSourceHashNormalizesPermissions(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "build.go")
	if err := os.WriteFile(source, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	base := projectSourceHash(t, dir)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(source, 0664); err != nil {
			t.Fatal(err)
		}
		if got := projectSourceHash(t, dir); got != base {
			t.Fatal("source hash changed between 0644 and 0664 permissions")
		}
		if err := os.Chmod(source, 0755); err != nil {
			t.Fatal(err)
		}
		executable := projectSourceHash(t, dir)
		if executable == base {
			t.Fatal("source hash ignored the executable bit")
		}
		if err := os.Chmod(source, 0775); err != nil {
			t.Fatal(err)
		}
		if got := projectSourceHash(t, dir); got != executable {
			t.Fatal("executable source hash depended on group/other write bits")
		}
		if err := os.Chmod(source, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(source, []byte("package main\n// edited\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := projectSourceHash(t, dir); got == base {
		t.Fatal("source hash ignored a content edit")
	}
}

func TestProjectSourceHashTracksSymlinkTargets(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"one", "two"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "current")
	if err := os.Symlink("one", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	before := projectSourceHash(t, dir)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("two", link); err != nil {
		t.Fatal(err)
	}
	if after := projectSourceHash(t, dir); after == before {
		t.Fatal("source hash ignored a symlink target change")
	}
}

func TestGitWorktreeAncestorDetectsGitFileAndDirectory(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "work", "tmp")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	ancestor, err := gitWorktreeAncestor(dir)
	if err != nil || ancestor != "" {
		t.Fatalf("clean ancestor = %q, %v", ancestor, err)
	}
	marker := filepath.Join(base, ".git")
	if err := os.WriteFile(marker, []byte("gitdir: /elsewhere\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ancestor, err = gitWorktreeAncestor(dir)
	if err != nil || ancestor != base {
		t.Fatalf(".git file ancestor = %q, %v; want %q", ancestor, err, base)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0755); err != nil {
		t.Fatal(err)
	}
	ancestor, err = gitWorktreeAncestor(dir)
	if err != nil || ancestor != base {
		t.Fatalf(".git directory ancestor = %q, %v; want %q", ancestor, err, base)
	}
}

func TestCleanProjectRemovesGeneratedFirmwareOutputs(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"vmake.json",
		"linux/build.go",
		"linux/.config",
		"linux/.config.old",
		"linux/vmlinux",
		"linux/zImage",
		"linux/arch/dts/board.dtb",
		"linux/arch/dts/_gen_dtb",
		"uboot/.config",
		"uboot/u-boot.bin",
	}
	for _, rel := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(rel), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := cleanProject(dir); err != nil {
		t.Fatal(err)
	}
	for _, rel := range files[:2] {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("cleanProject removed source file %s: %v", rel, err)
		}
	}
	for _, rel := range files[2:] {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("cleanProject left generated file %s (err=%v)", rel, err)
		}
	}
}

func TestNormalizeBytesCanonicalizesCrossRootCompileCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX path layout check")
	}
	makePayload := func(root, vmakeHome string) []byte {
		recipeDir := filepath.Join(vmakeHome, "repos", "official", "packages", "t", "tinyexpr")
		srcFile := filepath.Join(root, "test_data", "11_with_tinyexpr", ".vmake_deps", "src", "official", "tinyexpr", "src", "tinyexpr.c")
		relSrc, err := filepath.Rel(recipeDir, srcFile)
		if err != nil {
			t.Fatal(err)
		}
		relSlash := filepath.ToSlash(relSrc)
		raw := "[\n  {\n    \"directory\": \"" + recipeDir + "\",\n" +
			"    \"command\": \"/usr/bin/gcc -c " + relSlash + "\",\n" +
			"    \"arguments\": [\n      \"/usr/bin/gcc\",\n      \"-c\",\n      \"" + relSlash + "\"\n    ],\n" +
			"    \"file\": \"" + srcFile + "\"\n  }\n]"
		return normalizeBytes([]byte(raw), root, runEnv{
			vmakeHome: vmakeHome,
			home:      filepath.Join(filepath.Dir(vmakeHome), "home"),
		})
	}

	gotTmp := makePayload("/home/spock/git/vmake", "/tmp/TestSnap/001/vmake-home")
	gotDeepTmp := makePayload("/home/spock/git/vmake", "/tmp/sandbox/nested/TestSnap/001/vmake-home")
	gotCI := makePayload("/home/runner/work/vmake/vmake", "/home/runner/work/_temp/TestSnap/001/vmake-home")

	if !bytes.Equal(gotTmp, gotDeepTmp) {
		t.Fatalf("normalized compile_commands differs by TMPDIR depth:\n--- /tmp\n%s\n--- deep\n%s", gotTmp, gotDeepTmp)
	}
	if !bytes.Equal(gotTmp, gotCI) {
		t.Fatalf("normalized compile_commands differs under shared-prefix RUNNER_TEMP:\n--- /tmp\n%s\n--- ci\n%s", gotTmp, gotCI)
	}
}
