package api

import (
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

const defaultShellTimeout = 30 * time.Second

type KConfigEntry struct {
	name            string
	description     string
	configPath      string
	buildConfigPath string
	srcDir          string
	declaredSrcDir  string
	owner           string
	menuconfigCmd   string
	menuconfigArgs  []string
	presets         []string
	defaultPreset   string
	selectedPreset  string
	patchValues     map[string]string
	tree            *KConfigTree
	evalFn          func(map[string]string) EvalResult
	renderFn        func(map[string]string) RenderResult
	loadFn          func(string) LoadResult
	rootDir         string
	prefix          string
	recipeDir       string
	scriptScope     func(string, func())
	seedFn          func() string
	seedText        string
	seedResolved    bool
	env             map[string]string
	hidden          []string
	forced          map[string]string
	renderTextFn    func(map[string]string, string) RenderResult
	allowShell      bool
	shellTimeout    time.Duration
}

func BindCloneKConfigs(entries []*KConfigEntry) []*KConfigEntry {
	out := slices.Clone(entries)
	for i, entry := range out {
		if entry != nil {
			out[i] = entry.clone()
		}
	}
	return out
}

func (k *KConfigEntry) clone() *KConfigEntry {
	out := *k
	out.menuconfigArgs = slices.Clone(k.menuconfigArgs)
	out.presets = slices.Clone(k.presets)
	out.patchValues = maps.Clone(k.patchValues)
	out.env = maps.Clone(k.env)
	out.hidden = slices.Clone(k.hidden)
	out.forced = maps.Clone(k.forced)
	if k.tree != nil {
		out.tree = &KConfigTree{root: k.tree.root.clone()}
	}
	return &out
}

func (k *KConfigEntry) Name() string             { return k.name }
func (k *KConfigEntry) Description() string      { return k.description }
func (k *KConfigEntry) ConfigPath() string       { return k.configPath }
func (k *KConfigEntry) SrcDir() string           { return k.srcDir }
func (k *KConfigEntry) Presets() []string        { return k.presets }
func (k *KConfigEntry) DefaultPreset() string    { return k.defaultPreset }
func (k *KConfigEntry) SelectedPreset() string   { return k.selectedPreset }
func (k *KConfigEntry) MenuconfigCmd() string    { return k.menuconfigCmd }
func (k *KConfigEntry) MenuconfigArgs() []string { return append([]string(nil), k.menuconfigArgs...) }

func (k *KConfigEntry) SetDescription(desc string) *KConfigEntry {
	k.description = desc
	return k
}

func BindConfigPath(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" || strings.HasPrefix(raw, "/") ||
		strings.ContainsAny(raw, `\:`) || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("config path %q must be a relative path inside SrcDir(); use / separators, no backslashes, volume names or control characters", raw)
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." {
			return "", fmt.Errorf("config path %q must stay inside SrcDir(); \"..\" components are not allowed", raw)
		}
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || !filepath.IsLocal(filepath.FromSlash(cleaned)) {
		return "", fmt.Errorf("config path %q must stay inside SrcDir()", raw)
	}
	return cleaned, nil
}

func (k *KConfigEntry) SetConfigPath(path string) *KConfigEntry {
	normalized, err := BindConfigPath(path)
	if err != nil {
		fatalScript(k.owner, "SetConfigPath", "%v", err)
	}
	k.configPath = normalized
	return k
}

func (k *KConfigEntry) SetAllowShell(allow bool) *KConfigEntry {
	k.allowShell = allow
	return k
}

func (k *KConfigEntry) AllowShell() bool { return k.allowShell }

func (k *KConfigEntry) SetShellTimeout(timeout time.Duration) *KConfigEntry {
	if timeout <= 0 {
		timeout = defaultShellTimeout
	}
	k.shellTimeout = timeout
	return k
}

func (k *KConfigEntry) ShellTimeout() time.Duration {
	if k.shellTimeout <= 0 {
		return defaultShellTimeout
	}
	return k.shellTimeout
}

func BindBuildConfigPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" || strings.HasPrefix(slashed, "/") || (len(slashed) >= 2 && slashed[1] == ':') {
		return "", fmt.Errorf("build config path %q must be relative to BuildDir()", raw)
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." || !filepath.IsLocal(filepath.FromSlash(cleaned)) {
		return "", fmt.Errorf("build config path %q must stay inside BuildDir()", raw)
	}
	return cleaned, nil
}

