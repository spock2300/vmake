package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
)

func testKConfigClaim(t *testing.T, unit, pkg string, k *api.KConfigEntry, entry *config.EntryConfig) *kconfig.Claim {
	t.Helper()
	claim, err := kconfig.NewClaim(kconfig.ClaimOptions{
		Entry:   k,
		Unit:    unit,
		Package: pkg,
		Intent:  requestedIntent(entry),
	})
	if err != nil {
		t.Fatal(err)
	}
	return claim
}

func TestKConfigConflictBlocksPublicationWithoutLosingEitherEdit(t *testing.T) {
	ctx := sessionFixture(t).ctx
	ctx.Config.HasUnitsField = true
	ctx.Config.Units = map[string]*config.UnitConfig{"a": {Roots: []string{"//app"}}, "b": {Roots: []string{"//app"}}}
	r, err := config.ResolveProjectConfig(ctx.Paths.ProjectDir, "", ctx.Config)
	if err != nil {
		t.Fatal(err)
	}
	ctx.ResolvedConfig = r
	ctx.facts().kconfigs = map[string][]*api.KConfigEntry{"//app": {(&api.KConfigEntry{}).SetSrcDir(t.TempDir())}}
	s := ctx.editSession()
	s.Scope("a").SetKConfigText("//app", "A=y\n")
	s.Scope("b").SetKConfigText("//app", "B=y\n")
	called := false
	if err := CommitConfig(ctx, s, func(*config.ResolvedProjectConfig) error { called = true; return nil }); err == nil || called || s.TotalModifiedCount() != 2 || s.Scope("a").KConfigTextFor("//app") != "A=y\n" || s.Scope("b").KConfigTextFor("//app") != "B=y\n" {
		t.Fatalf("published=%v err=%v changes=%v", called, err, s.Changes())
	}
}

