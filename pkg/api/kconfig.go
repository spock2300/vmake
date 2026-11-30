package api

// KConfigEntry declares one package's Kconfig source and editor. It has three
// modes: an external menuconfig/preset command, a script-owned tree
// (SetTree/OnEval/OnLoad), or the built-in resolver (SetRoot without those
// callbacks).
type KConfigEntry struct {
	name           string
	description    string
	configPath     string
	srcDir         string
	menuconfigCmd  string
	menuconfigArgs []string
	presets        []string
	defaultPreset  string
	selectedPreset string
	patchValues    map[string]string
	tree           *KConfigTree
	evalFn         func(map[string]string) EvalResult
	renderFn       func(map[string]string) RenderResult
	loadFn         func(string) LoadResult
	rootDir        string
	prefix         string
	seedFn         func() string
	seedText       string
	seedResolved   bool
	env            map[string]string
	hidden         []string
	forced         map[string]string
	renderTextFn   func(map[string]string, string) RenderResult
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

func (k *KConfigEntry) SetConfigPath(path string) *KConfigEntry {
	k.configPath = path
	return k
}

func (k *KConfigEntry) SetSrcDir(dir string) *KConfigEntry {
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

// SetRoot makes vmake resolve this entry's tree itself: dir is the directory
// whose Kconfig is the entry point. When the entry has no OnEval/OnLoad/SetTree
// callback, the host installs the built-in tree, load, eval and render.
func (k *KConfigEntry) SetRoot(dir string) *KConfigEntry {
	k.rootDir = dir
	return k
}

func (k *KConfigEntry) RootDir() string { return k.rootDir }

// SetPrefix is the .config symbol prefix the entry uses; CONFIG_ when empty.
func (k *KConfigEntry) SetPrefix(prefix string) *KConfigEntry {
	k.prefix = prefix
	return k
}

func (k *KConfigEntry) Prefix() string { return k.prefix }

// SetSeed supplies the .config text used when the profile has none. The
// function runs once, while the configure context is alive.
func (k *KConfigEntry) SetSeed(fn func() string) *KConfigEntry {
	k.seedFn = fn
	k.seedText = ""
	k.seedResolved = false
	return k
}

// SeedText resolves and caches the seed. It is empty when no seed was set.
func (k *KConfigEntry) SeedText() string {
	if !k.seedResolved && k.seedFn != nil {
		k.seedText = k.seedFn()
		k.seedResolved = true
	}
	return k.seedText
}

// SetEnv adds variables for $(VAR) and $(shell,...) during parsing. They
// override the process environment.
func (k *KConfigEntry) SetEnv(env map[string]string) *KConfigEntry {
	k.env = make(map[string]string, len(env))
	for name, value := range env {
		k.env[name] = value
	}
	return k
}

func (k *KConfigEntry) Env() map[string]string {
	out := make(map[string]string, len(k.env))
	for name, value := range k.env {
		out[name] = value
	}
	return out
}

// SetHiddenSymbols removes symbols (and their subtrees) from the editor tree.
// Their values still resolve and reach KConfigResult, so build policy symbols
// can stay out of the menu without leaving the configuration.
func (k *KConfigEntry) SetHiddenSymbols(names ...string) *KConfigEntry {
	k.hidden = append([]string(nil), names...)
	return k
}

func (k *KConfigEntry) HiddenSymbols() []string {
	return append([]string(nil), k.hidden...)
}

// SetForcedValues pins values after resolution, bypassing visibility. It is
// for build policy such as vmake's mode symbols: the upstream tree may hide a
// symbol behind a condition, and a user value on an invisible symbol would be
// ignored.
func (k *KConfigEntry) SetForcedValues(values map[string]string) *KConfigEntry {
	k.forced = make(map[string]string, len(values))
	for name, value := range values {
		k.forced[name] = value
	}
	return k
}

func (k *KConfigEntry) ForcedValues() map[string]string {
	out := make(map[string]string, len(k.forced))
	for name, value := range k.forced {
		out[name] = value
	}
	return out
}

// OnRenderText composes with the built-in renderer. On save vmake resolves the
// edited values, writes the default .config text, and hands both to fn. On
// build it hands the values parsed from the restored, profile or seed text.
// The returned text is what the profile stores and what the build resolves.
func (k *KConfigEntry) OnRenderText(fn func(values map[string]string, text string) RenderResult) *KConfigEntry {
	k.renderTextFn = fn
	return k
}

// SetTree attaches a render model. When a tree and an eval/render callback are
// set, the config UI renders this tree instead of the external menuconfig
// command.
func (k *KConfigEntry) SetTree(tree *KConfigTree) *KConfigEntry {
	k.tree = tree
	return k
}

// OnEval registers the callback the host calls after a value change. The
// script owns Kconfig semantics; the host only stores the returned states.
func (k *KConfigEntry) OnEval(fn func(values map[string]string) EvalResult) *KConfigEntry {
	k.evalFn = fn
	return k
}

// OnRender registers the callback that turns values into .config text.
func (k *KConfigEntry) OnRender(fn func(values map[string]string) RenderResult) *KConfigEntry {
	k.renderFn = fn
	return k
}

// OnLoad registers the callback that restores values from .config text.
func (k *KConfigEntry) OnLoad(fn func(text string) LoadResult) *KConfigEntry {
	k.loadFn = fn
	return k
}
