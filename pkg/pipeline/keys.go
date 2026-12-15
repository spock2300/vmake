package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/kconfig"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type buildConfig struct {
	toolDemand           build.ToolDemand
	defaultCompilerLimit build.ToolDemand
	Axes                 api.BuildAxes
	TcName               string
	Tc                   *toolchain.Toolchain
	Platform             api.Platform
	GlobalValues         map[string]any
}

// axesKey is the build-key material for the resolved mode axes.
func (c *buildConfig) axesKey() string {
	if c == nil {
		return ""
	}
	return api.BuildAxesKeySignature(c.Axes)
}

func patchHashForNode(name string, node *resolver.PackageNode) (string, error) {
	if node == nil || node.Pkg == nil || len(node.Pkg.GetPatches()) == 0 {
		return "", nil
	}
	h, err := repo.PatchSetHash(node.Pkg)
	if err != nil {
		return "", fmt.Errorf("hash patches for %s: %w", name, err)
	}
	return h, nil
}

func containerVersionKey(ctx *RuntimeContext, containerID string, c *resolver.ContainerNode) (string, string, bool) {
	if c != nil && c.IsLinked() {
		return resolver.LocalLinkVersion, c.Link.Commit, true
	}
	if c != nil && c.IsLocalPath() {
		return c.Version, c.Commit, true
	}
	nativeSelected, nativeCommit := "", ""
	if c != nil {
		nativeSelected, nativeCommit = c.Version, c.Commit
	}
	decision := ctx.lockQuery().Containers().Decide(containerID, nativeSelected, nativeCommit)
	switch decision.Provenance {
	case resolver.ProvenanceTargetCommit:
		return "", decision.Commit, true
	case resolver.ProvenanceTargetVersion, resolver.ProvenanceConfigPin:
		commit := decision.Commit
		if commit == "" && c != nil && c.Version == decision.Version {
			commit = c.Commit
		}
		return decision.Version, commit, true
	case resolver.ProvenanceLock, resolver.ProvenanceNative:
		return decision.Version, decision.Commit, true
	}
	return "", "", false
}

func sourceVersionKey(ctx *RuntimeContext, name string, node *resolver.PackageNode) (string, string, bool) {
	if node != nil && node.Source != nil && node.Source.Link != nil && node.Source.Link.LocalSource {
		return resolver.LocalLinkVersion, node.Source.Link.Commit, true
	}
	decision := ctx.lockQuery().Sources().Decide(name, "", "")
	switch decision.Provenance {
	case resolver.ProvenanceTargetCommit:
		return "", decision.Commit, true
	case resolver.ProvenanceTargetVersion, resolver.ProvenanceConfigPin, resolver.ProvenanceLock:
		return decision.Version, decision.Commit, true
	}
	return "", "", false
}

func configRootOverrides(ctx *RuntimeContext) []string {
	if ctx == nil {
		return nil
	}
	if len(ctx.unitRoots) > 0 {
		return append([]string(nil), ctx.unitRoots...)
	}
	if ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit {
		var out []string
		for _, u := range ctx.ResolvedConfig.Units {
			for _, r := range u.Roots {
				if r != "" && !slices.Contains(out, r) {
					out = append(out, r)
				}
			}
		}
		return out
	}
	if ctx.Config == nil {
		return nil
	}
	return ctx.Config.RootOverrides()
}

func computeReachable(graph *resolver.Graph, rootOverrides ...string) (map[string]bool, error) {
	return computeReachableForDeps(graph, nil, rootOverrides...)
}

func computeReachableForDeps(graph *resolver.Graph, activeDeps map[string][]string, rootOverrides ...string) (map[string]bool, error) {
	var clean []string
	for _, r := range rootOverrides {
		if t := strings.TrimSpace(r); t != "" {
			clean = append(clean, t)
		}
	}
	needed, err := computeNeededForDeps(graph, activeDeps, clean)
	if err != nil {
		return nil, err
	}
	return needed.Set, nil
}

func computeRootSeeds(graph *resolver.Graph, rootOverrides []string) ([]string, error) {
	return computeRootSeedsForDeps(graph, nil, rootOverrides)
}

