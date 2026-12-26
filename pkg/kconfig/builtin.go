package kconfig

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
)

func builtinPrefix(e *api.KConfigEntry) string {
	return cmp.Or(api.BindKConfigSpec(e).Prefix, configPrefix)
}

func builtinInputs(e *api.KConfigEntry) (repo, prefix string, env map[string]string, err error) {
	spec := api.BindKConfigSpec(e)
	repo = spec.RootDir
	if repo == "" {
		return "", "", nil, nil
	}
	if !filepath.IsAbs(repo) {
		repo = filepath.Join(spec.SrcDir, repo)
	}
	repo, err = filepath.Abs(repo)
	if err != nil {
		return "", "", nil, err
	}
	prefix = cmp.Or(spec.Prefix, configPrefix)
	env = spec.Env
	if env == nil {
		env = make(map[string]string)
	}
	return repo, prefix, env, nil
}

func loadBuiltin(e *api.KConfigEntry, seed []byte) (*Model, error) {
	repo, prefix, env, err := builtinInputs(e)
	if err != nil {
		return nil, err
	}
	spec := api.BindKConfigSpec(e)
	m, err := Load(Inputs{
		Repo:         repo,
		Env:          env,
		Seed:         seed,
		Prefix:       prefix,
		AllowShell:   spec.AllowShell,
		ShellTimeout: spec.ShellTimeout,
	})
	if err != nil {
		return nil, err
	}
	m.Force(spec.ForcedValues)
	return m, nil
}

func BindEditor(e *api.KConfigEntry, hasText bool) (EditorBinding, bool) {
	if e == nil {
		return EditorBinding{}, false
	}
	spec := api.BindKConfigSpec(e)
	if spec.RootDir == "" {
		return EditorBinding{}, false
	}
	var seed []byte
	if !hasText {
		seed = []byte(api.BindKConfigSeedText(e))
	}
	m, err := loadBuiltin(e, seed)
	if err != nil {
		vlog.Info("kconfig: cannot show the tree: %v", err)
		return EditorBinding{}, false
	}
	hidden := symbolSet(spec.HiddenSymbols)
	names := builtinNames(m, hidden)
	tree := builtinTree(m, hidden)
	if tree == nil || tree.Root() == nil {
		return EditorBinding{}, false
	}
	return EditorBinding{
		Tree: tree,
		Load: func(text string) LoadResult {
			m.Reset()
			m.Apply(ValuesPrefix(text, builtinPrefix(e)))
			return LoadResult{Values: builtinValues(m, hidden), Diagnostics: builtinDiagnostics(m)}
		},
		Eval: func(values map[string]string) EvalResult {
			m.Apply(filterValues(values, names))
			return EvalResult{States: builtinStates(m, hidden), Diagnostics: builtinDiagnostics(m)}
		},
		Render: func(values map[string]string) api.RenderResult {
			m.Apply(filterValues(values, names))
			text, _ := api.BindKConfigRenderText(e, values, m.Config())
			return api.RenderResult{Text: text.Text, Diagnostics: append(text.Diagnostics, builtinDiagnostics(m)...)}
		},
	}, true
}

func AttachBuiltin(pkgName string, entries []*api.KConfigEntry, savedText string) (map[string]*api.KConfigResult, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	e := entries[0]
	spec := api.BindKConfigSpec(e)
	if e == nil || spec.RootDir == "" {
		return nil, nil
	}
	text := resolveBuiltinText(e, savedText)
	hook, hookErr := api.BindKConfigRenderText(e, ValuesPrefix(text, builtinPrefix(e)), text)
	if hookErr != nil {
		return nil, hookErr
	}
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
		spec.Name: {
			Values:   m.Resolved(),
			Types:    builtinTypes(m),
			Config:   m.Config(),
			Autoconf: m.Autoconf(),
			Warnings: warnings,
		},
	}, nil
}

func ReadFile(entry *api.KConfigEntry, fallbackSrcDir string) (string, bool) {
	location := SourceConfigPath(entry, fallbackSrcDir)
	if location == "" {
		return "", false
	}
	data, err := os.ReadFile(location)
	return string(data), err == nil
}

func resolveBuiltinText(e *api.KConfigEntry, savedText string) string {
	spec := api.BindKConfigSpec(e)
	if savedText != "" {
		return api.BindPatchedKConfig(savedText, spec.Patches)
	}
	if spec.BuildConfigPath == "" {
		if text, ok := ReadFile(e, ""); ok {
			return text
		}
	}
	return api.BindKConfigSeedText(e)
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

func builtinTree(m *Model, hidden map[string]bool) *Tree {
	tree := NewTree()
	stack := []*Node{tree.Root()}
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
				SetType(toValueType(item.Type)).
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

func builtinStates(m *Model, hidden map[string]bool) []NodeState {
	items := m.Items()
	states := make([]NodeState, 0, len(items))
	for _, item := range items {
		if hiddenItem(item, hidden) {
			continue
		}
		state := NodeState{ID: item.ID, Hidden: !item.Visible}
		if item.Kind == ItemConfig {
			state.Value = item.Value
		}
		states = append(states, state)
	}
	return states
}

func builtinTypes(m *Model) map[string]string {
	out := make(map[string]string)
	for _, item := range m.Items() {
		if item.Kind == ItemConfig {
			out[item.Name] = toValueType(item.Type).String()
		}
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

func toValueType(t Type) ValueType {
	switch t {
	case Bool:
		return ValueBool
	case Tristate:
		return ValueTristate
	case Int:
		return ValueInt
	case Hex:
		return ValueHex
	default:
		return ValueString
	}
}
