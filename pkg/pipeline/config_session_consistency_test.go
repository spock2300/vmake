package pipeline

import (
	"reflect"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

// `--set` (MutateConfig) and the TUI edit the same session shape, so the same
// edit must commit the same leaf.
func TestSetAndSessionEditCommitTheSameLeaf(t *testing.T) {
	s := sessionFixture(t)
	ctx := s.ctx
	optCtx := api.NewConfigContext("//app")
	optCtx.Option("mode").SetType(api.OptionString).SetDefault("slow")
	if ctx.allOptions == nil {
		ctx.allOptions = map[string]map[string]*api.Option{}
	}
	ctx.allOptions["//app"] = optCtx.GetOptions()

	fromSession := config.NewSessionFromWorkbench(buildConfigWorkbench(ctx))
	fromSession.Active().Set("//app", "mode", "fast")
	committed, err := fromSession.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	sessionValue := config.GetEntry(committed, "//app").Options["mode"]

	if _, err := MutateConfig(ctx, ConfigMutation{Sets: []SetItem{{Pkg: "//app", Opt: "mode", Raw: "fast"}}}); err != nil {
		t.Fatalf("MutateConfig: %v", err)
	}
	setValue := config.GetEntry(ctx.Config, "//app").Options["mode"]
	if !reflect.DeepEqual(setValue, sessionValue) {
		t.Fatalf("--set wrote %v, session wrote %v", setValue, sessionValue)
	}
}

func TestSetAndWorkbenchSessionAgreeOnStateAndDiff(t *testing.T) {
	s := sessionFixture(t)
	ctx := s.ctx
	optCtx := api.NewConfigContext("//app")
	optCtx.Option("mode").SetType(api.OptionString).SetDefault("slow")
	if ctx.allOptions == nil {
		ctx.allOptions = map[string]map[string]*api.Option{}
	}
	ctx.allOptions["//app"] = optCtx.GetOptions()

	session := config.NewSessionFromWorkbench(buildConfigWorkbench(ctx))
	session.Active().Set("//app", "mode", "fast")
	tuiState := session.Active().State("//app", "mode")
	tuiDiff := session.Active().Diff()
	if tuiState.Value != "fast" || !tuiState.Explicit {
		t.Fatalf("session state = %+v", tuiState)
	}
	if len(tuiDiff) != 1 || tuiDiff[0].Option != "mode" || tuiDiff[0].New != "fast" || !tuiDiff[0].NewExplicit {
		t.Fatalf("session diff = %+v", tuiDiff)
	}

	if _, err := MutateConfig(ctx, ConfigMutation{Sets: []SetItem{{Pkg: "//app", Opt: "mode", Raw: "fast"}}}); err != nil {
		t.Fatalf("MutateConfig: %v", err)
	}
	after := config.NewSessionFromWorkbench(buildConfigWorkbench(ctx))
	setState := after.Active().State("//app", "mode")
	if setState.Value != tuiState.Value || setState.Explicit != tuiState.Explicit {
		t.Fatalf("--set state = %+v, session state = %+v", setState, tuiState)
	}
	if diff := after.Active().Diff(); len(diff) != 0 {
		t.Fatalf("committed session reports pending changes: %+v", diff)
	}
}
