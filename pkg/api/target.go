package api

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/externalplan"
)

type PostLinkStep struct {
	Tool string
	Args []string
}

type Target struct {
	name              string
	pkgName           string
	ownerCtx          *BuildContext
	kind              TargetKind
	isDefault         bool
	isTest            bool
	testSerial        bool
	testTimeout       int
	skipReason        string
	files             []string
	excludeFiles      []string
	includes          []string
	publicIncludes    []string
	includeRules      map[string][]string
	defines           []string
	publicDefines     []string
	links             []string
	publicLinks       []string
	providedLibs      []string
	deps              []string
	privateDeps       []string
	objectInputs      []string
	unitDeps          []CrossUnitOutputEdge
	useRequires       bool
	noLink            bool
	cflags            []string
	publicCFlags      []string
	cxxflags          []string
	publicCxxFlags    []string
	ldflags           []string
	publicLdFlags     []string
	installDir        string
	installState      BindTargetInstallMode
	buildFunc         ActionFunc
	prebuilt          string
	linkerScript      string
	versionScript     string
	excludeLibs       []string
	symbolBinding     string
	symbolPrefix      string
	keepGlobalSymbols string
	postLinks         []PostLinkStep
	postLinkDeps      []string
	inputs            []string
	consumedOutputs   []string
	outputs           []string
	namedOutputs      map[string]string
	meta              map[string]any
	actionInputs      map[string]any
	genRules          []GenRule
	externalActions   []externalplan.Action
}

func (t *Target) requireMutable(op string) {
	if t != nil && t.ownerCtx != nil {
		t.ownerCtx.requireMutable(op)
	}
}

func (t *Target) SetKind(kind TargetKind) *Target {
	t.requireMutable("SetKind")
	t.kind = kind
	return t
}

func (t *Target) SetDefault(isDefault bool) *Target {
	t.requireMutable("SetDefault")
	t.isDefault = isDefault
	return t
}

func (t *Target) SetTest(v bool) *Target {
	t.requireMutable("SetTest")
	t.isTest = v
	return t
}

func (t *Target) SetSkip(reason string) *Target {
	t.requireMutable("SetSkip")
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		fatalScript(t.pkgName, "SetSkip", "target %q: skip reason must not be empty", t.name)
	}
	t.skipReason = trimmed
	return t
}

func (t *Target) skipReasonStr() string { return t.skipReason }

func (t *Target) SetTestSerial(v bool) *Target {
	t.requireMutable("SetTestSerial")
	t.testSerial = v
	return t
}

func (t *Target) isTestSerialFlag() bool { return t.testSerial }

func (t *Target) SetTestTimeout(seconds int) *Target {
	t.requireMutable("SetTestTimeout")
	if seconds < 0 {
		fatalScript(t.pkgName, "SetTestTimeout", "target %q: timeout must be >= 0 seconds, got %d", t.name, seconds)
	}
	t.testTimeout = seconds
	return t
}

func (t *Target) testTimeoutSec() int { return t.testTimeout }

func (t *Target) addStrings(dst *[]string, items []string) *Target {
	t.requireMutable("Add*")
	*dst = append(*dst, filterNonEmpty(items)...)
	return t
}

func (t *Target) removeFrom(dst *[]string, items []string) *Target {
	t.requireMutable("Remove*")
	*dst = removeStrings(*dst, filterNonEmpty(items)...)
	return t
}

func (t *Target) AddFiles(files ...string) *Target {
	return t.addStrings(&t.files, files)
}

func (t *Target) RemoveFiles(files ...string) *Target {
	return t.addStrings(&t.excludeFiles, files)
}

func (t *Target) AddIncludes(dirs ...string) *Target {
	return t.addStrings(&t.includes, dirs)
}

func (t *Target) AddPublicIncludes(dirs ...string) *Target {
	t.requireMutable("AddPublicIncludes")
	strs := filterNonEmpty(dirs)
	if len(strs) == 0 {
		return t
	}
	for _, d := range strs {
		if strings.HasPrefix(strings.TrimSpace(d), "@") {
			fatalScript(t.pkgName, "AddPublicIncludes", "target %q: @-prefixed include filter %q is not supported; use AddPublicIncludeFiles(dir, patterns...)", t.name, d)
		}
	}
	t.publicIncludes = append(t.publicIncludes, strs...)
	if t.includeRules != nil {
		for _, d := range strs {
			key := filepath.ToSlash(filepath.Clean(d))
			delete(t.includeRules, key)
		}
	}
	return t
}

