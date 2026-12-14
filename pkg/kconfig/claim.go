package kconfig

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

// Intent is the configuration-declared Kconfig content request for one
// package. Plain build options and source-tree .config files do not create an
// intent.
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

// ValidateBuildConfigPath enforces a normalized relative path contained by
// the package build directory.
func ValidateBuildConfigPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "\\") {
		return "", fmt.Errorf("build config path %q must be relative to BuildDir()", raw)
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	cleaned := path.Clean(slashed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains("/"+cleaned+"/", "/../") {
		return "", fmt.Errorf("build config path %q must stay inside BuildDir()", raw)
	}
	if !filepath.IsLocal(filepath.FromSlash(cleaned)) {
		return "", fmt.Errorf("build config path %q must stay inside BuildDir()", raw)
	}
	return cleaned, nil
}

// ClaimOptions describes one package's Kconfig content location and intent.
// BuildDir may be empty while a tree is unmaterialized; artifact identity is
// still stable through Package, Unit and BuildRel.
type ClaimOptions struct {
	Entry     *api.KConfigEntry
	Unit      string
	Package   string
	Intent    Intent
	SourceDir string
	BuildDir  string
}

// Claim is the single identity for one Kconfig content target. Shared source
// .config claims with different content conflict; per-unit build artifacts
// have distinct identities.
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

func (c *Claim) ReadText() (string, bool) {
	if c == nil || c.path == "" {
		return "", false
	}
	data, err := os.ReadFile(c.path)
	return string(data), err == nil
}

// PresetRequest is the single preset-generation entry point. It covers source
// .config files, per-unit build artifacts, and the editor's explicit force
// regeneration mode.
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
	configName := ".config"
	if entry != nil && entry.ConfigPath() != "" {
		configName = entry.ConfigPath()
	}
	configPath := req.ConfigPath
	if configPath == "" {
		if srcDir == "" {
			return false, nil
		}
		configPath = filepath.Join(srcDir, configName)
	} else {
		configName = filepath.Base(configPath)
		if srcDir == "" && entry != nil {
			srcDir = entry.SrcDir()
		}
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
		if entry.SelectedPreset() != "" {
			preset = entry.SelectedPreset()
		} else {
			preset = entry.DefaultPreset()
		}
	}
	if preset == "" {
		if req.RequirePreset {
			return false, fmt.Errorf("no kconfig preset selected; configure one via AddKConfig().SetDefaultPreset(...) or vmake config")
		}
		return false, nil
	}
	var extraEnv map[string]string
	if configName != ".config" {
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

// Ensure applies the claim's generation guard: explicit text never generates;
// explicit preset claims generate once; default claims skip a nonempty file.
func (c *Claim) Ensure(fallbackSrcDir, selectedPreset string, requirePreset bool, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
	if c == nil || c.intent.Text != "" || c.generated {
		return false, nil
	}
	if c.path == "" {
		return false, nil
	}
	srcDir := fallbackSrcDir
	if srcDir == "" && c.entry != nil {
		srcDir = c.entry.SrcDir()
	}
	if srcDir == "" {
		srcDir = c.sourceDir
	}
	preset := c.intent.Preset
	if preset == "" {
		preset = selectedPreset
	}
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

func SourceConfigPath(entry *api.KConfigEntry, fallbackSrcDir string) string {
	return canonicalConfigLocation(entry, fallbackSrcDir)
}

func canonicalConfigLocation(entry *api.KConfigEntry, fallback string) string {
	dir := fallback
	if entry != nil && entry.SrcDir() != "" {
		dir = entry.SrcDir()
	}
	if dir == "" {
		return ""
	}
	name := ".config"
	if entry != nil && entry.ConfigPath() != "" {
		name = entry.ConfigPath()
	}
	location := filepath.Join(dir, name)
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
