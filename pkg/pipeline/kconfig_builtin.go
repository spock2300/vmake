package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
	vlog "github.com/spock2300/vmake/pkg/log"
)

const kconfigDefaultPrefix = "CONFIG_"

// builtinInputs resolves an entry's declarative fields into Load inputs. The
// environment is the process environment with the entry's SetEnv on top, which
// is what $(shell,...) and $(VAR) see.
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
	prefix = e.Prefix()
	if prefix == "" {
		prefix = kconfigDefaultPrefix
	}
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

// installBuiltinKConfig gives an entry the host's tree, load, eval and render
// when it declared a root and no explicit callbacks. hasText reports whether the
// profile already stores .config text; the seed is only used when it does not.
func installBuiltinKConfig(e *api.KConfigEntry, hasText bool) {
	if e.RootDir() == "" {
		return
	}
	if b := api.BindKConfigTree(e); b.Tree != nil || b.Eval != nil || b.Load != nil {
		// A script-managed entry keeps its own semantics.
		return
	}
	repo, prefix, env, err := builtinInputs(e)
	if err != nil || repo == "" {
		vlog.Info("kconfig: %v", err)
		return
	}
	var seed []byte
	if !hasText {
		seed = []byte(e.SeedText())
	}
	m, err := kconfig.Load(kconfig.Inputs{Repo: repo, Env: env, Seed: seed, Prefix: prefix})
	if err != nil {
		vlog.Info("kconfig: cannot show the tree: %v", err)
		return
	}
	m.Force(e.ForcedValues())
	hidden := symbolSet(e.HiddenSymbols())
	names := builtinNames(m, hidden)
	e.SetTree(builtinTree(m, hidden))
	e.OnLoad(func(text string) api.LoadResult {
		m.Reset()
		m.Apply(kconfig.ValuesPrefix(text, prefix))
		return api.LoadResult{Values: builtinValues(m, hidden), Diagnostics: builtinDiagnostics(m)}
	})
	e.OnEval(func(values map[string]string) api.EvalResult {
		m.Apply(filterValues(values, names))
		return api.EvalResult{States: builtinStates(m, hidden), Diagnostics: builtinDiagnostics(m)}
	})
	e.OnRender(func(values map[string]string) api.RenderResult {
		m.Apply(filterValues(values, names))
		text := api.KConfigRenderText(e, values, m.Config())
		return api.RenderResult{Text: text.Text, Diagnostics: append(text.Diagnostics, builtinDiagnostics(m)...)}
	})
}

// attachBuiltinKConfig resolves the entry for the build side and attaches the
// plain-data result to the BuildContext.
func attachBuiltinKConfig(ctx *RuntimeContext, name string, bctx *api.BuildContext) error {
	entries := ctx.allKConfigs[name]
	if len(entries) == 0 {
		return nil
	}
	e := entries[0]
	if e.RootDir() == "" {
		return nil
	}
	if b := api.BindKConfigTree(e); b.Tree != nil || b.Eval != nil || b.Load != nil {
		return nil
	}
	repo, prefix, env, err := builtinInputs(e)
	if err != nil {
		return err
	}
	text := builtinText(ctx, name, e)
	// The text hook also runs on the build side, so a mode-owned rewrite
	// applies whether the text came from the profile or from the seed.
	text = api.KConfigRenderText(e, nil, text).Text
	m, err := kconfig.Load(kconfig.Inputs{Repo: repo, Env: env, Seed: []byte(text), Prefix: prefix})
	if err != nil {
		return fmt.Errorf("kconfig %s: %w", name, err)
	}
	m.Force(e.ForcedValues())
	for _, warning := range m.Warnings() {
		vlog.Info("kconfig: %s", warning)
	}
	api.AttachKConfigResult(bctx, e.Name(), &api.KConfigResult{
		Values:   m.Resolved(),
		Types:    builtinTypes(m),
		Config:   m.Config(),
		Autoconf: m.Autoconf(),
		Warnings: m.Warnings(),
	})
	return nil
}

// builtinText is what the build resolves: the .config restored for this build
// (patches included), else the profile text, else the seed.
func builtinText(ctx *RuntimeContext, name string, e *api.KConfigEntry) string {
	configPath := e.ConfigPath()
	if configPath == "" {
		configPath = ".config"
	}
	if e.SrcDir() != "" {
		if data, err := os.ReadFile(filepath.Join(e.SrcDir(), configPath)); err == nil {
			return string(data)
		}
	}
	if entry := config.GetEntry(ctx.Config, name); entry.KConfig != "" {
		return entry.KConfig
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

// builtinNames is the set of symbols the editor can set: the tree's config
// rows, hidden symbols excluded.
func builtinNames(m *kconfig.Model, hidden map[string]bool) map[string]bool {
	out := make(map[string]bool)
	for _, item := range m.Items() {
		if item.Kind == kconfig.ItemConfig && !hidden[item.Name] {
			out[item.Name] = true
		}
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

func builtinTree(m *kconfig.Model, hidden map[string]bool) *api.KConfigTree {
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
		if item.Kind == kconfig.ItemConfig && hidden[item.Name] {
			skipDepth = item.Depth
			continue
		}
		for len(stack) <= item.Depth+1 {
			stack = append(stack, stack[len(stack)-1])
		}
		parent := stack[item.Depth]
		switch item.Kind {
		case kconfig.ItemMenu:
			stack[item.Depth+1] = parent.AddMenu(item.Prompt).SetID(item.ID)
		case kconfig.ItemComment:
			parent.AddComment(item.Prompt).SetID(item.ID)
		case kconfig.ItemChoice:
			stack[item.Depth+1] = parent.AddChoice(item.Prompt).SetID(item.ID).SetHelp(item.Help)
		case kconfig.ItemConfig:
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

func builtinValues(m *kconfig.Model, hidden map[string]bool) map[string]string {
	out := make(map[string]string)
	for _, item := range m.Items() {
		if item.Kind == kconfig.ItemConfig && !hidden[item.Name] {
			out[item.Name] = item.Value
		}
	}
	return out
}

func builtinStates(m *kconfig.Model, hidden map[string]bool) []api.NodeState {
	items := m.Items()
	states := make([]api.NodeState, 0, len(items))
	for _, item := range items {
		if item.Kind == kconfig.ItemConfig && hidden[item.Name] {
			continue
		}
		state := api.NodeState{ID: item.ID, Hidden: !item.Visible}
		if item.Kind == kconfig.ItemConfig {
			state.Value = item.Value
		}
		states = append(states, state)
	}
	return states
}

func builtinTypes(m *kconfig.Model) map[string]api.KConfigType {
	out := make(map[string]api.KConfigType)
	for _, item := range m.Items() {
		if item.Kind == kconfig.ItemConfig {
			out[item.Name] = apiKConfigType(item.Type)
		}
	}
	return out
}

func builtinDiagnostics(m *kconfig.Model) []api.Diagnostic {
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

func apiKConfigType(t kconfig.Type) api.KConfigType {
	switch t {
	case kconfig.Bool:
		return api.KConfigBool
	case kconfig.Tristate:
		return api.KConfigTristate
	case kconfig.Int:
		return api.KConfigInt
	case kconfig.Hex:
		return api.KConfigHex
	}
	return api.KConfigString
}