func (t *Target) AddPublicIncludeFiles(dir string, patterns ...string) *Target {
	t.requireMutable("AddPublicIncludeFiles")
	trimmedDir := strings.TrimSpace(dir)
	if trimmedDir == "" {
		fatalScript(t.pkgName, "AddPublicIncludeFiles", "target %q: include directory must not be empty", t.name)
	}
	if len(patterns) == 0 {
		fatalScript(t.pkgName, "AddPublicIncludeFiles", "target %q: at least one header pattern is required", t.name)
	}
	cleanPatterns := make([]string, 0, len(patterns))
	for _, p := range patterns {
		tp := strings.TrimSpace(p)
		if tp == "" {
			fatalScript(t.pkgName, "AddPublicIncludeFiles", "target %q: header pattern must not be empty", t.name)
		}
		if strings.HasPrefix(tp, "@") {
			fatalScript(t.pkgName, "AddPublicIncludeFiles", "target %q: header pattern %q must not start with '@'", t.name, p)
		}
		cleanPatterns = append(cleanPatterns, tp)
	}
	t.publicIncludes = append(t.publicIncludes, trimmedDir)
	if t.includeRules == nil {
		t.includeRules = make(map[string][]string)
	}
	key := filepath.ToSlash(filepath.Clean(trimmedDir))
	t.includeRules[key] = append(t.includeRules[key], cleanPatterns...)
	return t
}

func (t *Target) includeRule(dir string) []string {
	if t.includeRules == nil {
		return nil
	}
	key := filepath.ToSlash(filepath.Clean(dir))
	if rules, ok := t.includeRules[key]; ok {
		return rules
	}
	return t.includeRules[dir]
}

func (t *Target) AddDefines(defines ...string) *Target {
	return t.addStrings(&t.defines, defines)
}

func (t *Target) AddPublicDefines(defines ...string) *Target {
	return t.addStrings(&t.publicDefines, defines)
}

func (t *Target) AddLinks(libs ...string) *Target {
	return t.addStrings(&t.links, libs)
}

func (t *Target) AddPublicLinks(libs ...string) *Target {
	return t.addStrings(&t.publicLinks, libs)
}

func (t *Target) AddProvidedLibs(libs ...string) *Target {
	return t.addStrings(&t.providedLibs, libs)
}

func (t *Target) appendDepRefs(dst *[]string, op string, rejectCrossUnit bool, crossUnitSuffix string, targets ...string) *Target {
	t.requireMutable(op)
	for _, d := range filterNonEmpty(targets) {
		if rejectCrossUnit && strings.HasPrefix(d, "@") {
			fatalScript(t.pkgName, op, "cross-unit reference %q is not allowed in %s%s", d, op, crossUnitSuffix)
		}
		if _, err := ParseDepRef(d); err != nil {
			fatalScript(t.pkgName, op, "%v", err)
		}
		*dst = append(*dst, d)
	}
	return t
}

func (t *Target) AddDeps(targets ...string) *Target {
	return t.appendDepRefs(&t.deps, "AddDeps", false, "", targets...)
}

func (t *Target) AddPrivateDeps(targets ...string) *Target {
	return t.appendDepRefs(&t.privateDeps, "AddPrivateDeps", true, "; use UseTargetOutput instead", targets...)
}

func (t *Target) AddObjectInputs(targets ...string) *Target {
	return t.appendDepRefs(&t.objectInputs, "AddObjectInputs", true, "", targets...)
}

type CrossUnitOutputEdge struct {
	Unit       string `json:"unit"`
	Package    string `json:"package"`
	Target     string `json:"target"`
	OutputName string `json:"outputName,omitempty"`
	Raw        string `json:"raw,omitempty"`
}

func (t *Target) UseTargetOutput(ref string, name ...string) string {
	return t.useTargetOutput("UseTargetOutput", false, ref, name...)
}

func (t *Target) UseOptionalTargetOutput(ref string, name ...string) string {
	return t.useTargetOutput("UseOptionalTargetOutput", true, ref, name...)
}