func computeRootSeedsForDeps(graph *resolver.Graph, activeDeps map[string][]string, rootOverrides []string) ([]string, error) {
	if len(rootOverrides) > 0 {
		roots := make([]string, 0, len(rootOverrides))
		for _, rootOverride := range rootOverrides {
			node, ok := graph.Packages[rootOverride]
			if !ok || node == nil {
				return nil, fmt.Errorf("config root %q not found in workspace", rootOverride)
			}
			if !node.IsLocal() {
				return nil, fmt.Errorf("config root %q must be a local workspace package", rootOverride)
			}
			roots = append(roots, rootOverride)
		}
		return roots, nil
	}

	if len(graph.Roots) > 0 {
		roots := make([]string, 0, len(graph.Roots))
		for _, root := range graph.Roots {
			if node := graph.Packages[root]; node != nil && node.IsLocal() {
				roots = append(roots, root)
			}
		}
		if len(roots) > 0 {
			return roots, nil
		}
	}

	dependedOn := make(map[string]bool)
	for id, node := range graph.Packages {
		if !node.IsLocal() {
			continue
		}
		for _, dep := range depsForNode(graph, activeDeps, id) {
			if depNode, ok := graph.Packages[dep]; ok && depNode.IsLocal() {
				dependedOn[dep] = true
			}
		}
	}

	var roots []string
	for id, node := range graph.Packages {
		if !node.IsLocal() || dependedOn[id] {
			continue
		}
		roots = append(roots, id)
	}
	if len(roots) == 0 {
		for id, node := range graph.Packages {
			if node.IsLocal() {
				roots = append(roots, id)
			}
		}
	}
	sort.Strings(roots)
	return roots, nil
}

func collectAllPkgOptions(ctx *RuntimeContext, needed NeededSet) map[string]map[string]any {
	return evaluateForPackages(ctx, needed).BuildKeyOptions(needed)
}

func packageFlagsHash(ctx *RuntimeContext, globalFlagsHash, pkgName string, node *resolver.PackageNode) string {
	baseHash := globalFlagsHash
	if isHostPackage(ctx, pkgName) {
		_, baseHash = hostGlobalFlags()
	}
	if !packageVisibilityHidden(ctx, pkgName) {
		return baseHash
	}
	hash := sha256.Sum256([]byte(baseHash + "\x00default-visibility=hidden"))
	return hex.EncodeToString(hash[:])[:16]
}

