package kconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
)

const defaultPrefix = "CONFIG_"

func builtinPrefix(e *api.KConfigEntry) string {
	if prefix := e.Prefix(); prefix != "" {
		return prefix
	}
	return defaultPrefix
}

func builtinInputs(e *api.KConfigEntry) (repo, prefix string, env map[string]string, err error) {
	repo = e.RootDir()
	if repo == "" {
		return "", "", nil, nil
	}
	if !filepath.IsAbs(repo) {
		repo = filepath.Join(e.SrcDir(), repo)
	}
	repo, err = filepath.Abs(repo)
	if err != nil {
		return "", "", nil, err
	}
	prefix = builtinPrefix(e)
	env = make(map[string]string)
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 {
			env[kv[:i]] = kv[i+1:]
		}
	}
	for name, value := range e.Env() {
		env[name] = value
	}
	return repo, prefix, env, nil
}

func scriptManaged(e *api.KConfigEntry) bool {
	b := api.BindKConfigHooks(e)
	return b.Tree != nil || b.Eval != nil || b.Load != nil
}

func loadBuiltin(e *api.KConfigEntry, seed []byte) (*Model, error) {
	repo, prefix, env, err := builtinInputs(e)
	if err != nil {
		return nil, err
	}
	m, err := Load(Inputs{Repo: repo, Env: env, Seed: seed, Prefix: prefix})
	if err != nil {
		return nil, err
	}
	m.Force(e.ForcedValues())
	return m, nil
}

func BindEditor(e *api.KConfigEntry, hasText bool) (api.BindKConfig, bool) {
	if e == nil {
		return api.BindKConfig{}, false
	}
	b := api.BindKConfigHooks(e)
	if b.Tree != nil || b.Eval != nil || b.Load != nil {
		if e.RootDir() != "" {
			vlog.Info("kconfig: %s uses explicit callbacks; SetRoot is ignored", e.Name())
		}
		return b, b.Tree != nil && b.Tree.Root() != nil && b.Render != nil
	}
	if e.RootDir() == "" {
		return api.BindKConfig{}, false
	}
	var seed []byte
	if !hasText {
		seed = []byte(e.SeedText())
	}
	m, err := loadBuiltin(e, seed)
	if err != nil {
		vlog.Info("kconfig: cannot show the tree: %v", err)
		return api.BindKConfig{}, false
	}
	hidden := symbolSet(e.HiddenSymbols())
	names := builtinNames(m, hidden)
	tree := builtinTree(m, hidden)
	if tree == nil || tree.Root() == nil {
		return api.BindKConfig{}, false
	}
	return api.BindKConfig{
		Tree: tree,
		Load: func(text string) api.LoadResult {
			m.Reset()
			m.Apply(ValuesPrefix(text, builtinPrefix(e)))
			return api.LoadResult{Values: builtinValues(m, hidden), Diagnostics: builtinDiagnostics(m)}
		},
		Eval: func(values map[string]string) api.EvalResult {
			m.Apply(filterValues(values, names))
			return api.EvalResult{States: builtinStates(m, hidden), Diagnostics: builtinDiagnostics(m)}
		},
		Render: func(values map[string]string) api.RenderResult {
			m.Apply(filterValues(values, names))
			text := b.RenderText(values, m.Config())
			return api.RenderResult{Text: text.Text, Diagnostics: append(text.Diagnostics, builtinDiagnostics(m)...)}
		},
	}, true
}

func AttachBuiltin(pkgName string, entries []*api.KConfigEntry, savedText string) (map[string]*api.KConfigResult, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	e := entries[0]
	if e == nil || e.RootDir() == "" || scriptManaged(e) {
		return nil, nil
	}
	text := resolveBuiltinText(e, savedText)
	hook := api.BindKConfigHooks(e).RenderText(ValuesPrefix(text, builtinPrefix(e)), text)
	for _, diagnostic := range hook.Diagnostics {
		vlog.Info("kconfig %s: %s", pkgName, diagnostic.Message)
	}
	m, err := loadBuiltin(e, []byte(hook.Text))
	if err != nil {
		return nil, fmt.Errorf("kconfig %s: %w", pkgName, err)
	}
	warnings := append([]string(nil), m.Warnings()...)
	for _, warning := range m.Warnings() {
		vlog.Info("kconfig: %s", warning)
	}
	for _, diagnostic := range hook.Diagnostics {
		warnings = append(warnings, diagnostic.Message)
	}
	return map[string]*api.KConfigResult{
		e.Name(): {
			Values:   m.Resolved(),
			Types:    builtinTypes(m),
			Config:   m.Config(),
			Autoconf: m.Autoconf(),
			Warnings: warnings,
		},
	}, nil
}

