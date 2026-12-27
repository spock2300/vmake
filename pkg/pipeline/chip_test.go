package pipeline

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func chipTestContext(t *testing.T, nodes ...*resolver.PackageNode) *RuntimeContext {
	t.Helper()
	dir := t.TempDir()
	r := resolver.NewResolver(nil, dir)
	graph := r.Graph()
	pkgChipProfiles := make(map[string]api.ChipProfile)
	for _, node := range nodes {
		graph.Order = append(graph.Order, node.ID)
		graph.Packages[node.ID] = node
		if node.Pkg != nil {
			res, err := api.BindEvalConfig(node.Pkg, node.ID, dir)
			if err != nil {
				t.Fatalf("BindEvalConfig(%s): %v", node.ID, err)
			}
			if res.HasChipProfile {
				pkgChipProfiles[node.ID] = res.ChipProfile
			}
		}
	}
	return &RuntimeContext{Config: emptyConfig(), Resolver: r, DepGraph: graph, staticFacts: &staticPackageFacts{pkgChipProfiles: pkgChipProfiles}}
}

func setChipProfile(node *resolver.PackageNode, profile api.ChipProfile) {
	node.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(profile)
	})
}

func chipOption(values ...string) *api.Option {
	return (&api.Option{}).
		SetType(api.OptionChoice).
		SetDefault(values[0]).
		SetValues(values...)
}

func TestCollectChipProfiles(t *testing.T) {
	first := localNode("chip-a")
	setChipProfile(first, api.ChipProfile{
		Name: "chip-a", PreferredToolchain: "tc-a", TargetOS: "none", TargetTriple: "triple-a",
	})
	second := localNode("chip-b")
	setChipProfile(second, api.ChipProfile{
		Name: "chip-b", PreferredToolchain: "tc-b", TargetOS: "none", TargetTriple: "triple-b",
	})
	ctx := chipTestContext(t, first, second)
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	if len(ctx.facts().chipProfiles) != 2 {
		t.Fatalf("profiles = %+v", ctx.facts().chipProfiles)
	}
	if got := ctx.facts().chipProfiles["chip-a"].PreferredToolchain; got != "tc-a" {
		t.Errorf("chip-a toolchain = %q", got)
	}
}

func TestCollectChipProfilesConflict(t *testing.T) {
	first := localNode("chip-a")
	setChipProfile(first, api.ChipProfile{Name: "chip-a", PreferredToolchain: "tc-a"})
	second := localNode("chip-b")
	setChipProfile(second, api.ChipProfile{Name: "chip-a", PreferredToolchain: "tc-b"})
	ctx := chipTestContext(t, first, second)
	if err := collectChipProfiles(ctx); err == nil || !strings.Contains(err.Error(), "chip-a") {
		t.Fatalf("conflict error = %v", err)
	}
}

func TestExtendChipChoice(t *testing.T) {
	ctx := chipTestContext(t)
	ctx.facts().chipProfiles = map[string]api.ChipProfile{
		"chip-a": {Name: "chip-a"},
		"chip-b": {Name: "chip-b"},
	}
	ctx.facts().globalOptions = map[string]*api.Option{api.ChipOptionName: chipOption("chip-a")}
	extendChipChoice(ctx, nil)
	got := ctx.facts().globalOptions[api.ChipOptionName].Values()
	if len(got) != 2 || got[0] != "chip-a" || got[1] != "chip-b" {
		t.Fatalf("chip values = %v", got)
	}
}