func (t *Target) useTargetOutput(op string, optional bool, ref string, name ...string) string {
	t.requireMutable(op)
	if len(name) > 1 {
		fatalScript(t.pkgName, op, "expected at most 1 output name, got %d", len(name))
	}
	if t.ownerCtx == nil || t.ownerCtx.targetOutputResolver == nil {
		fatalScript(t.pkgName, op, "not available")
	}
	outName := ""
	if len(name) == 1 {
		outName = name[0]
	}
	var parsed *DepRef
	var err error
	if strings.HasPrefix(ref, "@") {
		parsed, err = ParseCrossUnitOutputRef(ref)
		if err != nil {
			fatalScript(t.pkgName, op, "%w", err)
		}
	}
	pathOrToken, err := t.ownerCtx.targetOutputResolver(t, ref, outName)
	if err != nil {
		if optional && outName != "" && BindIsNamedOutputNotFound(err) {
			return ""
		}
		fatalScript(t.pkgName, op, "%w", err)
	}
	if parsed != nil {
		edge := CrossUnitOutputEdge{
			Unit:       parsed.Unit,
			Package:    parsed.Pkg,
			Target:     parsed.Target,
			OutputName: outName,
			Raw:        ref,
		}
		if !slices.ContainsFunc(t.unitDeps, func(e CrossUnitOutputEdge) bool {
			return e.Unit == edge.Unit && e.Package == edge.Package && e.Target == edge.Target && e.OutputName == edge.OutputName
		}) {
			t.unitDeps = append(t.unitDeps, edge)
		}
	} else if !t.hasDep(ref) && !t.hasPrivateDep(ref) {
		t.AddPrivateDeps(ref)
	}
	if !slices.Contains(t.consumedOutputs, pathOrToken) {
		t.consumedOutputs = append(t.consumedOutputs, pathOrToken)
	}
	return pathOrToken
}

func (t *Target) UseRequires() *Target {
	t.requireMutable("UseRequires")
	t.useRequires = true
	return t
}

func (t *Target) usesRequires() bool { return t.useRequires }

func (t *Target) SetLinkable(v bool) *Target {
	t.requireMutable("SetLinkable")
	t.noLink = !v
	return t
}

func (t *Target) IsLinkable() bool { return !t.noLink }

func (t *Target) AddCFlags(flags ...string) *Target {
	return t.addStrings(&t.cflags, flags)
}

func (t *Target) AddPublicCFlags(flags ...string) *Target {
	return t.addStrings(&t.publicCFlags, flags)
}

func (t *Target) AddCxxFlags(flags ...string) *Target {
	return t.addStrings(&t.cxxflags, flags)
}

func (t *Target) AddPublicCxxFlags(flags ...string) *Target {
	return t.addStrings(&t.publicCxxFlags, flags)
}

func (t *Target) AddLdFlags(flags ...string) *Target {
	return t.addStrings(&t.ldflags, flags)
}

func (t *Target) AddPublicLdFlags(flags ...string) *Target {
	return t.addStrings(&t.publicLdFlags, flags)
}

func (t *Target) SetBuildFunc(fn ActionFunc) *Target {
	t.requireMutable("SetBuildFunc")
	t.buildFunc = fn
	return t
}

func (t *Target) getBuildFunc() ActionFunc {
	return t.buildFunc
}

func (t *Target) SetPrebuilt(path string) *Target {
	t.requireMutable("SetPrebuilt")
	setOnceString(t.pkgName, "SetPrebuilt", "prebuilt", &t.prebuilt, path)
	return t
}

func (t *Target) Prebuilt() string {
	return t.prebuilt
}

func (t *Target) SetLinkerScript(path string) *Target {
	t.requireMutable("SetLinkerScript")
	setOnceString(t.pkgName, "SetLinkerScript", "linker script", &t.linkerScript, path)
	return t
}

func (t *Target) SetVersionScript(path string) *Target {
	t.requireMutable("SetVersionScript")
	setOnceString(t.pkgName, "SetVersionScript", "version script", &t.versionScript, path)
	return t
}

func (t *Target) AddExcludeLibs(libs ...string) *Target {
	return t.addStrings(&t.excludeLibs, libs)
}

func (t *Target) SetSymbolBinding(mode string) *Target {
	t.requireMutable("SetSymbolBinding")
	switch mode {
	case "", "static", "static-functions":
		t.symbolBinding = mode
	default:
		fatalScript(t.pkgName, "SetSymbolBinding", "invalid mode %q (use \"static\" or \"static-functions\")", mode)
	}
	return t
}