func packageKConfigHash(ctx *RuntimeContext, name string) (string, error) {
	entries := ctx.facts().kconfigs
	if len(entries) == 0 {
		return "", nil
	}
	inputs := make(map[string]artifactConfig)
	seen := make(map[string]bool)
	pending := []string{name}
	for len(pending) > 0 {
		pkg := pending[0]
		pending = pending[1:]
		if seen[pkg] {
			continue
		}
		seen[pkg] = true
		pending = append(pending, ctx.packageDeps(pkg)...)
		if list := entries[pkg]; len(list) > 0 && list[0].BuildConfigPath() != "" {
			inputs[pkg] = artifactConfigFor(ctx, pkg, list[0])
		}
	}
	if len(inputs) == 0 {
		return "", nil
	}
	data, err := json.Marshal(inputs)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

type artifactConfig struct {
	Path, Prefix, Seed, Source string
	Intent                     kconfig.Intent
	Patches, Env, Forced       map[string]string
}

func artifactConfigFor(ctx *RuntimeContext, name string, e *api.KConfigEntry) artifactConfig {
	var intent kconfig.Intent
	if ctx.Config != nil {
		intent = kconfig.RequestedIntent(ctx.Config.Entries[name])
	}
	var seed string
	if intent.Text == "" {
		intent.Preset = ctx.kconfigPresetFor(name)
		seed = e.SeedText()
	}
	return artifactConfig{Path: e.BuildConfigPath(), Prefix: e.Prefix(), Seed: seed, Source: filepath.ToSlash(filepath.Clean(api.BindKConfigDeclaredSource(e))), Intent: intent, Patches: e.Patches(), Env: e.Env(), Forced: e.ForcedValues()}
}

// LayoutFacts is the key material for a package layout. The build stage derives
// it from live source state and the inspection from the lock; for the same
// package both adapters must produce this same value.
type LayoutFacts struct {
	Version     string
	Commit      string
	PatchHash   string
	SourceLink  string
	FlagsHash   string
	KConfigHash string
}

func (m LayoutFacts) withArtifactConfig(extra string) string {
	if m.KConfigHash != "" {
		extra += "kconfig=" + m.KConfigHash + "\x00"
	}
	return extra
}

func (m LayoutFacts) localExtra() string {
	// Buildscript text is intentionally not part of the build-directory key:
	// a comment-only build.go edit must not discard every action record. The
	// commands, includes, defines and file lists produced by the script are
	// captured by each action signature instead.
	extra := build.JoinKeyExtra("", m.Commit, m.FlagsHash, "")
	if m.SourceLink != "" {
		extra += m.SourceLink + "\x00"
	}
	return m.withArtifactConfig(extra)
}

func (m LayoutFacts) remoteExtra() string {
	// Patch and source identity affect the materialized tree, so they stay in
	// the remote build-directory key. Buildscript text is action-level.
	extra := build.JoinKeyExtra(m.Version, m.Commit, m.FlagsHash, m.PatchHash)
	if m.SourceLink != "" {
		extra += m.SourceLink + "\x00"
	}
	return m.withArtifactConfig(extra)
}

type pkgKey struct {
	ccKey   string
	axesKey string
	options map[string]any
	extra   string
}

func newLocalPkgKey(ccKey, axesKey string, opts map[string]any, material LayoutFacts) pkgKey {
	return pkgKey{
		ccKey:   ccKey,
		axesKey: axesKey,
		options: opts,
		extra:   material.localExtra(),
	}
}

func newRemotePkgKey(ccKey, axesKey string, opts map[string]any, material LayoutFacts) pkgKey {
	return pkgKey{
		ccKey:   ccKey,
		axesKey: axesKey,
		options: opts,
		extra:   material.remoteExtra(),
	}
}

func (k pkgKey) buildKeyE() (string, error) {
	return build.BuildKeyE(k.ccKey, k.axesKey, k.options, k.extra)
}

func remoteOwnerName(ctx *RuntimeContext, name string) string {
	if ctx != nil && ctx.DepGraph != nil {
		if node := ctx.DepGraph.Packages[name]; node != nil && node.IsNative() && node.Container != "" {
			return node.Container
		}
	}
	return name
}

func applyPatchesContext(ctx context.Context, pkg *api.Package, sourceDir string) error {
	patches := pkg.GetPatches()
	if len(patches) == 0 {
		return nil
	}

	scriptDir := pkg.RecipeDir()
	vlog.Info("Applying patches for %s", pkg.FullName())

	for _, patch := range patches {
		absPath := filepath.Join(scriptDir, patch)
		applied, err := repo.IsPatchAppliedContext(ctx, sourceDir, absPath)
		if err != nil {
			return err
		}
		if applied {
			vlog.Info("  %s (already applied)", patch)
			continue
		}
		vlog.Info("  %s", patch)
		if err := repo.ApplyPatchContext(ctx, sourceDir, absPath); err != nil {
			return err
		}
	}

	return nil
}

func rebaseKConfigSourceDirs(ctx *RuntimeContext, name, oldRoot, newRoot string) error {
	member, seedRoot := "", oldRoot
	if ctx.DepGraph != nil {
		if node := ctx.DepGraph.Packages[name]; node != nil && !node.IsLocal() && node.Source != nil {
			member = node.RelPath
			seedRoot = node.Source.Dir
		}
	}
	entries := ctx.facts().kconfigs[name]
	if len(entries) == 0 {
		return nil
	}
	if ctx.ws != nil && ctx.ws.staticFacts != nil && len(ctx.ws.staticFacts.kconfigs[name]) != 0 && entries[0] == ctx.ws.staticFacts.kconfigs[name][0] {
		ctx.cloneKConfigFacts()
		entries = ctx.facts().kconfigs[name]
		cloned := make([]*api.KConfigEntry, len(entries))
		for i, entry := range entries {
			k := *entry
			cloned[i] = &k
		}
		ctx.facts().kconfigs[name] = cloned
	}
	for _, k := range ctx.facts().kconfigs[name] {
		if srcDir := k.SrcDir(); srcDir != "" {
			if rel, err := filepath.Rel(newRoot, srcDir); err == nil && filepath.IsLocal(rel) {
				continue
			}
			rebased, err := rebaseSourcePath(srcDir, oldRoot, newRoot, member, seedRoot)
			if err != nil {
				return fmt.Errorf("rebase kconfig %s: %w", name, err)
			}
			api.BindKConfigSource(k, rebased)
		}
	}
	return nil
}