func TestExtendChipChoiceDoesNotMutateAllOptionsOrLeakPrunedPackages(t *testing.T) {
	neededChip := localNode("chip-a")
	setChipProfile(neededChip, api.ChipProfile{Name: "chip-a"})
	prunedChip := localNode("chip-pruned")
	setChipProfile(prunedChip, api.ChipProfile{Name: "chip-pruned"})
	ctx := chipTestContext(t, neededChip, prunedChip)
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	pkgOpt := api.BindMarkGlobalOption(chipOption("chip-a"))
	prunedOpt := api.BindMarkGlobalOption((&api.Option{}).SetType(api.OptionChoice).SetValues("chip-pruned"))
	ctx.facts().options = map[string]map[string]*api.Option{
		"chip-a":      {api.ChipOptionName: pkgOpt},
		"chip-pruned": {api.ChipOptionName: prunedOpt},
	}
	if err := mergeGlobalOptions(ctx); err != nil {
		t.Fatal(err)
	}
	extendChipChoice(ctx, nil)
	if got := pkgOpt.Values(); len(got) != 1 || got[0] != "chip-a" {
		t.Fatalf("AllOptions[chip-a] mutated in-place: %v", got)
	}
	needed := map[string]bool{"chip-a": true}
	if err := mergeGlobalOptionsFiltered(ctx, needed); err != nil {
		t.Fatal(err)
	}
	extendChipChoice(ctx, needed)
	got := ctx.facts().globalOptions[api.ChipOptionName].Values()
	if len(got) != 1 || got[0] != "chip-a" {
		t.Fatalf("filtered chip values leaked pruned package: %v", got)
	}
}

func TestExtendChipChoiceDoesNotCreateOption(t *testing.T) {
	ctx := chipTestContext(t)
	ctx.facts().chipProfiles = map[string]api.ChipProfile{
		"chip-a": {Name: "chip-a"},
		"chip-b": {Name: "chip-b"},
	}
	ctx.facts().globalOptions = map[string]*api.Option{}
	extendChipChoice(ctx, nil)
	if opt := ctx.facts().globalOptions[api.ChipOptionName]; opt != nil {
		t.Fatalf("chip option should not be created: %+v", opt)
	}
}

func TestResolveActiveChipUsesNeededProfile(t *testing.T) {
	tc := registerTargetDefaultsToolchain(t, "chip-default", "none", "arm-none-eabi")
	active := localNode("chip-a")
	setChipProfile(active, api.ChipProfile{
		Name: "chip-a", PreferredToolchain: tc, TargetOS: "none", TargetTriple: "arm-none-eabi",
	})
	inactive := localNode("chip-b")
	setChipProfile(inactive, api.ChipProfile{
		Name: "chip-b", PreferredToolchain: "other-tc", TargetOS: "none", TargetTriple: "other",
	})
	ctx := chipTestContext(t, active, inactive)
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	ctx.facts().globalOptions = map[string]*api.Option{api.ChipOptionName: chipOption("chip-a", "chip-b")}
	needed := map[string]bool{"chip-a": true, "chip-b": false}
	if err := resolveActiveChip(ctx, needed); err != nil {
		t.Fatal(err)
	}
	if ctx.PreferredToolchain != tc {
		t.Errorf("preferred toolchain = %q, want %q", ctx.PreferredToolchain, tc)
	}
	if ctx.chipProfile.TargetOS != "none" || ctx.chipProfile.TargetTriple != "arm-none-eabi" {
		t.Errorf("chip profile = %+v", ctx.chipProfile)
	}
}

func TestResolveActiveChipIgnoresUnconfiguredDefault(t *testing.T) {
	first := localNode("chip-a")
	setChipProfile(first, api.ChipProfile{Name: "chip-a"})
	second := localNode("chip-b")
	setChipProfile(second, api.ChipProfile{Name: "chip-b"})
	ctx := chipTestContext(t, first, second)
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	ctx.facts().globalOptions = map[string]*api.Option{api.ChipOptionName: chipOption("chip-a", "chip-b")}
	if err := resolveActiveChip(ctx, map[string]bool{"chip-b": true}); err != nil {
		t.Fatalf("needed chip must win over the option default: %v", err)
	}
	if ctx.chipProfile.Name != "chip-b" {
		t.Fatalf("active profile = %q, want chip-b", ctx.chipProfile.Name)
	}
}

func TestResolveActiveChipIgnoresOptionWithoutProfiles(t *testing.T) {
	app := localNode("app")
	ctx := chipTestContext(t, app)
	ctx.facts().globalOptions = map[string]*api.Option{api.ChipOptionName: chipOption("board-x")}
	if err := resolveActiveChip(ctx, map[string]bool{"app": true}); err != nil {
		t.Fatalf("existing chip option without profiles must not fail: %v", err)
	}
}

