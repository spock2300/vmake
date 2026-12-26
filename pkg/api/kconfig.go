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

type Diagnostic struct {
	NodeID  string
	Message string
}

type RenderResult struct {
	Text        string
	Diagnostics []Diagnostic
}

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
	patchValues     map[string]string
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

type BindKConfigSpecData struct {
	Name            string
	Description     string
	ConfigPath      string
	BuildConfigPath string
	SrcDir          string
	DeclaredSrcDir  string
	MenuconfigCmd   string
	MenuconfigArgs  []string
	Presets         []string
	DefaultPreset   string
	Patches         map[string]string
	RootDir         string
	Prefix          string
	Env             map[string]string
	HiddenSymbols   []string
	ForcedValues    map[string]string
	AllowShell      bool
	ShellTimeout    time.Duration
}

func BindKConfigSpec(k *KConfigEntry) BindKConfigSpecData {
	if k == nil {
		return BindKConfigSpecData{ShellTimeout: defaultShellTimeout}
	}
	timeout := k.shellTimeout
	if timeout <= 0 {
		timeout = defaultShellTimeout
	}
	return BindKConfigSpecData{
		Name:            k.name,
		Description:     k.description,
		ConfigPath:      k.configPath,
		BuildConfigPath: k.buildConfigPath,
		SrcDir:          k.srcDir,
		DeclaredSrcDir:  k.declaredSrcDir,
		MenuconfigCmd:   k.menuconfigCmd,
		MenuconfigArgs:  append([]string(nil), k.menuconfigArgs...),
		Presets:         append([]string(nil), k.presets...),
		DefaultPreset:   k.defaultPreset,
		Patches:         cloneStringMap(k.patchValues),
		RootDir:         k.rootDir,
		Prefix:          k.prefix,
		Env:             cloneStringMap(k.env),
		HiddenSymbols:   append([]string(nil), k.hidden...),
		ForcedValues:    cloneStringMap(k.forced),
		AllowShell:      k.allowShell,
		ShellTimeout:    timeout,
	}
}

func BindKConfigSeedText(k *KConfigEntry) string {
	if k == nil {
		return ""
	}
	if !k.seedResolved && k.seedFn != nil {
		runScriptInDir(k.name, k.recipeDir, k.scriptScope, func() { k.seedText = k.seedFn() })
		k.seedResolved = true
	}
	return k.seedText
}

func BindKConfigRenderText(entry *KConfigEntry, values map[string]string, text string) (res RenderResult, err error) {
	if entry == nil || entry.renderTextFn == nil {
		return RenderResult{Text: text}, nil
	}
	owner := entry.owner
	if owner == "" {
		owner = entry.name
	}
	defer func() {
		if r := recover(); r != nil {
			err = normalizeScriptPanic(owner, r)
			res = RenderResult{Diagnostics: []Diagnostic{{Message: err.Error()}}}
		}
	}()
	runScriptInDir(owner, entry.recipeDir, entry.scriptScope, func() {
		res = entry.renderTextFn(values, text)
	})
	return res, nil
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
	return &out
}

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

func (k *KConfigEntry) SetShellTimeout(timeout time.Duration) *KConfigEntry {
	if timeout <= 0 {
		timeout = defaultShellTimeout
	}
	k.shellTimeout = timeout
	return k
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

func BindKConfigSource(k *KConfigEntry, dir string) {
	if k != nil {
		k.srcDir = dir
	}
}

func BindKConfigDeclaredSource(k *KConfigEntry) string {
	if k == nil {
		return ""
	}
	return k.declaredSrcDir
}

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

func (k *KConfigEntry) SetKConfigPatches(patches map[string]string) *KConfigEntry {
	k.patchValues = patches
	return k
}

func (k *KConfigEntry) SetRoot(dir string) *KConfigEntry {
	k.rootDir = dir
	return k
}

func (k *KConfigEntry) SetPrefix(prefix string) *KConfigEntry {
	k.prefix = prefix
	return k
}

func (k *KConfigEntry) SetSeed(fn func() string) *KConfigEntry {
	k.seedFn = fn
	k.seedText = ""
	k.seedResolved = false
	return k
}

func cloneStringMap(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	out := make(map[string]string, len(src))
	maps.Copy(out, src)
	return out
}

func (k *KConfigEntry) SetEnv(env map[string]string) *KConfigEntry {
	k.env = cloneStringMap(env)
	return k
}

func (k *KConfigEntry) SetHiddenSymbols(names ...string) *KConfigEntry {
	k.hidden = append([]string(nil), names...)
	return k
}

func (k *KConfigEntry) SetForcedValues(values map[string]string) *KConfigEntry {
	k.forced = cloneStringMap(values)
	return k
}

func (k *KConfigEntry) OnRenderText(fn func(values map[string]string, text string) RenderResult) *KConfigEntry {
	k.renderTextFn = fn
	return k
}