func (t *Target) SetSymbolPrefix(prefix string) *Target {
	t.requireMutable("SetSymbolPrefix")
	setOnceString(t.pkgName, "SetSymbolPrefix", "prefix", &t.symbolPrefix, prefix)
	return t.AddPostLink("objcopy", "--prefix-symbols="+prefix, "{output}")
}

func (t *Target) SetKeepGlobalSymbols(path string) *Target {
	t.requireMutable("SetKeepGlobalSymbols")
	setOnceString(t.pkgName, "SetKeepGlobalSymbols", "keep-global-symbols file", &t.keepGlobalSymbols, path)
	return t.AddPostLink("objcopy", "--keep-global-symbols="+path, "{output}").AddPostLinkDeps(path)
}

func (t *Target) KeepGlobalSymbols() string { return t.keepGlobalSymbols }

func (t *Target) AddPostLink(tool string, args ...string) *Target {
	t.requireMutable("AddPostLink")
	t.postLinks = append(t.postLinks, PostLinkStep{Tool: tool, Args: args})
	return t
}

func (t *Target) AddPostLinkDeps(files ...string) *Target {
	t.requireMutable("AddPostLinkDeps")
	t.postLinkDeps = append(t.postLinkDeps, filterNonEmpty(files)...)
	return t
}

func (t *Target) AddNamedOutput(name, path string) *Target {
	t.requireMutable("AddNamedOutput")
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		fatalScript(t.pkgName, "AddNamedOutput", "target %q: output name must not be empty", t.name)
	}
	if strings.TrimSpace(path) == "" {
		fatalScript(t.pkgName, "AddNamedOutput", "target %q: output path for %q must not be empty", t.name, trimmedName)
	}
	if t.namedOutputs == nil {
		t.namedOutputs = make(map[string]string)
	}
	if prev, exists := t.namedOutputs[trimmedName]; exists {
		fatalScript(t.pkgName, "AddNamedOutput", "target %q: duplicate named output %q (already registered as %q)", t.name, trimmedName, prev)
	}
	t.namedOutputs[trimmedName] = path
	return t.AddOutputs(path)
}

func (t *Target) NamedOutputs() map[string]string {
	if len(t.namedOutputs) == 0 {
		return nil
	}
	return maps.Clone(t.namedOutputs)
}

func (t *Target) SetMeta(key string, value any) *Target {
	t.requireMutable("SetMeta")
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		fatalScript(t.pkgName, "SetMeta", "target %q: metadata key must not be empty", t.name)
	}
	switch value.(type) {
	case string, bool, int:
	default:
		fatalScript(t.pkgName, "SetMeta", "target %q: unsupported metadata type %T for key %q (allowed: string, bool, int)", t.name, value, trimmed)
	}
	if t.meta == nil {
		t.meta = make(map[string]any)
	}
	t.meta[trimmed] = value
	return t
}

func (t *Target) Meta() map[string]any {
	if len(t.meta) == 0 {
		return nil
	}
	return maps.Clone(t.meta)
}

func cloneActionInputValue(value any) (any, bool) {
	switch v := value.(type) {
	case string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return v, true
	case []string:
		return append([]string(nil), v...), true
	default:
		return nil, false
	}
}

func (t *Target) AddActionInput(key string, value any) *Target {
	t.requireMutable("AddActionInput")
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		fatalScript(t.pkgName, "AddActionInput", "target %q: action input key must not be empty", t.name)
	}
	cloned, ok := cloneActionInputValue(value)
	if !ok {
		fatalScript(t.pkgName, "AddActionInput", "target %q: unsupported action input type %T for key %q (allowed: string, bool, integers, floats, []string)", t.name, value, trimmed)
	}
	if t.actionInputs == nil {
		t.actionInputs = make(map[string]any)
	}
	if _, exists := t.actionInputs[trimmed]; exists {
		fatalScript(t.pkgName, "AddActionInput", "target %q: duplicate action input key %q", t.name, trimmed)
	}
	t.actionInputs[trimmed] = cloned
	return t
}

func (t *Target) cloneActionInputs() map[string]any {
	if len(t.actionInputs) == 0 {
		return nil
	}
	out := make(map[string]any, len(t.actionInputs))
	for k, v := range t.actionInputs {
		cloned, _ := cloneActionInputValue(v)
		out[k] = cloned
	}
	return out
}

func (t *Target) AddInputs(files ...string) *Target {
	return t.addStrings(&t.inputs, files)
}