func TestResolveActiveChipConflict(t *testing.T) {
	first := localNode("chip-a")
	setChipProfile(first, api.ChipProfile{Name: "chip-a", PreferredToolchain: "tc-a"})
	second := localNode("chip-b")
	setChipProfile(second, api.ChipProfile{Name: "chip-b", PreferredToolchain: "tc-b"})
	ctx := chipTestContext(t, first, second)
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	needed := map[string]bool{"chip-a": true, "chip-b": true}
	if err := resolveActiveChip(ctx, needed); err == nil || !strings.Contains(err.Error(), "chip-a") {
		t.Fatalf("conflict error = %v", err)
	}
}

func TestResolveActiveChipExplicitToolchainBypassesConflict(t *testing.T) {
	first := localNode("chip-a")
	setChipProfile(first, api.ChipProfile{Name: "chip-a", PreferredToolchain: "tc-a"})
	second := localNode("chip-b")
	setChipProfile(second, api.ChipProfile{Name: "chip-b", PreferredToolchain: "tc-b"})
	ctx := chipTestContext(t, first, second)
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	ctx.ToolchainOverride = "host"
	needed := map[string]bool{"chip-a": true, "chip-b": true}
	if err := resolveActiveChip(ctx, needed); err != nil {
		t.Fatal(err)
	}
	if ctx.PreferredToolchain != "" {
		t.Errorf("preferred toolchain = %q, want empty", ctx.PreferredToolchain)
	}
}

func TestResolveActiveChipMissingToolchain(t *testing.T) {
	active := localNode("chip-a")
	setChipProfile(active, api.ChipProfile{Name: "chip-a", PreferredToolchain: "missing-chip-toolchain"})
	ctx := chipTestContext(t, active)
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	ctx.facts().globalOptions = map[string]*api.Option{api.ChipOptionName: chipOption("chip-a")}
	if err := resolveActiveChip(ctx, map[string]bool{"chip-a": true}); err == nil ||
		!strings.Contains(err.Error(), "missing-chip-toolchain") {
		t.Fatalf("missing toolchain error = %v", err)
	}
}

func TestResolveActiveChipRejectsConfiguredMismatch(t *testing.T) {
	tc := registerTargetDefaultsToolchain(t, "chip-mismatch", "none", "arm-none-eabi")
	active := localNode("chip-a")
	setChipProfile(active, api.ChipProfile{Name: "chip-a", PreferredToolchain: tc})
	inactive := localNode("chip-b")
	setChipProfile(inactive, api.ChipProfile{Name: "chip-b"})
	ctx := chipTestContext(t, active, inactive)
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	ctx.Config.Global.Options[api.ChipOptionName] = "chip-b"
	if err := resolveActiveChip(ctx, map[string]bool{"chip-a": true}); err == nil ||
		!strings.Contains(err.Error(), "chip-b") {
		t.Fatalf("chip mismatch error = %v", err)
	}
}

func TestResolveActiveChipExplicitToolchainKeepsNeededProfile(t *testing.T) {
	tc := registerTargetDefaultsToolchain(t, "chip-explicit", "none", "arm-none-eabi")
	active := localNode("chip-a")
	setChipProfile(active, api.ChipProfile{
		Name: "chip-a", PreferredToolchain: tc, TargetOS: "none", TargetTriple: "arm-none-eabi",
	})
	inactive := localNode("chip-b")
	setChipProfile(inactive, api.ChipProfile{Name: "chip-b"})
	ctx := chipTestContext(t, active, inactive)
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	ctx.Config.Global.Options[api.ChipOptionName] = "chip-b"
	ctx.ToolchainOverride = tc
	if err := resolveActiveChip(ctx, map[string]bool{"chip-a": true}); err != nil {
		t.Fatal(err)
	}
	if ctx.chipProfile.Name != "chip-a" || ctx.PreferredToolchain != tc {
		t.Fatalf("profile = %+v / %q", ctx.chipProfile, ctx.PreferredToolchain)
	}
}

