package tui

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unsafe"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
)

func TestExternalMenuconfigCapturesAndRestores(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	m, _ := buildMultiUnitTestModel(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "selected.config")
	if err := os.WriteFile(path, []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"boot", "app"} {
		m.sess().SelectScope(i)
		u := m.ed()
		u.SetKConfigText("//sdk", "draft")
		entry := (&api.KConfigEntry{}).SetSrcDir(dir).SetConfigPath("selected.config").SetMenuconfigCmd("sh", "-c", `set -eu
[ "$KCONFIG_CONFIG" = "$PWD/selected.config" ]
[ "$(cat selected.config)" = draft ]
read input
printf %s "$input" >&2
printf %s "$1"
printf %s "$1" > selected.config`, "menu", name)
		in := u.KConfigInput("//sdk")
		e, err := kconfig.NewExternalEditor(m.workDir, entry, m.workDir, toKConfigStageInput(in), fixedMake("unused"))
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		e.SetStdin(strings.NewReader("terminal\n"))
		e.SetStderr(&stderr)
		e.SetStdout(&stdout)
		if err := e.Run(); err != nil || stdout.String() != name || stderr.String() != "terminal" {
			t.Fatalf("run: %v %q %q", err, stdout.String(), stderr.String())
		}
		m.sess().SelectScope(1 - i)
		m.Update(menuconfigDone{unit: name, pkgName: "//sdk", input: in, text: e.Text()})
		if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
			t.Fatalf("disk: %q %v", data, err)
		}
	}
	for _, name := range []string{"boot", "app"} {
		if got := m.sess().Scope(name).KConfigTextFor("//sdk"); got != name {
			t.Errorf("%s got %q", name, got)
		}
	}
}

