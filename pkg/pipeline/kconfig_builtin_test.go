package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func writeBuiltinTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	kconfig := `config A
	bool "a"
	default y

config B
	bool "b"
	depends on A

config D
	bool "d" if B
	default y

choice
	prompt "pick"
	default P1

config P1
	bool "p1"

config P2
	bool "p2"

endchoice
`
	if err := os.WriteFile(filepath.Join(dir, "Kconfig"), []byte(kconfig), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func builtinEntry(t *testing.T) *api.KConfigEntry {
	t.Helper()
	dir := writeBuiltinTree(t)
	return api.NewConfigContextWithPackage("kernel", api.NewPackage()).KConfig("kernel").SetRoot(dir).SetSrcDir(dir).SetConfigPath("out.config")
}

func collectNodeIDs(n *api.KConfigNode, out map[string]bool) {
	if n == nil {
		return
	}
	out[n.ID()] = true
	for _, child := range n.Children() {
		collectNodeIDs(child, out)
	}
}

func TestBuiltinKConfigTreeLoadsEvalsAndRenders(t *testing.T) {
	e := builtinEntry(t)
	e.SetHiddenSymbols("A")
	installBuiltinKConfig(e, false)

	b := api.BindKConfigTree(e)
	if b.Tree == nil || b.Eval == nil || b.Load == nil || b.Render == nil {
		t.Fatal("install did not provide the tree and the three callbacks")
	}
	ids := make(map[string]bool)
	collectNodeIDs(b.Tree.Root(), ids)
	if ids["A"] {
		t.Error("hidden symbol A is still in the tree")
	}
	if !ids["B"] || !ids["P1"] || !ids["P2"] {
		t.Errorf("tree is missing rows: %v", ids)
	}

	loaded := b.Load("CONFIG_B=n\n")
	if loaded.Values["B"] != "n" {
		t.Errorf("Load(B=n) returned B=%q", loaded.Values["B"])
	}
	if _, ok := loaded.Values["A"]; ok {
		t.Error("Load returned the hidden symbol")
	}

	ev := b.Eval(map[string]string{"B": "y"})
	var bState *api.NodeState
	for i := range ev.States {
		if ev.States[i].ID == "B" {
			bState = &ev.States[i]
		}
		if ev.States[i].ID == "A" {
			t.Error("Eval reported the hidden symbol")
		}
	}
	if bState == nil || bState.Value != "y" {
		t.Errorf("Eval did not report B=y: %+v", bState)
	}

	out := b.Render(map[string]string{"B": "y"})
	if !strings.Contains(out.Text, "CONFIG_B=y") {
		t.Errorf("Render text lacks B=y:\n%s", out.Text)
	}
	if !strings.Contains(out.Text, "CONFIG_A=y") {
		t.Errorf("hidden A must still be written:\n%s", out.Text)
	}
}

func TestBuiltinRenderTextHookComposesWithTheDefaultText(t *testing.T) {
	e := builtinEntry(t)
	e.OnRenderText(func(values map[string]string, text string) api.RenderResult {
		return api.RenderResult{Text: text + "# rewritten\n"}
	})
	installBuiltinKConfig(e, false)
	out := api.BindKConfigTree(e).Render(map[string]string{"B": "y"})
	if !strings.HasSuffix(out.Text, "# rewritten\n") {
		t.Errorf("OnRenderText did not run:\n%s", out.Text)
	}
	if !strings.Contains(out.Text, "CONFIG_B=y") {
		t.Errorf("the default text was lost:\n%s", out.Text)
	}
}

func TestBuiltinForcedValuesBypassVisibility(t *testing.T) {
	e := builtinEntry(t)
	e.SetForcedValues(map[string]string{"D": "n"})
	installBuiltinKConfig(e, false)
	out := api.BindKConfigTree(e).Render(map[string]string{})
	if !strings.Contains(out.Text, "# CONFIG_D is not set") {
		t.Errorf("forced D did not reach the render:\n%s", out.Text)
	}

	buildEntry := builtinEntry(t)
	buildEntry.SetForcedValues(map[string]string{"D": "n"})
	ctx := &RuntimeContext{
		allKConfigs: map[string][]*api.KConfigEntry{"pkg": {buildEntry}},
		Config:      &config.ConfigFile{},
	}
	bctx := api.NewBuildContext("pkg", nil)
	if err := attachBuiltinKConfig(ctx, "pkg", bctx); err != nil {
		t.Fatal(err)
	}
	res, ok := bctx.KConfigResult("kernel")
	if !ok || res.Values["D"] != "n" {
		t.Errorf("forced D did not reach the build result: %+v", res)
	}
}

func TestBuiltinKConfigLeavesScriptManagedEntriesAlone(t *testing.T) {
	e := builtinEntry(t)
	e.OnEval(func(map[string]string) api.EvalResult { return api.EvalResult{} })
	installBuiltinKConfig(e, false)
	if b := api.BindKConfigTree(e); b.Tree != nil {
		t.Error("install replaced a script-managed entry's tree")
	}
}

func TestBuiltinSeedRunsOnlyWithoutProfileText(t *testing.T) {
	withText := builtinEntry(t)
	calls := 0
	withText.SetSeed(func() string { calls++; return "CONFIG_B=y\n" })
	installBuiltinKConfig(withText, true)
	if calls != 0 {
		t.Errorf("seed ran %d times with profile text", calls)
	}

	withoutText := builtinEntry(t)
	calls = 0
	withoutText.SetSeed(func() string { calls++; return "CONFIG_B=y\n" })
	installBuiltinKConfig(withoutText, false)
	if calls != 1 {
		t.Fatalf("seed ran %d times, want 1", calls)
	}
	if got := withoutText.SeedText(); got != "CONFIG_B=y\n" {
		t.Errorf("SeedText = %q", got)
	}
	if calls != 1 {
		t.Errorf("SeedText re-ran the seed (%d calls)", calls)
	}
}

func TestAttachBuiltinKConfigAppliesTheTextHook(t *testing.T) {
	e := builtinEntry(t)
	e.SetSeed(func() string { return "CONFIG_A=y\n" })
	var hookValues map[string]string
	e.OnRenderText(func(values map[string]string, text string) api.RenderResult {
		hookValues = values
		return api.RenderResult{
			Text:        strings.Replace(text, "CONFIG_A=y", "CONFIG_A=n", 1),
			Diagnostics: []api.Diagnostic{{Message: "hook warning"}},
		}
	})
	ctx := &RuntimeContext{
		allKConfigs: map[string][]*api.KConfigEntry{"pkg": {e}},
		Config:      &config.ConfigFile{},
	}
	bctx := api.NewBuildContext("pkg", nil)
	if err := attachBuiltinKConfig(ctx, "pkg", bctx); err != nil {
		t.Fatal(err)
	}
	res, ok := bctx.KConfigResult("kernel")
	if !ok || res.Values["A"] != "n" {
		t.Errorf("the build text hook did not run: %+v", res)
	}
	if hookValues["A"] != "y" {
		t.Errorf("the build hook did not receive the text values: %v", hookValues)
	}
	found := false
	for _, warning := range res.Warnings {
		if warning == "hook warning" {
			found = true
		}
	}
	if !found {
		t.Errorf("the hook diagnostic was dropped: %v", res.Warnings)
	}
}

func TestAttachBuiltinKConfigRunsInDryRun(t *testing.T) {
	e := builtinEntry(t)
	ctx := &RuntimeContext{
		allKConfigs: map[string][]*api.KConfigEntry{"pkg": {e}},
		Config:      &config.ConfigFile{},
	}
	bctx := api.NewBuildContext("pkg", nil).SetDryRun(true)
	if err := attachBuiltinKConfig(ctx, "pkg", bctx); err != nil {
		t.Fatal(err)
	}
	if res, ok := bctx.KConfigResult("kernel"); !ok || res.Values["A"] != "y" {
		t.Errorf("dry-run result = %+v", res)
	}
}

func TestAttachBuiltinKConfigFillsTheBuildResult(t *testing.T) {
	e := builtinEntry(t)
	ctx := &RuntimeContext{
		allKConfigs: map[string][]*api.KConfigEntry{"pkg": {e}},
		Config:      &config.ConfigFile{},
	}
	bctx := api.NewBuildContext("pkg", nil)
	if err := attachBuiltinKConfig(ctx, "pkg", bctx); err != nil {
		t.Fatal(err)
	}
	res, ok := bctx.KConfigResult("kernel")
	if !ok {
		t.Fatal("KConfigResult is missing")
	}
	if res.Values["A"] != "y" || res.Types["B"] != api.KConfigBool {
		t.Errorf("result = %+v", res)
	}
	if !strings.Contains(res.Config, "CONFIG_A=y") || !strings.Contains(res.Autoconf, "CONFIG_A") {
		t.Errorf("result text is incomplete:\n%s\n%s", res.Config, res.Autoconf)
	}
}
