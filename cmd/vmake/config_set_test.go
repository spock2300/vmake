package main

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestApplyEphemeralOverrideRequiresCanonicalPackageID(t *testing.T) {
	name := "vendor/sdk/kernel"
	pkg := api.NewPackage()
	pkg.SetName(name)
	pkg.OnConfig(func(c *api.ConfigContext) {
		c.Option("debug").SetType(api.OptionBool).SetDefault(false)
	})
	tmp := t.TempDir()
	r := resolver.NewResolver(nil, tmp)
	r.Graph().Packages[name] = &resolver.PackageNode{
		ID:     name,
		Source: buildscript.NewSource(name, "build.go", tmp, api.SourceRemote),
		Pkg:    pkg,
	}
	r.Graph().Order = []string{name}
	ctx := &RuntimeContext{
		Config: &config.ConfigFile{
			Global:  &config.GlobalConfig{Options: map[string]any{}},
			Entries: map[string]*config.EntryConfig{},
		},
		Paths:    &pipeline.Paths{ProjectDir: tmp, DepsDir: tmp},
		Resolver: r,
		DepGraph: r.Graph(),
	}
	if err := pipeline.Configure(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Workspace().ApplyEphemeralOverrides([]pipeline.EphemeralOverride{{Pkg: "kernel", Opt: "debug", Raw: "true"}}); err == nil {
		t.Fatal("short package name override unexpectedly succeeded")
	}
	if _, err := ctx.Workspace().ApplyEphemeralOverrides([]pipeline.EphemeralOverride{{Pkg: name, Opt: "debug", Raw: "true"}}); err != nil {
		t.Fatal(err)
	}
	if got := config.GetEntry(ctx.Config, name).Options["debug"]; got != true {
		t.Fatalf("%s:debug = %v, want true", name, got)
	}
}