func (t *Target) RemoveInputs(files ...string) *Target {
	t.removeFrom(&t.inputs, files)
	return t.removeFrom(&t.consumedOutputs, files)
}

func (t *Target) Inputs() []string {
	if len(t.consumedOutputs) == 0 {
		return t.inputs
	}
	if len(t.inputs) == 0 {
		return append([]string(nil), t.consumedOutputs...)
	}
	return slices.Concat(t.inputs, t.consumedOutputs)
}

func (t *Target) AddOutputs(files ...string) *Target {
	return t.addStrings(&t.outputs, files)
}

func (t *Target) RemoveOutputs(files ...string) *Target {
	t.requireMutable("RemoveOutputs")
	removed := filterNonEmpty(files)
	t.outputs = removeStrings(t.outputs, removed...)
	maps.DeleteFunc(t.namedOutputs, func(_ string, outPath string) bool {
		return slices.Contains(removed, outPath)
	})
	return t
}

func (t *Target) Outputs() []string {
	if len(t.outputs) == 0 {
		return nil
	}
	return slices.Clone(t.outputs)
}

func (t *Target) voidOutputs() []string {
	if t == nil || t.kind != TargetVoid {
		return nil
	}
	var out []string
	for _, p := range t.outputs {
		if !strings.Contains(p, "{output}") {
			out = append(out, p)
		}
	}
	return out
}

func (t *Target) AddPostLinkHex() *Target {
	return t.AddPostLink("objcopy", "-O", "ihex", "{output}", "{output}.hex").AddNamedOutput("hex", "{output}.hex")
}

func (t *Target) AddPostLinkBin() *Target {
	return t.AddPostLink("objcopy", "-O", "binary", "{output}", "{output}.bin").AddNamedOutput("bin", "{output}.bin")
}

func (t *Target) AddPostLinkSize() *Target {
	return t.AddPostLink("size", "{output}")
}

func (t *Target) AddPostLinkStrip() *Target {
	return t.AddPostLink("strip", "-o", "{output}.stripped", "{output}").AddOutputs("{output}.stripped")
}

func (t *Target) AddBinHeader(inputs ...string) *Target {
	t.requireMutable("AddBinHeader")
	for _, input := range filterNonEmpty(inputs) {
		stem := strings.TrimSuffix(filepath.Base(input), filepath.Ext(input))
		t.genRules = append(t.genRules, GenRule{
			kind:       GenRuleBinHeader,
			input:      input,
			outputStem: stem,
		})
	}
	return t
}

func (t *Target) getGenRules() []GenRule { return t.genRules }

func (t *Target) Name() string             { return t.name }
func (t *Target) Kind() TargetKind         { return t.kind }
func (t *Target) IsDefault() bool          { return t.isDefault }
func (t *Target) IsTest() bool             { return t.isTest }
func (t *Target) Files() []string          { return t.files }
func (t *Target) excludedFiles() []string  { return t.excludeFiles }
func (t *Target) Includes() []string       { return t.includes }
func (t *Target) PublicIncludes() []string { return t.publicIncludes }
func (t *Target) Defines() []string        { return t.defines }
func (t *Target) PublicDefines() []string  { return t.publicDefines }
func (t *Target) Links() []string          { return t.links }
func (t *Target) PublicLinks() []string    { return t.publicLinks }
func (t *Target) ProvidedLibs() []string   { return t.providedLibs }
func (t *Target) Deps() []string           { return t.deps }
func (t *Target) PrivateDeps() []string    { return t.privateDeps }
func (t *Target) ObjectInputs() []string   { return t.objectInputs }

func (t *Target) hasDep(depRef string) bool {
	return slices.Contains(t.deps, depRef)
}

func (t *Target) hasPrivateDep(depRef string) bool {
	return slices.Contains(t.privateDeps, depRef)
}
func (t *Target) CFlags() []string         { return t.cflags }
func (t *Target) PublicCFlags() []string   { return t.publicCFlags }
func (t *Target) CxxFlags() []string       { return t.cxxflags }
func (t *Target) PublicCxxFlags() []string { return t.publicCxxFlags }
func (t *Target) LdFlags() []string        { return t.ldflags }
func (t *Target) PublicLdFlags() []string  { return t.publicLdFlags }
func (t *Target) InstallDir() string       { return t.installDir }

