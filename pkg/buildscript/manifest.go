package buildscript

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	internalfs "github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/gitstore"
	"github.com/spock2300/vmake/pkg/api"
)

const ManifestFileName = "vmake.json"

var manifestTopLevelFields = []string{"script", "roots", "dev_roots", "repos", "modules", "exports", "sources", "visibility"}

type ScriptSection struct {
	Module  string   `json:"module,omitempty"`
	Root    string   `json:"root,omitempty"`
	Exports []string `json:"exports,omitempty"`
	Imports []string `json:"imports,omitempty"`
}

type RepoSpec struct {
	Native string `json:"native,omitempty"`
}

type ModuleSpec struct {
	Version string `json:"version,omitempty"`
	Path    string `json:"path,omitempty"`
}

func (m *ModuleSpec) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		m.Version = s
		m.Path = ""
		return nil
	}
	type alias ModuleSpec
	var obj alias
	if err := json.Unmarshal(data, &obj); err != nil {
		return fmt.Errorf("module spec must be a version constraint string or {\"version\"|\"path\"} object: %w", err)
	}
	*m = ModuleSpec(obj)
	return nil
}

func (m ModuleSpec) MarshalJSON() ([]byte, error) {
	if m.Path == "" {
		return json.Marshal(m.Version)
	}
	type alias ModuleSpec
	return json.Marshal(alias(m))
}

type Manifest struct {
	Script        *ScriptSection        `json:"script,omitempty"`
	Roots         []string              `json:"roots,omitempty"`
	DevRoots      []string              `json:"dev_roots,omitempty"`
	Repos         map[string]RepoSpec   `json:"repos,omitempty"`
	Modules       map[string]ModuleSpec `json:"modules,omitempty"`
	Exports       map[string]string     `json:"-"`
	HiddenExports map[string]bool       `json:"-"`
	Sources       map[string]string     `json:"sources,omitempty"`
	Visibility    *VisibilityPolicy     `json:"-"`
}

func (m Manifest) MarshalJSON() ([]byte, error) {
	type alias Manifest
	var exports map[string]any
	if len(m.Exports) > 0 {
		exports = make(map[string]any, len(m.Exports))
		for k, target := range m.Exports {
			if m.HiddenExports != nil && m.HiddenExports[k] {
				exports[k] = map[string]any{"target": target, "catalog": false}
			} else {
				exports[k] = target
			}
		}
	}
	return json.Marshal(struct {
		alias
		Exports map[string]any `json:"exports,omitempty"`
	}{
		alias:   alias(m),
		Exports: exports,
	})
}