func TestResolveActiveChipWithoutProfilesKeepsChipOption(t *testing.T) {
	app := localNode("app")
	ctx := chipTestContext(t, app)
	ctx.Config.Global.Options[api.ChipOptionName] = "board-x"
	if err := resolveActiveChip(ctx, map[string]bool{"app": true}); err != nil {
		t.Fatalf("pre-existing chip option must not fail: %v", err)
	}
}

func TestResolveActiveChipForDisplayUsesSelectedProfile(t *testing.T) {
	tc := registerTargetDefaultsToolchain(t, "chip-display", "none", "arm-none-eabi")
	active := localNode("chip-a")
	setChipProfile(active, api.ChipProfile{
		Name: "chip-a", PreferredToolchain: tc, TargetOS: "none", TargetTriple: "arm-none-eabi",
	})
	ctx := chipTestContext(t, active)
	ctx.facts().globalOptions = map[string]*api.Option{api.ChipOptionName: chipOption("chip-a")}
	ResolveActiveChipForDisplay(ctx)
	if ctx.PreferredToolchain != tc || ctx.chipProfile.Name != "chip-a" {
		t.Fatalf("display profile = %+v / %q", ctx.chipProfile, ctx.PreferredToolchain)
	}
}

func TestResolveActiveChipForDisplayFiltersBoardSelectionAndConflict(t *testing.T) {
	dir := t.TempDir()
	app := localNode("//app")
	chipA := localNode("//chip/py32f539")
	chipB := localNode("//chip/py32f537")
	app.Source.Dir = dir
	chipA.Source.Dir = dir
	chipB.Source.Dir = dir
	setChipProfile(chipA, api.ChipProfile{
		Name: "py32f539", PreferredToolchain: "arm-none-eabi", TargetOS: "none", TargetTriple: "arm-none-eabi",
	})
	setChipProfile(chipB, api.ChipProfile{
		Name: "py32f537", PreferredToolchain: "arm-none-eabi", TargetOS: "none", TargetTriple: "arm-none-eabi",
	})
	app.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("board").SetType(api.OptionChoice).SetValues("f539", "both").SetDefault("f539")
	})
	app.Pkg.AddRequiresIf(api.Eq("board", "f539"), "//chip/py32f539")
	app.Pkg.AddRequiresIf(api.Eq("board", "both"), "//chip/py32f539", "//chip/py32f537")
	app.Deps = []string{"//chip/py32f539", "//chip/py32f537"}

	ctx := chipTestContext(t, chipA, chipB, app)
	ctx.DepGraph.Roots = []string{"//app"}
	if err := ApplyConfigured(ctx); err != nil {
		t.Fatal(err)
	}

	ResolveActiveChipForDisplay(ctx)
	if ctx.PreferredToolchain != "arm-none-eabi" || ctx.chipProfile.Name != "py32f539" {
		t.Fatalf("display chip = (%+v, tc=%q), want py32f539 / arm-none-eabi", ctx.chipProfile, ctx.PreferredToolchain)
	}
	if len(app.Deps) != 2 {
		t.Fatalf("eager app.Deps mutated: %v", app.Deps)
	}

	config.SetEntry(ctx.Config, "//app", &config.EntryConfig{Options: map[string]any{"board": "both"}})
	ResolveActiveChipForDisplay(ctx)
	if ctx.PreferredToolchain != "" || ctx.chipProfile.Name != "" {
		t.Fatalf("conflict display chip = (%+v, tc=%q), want empty", ctx.chipProfile, ctx.PreferredToolchain)
	}
	targets := ResolveDoctorToolchains(ctx)
	if len(targets) != 1 || targets[0].Conflict == "" || targets[0].Name != "" {
		t.Fatalf("conflict doctor targets = %+v, want single conflict without host fallback", targets)
	}
}

