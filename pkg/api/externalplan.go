package api

import (
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/externalplan"
)

func (ctx *BuildContext) ImportExternalBuildPlan(path string) *BuildContext {
	ctx.requireMutable("ImportExternalBuildPlan")
	if strings.TrimSpace(path) == "" {
		fatalScript(ctx.PackageName(), "ImportExternalBuildPlan", "path must not be empty")
	}
	resolved := path
	if !filepath.IsAbs(resolved) {
		base := ctx.RecipeDir()
		if base == "" {
			base = ctx.SourceDir()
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
		BuildDirReady: ctx.env.dirs.BuildDir != "",
	})
	if err != nil {
		fatalScript(ctx.PackageName(), "ImportExternalBuildPlan", "%v", err)
	}
	existing := ctx.getTargets()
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
	t := ctx.Target(target.Name).
		SetKind(TargetKind(target.Kind)).
		AddFiles(target.Sources...).
		AddIncludes(target.Includes...).
		AddPublicIncludes(target.PublicIncludes...).
		AddDefines(target.Defines...).
		AddPublicDefines(target.PublicDefines...).
		AddCFlags(target.CFlags...).
		AddPublicCFlags(target.PublicCFlags...).
		AddCxxFlags(target.CxxFlags...).
		AddPublicCxxFlags(target.PublicCxxFlags...).
		AddLdFlags(target.LdFlags...).
		AddPublicLdFlags(target.PublicLdFlags...).
		AddLinks(target.Links...).
		AddPublicLinks(target.PublicLinks...).
		AddDeps(target.Deps...).
		AddPrivateDeps(target.PrivateDeps...).
		AddInputs(target.Inputs...).
		AddOutputs(target.Outputs...)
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
