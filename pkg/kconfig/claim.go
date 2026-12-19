package kconfig

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type Intent struct {
	Preset string
	Text   string
}

func RequestedIntent(entry *config.EntryConfig) Intent {
	if entry == nil {
		return Intent{}
	}
	if entry.KConfig != "" {
		return Intent{Text: entry.KConfig}
	}
	return Intent{Preset: entry.SelectedPreset}
}

func (i Intent) Empty() bool { return i.Preset == "" && i.Text == "" }

func ValidateBuildConfigPath(raw string) (string, error) {
	return api.BindBuildConfigPath(raw)
}

type ClaimOptions struct {
	Entry     *api.KConfigEntry
	Unit      string
	Package   string
	Intent    Intent
	SourceDir string
	BuildDir  string
}

type Claim struct {
	unit      string
	pkg       string
	entry     *api.KConfigEntry
	intent    Intent
	artifact  bool
	identity  string
	path      string
	buildRel  string
	sourceDir string
	ensureMu  sync.Mutex
	generated bool
}

func NewClaim(opts ClaimOptions) (*Claim, error) {
	entry := opts.Entry
	c := &Claim{
		unit:      opts.Unit,
		pkg:       opts.Package,
		entry:     entry,
		intent:    opts.Intent,
		sourceDir: opts.SourceDir,
	}
	if entry != nil && entry.ConfigPath() != "" {
		if _, err := api.BindConfigPath(entry.ConfigPath()); err != nil {
			return nil, err
		}
	}
	if entry != nil && entry.BuildConfigPath() != "" {
		rel, err := ValidateBuildConfigPath(entry.BuildConfigPath())
		if err != nil {
			return nil, err
		}
		c.artifact = true
		c.buildRel = rel
		c.identity = "artifact\x00" + opts.Package + "\x00" + opts.Unit + "\x00" + rel
		if opts.BuildDir != "" {
			c.path = filepath.Clean(filepath.Join(opts.BuildDir, filepath.FromSlash(rel)))
		}
		return c, nil
	}
	c.path = canonicalConfigLocation(entry, opts.SourceDir)
	if c.path != "" {
		c.identity = "source\x00" + c.path
	}
	return c, nil
}

func (c *Claim) Unit() string             { return c.unit }
func (c *Claim) Package() string          { return c.pkg }
func (c *Claim) Entry() *api.KConfigEntry { return c.entry }
func (c *Claim) Intent() Intent           { return c.intent }
func (c *Claim) Artifact() bool           { return c.artifact }
func (c *Claim) Identity() string         { return c.identity }
func (c *Claim) Path() string             { return c.path }
func (c *Claim) BuildRel() string         { return c.buildRel }

func (c *Claim) DisplayPath() string {
	if c == nil {
		return ""
	}
	if c.path != "" {
		return c.path
	}
	if c.artifact {
		return "build:" + c.buildRel
	}
	return ""
}

func (c *Claim) SameContent(other *Claim) bool {
	if c == nil || other == nil || c.entry == nil || other.entry == nil {
		return c != nil && other != nil && c.entry == nil && other.entry == nil && c.intent == other.intent
	}
	return c.intent == other.intent && maps.Equal(c.entry.Patches(), other.entry.Patches())
}

func (c *Claim) Conflicts(other *Claim) bool {
	if c == nil || other == nil || c.identity == "" || c.identity != other.identity {
		return false
	}
	return !c.SameContent(other)
}

type PresetRequest struct {
	Entry          *api.KConfigEntry
	SelectedPreset string
	SourceDir      string
	ConfigPath     string
	RequirePreset  bool
	SkipExisting   bool
	RunMake        func(dir string, extraEnv map[string]string, args ...string) error
}

