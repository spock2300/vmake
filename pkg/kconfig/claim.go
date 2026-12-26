package kconfig

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
)

type Intent struct {
	Preset string
	Text   string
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
	spec := api.BindKConfigSpec(entry)
	if entry != nil && spec.ConfigPath != "" {
		if _, err := api.BindConfigPath(spec.ConfigPath); err != nil {
			return nil, err
		}
	}
	if entry != nil && spec.BuildConfigPath != "" {
		rel, err := ValidateBuildConfigPath(spec.BuildConfigPath)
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
	location, err := resolveConfigLocation(entry, opts.SourceDir)
	if err != nil {
		return nil, err
	}
	c.path = location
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
	return c.intent == other.intent && maps.Equal(api.BindKConfigSpec(c.entry).Patches, api.BindKConfigSpec(other.entry).Patches)
}

func (c *Claim) PlanKey() string {
	if c == nil {
		return ""
	}
	if c.artifact && c.path != "" {
		return "artifact-path\x00" + c.path
	}
	return c.identity
}

func (c *Claim) RestorePath(path string) (bool, error) {
	if err := c.ValidatePath(path); err != nil {
		return false, err
	}
	text := api.BindPatchedKConfig(c.intent.Text, api.BindKConfigSpec(c.entry).Patches)
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if string(existing) == text {
		return false, nil
	}
	if err := fs.EnsureParentDir(path); err != nil {
		return false, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".vmake-kconfig-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(text); err == nil {
		err = f.Chmod(0644)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return false, err
	}
	if err := fs.RenameRetry(f.Name(), path); err != nil {
		return false, err
	}
	return true, nil
}

type Plan struct {
	claims map[string]*Claim
}

func NewPlan() *Plan {
	return &Plan{claims: make(map[string]*Claim)}
}

func BuildPlan(claims ...*Claim) (*Plan, error) {
	plan := NewPlan()
	for _, claim := range claims {
		if err := plan.Add(claim); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func (p *Plan) Clone() *Plan {
	out := NewPlan()
	if p != nil {
		maps.Copy(out.claims, p.claims)
	}
	return out
}

func (p *Plan) Len() int {
	if p == nil {
		return 0
	}
	return len(p.claims)
}

func (p *Plan) Lookup(claim *Claim) *Claim {
	if p == nil || claim == nil {
		return nil
	}
	return p.claims[claim.PlanKey()]
}

func (p *Plan) Claims() []*Claim {
	if p == nil || len(p.claims) == 0 {
		return nil
	}
	out := make([]*Claim, 0, len(p.claims))
	for _, key := range slices.Sorted(maps.Keys(p.claims)) {
		out = append(out, p.claims[key])
	}
	return out
}

func (p *Plan) Add(claim *Claim) error {
	if p == nil || claim == nil || claim.Identity() == "" || claim.Intent().Empty() {
		return nil
	}
	if p.claims == nil {
		p.claims = make(map[string]*Claim)
	}
	key := claim.PlanKey()
	if prev := p.claims[key]; prev != nil {
		if !prev.SameContent(claim) {
			return fmt.Errorf("shared package %s has conflicting Kconfig .config content between unit %q and unit %q (%s, %s)", prev.Package(), prev.Unit(), claim.Unit(), claim.Package(), prev.DisplayPath())
		}
		return nil
	}
	p.claims[key] = claim
	return nil
}

func (p *Plan) Merge(other *Plan) error {
	if p == nil || other == nil {
		return nil
	}
	for _, claim := range other.Claims() {
		if err := p.Add(claim); err != nil {
			return err
		}
	}
	return nil
}

func (p *Plan) Restore(onRestored func(pkg string, size int)) error {
	if p == nil {
		return nil
	}
	for _, claim := range p.Claims() {
		if claim.Intent().Text == "" || claim.Path() == "" {
			continue
		}
		written, err := claim.RestorePath(claim.Path())
		if err != nil {
			return fmt.Errorf("restore kconfig %s: %w", claim.Package(), err)
		}
		if written && onRestored != nil {
			text := api.BindPatchedKConfig(claim.Intent().Text, api.BindKConfigSpec(claim.Entry()).Patches)
			onRestored(claim.Package(), len(text))
		}
	}
	return nil
}

type PresetRequest struct {
	Entry          *api.KConfigEntry
	SelectedPreset string
	SourceDir      string
	ConfigPath     string
	RequirePreset  bool
	SkipExisting   bool
	RunMake        func(dir string, extraEnv map[string]string, args ...string) error
	artifactPath   bool
}

func GeneratePreset(req PresetRequest) (bool, error) {
	entry := req.Entry
	spec := api.BindKConfigSpec(entry)
	srcDir := req.SourceDir
	if srcDir == "" && entry != nil {
		srcDir = spec.SrcDir
	}
	configName, err := configPathName(entry)
	if err != nil {
		return false, err
	}
	configPath := req.ConfigPath
	if req.artifactPath {
		if configPath == "" {
			return false, fmt.Errorf("artifact config path is empty")
		}
		configPath = filepath.Clean(configPath)
	} else if configPath != "" {
		if srcDir == "" {
			return false, fmt.Errorf("cannot verify Kconfig config path %q without a source directory", configPath)
		}
		root, err := canonicalConfigRoot(srcDir)
		if err != nil {
			return false, fmt.Errorf("Kconfig source directory %q: %w", srcDir, err)
		}
		candidate := configPath
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(root, candidate)
		}
		resolved, err := containedConfigPath(root, candidate)
		if err != nil {
			return false, err
		}
		configPath = resolved
	} else {
		if srcDir == "" {
			return false, nil
		}
		root, err := canonicalConfigRoot(srcDir)
		if err != nil {
			return false, fmt.Errorf("Kconfig source directory %q: %w", srcDir, err)
		}
		resolved, err := containedConfigPath(root, filepath.Join(root, filepath.FromSlash(configName)))
		if err != nil {
			return false, err
		}
		configPath = resolved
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
		preset = spec.DefaultPreset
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
		if err := ApplyPatches(configPath, spec.Patches); err != nil {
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
		srcDir = api.BindKConfigSpec(c.entry).SrcDir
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
		artifactPath:   c.artifact,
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
	cfgPath := api.BindKConfigSpec(entry).ConfigPath
	if entry == nil || cfgPath == "" {
		return ".config", nil
	}
	return api.BindConfigPath(cfgPath)
}

func SourceConfigPath(entry *api.KConfigEntry, fallbackSrcDir string) string {
	location, err := resolveConfigLocation(entry, fallbackSrcDir)
	if err != nil {
		return ""
	}
	return location
}

func ResolveConfigPath(entry *api.KConfigEntry, fallbackSrcDir string) (string, error) {
	return resolveConfigLocation(entry, fallbackSrcDir)
}

func (c *Claim) ValidatePath(path string) error {
	if c == nil {
		return fmt.Errorf("nil Kconfig claim")
	}
	if c.artifact {
		if path != c.path {
			return fmt.Errorf("Kconfig artifact path %q does not match claim path %q", path, c.path)
		}
		return nil
	}
	dir := configSourceDir(c.entry, c.sourceDir)
	if dir == "" {
		return fmt.Errorf("Kconfig source directory is empty; cannot verify config path %q", path)
	}
	root, err := canonicalConfigRoot(dir)
	if err != nil {
		return fmt.Errorf("Kconfig source directory %q: %w", dir, err)
	}
	candidate := path
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	_, err = containedConfigPath(root, candidate)
	return err
}

func canonicalConfigLocation(entry *api.KConfigEntry, fallback string) string {
	location, err := resolveConfigLocation(entry, fallback)
	if err != nil {
		return ""
	}
	return location
}

func configSourceDir(entry *api.KConfigEntry, fallback string) string {
	if src := api.BindKConfigSpec(entry).SrcDir; entry != nil && src != "" {
		return src
	}
	return fallback
}

func resolveConfigLocation(entry *api.KConfigEntry, fallback string) (string, error) {
	name, err := configPathName(entry)
	if err != nil {
		return "", err
	}
	dir := configSourceDir(entry, fallback)
	if dir == "" {
		return "", nil
	}
	root, err := canonicalConfigRoot(dir)
	if err != nil {
		return "", fmt.Errorf("Kconfig source directory %q: %w", dir, err)
	}
	return containedConfigPath(root, filepath.Join(root, filepath.FromSlash(name)))
}

func canonicalConfigRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return resolvePathAllowMissing(filepath.Clean(abs), 0)
}

func containedConfigPath(root, candidate string) (string, error) {
	target, err := resolvePathAllowMissing(candidate, 0)
	if err != nil {
		return "", fmt.Errorf("Kconfig config path %q: %w", candidate, err)
	}
	if !withinDir(root, target) {
		return "", fmt.Errorf("Kconfig config path %q escapes SrcDir() after resolving symbolic links (%s)", candidate, target)
	}
	if filepath.Clean(target) == filepath.Clean(root) {
		return "", fmt.Errorf("Kconfig config path %q resolves to SrcDir() itself", candidate)
	}
	return target, nil
}

func resolvePathAllowMissing(path string, links int) (string, error) {
	if links > 40 {
		return "", fmt.Errorf("too many symbolic links resolving %q", path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real, nil
	}
	info, lerr := os.Lstat(abs)
	if lerr != nil {
		if isMissingPathError(lerr) {
			parent, err := resolvePathAllowMissing(filepath.Dir(abs), links)
			if err != nil {
				return "", err
			}
			return filepath.Join(parent, filepath.Base(abs)), nil
		}
		return "", lerr
	}
	if info.Mode()&os.ModeSymlink != 0 {
		link, err := os.Readlink(abs)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(link) {
			parent, err := resolvePathAllowMissing(filepath.Dir(abs), links)
			if err != nil {
				return "", err
			}
			link = filepath.Join(parent, link)
		}
		return resolvePathAllowMissing(link, links+1)
	}
	if _, err := filepath.EvalSymlinks(abs); err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

func isMissingPathError(err error) bool {
	return os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR)
}