func (t *Target) SetInstallDir(dir string) *Target {
	t.requireMutable("SetInstallDir")
	if err := fs.ValidateInstallDestination(dir); err != nil {
		fatalScript(t.pkgName, "SetInstallDir", "target %q: %w", t.name, err)
	}
	t.installDir = dir
	return t
}

func (t *Target) SetInstall(install bool) *Target {
	t.requireMutable("SetInstall")
	if install {
		t.installState = BindTargetInstallEnabled
	} else {
		t.installState = BindTargetInstallDisabled
	}
	return t
}

func (t *Target) noInstall() bool {
	switch t.installState {
	case BindTargetInstallEnabled:
		return false
	case BindTargetInstallDisabled:
		return true
	default:
		if t.kind == TargetVoid {
			return true
		}
		if t.ownerCtx != nil && t.ownerCtx.env.hostPackage {
			return true
		}
		return false
	}
}
func (t *Target) LinkerScript() string          { return t.linkerScript }
func (t *Target) VersionScript() string         { return t.versionScript }
func (t *Target) ExcludeLibs() []string         { return t.excludeLibs }
func (t *Target) SymbolBinding() string         { return t.symbolBinding }
func (t *Target) SymbolPrefix() string          { return t.symbolPrefix }
func (t *Target) postLinkSteps() []PostLinkStep { return t.postLinks }
func (t *Target) getPostLinkDeps() []string     { return t.postLinkDeps }
func (t *Target) postLinkOutputs() []string {
	if t.kind != TargetVoid {
		return slices.Clone(t.outputs)
	}
	var out []string
	for _, p := range t.outputs {
		if strings.Contains(p, "{output}") {
			out = append(out, p)
		}
	}
	return out
}

func (t *Target) RemoveCFlags(flags ...string) *Target {
	return t.removeFrom(&t.cflags, flags)
}

func (t *Target) RemovePublicCFlags(flags ...string) *Target {
	return t.removeFrom(&t.publicCFlags, flags)
}

func (t *Target) RemoveCxxFlags(flags ...string) *Target {
	return t.removeFrom(&t.cxxflags, flags)
}

func (t *Target) RemovePublicCxxFlags(flags ...string) *Target {
	return t.removeFrom(&t.publicCxxFlags, flags)
}

func (t *Target) RemoveLdFlags(flags ...string) *Target {
	return t.removeFrom(&t.ldflags, flags)
}

func (t *Target) RemovePublicLdFlags(flags ...string) *Target {
	return t.removeFrom(&t.publicLdFlags, flags)
}

func (t *Target) RemoveDefines(defines ...string) *Target {
	return t.removeFrom(&t.defines, defines)
}

func (t *Target) RemovePublicDefines(defines ...string) *Target {
	return t.removeFrom(&t.publicDefines, defines)
}

func (t *Target) RemoveIncludes(dirs ...string) *Target {
	return t.removeFrom(&t.includes, dirs)
}

func (t *Target) RemovePublicIncludes(dirs ...string) *Target {
	t.requireMutable("RemovePublicIncludes")
	rem := filterNonEmpty(dirs)
	t.publicIncludes = removeStrings(t.publicIncludes, rem...)
	if t.includeRules != nil {
		for _, d := range rem {
			delete(t.includeRules, filepath.ToSlash(filepath.Clean(strings.TrimSpace(d))))
		}
	}
	return t
}

func (t *Target) RemoveLinks(libs ...string) *Target {
	return t.removeFrom(&t.links, libs)
}

func (t *Target) RemovePublicLinks(libs ...string) *Target {
	return t.removeFrom(&t.publicLinks, libs)
}

func (t *Target) RemoveProvidedLibs(libs ...string) *Target {
	return t.removeFrom(&t.providedLibs, libs)
}

func (t *Target) RemoveDeps(targets ...string) *Target {
	return t.removeFrom(&t.deps, targets)
}

func (t *Target) RemovePrivateDeps(targets ...string) *Target {
	return t.removeFrom(&t.privateDeps, targets)
}

func (t *Target) RemoveObjectInputs(targets ...string) *Target {
	return t.removeFrom(&t.objectInputs, targets)
}

func filterNonEmpty(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, s := range items {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func removeStrings(slice []string, remove ...string) []string {
	if len(remove) == 0 {
		return slice
	}
	removeSet := make(map[string]bool, len(remove))
	for _, r := range remove {
		removeSet[r] = true
	}
	var result []string
	for _, s := range slice {
		if !removeSet[s] {
			result = append(result, s)
		}
	}
	return result
}