func (k *KConfigEntry) SetBuildConfigPath(path string) *KConfigEntry {
	normalized, err := BindBuildConfigPath(path)
	if err != nil {
		fatalScript(k.owner, "SetBuildConfigPath", "%v", err)
	}
	k.buildConfigPath = normalized
	return k
}

func (k *KConfigEntry) BuildConfigPath() string { return k.buildConfigPath }

func BindKConfigSource(k *KConfigEntry, dir string) { k.srcDir = dir }

func BindKConfigDeclaredSource(k *KConfigEntry) string { return k.declaredSrcDir }

func (k *KConfigEntry) SetSrcDir(dir string) *KConfigEntry {
	k.declaredSrcDir = dir
	k.srcDir = dir
	return k
}

func (k *KConfigEntry) SetMenuconfigCmd(program string, args ...string) *KConfigEntry {
	k.menuconfigCmd = program
	k.menuconfigArgs = append([]string(nil), args...)
	return k
}

func (k *KConfigEntry) AddPreset(name string) *KConfigEntry {
	k.presets = append(k.presets, name)
	return k
}

func (k *KConfigEntry) SetDefaultPreset(presetName string) *KConfigEntry {
	k.defaultPreset = presetName
	return k
}

func (k *KConfigEntry) SelectPreset(name string) *KConfigEntry {
	k.selectedPreset = name
	return k
}

func (k *KConfigEntry) SetKConfigPatches(patches map[string]string) *KConfigEntry {
	k.patchValues = patches
	return k
}

func (k *KConfigEntry) Patches() map[string]string {
	return k.patchValues
}

func (k *KConfigEntry) SetRoot(dir string) *KConfigEntry {
	k.rootDir = dir
	return k
}

func (k *KConfigEntry) RootDir() string { return k.rootDir }

func (k *KConfigEntry) SetPrefix(prefix string) *KConfigEntry {
	k.prefix = prefix
	return k
}

func (k *KConfigEntry) Prefix() string { return k.prefix }

func (k *KConfigEntry) SetSeed(fn func() string) *KConfigEntry {
	k.seedFn = fn
	k.seedText = ""
	k.seedResolved = false
	return k
}

func (k *KConfigEntry) SeedText() string {
	if !k.seedResolved && k.seedFn != nil {
		runScriptInDir(k.name, k.recipeDir, k.scriptScope, func() { k.seedText = k.seedFn() })
		k.seedResolved = true
	}
	return k.seedText
}

func cloneStringMap(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	maps.Copy(out, src)
	return out
}

func (k *KConfigEntry) SetEnv(env map[string]string) *KConfigEntry {
	k.env = cloneStringMap(env)
	return k
}

func (k *KConfigEntry) Env() map[string]string {
	return cloneStringMap(k.env)
}

func (k *KConfigEntry) SetHiddenSymbols(names ...string) *KConfigEntry {
	k.hidden = append([]string(nil), names...)
	return k
}

func (k *KConfigEntry) HiddenSymbols() []string {
	return append([]string(nil), k.hidden...)
}

func (k *KConfigEntry) SetForcedValues(values map[string]string) *KConfigEntry {
	k.forced = cloneStringMap(values)
	return k
}

func (k *KConfigEntry) ForcedValues() map[string]string {
	return cloneStringMap(k.forced)
}

func (k *KConfigEntry) OnRenderText(fn func(values map[string]string, text string) RenderResult) *KConfigEntry {
	k.renderTextFn = fn
	return k
}

func (k *KConfigEntry) SetTree(tree *KConfigTree) *KConfigEntry {
	k.tree = tree
	return k
}

func (k *KConfigEntry) OnEval(fn func(map[string]string) EvalResult) *KConfigEntry {
	k.evalFn = fn
	return k
}

func (k *KConfigEntry) OnRender(fn func(map[string]string) RenderResult) *KConfigEntry {
	k.renderFn = fn
	return k
}

func (k *KConfigEntry) OnLoad(fn func(string) LoadResult) *KConfigEntry {
	k.loadFn = fn
	return k
}