func GeneratePreset(req PresetRequest) (bool, error) {
	entry := req.Entry
	srcDir := req.SourceDir
	if srcDir == "" && entry != nil {
		srcDir = entry.SrcDir()
	}
	configName, err := configPathName(entry)
	if err != nil {
		return false, err
	}
	configPath := req.ConfigPath
	if configPath == "" {
		if srcDir == "" {
			return false, nil
		}
		configPath = filepath.Join(srcDir, configName)
	}
	if req.SkipExisting {
		if info, err := os.Stat(configPath); err == nil && info.Size() > 0 {
			return false, nil
		}
	}
	previous, statErr := os.Stat(configPath)
	old, readErr := os.ReadFile(configPath)
	preset := req.SelectedPreset
	if preset == "" && entry != nil {
		preset = cmp.Or(entry.SelectedPreset(), entry.DefaultPreset())
	}
	if preset == "" {
		if req.RequirePreset {
			return false, fmt.Errorf("no kconfig preset selected; configure one via AddKConfig().SetDefaultPreset(...) or vmake config")
		}
		return false, nil
	}
	var extraEnv map[string]string
	if req.ConfigPath != "" || configName != ".config" {
		if err := fs.EnsureParentDir(configPath); err != nil {
			return false, fmt.Errorf("create preset directory: %w", err)
		}
		extraEnv = map[string]string{"KCONFIG_CONFIG": filepath.ToSlash(configPath)}
	}
	if err := req.RunMake(srcDir, extraEnv, preset); err != nil {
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

func (c *Claim) Ensure(fallbackSrcDir, selectedPreset string, requirePreset bool, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
	if c == nil || c.intent.Text != "" || c.path == "" {
		return false, nil
	}
	c.ensureMu.Lock()
	defer c.ensureMu.Unlock()
	if c.generated {
		return false, nil
	}
	srcDir := fallbackSrcDir
	if c.entry != nil && (api.BindKConfigDeclaredSource(c.entry) != "" || srcDir == "") {
		srcDir = c.entry.SrcDir()
	}
	if srcDir == "" {
		srcDir = c.sourceDir
	}
	preset := cmp.Or(c.intent.Preset, selectedPreset)
	req := PresetRequest{
		Entry:          c.entry,
		SelectedPreset: preset,
		SourceDir:      srcDir,
		RequirePreset:  requirePreset,
		SkipExisting:   c.intent.Empty(),
		RunMake:        runMake,
	}
	if c.artifact {
		req.ConfigPath = c.path
	}
	generated, err := GeneratePreset(req)
	if err == nil {
		c.generated = generated
	}
	return generated, err
}

func configPathName(entry *api.KConfigEntry) (string, error) {
	if entry == nil || entry.ConfigPath() == "" {
		return ".config", nil
	}
	return api.BindConfigPath(entry.ConfigPath())
}

func SourceConfigPath(entry *api.KConfigEntry, fallbackSrcDir string) string {
	return canonicalConfigLocation(entry, fallbackSrcDir)
}

func canonicalConfigLocation(entry *api.KConfigEntry, fallback string) string {
	name, err := configPathName(entry)
	if err != nil {
		return ""
	}
	dir := fallback
	if entry != nil && entry.SrcDir() != "" {
		dir = entry.SrcDir()
	}
	if dir == "" {
		return ""
	}
	location := filepath.Join(dir, filepath.FromSlash(name))
	for range 40 {
		if real, err := filepath.EvalSymlinks(location); err == nil {
			return real
		}
		link, err := os.Readlink(location)
		if err != nil {
			break
		}
		if !filepath.IsAbs(link) {
			parent, err := filepath.EvalSymlinks(filepath.Dir(location))
			if err != nil {
				break
			}
			link = parent + string(filepath.Separator) + link
		}
		linkDir, base := filepath.Split(link)
		if real, err := filepath.EvalSymlinks(linkDir); err == nil {
			link = filepath.Join(real, base)
		}
		location = link
	}
	for p := filepath.Dir(location); ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			rel, err := filepath.Rel(p, location)
			if err == nil {
				return filepath.Join(real, rel)
			}
		}
		if filepath.Dir(p) == p {
			return location
		}
	}
}