func TestInactiveUnitKConfigDoesNotBlockSave(t *testing.T) {
	ctx := sessionFixture(t).ctx
	ctx.Config.HasUnitsField = true
	ctx.Config.Units = map[string]*config.UnitConfig{"a": {Roots: []string{"//app"}}, "b": {Roots: []string{"//dep"}}}
	r, err := config.ResolveProjectConfig(ctx.Paths.ProjectDir, "", ctx.Config)
	if err != nil {
		t.Fatal(err)
	}
	ctx.ResolvedConfig = r
	ctx.facts().kconfigs = map[string][]*api.KConfigEntry{"//app": {(&api.KConfigEntry{}).SetSrcDir(t.TempDir())}}
	s := ctx.editSession()
	s.Scope("a").SetKConfigText("//app", "A=y\n")
	s.Scope("b").SetKConfigText("//app", "B=y\n")
	if err := CommitConfig(ctx, s, func(*config.ResolvedProjectConfig) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestRebaseKeepsAlreadyBoundKConfig(t *testing.T) {
	ctx := sessionFixture(t).ctx
	old := ctx.DepGraph.Packages["//app"].Source.Dir
	next := filepath.Join(old, "checkout")
	want := filepath.Join(next, "sub")
	ctx.facts().kconfigs = map[string][]*api.KConfigEntry{"//app": {(&api.KConfigEntry{}).SetSrcDir(want)}}
	if err := rebaseKConfigSourceDirs(ctx, "//app", old, next); err != nil {
		t.Fatal(err)
	}
	if got := api.BindKConfigSpec(ctx.facts().kconfigs["//app"][0]).SrcDir; got != want {
		t.Fatal(got)
	}
}

func TestKConfigPresetSourceAndIdentity(t *testing.T) {
	ctx := sessionFixture(t).ctx
	ctx.DepGraph.Packages["//app"].Pkg.OnConfig(func(c *api.ConfigContext) {
		c.KConfig("cfg").SetBuildConfigPath(".config").SetDefaultPreset("A")
	})
	config.SetEntry(ctx.Config, "//app", &config.EntryConfig{SelectedPreset: "B"})
	if err := CollectStaticConfig(ctx); err != nil {
		t.Fatal(err)
	}
	computeUnitKConfigPresets(ctx)
	e := ctx.facts().kconfigs["//app"][0]
	eSrcDir := api.BindKConfigSpec(e).SrcDir
	fallback := filepath.Join(eSrcDir, "subdir")
	claim, err := newKConfigClaim("u", ctx, "//app", e, eSrcDir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	generated, err := claim.Ensure(fallback, "", true, func(dir string, _ map[string]string, args ...string) error {
		if dir != fallback || args[0] != "B" {
			t.Errorf("preset in %q %v, want %q B", dir, args, fallback)
		}
		return nil
	})
	if err != nil || !generated {
		t.Fatal(generated, err)
	}
	before, err := packageKConfigHash(ctx, "//app")
	if err != nil {
		t.Fatal(err)
	}
	e.SetSrcDir("other")
	after, err := packageKConfigHash(ctx, "//app")
	if err != nil || before == after {
		t.Fatalf("source change did not rotate key: %s, %v", after, err)
	}
}

func TestLocalGitEditorUsesSourceTree(t *testing.T) {
	ctx := sessionFixture(t).ctx
	node := ctx.DepGraph.Packages["//app"]
	node.Pkg.SetGit("https://example.invalid/app.git")
	node.Pkg.OnConfig(func(c *api.ConfigContext) { c.KConfig("cfg").SetSrcDir("sub") })
	if err := CollectStaticConfig(ctx); err != nil {
		t.Fatal(err)
	}
	sess := ctx.Workspace().InteractiveSession()
	want := filepath.Join(ExpectedPackageSourceDir(ctx, "//app", node), "sub")
	if got := api.BindKConfigSpec(sess.Catalog().KConfigs["//app"][0]).SrcDir; got != want || got == filepath.Join(node.Source.Dir, "sub") {
		t.Fatalf("editor directory %s want %s", got, want)
	}
}

func TestLocalGitPresetRunsInMaterializedSource(t *testing.T) {
	ctx := sessionFixture(t).ctx
	node := ctx.DepGraph.Packages["//app"]
	node.Pkg.SetGit("https://example.invalid/app.git")
	ctx.facts().kconfigs = map[string][]*api.KConfigEntry{"//app": {(&api.KConfigEntry{}).SetSrcDir(node.Source.Dir)}}
	config.SetEntry(ctx.Config, "//app", &config.EntryConfig{SelectedPreset: "board"})
	dir := t.TempDir()
	plan := kconfig.NewPlan()
	if err := addUnitKConfigClaims(plan, "app", ctx, map[string]*api.PkgDirs{"//app": {RecipeDir: dir}}, NeededSet{"//app": true}); err != nil {
		t.Fatal(err)
	}
	var claim *kconfig.Claim
	for _, c := range plan.Claims() {
		claim = c
	}
	if claim == nil || claim.Path() != filepath.Join(dir, ".config") {
		t.Fatalf("wrong target: %v", plan)
	}
	called := false
	_, err := claim.Ensure(dir, "", true, func(got string, _ map[string]string, args ...string) error {
		called = true
		if got != dir {
			t.Errorf("preset ran in %s", got)
		}
		return nil
	})
	if err != nil || !called {
		t.Fatal(err)
	}
}

func TestKConfigPlanIntentMatrix(t *testing.T) {
	dir := t.TempDir()
	k := (&api.KConfigEntry{}).SetSrcDir(dir)
	path := kconfig.SourceConfigPath(k, "")
	values := []*config.EntryConfig{nil, {Options: map[string]any{"flag": true}}, {SelectedPreset: "one"}, {SelectedPreset: "two"}, {KConfig: "one"}, {KConfig: "two"}, {KConfig: "one", SelectedPreset: "two"}}
	groups := []string{"", "", "p1", "p2", "t1", "t2", "t1"}
	for i, a := range values {
		for j, b := range values {
			plan := kconfig.NewPlan()
			if err := plan.Add(testKConfigClaim(t, "a", "//left", k, a)); err != nil {
				t.Fatal(err)
			}
			if err := plan.Add(testKConfigClaim(t, "neutral", "//sdk", k, nil)); err != nil {
				t.Fatal(err)
			}
			err := plan.Add(testKConfigClaim(t, "b", "//right", k, b))
			conflict := groups[i] != "" && groups[j] != "" && groups[i] != groups[j]
			if (err != nil) != conflict {
				t.Errorf("%d/%d: conflict=%v err=%v", i, j, conflict, err)
			}
			if err != nil && (!strings.Contains(err.Error(), "//left") || !strings.Contains(err.Error(), "//right")) {
				t.Error(err)
			}
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("checking created a file")
	}
}

func TestRelativeKConfigLinkEscapeRejected(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "real", "sub")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink("../shared", filepath.Join(dir, ".config")); err != nil {
		t.Skip(err)
	}
	outside := filepath.Join(root, "real", "shared")
	if err := os.WriteFile(outside, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	k := (&api.KConfigEntry{}).SetSrcDir(alias)
	if _, err := kconfig.NewClaim(kconfig.ClaimOptions{
		Entry:   k,
		Unit:    "a",
		Package: "//app",
		Intent:  kconfig.Intent{Text: "CONFIG_NEW=y\n"},
	}); err == nil || !strings.Contains(err.Error(), "SrcDir") {
		t.Fatalf("NewClaim err = %v, want SrcDir containment", err)
	}
	if b, err := os.ReadFile(outside); err != nil || string(b) != "keep" {
		t.Fatalf("outside target changed: %q, %v", b, err)
	}
}

func TestDanglingKConfigAlias(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".config")
	if err := os.Symlink("shared", path); err != nil {
		t.Skip(err)
	}
	k := (&api.KConfigEntry{}).SetSrcDir(dir)
	claim := testKConfigClaim(t, "a", "//app", k, &config.EntryConfig{KConfig: "text"})
	p := claim.Path()
	if p != filepath.Join(dir, "shared") {
		t.Fatalf("alias target %s", p)
	}
	if _, err := claim.RestorePath(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Readlink(path); err != nil {
		t.Fatal(err)
	}
}

func TestKConfigPlanAliasesAndPatches(t *testing.T) {
	dir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, alias); err != nil {
		t.Skip(err)
	}
	a := (&api.KConfigEntry{}).SetSrcDir(dir)
	b := (&api.KConfigEntry{}).SetSrcDir(alias).SetKConfigPatches(map[string]string{"CONFIG_A": "CONFIG_A=y"})
	entry := &config.EntryConfig{KConfig: "CONFIG_A=n\n"}
	plan := kconfig.NewPlan()
	if err := plan.Add(testKConfigClaim(t, "a", "//left", a, entry)); err != nil {
		t.Fatal(err)
	}
	if err := plan.Add(testKConfigClaim(t, "b", "//right", b, entry)); err == nil {
		t.Fatal("different patches accepted on alias")
	}
	b.SetConfigPath(".other")
	if err := plan.Add(testKConfigClaim(t, "b", "//right", b, entry)); err != nil {
		t.Fatal(err)
	}
}

func TestSharedArtifactPresetGeneratedOnce(t *testing.T) {
	dir := t.TempDir()
	plan := kconfig.NewPlan()
	calls := 0
	for _, unit := range []string{"a", "b"} {
		claim, err := kconfig.NewClaim(kconfig.ClaimOptions{Entry: (&api.KConfigEntry{}).SetBuildConfigPath(".config"), BuildDir: dir, Unit: unit, Package: "//lib", Intent: kconfig.Intent{Preset: "defconfig"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := plan.Add(claim); err != nil {
			t.Fatal(err)
		}
		_, err = plan.Lookup(claim).Ensure(dir, "", true, func(string, map[string]string, ...string) error {
			calls++
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("same artifact generated %d times", calls)
	}
}

func TestExplicitPresetOverridesResidualFileOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".config")
	if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	k := (&api.KConfigEntry{}).SetSrcDir(dir)
	plan := kconfig.NewPlan()
	if err := plan.Add(testKConfigClaim(t, "a", "//sdk", k, &config.EntryConfig{SelectedPreset: "new"})); err != nil {
		t.Fatal(err)
	}
	var claim *kconfig.Claim
	for _, c := range plan.Claims() {
		claim = c
	}
	calls := 0
	makePreset := func(d string, _ map[string]string, args ...string) error {
		calls++
		if d != dir || args[0] != "new" {
			t.Fatal(d, args)
		}
		return os.WriteFile(path, []byte("new"), 0644)
	}
	for i := range 2 {
		if generated, err := claim.Ensure(dir, "", true, makePreset); err != nil || generated != (i == 0) {
			t.Fatal(generated, err)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}