func TestProjectPlatformUsesChipProfileDefaults(t *testing.T) {
	node := localNode("chip-a")
	setChipProfile(node, api.ChipProfile{Name: "chip-a", TargetOS: "none", TargetTriple: "arm-none-eabi"})
	ctx := chipTestContext(t, node)
	platform, err := ProjectPlatform(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if platform.OS != "none" || platform.Triple != "arm-none-eabi" {
		t.Fatalf("platform = %+v", platform)
	}
}

func TestChipTargetsApply(t *testing.T) {
	alternate := registerTargetDefaultsToolchain(t, "chip-alt", "none", "arm-none-eabi")
	other := registerTargetDefaultsToolchain(t, "chip-other", "none", "riscv32-unknown-elf")
	lookupTriple := func(name string) string {
		return lookupToolchainInfoFor(nil, name).TargetTriple
	}
	profile := api.ChipProfile{
		Name:               "chip-a",
		PreferredToolchain: "chip-preferred",
		TargetOS:           "none",
		TargetTriple:       "arm-none-eabi",
	}
	if !config.ChipTargetsApply(profile, "chip-preferred", lookupTriple) {
		t.Error("preferred toolchain should apply")
	}
	if !config.ChipTargetsApply(profile, alternate, lookupTriple) {
		t.Error("alternate toolchain with the same triple should apply")
	}
	if config.ChipTargetsApply(profile, other, lookupTriple) {
		t.Error("toolchain with another triple should not apply")
	}
	if config.ChipTargetsApply(profile, "host", lookupTriple) {
		t.Error("host should not apply chip targets")
	}
	if !config.ChipTargetsApply(api.ChipProfile{Name: "chip-a"}, "host", lookupTriple) {
		t.Error("profile without a preferred toolchain should apply")
	}
	if config.ChipTargetsApply(api.ChipProfile{}, "host", lookupTriple) {
		t.Error("empty profile should not apply")
	}
}

func TestCollectChipProfilesIncludesRemotePackages(t *testing.T) {
	local := localNode("app")
	remote := remoteNode("vendor/sdk/chip")
	setChipProfile(remote, api.ChipProfile{Name: "remote-chip", PreferredToolchain: "arm", TargetOS: "none"})
	ctx := chipTestContext(t, local, remote)
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	profile, ok := ctx.facts().chipProfiles["remote-chip"]
	if !ok || profile.PreferredToolchain != "arm" || profile.TargetOS != "none" {
		t.Fatalf("remote chip profile = %+v, ok=%v", profile, ok)
	}
}

func TestCollectChipProfilesRemoteConflict(t *testing.T) {
	local := localNode("chip-local")
	setChipProfile(local, api.ChipProfile{Name: "shared-chip", PreferredToolchain: "local-tc"})
	remote := remoteNode("vendor/sdk/chip")
	setChipProfile(remote, api.ChipProfile{Name: "shared-chip", PreferredToolchain: "remote-tc"})
	ctx := chipTestContext(t, local, remote)
	if err := collectChipProfiles(ctx); err == nil || !strings.Contains(err.Error(), "shared-chip") {
		t.Fatalf("remote conflict error = %v", err)
	}
}

func TestSyncOrUpdateDepsAllowsMultipleChipsInSDKRepo(t *testing.T) {
	first := localNode("chip-a")
	setChipProfile(first, api.ChipProfile{Name: "chip-a", PreferredToolchain: "tc-a", TargetOS: "none"})
	second := localNode("chip-b")
	setChipProfile(second, api.ChipProfile{Name: "chip-b", PreferredToolchain: "tc-b", TargetOS: "none"})
	ctx := chipTestContext(t, first, second)
	tmp := t.TempDir()
	ctx.WorkDir = tmp
	ctx.LockPath = filepath.Join(tmp, ".vmake", "vmake.lock")
	ctx.Paths = &Paths{
		ProjectDir: tmp,
		DepsDir:    filepath.Join(tmp, ".vmake_deps"),
		CacheDir:   filepath.Join(tmp, "cache"),
		LockPath:   ctx.LockPath,
	}
	if err := collectChipProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncOrUpdateDeps(ctx, true); err != nil {
		t.Fatalf("SyncOrUpdateDeps dry-run failed in multi-chip SDK workspace: %v", err)
	}
}