func TestExternalMenuconfigRejectsFailedOrMissingResults(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	for _, tc := range []struct {
		name, script string
		unchanged    bool
	}{
		{"nonzero", `echo partial > "$KCONFIG_CONFIG"; exit 7`, false},
		{"interrupted", `echo partial > "$KCONFIG_CONFIG"; kill -INT $$`, false},
		{"removed", `rm "$KCONFIG_CONFIG"`, false},
		{"ignored", `echo ignored > .config`, false},
		{"unchanged", `test -s "$KCONFIG_CONFIG"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "custom.config")
			if tc.name != "ignored" {
				if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			entry := (&api.KConfigEntry{}).SetSrcDir(root).SetConfigPath("custom.config").SetMenuconfigCmd("sh", "-c", tc.script)
			e, err := kconfig.NewExternalEditor(root, entry, root, kconfig.StageInput{}, fixedMake("unused"))
			if err != nil {
				t.Fatal(err)
			}
			err = e.Run()
			if (err == nil) != tc.unchanged || e.Text() != "" {
				t.Fatalf("result %q error %v", e.Text(), err)
			}
			data, err := os.ReadFile(path)
			if tc.name == "ignored" {
				if !os.IsNotExist(err) {
					t.Fatal("created missing file")
				}
			} else if err != nil || string(data) != "original" {
				t.Fatal(string(data), err)
			}
		})
	}
}

func TestMenuconfigProcessPreservesCommandAndArguments(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "source directory")
	program := filepath.Join(t.TempDir(), "tool directory", "menuconfig.exe")
	entry := (&api.KConfigEntry{}).SetSrcDir(dir).SetMenuconfigCmd(program, "--config", "config file")
	cmd, err := kconfig.MenuconfigCommand(entry, "unused", fixedMake("unused-make"))
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != program || cmd.Dir != dir || !slices.Equal(cmd.Args, []string{program, "--config", "config file"}) {
		t.Fatalf("command = %q %q, dir=%q", cmd.Path, cmd.Args, cmd.Dir)
	}
	cmd, err = kconfig.MenuconfigCommand(&api.KConfigEntry{}, dir, fixedMake(program))
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Dir != dir || !slices.Equal(cmd.Args, []string{program, "menuconfig"}) {
		t.Fatalf("default command = %q, dir=%q", cmd.Args, cmd.Dir)
	}
}

func TestBuiltinSwitchedPresetUsesProtectedGeneration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX make fixture")
	}
	dir := t.TempDir()
	entry := writeKConfigTestEntryIn(t, dir, defaultKConfigSchema).AddPreset("new")
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("new:\n\t@echo CONFIG_NET=n > .config\n"), 0644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".config")
	if err := os.WriteFile(path, []byte("CONFIG_NET=y\n"), 0644); err != nil {
		t.Fatal(err)
	}
	m := kconfigTestModel(t, entry, &config.ConfigFile{})
	m.workDir = dir
	m.selectPreset("new")
	if !m.openKConfig("linux") || m.kconfig == nil || m.kconfig.values["NET"] != "n" {
		t.Fatalf("preset did not load: %v", m.menuconfigErr)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "CONFIG_NET=y\n" {
		t.Fatal(string(data), err)
	}
}

func TestPresetIgnoringCustomConfigCannotReuseOldText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX make fixture")
	}
	dir := t.TempDir()
	entry := writeKConfigTestEntryIn(t, dir, defaultKConfigSchema).SetConfigPath("custom.config").AddPreset("new")
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("new:\n\t@echo CONFIG_NET=n > .config\n"), 0644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "custom.config")
	if err := os.WriteFile(path, []byte("CONFIG_NET=y\n"), 0644); err != nil {
		t.Fatal(err)
	}
	m := kconfigTestModel(t, entry, &config.ConfigFile{})
	m.workDir = dir
	m.selectPreset("new")
	m.openKConfig("linux")
	if m.kconfig != nil || m.menuconfigErr == nil {
		t.Fatal("read old custom.config after make ignored KCONFIG_CONFIG")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "CONFIG_NET=y\n" {
		t.Fatal(string(data), err)
	}
}

func TestSwitchedPresetDoesNotReuseOldDisk(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, ".config")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	entry := (&api.KConfigEntry{}).SetSrcDir(dir).SetConfigPath(".config")
	err := kconfig.StageEdit(entry, dir, kconfig.StageInput{Preset: "new", ForcePreset: true}, fixedMake(filepath.Join(dir, "absent")))
	if err == nil {
		t.Fatal("old disk skipped generation of switched preset")
	}
}

func TestEnsureConfigUsesSelectedMakeInsteadOfMenuconfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX test executable")
	}
	dir := filepath.Join(t.TempDir(), "source directory")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	makePath := filepath.Join(t.TempDir(), "selected make")
	program := "#!/bin/sh\n[ \"$1\" = -C ] || exit 11\n[ \"$3\" = selected_defconfig ] || exit 12\n[ \"$#\" = 3 ] || exit 13\nprintf 'CONFIG_TEST=n\\n' > \"$2/.config\"\n"
	if err := os.WriteFile(makePath, []byte(program), 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, ".config")
	if err := os.WriteFile(configPath, nil, 0644); err != nil {
		t.Fatal(err)
	}
	entry := (&api.KConfigEntry{}).SetSrcDir(dir).SetConfigPath(".config").SetDefaultPreset("selected_defconfig").SetMenuconfigCmd("not-the-make-program", "menuconfig").SetKConfigPatches(map[string]string{"CONFIG_TEST=n": "CONFIG_TEST=y"})
	if err := kconfig.StageEdit(entry, dir, kconfig.StageInput{}, fixedMake(makePath)); err != nil {
		t.Fatalf("ensure config: %+v", err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil || string(data) != "CONFIG_TEST=y\n" {
		t.Fatalf("config = %q, %v", data, err)
	}
}

func TestEnsureConfigFailureIncludesCommand(t *testing.T) {
	program := filepath.Join(t.TempDir(), "missing make")
	entry := (&api.KConfigEntry{}).SetConfigPath(".config").SetDefaultPreset("project_defconfig")
	err := kconfig.StageEdit(entry, t.TempDir(), kconfig.StageInput{}, fixedMake(program))
	if err == nil || !strings.Contains(err.Error(), "missing make") || !strings.Contains(err.Error(), "project_defconfig") {
		t.Fatalf("error = %v", err)
	}
}

func fixedMake(program string) kconfig.MakeResolver {
	return func() (string, error) { return program, nil }
}

func TestMakeIsResolvedOnlyForPresetOrDefaultMenuconfig(t *testing.T) {
	for _, test := range []struct {
		name, config, preset string
		custom               bool
		ensureNeedsMake      bool
	}{
		{"configured-custom", "CONFIG_TEST=y", "selected_defconfig", true, false},
		{"missing-custom-no-preset", "missing", "", true, false},
		{"missing-custom-preset", "missing", "selected_defconfig", true, true},
		{"empty-custom-preset", "", "selected_defconfig", true, true},
		{"configured-default", "CONFIG_TEST=y", "", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			if test.config != "missing" {
				if err := os.WriteFile(filepath.Join(dir, ".config"), []byte(test.config), 0644); err != nil {
					t.Fatal(err)
				}
			}
			entry := (&api.KConfigEntry{}).SetSrcDir(dir).SetConfigPath(".config").SetDefaultPreset(test.preset)
			if test.custom {
				entry.SetMenuconfigCmd("custom-menuconfig", "--config", ".config")
			}
			calls := 0
			missingMake := errors.New("selected make unavailable")
			resolve := func() (string, error) { calls++; return "", missingMake }
			err := kconfig.StageEdit(entry, dir, kconfig.StageInput{}, resolve)
			if errors.Is(err, missingMake) != test.ensureNeedsMake || (calls > 0) != test.ensureNeedsMake {
				t.Fatalf("ensure = %+v, make lookups = %d", err, calls)
			}
			calls = 0
			cmd, err := kconfig.MenuconfigCommand(entry, dir, resolve)
			if test.custom {
				if err != nil || cmd == nil || calls != 0 {
					t.Fatalf("custom menu = %v, %v; make lookups = %d", cmd, err, calls)
				}
			} else if cmd != nil || !errors.Is(err, missingMake) || calls != 1 {
				t.Fatalf("default menu = %v, %v; make lookups = %d", cmd, err, calls)
			}
		})
	}
}

func TestCustomMenuconfigStartsWithoutMake(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, ".config"), []byte("CONFIG_TEST=y\n"), 0644); err != nil {
		t.Fatal(err)
	}
	entry := (&api.KConfigEntry{}).SetSrcDir(dir).SetConfigPath(".config").SetDefaultPreset("selected_defconfig").SetMenuconfigCmd(exe, "-test.run=^$")
	m := Model{
		workDir: dir, selectedPkg: "firmware",
	}
	m.ed().Set("", api.ToolchainOptionName, "unused-missing-toolchain")
	m.catalog().KConfigs["firmware"] = []*api.KConfigEntry{entry}
	_, ensure := m.handleOptionsKey(tea.KeyMsg{Type: tea.KeyEnter})
	if ensure == nil || !m.runningMenuconfig || m.menuconfigErr != nil {
		t.Fatalf("menuconfig did not start: %v", m.menuconfigErr)
	}
	cmd, err := kconfig.MenuconfigCommand(entry, dir, m.resolveMake())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("custom menuconfig: %v\n%s", err, out)
	}
}

func rawConfigPathEntry(t *testing.T, src, raw string) *api.KConfigEntry {
	t.Helper()
	entry := (&api.KConfigEntry{}).SetSrcDir(src)
	field := reflect.ValueOf(entry).Elem().FieldByName("configPath")
	reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().SetString(raw)
	return entry
}

func TestMenuconfigRejectsEscapingConfigPath(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.config")
	if err := os.WriteFile(outside, []byte("KEEP"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"../outside.config", "/abs.config", `..\outside.config`} {
		t.Run(raw, func(t *testing.T) {
			entry := rawConfigPathEntry(t, src, raw)
			if _, err := kconfig.MenuconfigCommand(entry, src, fixedMake("unused")); err == nil || !strings.Contains(err.Error(), "config path") {
				t.Fatalf("MenuconfigCommand err = %v, want invalid config path", err)
			}
			if err := kconfig.StageEdit(entry, src, kconfig.StageInput{Text: "NEW"}, fixedMake("unused")); err == nil || !strings.Contains(err.Error(), "config path") {
				t.Fatalf("StageEdit err = %v, want invalid config path", err)
			}
			called := false
			_, err := kconfig.GeneratePreset(kconfig.PresetRequest{
				Entry:          entry,
				SelectedPreset: "defconfig",
				SourceDir:      src,
				RequirePreset:  true,
				RunMake: func(string, map[string]string, ...string) error {
					called = true
					return nil
				},
			})
			if err == nil || called {
				t.Fatalf("GeneratePreset err = %v, called = %v", err, called)
			}
			data, err := os.ReadFile(outside)
			if err != nil || string(data) != "KEEP" {
				t.Fatalf("outside file changed: %q, %v", data, err)
			}
		})
	}
}

func TestMenuconfigConfigPathStaysInsideSrcDir(t *testing.T) {
	src := t.TempDir()
	entry := (&api.KConfigEntry{}).SetSrcDir(src).SetConfigPath("blocked/.config").SetMenuconfigCmd("tool")
	cmd, err := kconfig.MenuconfigCommand(entry, src, fixedMake("unused"))
	if err != nil {
		t.Fatal(err)
	}
	want := "KCONFIG_CONFIG=" + filepath.ToSlash(filepath.Join(src, "blocked", ".config"))
	if !slices.Contains(cmd.Env, want) {
		t.Fatalf("env lacks %q: %v", want, cmd.Env)
	}
}

func TestToolchainDiagnosticsPreserveInvalidSelection(t *testing.T) {
	global := map[string]*api.Option{"toolchain": (&api.Option{}).SetType(api.OptionChoice).SetDefault("host").SetValues("host")}
	m := testModel(nil, nil, nil, nil, t.TempDir(), "broken", global, nil, nil)
	m.checkToolchain = func(name string) (int, error) {
		if name == "broken" {
			return 2, fmt.Errorf("toolchain %q: unsupported field install", name)
		}
		return 2, nil
	}
	m.language = languageEnglish
	if m.ed().SelectedToolchain() != "broken" {
		t.Fatalf("selection was replaced: %v", m.ed().SelectedToolchain())
	}
	m.width = 120
	footer := strings.Join(strings.Fields(m.renderFooter()), " ")
	for _, want := range []string{"2 unavailable toolchain definitions", "vmake toolchain list", "broken", "unsupported field install"} {
		if !strings.Contains(footer, want) {
			t.Fatalf("footer missing %q: %s", want, footer)
		}
	}
	m.ed().Set("", api.ToolchainOptionName, "host")
	if strings.Contains(m.toolchainDiagnostics(), "Selected toolchain") {
		t.Fatal("healthy selection still reports a selection error")
	}
}

func TestMenuconfigRejectsSymlinkConfigEscape(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(outsideDir, "outside.config")
	if err := os.WriteFile(outside, []byte("KEEP"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "link.config")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(src, "blocked")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	for _, configPath := range []string{"link.config", "blocked/outside.config"} {
		t.Run(configPath, func(t *testing.T) {
			entry := (&api.KConfigEntry{}).SetSrcDir(src).SetConfigPath(configPath).SetMenuconfigCmd("unused")
			if _, err := kconfig.MenuconfigCommand(entry, src, fixedMake("unused")); err == nil || !strings.Contains(err.Error(), "SrcDir") {
				t.Fatalf("MenuconfigCommand err = %v, want SrcDir containment", err)
			}
			for _, input := range []kconfig.StageInput{
				{Text: "NEW"},
				{Preset: "defconfig", ForcePreset: true},
			} {
				if err := kconfig.StageEdit(entry, src, input, fixedMake("unused")); err == nil || !strings.Contains(err.Error(), "SrcDir") {
					t.Fatalf("StageEdit(%+v) err = %v, want SrcDir containment", input, err)
				}
			}
			edit := kconfig.NewExternalEditorWithProcess(t.TempDir(), entry, exec.Command("unused"), kconfig.StageInput{}, nil)
			if err := edit.Run(); err == nil || !strings.Contains(err.Error(), "SrcDir") {
				t.Fatalf("ExternalEditor.Run err = %v, want SrcDir containment", err)
			}
			data, err := os.ReadFile(outside)
			if err != nil || string(data) != "KEEP" {
				t.Fatalf("outside file changed: %q, %v", data, err)
			}
		})
	}
}
