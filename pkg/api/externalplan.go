package api

import (
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/externalplan"
)

func (ctx *BuildContext) ImportExternalBuildPlan(path string) *BuildContext {
	if strings.TrimSpace(path) == "" {
		fatalScript(ctx.PackageName(), "ImportExternalBuildPlan", "path must not be empty")
	}
	resolved := path
	if !filepath.IsAbs(resolved) {
		base := ctx.SourceDir()
		if base == "" {
			base = ctx.RecipeDir()
		}
		resolved = filepath.Join(base, resolved)
	}
	plan, err := externalplan.Load(resolved)
	if err != nil {
		fatalScript(ctx.PackageName(), "ImportExternalBuildPlan", "%v", err)
	}
	resolvedPlan, err := plan.Resolve(externalplan.Paths{
		PlanDir:       filepath.Dir(resolved),
		SourceDir:     ctx.SourceDir(),
		BuildDir:      ctx.BuildPath(),
		BuildDirReady: ctx.BuildDir() != "",
	})
	if err != nil {
		fatalScript(ctx.PackageName(), "ImportExternalBuildPlan", "%v", err)
	}
	existing := ctx.GetTargets()
	seen := make(map[string]bool, len(resolvedPlan.Targets))
	for _, target := range resolvedPlan.Targets {
		if seen[target.Name] || existing[target.Name] != nil {
			fatalScript(ctx.PackageName(), "ImportExternalBuildPlan", "target %q already exists", target.Name)
		}
		seen[target.Name] = true
		ctx.declareExternalTarget(resolvedPlan.Producer, target)
	}
	return ctx
}

func (ctx *BuildContext) declareExternalTarget(producer externalplan.Producer, target externalplan.Target) {
	t := ctx.Target(target.Name)
	t.SetKind(TargetKind(target.Kind))
	if len(target.Sources) > 0 {
		t.AddFiles(anyStrings(target.Sources))
	}
	if len(target.Includes) > 0 {
		t.AddIncludes(anyStrings(target.Includes))
	}
	if len(target.PublicIncludes) > 0 {
		t.AddPublicIncludes(anyStrings(target.PublicIncludes))
	}
	if len(target.Defines) > 0 {
		t.AddDefines(anyStrings(target.Defines))
	}
	if len(target.PublicDefines) > 0 {
		t.AddPublicDefines(anyStrings(target.PublicDefines))
	}
	if len(target.CFlags) > 0 {
		t.AddCFlags(anyStrings(target.CFlags))
	}
	if len(target.PublicCFlags) > 0 {
		t.AddPublicCFlags(anyStrings(target.PublicCFlags))
	}
	if len(target.CxxFlags) > 0 {
		t.AddCxxFlags(anyStrings(target.CxxFlags))
	}
	if len(target.PublicCxxFlags) > 0 {
		t.AddPublicCxxFlags(anyStrings(target.PublicCxxFlags))
	}
	if len(target.LdFlags) > 0 {
		t.AddLdFlags(anyStrings(target.LdFlags))
	}
	if len(target.PublicLdFlags) > 0 {
		t.AddPublicLdFlags(anyStrings(target.PublicLdFlags))
	}
	if len(target.Links) > 0 {
		t.AddLinks(anyStrings(target.Links))
	}
	if len(target.PublicLinks) > 0 {
		t.AddPublicLinks(anyStrings(target.PublicLinks))
	}
	if len(target.Deps) > 0 {
		t.AddDeps(anyStrings(target.Deps))
	}
	if len(target.PrivateDeps) > 0 {
		t.AddPrivateDeps(anyStrings(target.PrivateDeps))
	}
	if len(target.Inputs) > 0 {
		t.AddInputs(anyStrings(target.Inputs))
	}
	if len(target.Outputs) > 0 {
		t.AddOutputs(anyStrings(target.Outputs))
	}
	if target.Install {
		t.SetInstall(true)
	}
	if target.InstallDir != "" {
		t.SetInstallDir(target.InstallDir)
	}
	if len(target.Actions) > 0 {
		t.externalActions = cloneExternalActions(target.Actions)
	}
	t.SetMeta("external.producer", producer.ID)
	if producer.Version != "" {
		t.SetMeta("external.version", producer.Version)
	}
	if producer.Digest != "" {
		t.SetMeta("external.digest", producer.Digest)
	}
	t.SetMeta("external.schema", externalplan.SchemaVersion)
	for key, value := range target.Provenance {
		if strings.TrimSpace(key) != "" {
			t.SetMeta("external.provenance."+key, value)
		}
	}
	for key, value := range target.Metadata {
		if strings.TrimSpace(key) != "" {
			t.SetMeta("external.metadata."+key, value)
		}
	}
}

func anyStrings(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}