func ReadFile(entry *api.KConfigEntry, fallbackSrcDir string) (string, bool) {
	srcDir := fallbackSrcDir
	if entry != nil && entry.SrcDir() != "" {
		srcDir = entry.SrcDir()
	}
	if srcDir == "" {
		return "", false
	}
	name := ".config"
	if entry != nil && entry.ConfigPath() != "" {
		name = entry.ConfigPath()
	}
	data, err := os.ReadFile(filepath.Join(srcDir, name))
	return string(data), err == nil
}

func EnsurePreset(
	entry *api.KConfigEntry,
	selectedPreset string,
	fallbackSrcDir string,
	requirePreset bool,
	runMake func(dir string, extraEnv map[string]string, args ...string) error,
) (bool, error) {
	srcDir := fallbackSrcDir
	if srcDir == "" && entry != nil {
		srcDir = entry.SrcDir()
	}
	if srcDir == "" {
		return false, nil
	}
	configName := ".config"
	if entry != nil && entry.ConfigPath() != "" {
		configName = entry.ConfigPath()
	}
	configPath := filepath.Join(srcDir, configName)
	if info, err := os.Stat(configPath); err == nil && info.Size() > 0 {
		return false, nil
	}
	return GeneratePreset(entry, selectedPreset, srcDir, requirePreset, runMake)
}

func GeneratePreset(entry *api.KConfigEntry, selectedPreset, srcDir string, requirePreset bool, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
	configName := ".config"
	if entry != nil && entry.ConfigPath() != "" {
		configName = entry.ConfigPath()
	}
	return generatePresetAt(entry, selectedPreset, srcDir, configName, filepath.Join(srcDir, configName), requirePreset, runMake)
}

func EnsurePresetAt(entry *api.KConfigEntry, selectedPreset, srcDir, configPath string, requirePreset bool, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
	if configPath == "" {
		return false, nil
	}
	if info, err := os.Stat(configPath); err == nil && info.Size() > 0 {
		return false, nil
	}
	return generatePresetAt(entry, selectedPreset, srcDir, filepath.Base(configPath), configPath, requirePreset, runMake)
}

func GeneratePresetAt(entry *api.KConfigEntry, selectedPreset, srcDir, configPath string, requirePreset bool, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
	if configPath == "" {
		return false, nil
	}
	return generatePresetAt(entry, selectedPreset, srcDir, filepath.Base(configPath), configPath, requirePreset, runMake)
}

func generatePresetAt(entry *api.KConfigEntry, selectedPreset, srcDir, configName, configPath string, requirePreset bool, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
	previous, statErr := os.Stat(configPath)
	old, readErr := os.ReadFile(configPath)
	preset := selectedPreset
	if preset == "" && entry != nil {
		if entry.SelectedPreset() != "" {
			preset = entry.SelectedPreset()
		} else {
			preset = entry.DefaultPreset()
		}
	}
	if preset == "" {
		if requirePreset {
			return false, fmt.Errorf("no kconfig preset selected; configure one via AddKConfig().SetDefaultPreset(...) or vmake config")
		}
		return false, nil
	}
	var extraEnv map[string]string
	if configName != ".config" {
		extraEnv = map[string]string{"KCONFIG_CONFIG": filepath.ToSlash(configPath)}
	}
	if err := runMake(srcDir, extraEnv, preset); err != nil {
		return false, err
	}
	if entry != nil {
		if err := api.ApplyKConfigPatches(configPath, entry.Patches()); err != nil {
			return false, fmt.Errorf("apply kconfig patches: %w", err)
		}
	}
	if statErr == nil && readErr == nil {
		if data, err := os.ReadFile(configPath); err == nil && string(data) == string(old) {
			if err := os.Chtimes(configPath, previous.ModTime(), previous.ModTime()); err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

func EnsurePresetFunc(entry *api.KConfigEntry, selectedPreset string, requirePreset bool) func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
	return func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
		return EnsurePreset(entry, selectedPreset, srcDir, requirePreset, runMake)
	}
}

func EnsurePresetAtFunc(entry *api.KConfigEntry, selectedPreset, configPath string, requirePreset bool) func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
	return func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
		return EnsurePresetAt(entry, selectedPreset, srcDir, configPath, requirePreset, runMake)
	}
}

