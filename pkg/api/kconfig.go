package api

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