func decodeManifestExports(raw json.RawMessage) (map[string]string, map[string]bool, error) {
	if string(raw) == "null" {
		return nil, nil, nil
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, nil, fmt.Errorf("exports must be an object: %w", err)
	}
	exports := make(map[string]string, len(entries))
	var hidden map[string]bool
	for key, val := range entries {
		var s string
		if err := json.Unmarshal(val, &s); err == nil {
			exports[key] = s
			continue
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(val, &obj); err != nil {
			return nil, nil, fmt.Errorf("exports[%q] must be a target string or {\"target\", \"catalog\"?} object", key)
		}
		for field := range obj {
			if field != "target" && field != "catalog" {
				return nil, nil, fmt.Errorf("exports[%q]: unknown field %q (allowed: target, catalog)", key, field)
			}
		}
		targetRaw, ok := obj["target"]
		if !ok {
			return nil, nil, fmt.Errorf("exports[%q]: missing required field \"target\"", key)
		}
		var target string
		if err := json.Unmarshal(targetRaw, &target); err != nil {
			return nil, nil, fmt.Errorf("exports[%q].target must be a string: %w", key, err)
		}
		exports[key] = target
		if catRaw, ok := obj["catalog"]; ok {
			var catalog bool
			if err := json.Unmarshal(catRaw, &catalog); err != nil {
				return nil, nil, fmt.Errorf("exports[%q].catalog must be a boolean: %w", key, err)
			}
			if !catalog {
				if hidden == nil {
					hidden = make(map[string]bool)
				}
				hidden[key] = true
			}
		}
	}
	return exports, hidden, nil
}

func decodeManifest(path string, data []byte, enforceVisibility bool) (*Manifest, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	for _, field := range slices.Sorted(maps.Keys(raw)) {
		if !slices.Contains(manifestTopLevelFields, field) {
			return nil, fmt.Errorf("unknown top-level field %q (allowed: %s)", field, strings.Join(manifestTopLevelFields, ", "))
		}
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if expRaw, ok := raw["exports"]; ok {
		exports, hidden, err := decodeManifestExports(expRaw)
		if err != nil {
			return nil, err
		}
		m.Exports = exports
		m.HiddenExports = hidden
	}
	if visRaw, ok := raw["visibility"]; ok && enforceVisibility {
		vis, err := decodeVisibilityPolicy(path, visRaw)
		if err != nil {
			return nil, err
		}
		m.Visibility = vis
	}
	return &m, nil
}

func LoadManifest(rootDir string) (*Manifest, bool, error) {
	return loadManifest(rootDir, true)
}

func LoadContainerManifest(rootDir string) (*Manifest, bool, error) {
	return loadManifest(rootDir, false)
}

func loadManifest(rootDir string, enforceVisibility bool) (*Manifest, bool, error) {
	path := filepath.Join(rootDir, ManifestFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Manifest{}, false, nil
		}
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	m, err := decodeManifest(path, data, enforceVisibility)
	if err != nil {
		var visErr *VisibilityConfigError
		if errors.As(err, &visErr) {
			return nil, true, err
		}
		return nil, true, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := m.Validate(path); err != nil {
		return nil, true, err
	}
	return m, true, nil
}

func (m *Manifest) Validate(path string) error {
	if m == nil {
		return nil
	}
	if err := validateLocalRootList(path, "roots", m.Roots); err != nil {
		return err
	}
	if err := validateLocalRootList(path, "dev_roots", m.DevRoots); err != nil {
		return err
	}
	for repoName, spec := range m.Repos {
		if err := gitstore.ValidateName(repoName); err != nil {
			return fmt.Errorf("%s: repos key %q: %w", path, repoName, err)
		}
		tmpl := strings.TrimSpace(spec.Native)
		if tmpl == "" {
			return fmt.Errorf("%s: repos[%q] must specify a non-empty \"native\" URL template", path, repoName)
		}
		if !strings.Contains(tmpl, "{name}") {
			return fmt.Errorf("%s: repos[%q].native %q must contain the {name} placeholder", path, repoName, spec.Native)
		}
	}
	for mod, spec := range m.Modules {
		if mod == api.LocalContainerID {
			return fmt.Errorf("%s: modules key %q must be an external container ID", path, mod)
		}
		if err := api.ValidateContainerID(mod); err != nil {
			return fmt.Errorf("%s: modules key %q: %w", path, mod, err)
		}
		if err := validateModuleSpec(spec); err != nil {
			return fmt.Errorf("%s: modules[%q]: %w", path, mod, err)
		}
	}
	if err := validateExports(path, m.Exports); err != nil {
		return err
	}
	if err := validateScriptSection(path, m.Script, m.Modules); err != nil {
		return err
	}
	for srcPkg, raw := range m.Sources {
		if err := api.ValidatePackageRef(srcPkg); err != nil {
			return fmt.Errorf("%s: sources key %q: %w", path, srcPkg, err)
		}
		if err := validateConstraint(raw); err != nil {
			return fmt.Errorf("%s: sources[%q]: %w", path, srcPkg, err)
		}
	}
	return nil
}

func validateModuleSpec(spec ModuleSpec) error {
	p := strings.TrimSpace(spec.Path)
	v := strings.TrimSpace(spec.Version)
	if p != "" {
		if v != "" {
			return fmt.Errorf("cannot specify both \"path\" and \"version\"")
		}
		if filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
			return fmt.Errorf("path %q must be relative to the project root", spec.Path)
		}
		return nil
	}
	return validateConstraint(v)
}

func validateConstraint(raw string) error {
	c := strings.TrimSpace(raw)
	if c == "" || c == "*" {
		return nil
	}
	if isHexCommit(c) {
		return nil
	}
	if _, ok := api.ParseConstraint(c); !ok {
		return fmt.Errorf("invalid version constraint %q", raw)
	}
	return nil
}

func isHexCommit(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func validateLocalRootList(path, field string, roots []string) error {
	seen := make(map[string]bool, len(roots))
	for _, root := range roots {
		if err := api.ValidatePackageRef(root); err != nil {
			return fmt.Errorf("%s: %s entry %q: %w", path, field, root, err)
		}
		if !api.IsLocalPackageID(root) {
			return fmt.Errorf("%s: %s entry %q must be a local package starting with '//'", path, field, root)
		}
		if seen[root] {
			return fmt.Errorf("%s: duplicate %s entry %q", path, field, root)
		}
		seen[root] = true
	}
	return nil
}

func validateRelativeExportPath(raw, label string, disallowColon bool) ([]string, error) {
	if raw == "." {
		return nil, nil
	}
	if raw == "" || strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") ||
		strings.Contains(raw, "\\") || strings.Contains(raw, "//") ||
		(disallowColon && strings.Contains(raw, ":")) {
		return nil, fmt.Errorf("invalid %s %q (use '.' or a clean relative path without leading/trailing '/')", label, raw)
	}
	segs := strings.Split(raw, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return nil, fmt.Errorf("invalid %s %q (path segments must not be empty, '.' or '..')", label, raw)
		}
	}
	return segs, nil
}

func validateExportKey(key string) error {
	_, err := validateRelativeExportPath(key, "export name", true)
	return err
}

func validateScriptSection(path string, script *ScriptSection, modules map[string]ModuleSpec) error {
	if script == nil {
		return nil
	}
	mod := strings.TrimSpace(script.Module)
	if mod != "" {
		if !validModulePath(mod) {
			return fmt.Errorf("%s: invalid script.module %q", path, script.Module)
		}
		if hasTwoSegmentDuplicate(mod) {
			return fmt.Errorf("%s: invalid script.module %q (two-segment identical path is not supported)", path, script.Module)
		}
	}
	if len(script.Exports) > 0 && mod == "" {
		return fmt.Errorf("%s: non-empty script.exports requires non-empty script.module", path)
	}
	seenExports := make(map[string]bool, len(script.Exports))
	for _, exp := range script.Exports {
		if err := validateScriptExport(exp, mod); err != nil {
			return fmt.Errorf("%s: script.exports entry %q: %w", path, exp, err)
		}
		if seenExports[exp] {
			return fmt.Errorf("%s: duplicate script.exports entry %q", path, exp)
		}
		seenExports[exp] = true
	}
	seenImports := make(map[string]bool, len(script.Imports))
	for _, imp := range script.Imports {
		if imp == api.LocalContainerID {
			return fmt.Errorf("%s: script.imports entry %q cannot reference local container", path, imp)
		}
		if err := api.ValidateContainerID(imp); err != nil {
			return fmt.Errorf("%s: script.imports entry %q: %w", path, imp, err)
		}
		if seenImports[imp] {
			return fmt.Errorf("%s: duplicate script.imports entry %q", path, imp)
		}
		seenImports[imp] = true
		if _, ok := modules[imp]; !ok {
			return fmt.Errorf("%s: script.imports entry %q is not declared in \"modules\"", path, imp)
		}
	}
	return nil
}

func validateScriptExport(exp, modulePath string) error {
	segs, err := validateRelativeExportPath(exp, "script export path", false)
	if err != nil || len(segs) == 0 {
		return err
	}
	for _, seg := range segs {
		if seg == "vendor" || seg == "internal" {
			return fmt.Errorf("invalid script export path %q (cannot export %q package)", exp, seg)
		}
	}
	if hasTwoSegmentDuplicate(exp) {
		return fmt.Errorf("invalid script export path %q (two-segment identical path <x>/<x> is not supported)", exp)
	}
	if modulePath != "" {
		full := modulePath + "/" + exp
		if hasTwoSegmentDuplicate(full) {
			return fmt.Errorf("invalid script export path %q: full import path %q is a two-segment identical path <x>/<x>", exp, full)
		}
	}
	return nil
}

func hasTwoSegmentDuplicate(p string) bool {
	parts := strings.Split(p, "/")
	return len(parts) == 2 && parts[0] == parts[1]
}

func (m *Manifest) ScriptExports() []string {
	if m == nil || m.Script == nil || len(m.Script.Exports) == 0 {
		return nil
	}
	return slices.Clone(m.Script.Exports)
}

func (m *Manifest) ScriptImports() []string {
	if m == nil || m.Script == nil || len(m.Script.Imports) == 0 {
		return nil
	}
	return slices.Clone(m.Script.Imports)
}

func (m *Manifest) HasScriptExport(relPkg string) bool {
	if m == nil || m.Script == nil || len(m.Script.Exports) == 0 {
		return false
	}
	relPkg = cmp.Or(strings.Trim(filepath.ToSlash(relPkg), "/"), ".")
	return slices.Contains(m.Script.Exports, relPkg)
}

func (m *Manifest) HasScriptImport(containerID string) bool {
	if m == nil || m.Script == nil || len(m.Script.Imports) == 0 {
		return false
	}
	return slices.Contains(m.Script.Imports, containerID)
}

func validateExports(path string, exports map[string]string) error {
	seenTargets := make(map[string]string, len(exports))
	for key, target := range exports {
		if err := validateExportKey(key); err != nil {
			return fmt.Errorf("%s: exports[%q]: %w", path, key, err)
		}
		if err := api.ValidatePackageRef(target); err != nil {
			return fmt.Errorf("%s: exports[%q] target %q: %w", path, key, target, err)
		}
		if !api.IsLocalPackageID(target) {
			return fmt.Errorf("%s: exports[%q] target %q must be a local package starting with '//'", path, key, target)
		}
		if prev, dup := seenTargets[target]; dup {
			return fmt.Errorf("%s: exports[%q] and exports[%q] both target %q; export targets must be unique", path, prev, key, target)
		}
		seenTargets[target] = key
	}
	return nil
}

func (m *Manifest) HasExports() bool {
	return m != nil && m.Exports != nil
}

func (m *Manifest) ExportNames() []string {
	if !m.HasExports() {
		return nil
	}
	return slices.Sorted(maps.Keys(m.Exports))
}

func (m *Manifest) CatalogExportNames() []string {
	if !m.HasExports() {
		return nil
	}
	out := make([]string, 0, len(m.Exports))
	for k := range m.Exports {
		if m.HiddenExports != nil && m.HiddenExports[k] {
			continue
		}
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (m *Manifest) ResolveExport(reqRelPath string) (string, bool) {
	reqRelPath = strings.Trim(filepath.ToSlash(reqRelPath), "/")
	if !m.HasExports() {
		return reqRelPath, true
	}
	key := reqRelPath
	if key == "" {
		key = "."
	}
	target, ok := m.Exports[key]
	if !ok {
		return "", false
	}
	rel, _ := api.LocalRelPath(target)
	return rel, true
}

func (m *Manifest) ExportKeyForRelPath(relPath string) (string, bool) {
	if !m.HasExports() {
		return "", false
	}
	relPath = strings.Trim(filepath.ToSlash(relPath), "/")
	want := api.LocalContainerID
	if relPath != "" {
		want = api.LocalContainerID + relPath
	}
	for k, target := range m.Exports {
		if target == want {
			if k == "." {
				return "", true
			}
			return k, true
		}
	}
	return "", false
}

func (m *Manifest) IsExportedRelPath(relPath string) bool {
	if !m.HasExports() {
		return true
	}
	_, ok := m.ExportKeyForRelPath(relPath)
	return ok
}

func (m *Manifest) ExportKeyCollision(relPath string) (string, string, bool) {
	if !m.HasExports() {
		return "", "", false
	}
	if _, exported := m.ExportKeyForRelPath(relPath); exported {
		return "", "", false
	}
	relPath = strings.Trim(filepath.ToSlash(relPath), "/")
	key := relPath
	if key == "" {
		key = "."
	}
	if target, ok := m.Exports[key]; ok {
		return key, target, true
	}
	return "", "", false
}

func (m *Manifest) CanonicalPackageID(containerID, relPath string) string {
	relPath = strings.Trim(filepath.ToSlash(relPath), "/")
	if containerID == "" || containerID == api.LocalContainerID {
		if relPath == "" {
			return api.LocalContainerID
		}
		return api.LocalContainerID + relPath
	}
	if m.HasExports() {
		if expKey, ok := m.ExportKeyForRelPath(relPath); ok {
			if expKey == "" {
				return containerID
			}
			return containerID + "/" + expKey
		}
	}
	if relPath == "" {
		return containerID
	}
	return containerID + "/" + relPath
}

func (m *Manifest) InternalRefMap(containerID string) map[string]string {
	if !m.HasExports() || containerID == "" || containerID == api.LocalContainerID {
		return nil
	}
	out := make(map[string]string, len(m.Exports))
	for k, target := range m.Exports {
		if k == "." {
			out[target] = containerID
		} else {
			out[target] = containerID + "/" + k
		}
	}
	return out
}

func (m *Manifest) EffectiveRoots(rootDir string) ([]string, error) {
	if m != nil && len(m.Roots) > 0 {
		return slices.Clone(m.Roots), nil
	}
	if m != nil && len(m.DevRoots) > 0 {
		return slices.Clone(m.DevRoots), nil
	}
	if _, err := os.Stat(filepath.Join(rootDir, "build.go")); err == nil {
		return []string{api.LocalContainerID}, nil
	}
	return nil, fmt.Errorf("no roots or dev_roots declared in %s and no root build.go found in %s", ManifestFileName, rootDir)
}

func (m *Manifest) MatchModule(ref string) (containerID, relPath string, spec ModuleSpec, ok bool) {
	if m == nil || len(m.Modules) == 0 || ref == "" || api.IsLocalPackageID(ref) {
		return "", "", ModuleSpec{}, false
	}
	bestLen := -1
	for mod, rawSpec := range m.Modules {
		trimmed := ModuleSpec{
			Version: strings.TrimSpace(rawSpec.Version),
			Path:    strings.TrimSpace(rawSpec.Path),
		}
		if ref == mod {
			if len(mod) > bestLen {
				bestLen = len(mod)
				containerID, relPath, spec, ok = mod, "", trimmed, true
			}
			continue
		}
		if strings.HasPrefix(ref, mod+"/") && len(mod) > bestLen {
			bestLen = len(mod)
			containerID, relPath, spec, ok = mod, strings.TrimPrefix(ref, mod+"/"), trimmed, true
		}
	}
	return containerID, relPath, spec, ok
}

var ErrMissingBuildScript = errors.New("build.go not found")

func LoadPackageSource(rootDir, containerID, relPath string, origin api.SourceOrigin) (*Source, error) {
	relPath = strings.Trim(filepath.ToSlash(relPath), "/")
	dir := rootDir
	if relPath != "" {
		dir = filepath.Join(rootDir, filepath.FromSlash(relPath))
	}
	buildGo := filepath.Join(dir, "build.go")
	if _, err := os.Stat(buildGo); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w in %s", ErrMissingBuildScript, dir)
		}
		return nil, fmt.Errorf("stat %s: %w", buildGo, err)
	}
	id := containerID
	if containerID == api.LocalContainerID {
		if relPath != "" {
			id = api.LocalContainerID + relPath
		}
	} else if relPath != "" {
		id = containerID + "/" + relPath
	}
	opts, err := DetectScriptOptions(dir, rootDir)
	if err != nil {
		return nil, err
	}
	src := NewSource(id, buildGo, dir, origin)
	src.Container = containerID
	src.RelPath = relPath
	src.Script = opts
	return src, nil
}

type ExportValidationIssue struct {
	Category string
	Message  string
}

func (m *Manifest) ValidateScriptExports(workDir string) []ExportValidationIssue {
	if m == nil || m.Script == nil || len(m.Script.Exports) == 0 {
		return nil
	}
	scriptRoot := cmp.Or(strings.TrimSpace(m.Script.Root), ".")
	if filepath.IsAbs(scriptRoot) {
		return []ExportValidationIssue{{
			Category: "manifest",
			Message:  fmt.Sprintf("script.root must be relative, got %q", m.Script.Root),
		}}
	}
	rootDir := filepath.Clean(filepath.Join(workDir, filepath.FromSlash(scriptRoot)))
	if !internalfs.WithinDir(workDir, rootDir) {
		return []ExportValidationIssue{{
			Category: "manifest",
			Message:  fmt.Sprintf("script.root %q escapes project root", m.Script.Root),
		}}
	}
	var issues []ExportValidationIssue
	for _, exp := range m.Script.Exports {
		expDir := rootDir
		if exp != "." {
			expDir = filepath.Join(rootDir, filepath.FromSlash(exp))
		}
		info, err := os.Stat(expDir)
		if err != nil {
			issues = append(issues, ExportValidationIssue{
				Category: "scriptExports",
				Message:  fmt.Sprintf("script.exports entry %q: directory %s does not exist", exp, expDir),
			})
			continue
		}
		if !info.IsDir() {
			issues = append(issues, ExportValidationIssue{
				Category: "scriptExports",
				Message:  fmt.Sprintf("script.exports entry %q: %s is not a directory", exp, expDir),
			})
			continue
		}
		entries, err := os.ReadDir(expDir)
		if err != nil {
			issues = append(issues, ExportValidationIssue{
				Category: "scriptExports",
				Message:  fmt.Sprintf("script.exports entry %q: read directory %s: %v", exp, expDir, err),
			})
			continue
		}
		hasNonTestGo := slices.ContainsFunc(entries, func(e os.DirEntry) bool {
			return !e.IsDir() && strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go")
		})
		if !hasNonTestGo {
			issues = append(issues, ExportValidationIssue{
				Category: "scriptExports",
				Message:  fmt.Sprintf("script.exports entry %q: directory %s contains no non-_test.go .go files", exp, expDir),
			})
		}
	}
	return issues
}