func resolveBuiltinText(e *api.KConfigEntry, savedText string) string {
	if savedText != "" {
		return api.BindPatchedKConfig(savedText, e.Patches())
	}
	if e.BuildConfigPath() == "" {
		if text, ok := ReadFile(e, ""); ok {
			return text
		}
	}
	return e.SeedText()
}

func symbolSet(names []string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, name := range names {
		out[name] = true
	}
	return out
}

func hiddenItem(item Item, hidden map[string]bool) bool {
	return item.Kind == ItemConfig && hidden[item.Name]
}

func builtinItems(m *Model, hidden map[string]bool) []Item {
	items := m.Items()
	out := make([]Item, 0, len(items))
	for _, item := range items {
		if item.Kind == ItemConfig && !hidden[item.Name] {
			out = append(out, item)
		}
	}
	return out
}

func builtinNames(m *Model, hidden map[string]bool) map[string]bool {
	out := make(map[string]bool)
	for _, item := range builtinItems(m, hidden) {
		out[item.Name] = true
	}
	return out
}

func filterValues(values map[string]string, names map[string]bool) map[string]string {
	out := make(map[string]string, len(values))
	for name, value := range values {
		if names[name] {
			out[name] = value
		}
	}
	return out
}

func builtinTree(m *Model, hidden map[string]bool) *api.KConfigTree {
	tree := api.NewKConfigTree()
	stack := []*api.KConfigNode{tree.Root()}
	skipDepth := -1
	for _, item := range m.Items() {
		if skipDepth >= 0 {
			if item.Depth > skipDepth {
				continue
			}
			skipDepth = -1
		}
		if hiddenItem(item, hidden) {
			skipDepth = item.Depth
			continue
		}
		for len(stack) <= item.Depth+1 {
			stack = append(stack, stack[len(stack)-1])
		}
		parent := stack[item.Depth]
		switch item.Kind {
		case ItemMenu:
			stack[item.Depth+1] = parent.AddMenu(item.Prompt).SetID(item.ID)
		case ItemComment:
			parent.AddComment(item.Prompt).SetID(item.ID)
		case ItemChoice:
			stack[item.Depth+1] = parent.AddChoice(item.Prompt).SetID(item.ID).SetHelp(item.Help)
		case ItemConfig:
			parent.AddConfig(item.Name).
				SetID(item.ID).
				SetPrompt(item.Prompt).
				SetHelp(item.Help).
				SetType(apiKConfigType(item.Type)).
				SetDefault(item.Value)
		}
	}
	return tree
}

func builtinValues(m *Model, hidden map[string]bool) map[string]string {
	out := make(map[string]string)
	for _, item := range builtinItems(m, hidden) {
		out[item.Name] = item.Value
	}
	return out
}

func builtinStates(m *Model, hidden map[string]bool) []api.NodeState {
	items := m.Items()
	states := make([]api.NodeState, 0, len(items))
	for _, item := range items {
		if hiddenItem(item, hidden) {
			continue
		}
		state := api.NodeState{ID: item.ID, Hidden: !item.Visible}
		if item.Kind == ItemConfig {
			state.Value = item.Value
		}
		states = append(states, state)
	}
	return states
}

func builtinTypes(m *Model) map[string]api.KConfigType {
	out := make(map[string]api.KConfigType)
	for _, item := range builtinItems(m, nil) {
		out[item.Name] = apiKConfigType(item.Type)
	}
	return out
}

func builtinDiagnostics(m *Model) []api.Diagnostic {
	warnings := m.Warnings()
	if len(warnings) == 0 {
		return nil
	}
	out := make([]api.Diagnostic, 0, len(warnings))
	for _, warning := range warnings {
		out = append(out, api.Diagnostic{Message: warning})
	}
	return out
}

func apiKConfigType(t Type) api.KConfigType {
	switch t {
	case Bool:
		return api.KConfigBool
	case Tristate:
		return api.KConfigTristate
	case Int:
		return api.KConfigInt
	case Hex:
		return api.KConfigHex
	}
	return api.KConfigString
}
