package api

import (
	"fmt"
	"path/filepath"
	"strconv"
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
	planDir := filepath.Dir(resolved)
	existing := ctx.GetTargets()
	seen := make(map[string]bool, len(plan.Targets))
	for _, target := range plan.Targets {
		if seen[target.Name] || existing[target.Name] != nil {
			fatalScript(ctx.PackageName(), "ImportExternalBuildPlan", "target %q already exists", target.Name)
		}
		seen[target.Name] = true
		ctx.declareExternalTarget(plan.Producer, target, planDir)
	}
	return ctx
}

func (ctx *BuildContext) declareExternalTarget(producer externalplan.Producer, target externalplan.Target, planDir string) {
	t := ctx.Target(target.Name)
	t.SetKind(TargetKind(target.Kind))
	if len(target.Sources) > 0 {
		t.AddFiles(anyStrings(resolveExternalPlanPaths(planDir, target.Sources)))
	}
	if len(target.Includes) > 0 {
		t.AddIncludes(anyStrings(resolveExternalPlanPaths(planDir, target.Includes)))
	}
	if len(target.PublicIncludes) > 0 {
		t.AddPublicIncludes(anyStrings(resolveExternalPlanPaths(planDir, target.PublicIncludes)))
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
	for _, raw := range target.Inputs {
		t.AddInputs(ctx.externalPlanInput(raw, planDir))
	}
	for _, raw := range target.Outputs {
		t.AddOutputs(ctx.externalPlanOutput(raw))
	}
	if target.Install {
		t.SetInstall(true)
	}
	if target.InstallDir != "" {
		t.SetInstallDir(target.InstallDir)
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
	if len(target.Actions) == 0 {
		return
	}
	actions := append([]externalplan.Action(nil), target.Actions...)
	for _, action := range actions {
		for _, raw := range action.Inputs {
			t.AddInputs(ctx.externalPlanInput(raw, planDir))
		}
		for _, raw := range action.Outputs {
			t.AddOutputs(ctx.externalPlanOutput(raw))
		}
		if action.Cacheable != nil && !*action.Cacheable {
			t.AddActionInput("uncacheable."+action.Name, true)
		}
	}
	provenance := producer.ID
	if producer.Version != "" {
		provenance += "@" + producer.Version
	}
	t.SetBuildFunc(func(_ *Package) error {
		return ctx.runExternalPlanActions(actions, provenance, planDir)
	})
}

func resolveExternalPlanPaths(base string, paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		path := strings.TrimSpace(raw)
		if path == "" || filepath.IsAbs(path) || strings.HasPrefix(path, "{") {
			out = append(out, path)
			continue
		}
		if base == "" {
			out = append(out, path)
			continue
		}
		out = append(out, filepath.Clean(filepath.Join(base, filepath.FromSlash(path))))
	}
	return out
}

func anyStrings(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

func (ctx *BuildContext) externalPlanInput(raw, planDir string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "{build}") {
		rest := strings.TrimPrefix(raw, "{build}")
		rest = strings.TrimPrefix(rest, "/")
		if rest == "" {
			return ctx.BuildPath()
		}
		return ctx.BuildPath(filepath.FromSlash(rest))
	}
	if strings.HasPrefix(raw, "{source}") {
		rest := strings.TrimPrefix(raw, "{source}")
		rest = strings.TrimPrefix(rest, "/")
		if rest == "" {
			return ctx.SourceDir()
		}
		return filepath.Join(ctx.SourceDir(), filepath.FromSlash(rest))
	}
	if strings.HasPrefix(raw, "{plan}") {
		rest := strings.TrimPrefix(raw, "{plan}")
		rest = strings.TrimPrefix(rest, "/")
		return filepath.Join(planDir, filepath.FromSlash(rest))
	}
	if filepath.IsAbs(raw) || planDir == "" {
		return raw
	}
	return filepath.Join(planDir, filepath.FromSlash(raw))
}

func (ctx *BuildContext) externalPlanOutput(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || filepath.IsAbs(raw) {
		return raw
	}
	if strings.HasPrefix(raw, "{build}") {
		raw = strings.TrimPrefix(raw, "{build}")
		raw = strings.TrimPrefix(raw, "/")
	}
	return ctx.BuildPath(filepath.FromSlash(raw))
}

func (ctx *BuildContext) runExternalPlanActions(actions []externalplan.Action, provenance, planDir string) error {
	for _, action := range actions {
		if err := ctx.runExternalPlanAction(action, provenance, planDir); err != nil {
			return err
		}
	}
	return nil
}

func (ctx *BuildContext) runExternalPlanAction(action externalplan.Action, provenance, planDir string) error {
	workDir := ctx.BuildDir()
	if action.WorkDir == "source" || workDir == "" {
		workDir = ctx.SourceDir()
	}
	outputs := make([]string, len(action.Outputs))
	for i, raw := range action.Outputs {
		outputs[i] = ctx.resolveExternalActionPath(raw, ctx.BuildDir())
	}
	inputs := make([]string, len(action.Inputs))
	for i, raw := range action.Inputs {
		inputs[i] = ctx.externalPlanInput(raw, planDir)
	}
	expand := func(value string) string {
		value = strings.ReplaceAll(value, "{source}", ctx.SourceDir())
		value = strings.ReplaceAll(value, "{build}", ctx.BuildDir())
		value = strings.ReplaceAll(value, "{plan}", planDir)
		if len(outputs) > 0 {
			value = strings.ReplaceAll(value, "{output}", outputs[0])
		}
		for i, output := range outputs {
			value = strings.ReplaceAll(value, "{output:"+strconv.Itoa(i)+"}", output)
		}
		for i, input := range inputs {
			value = strings.ReplaceAll(value, "{input:"+strconv.Itoa(i)+"}", input)
		}
		return value
	}
	args := make([]string, len(action.Command))
	for i, arg := range action.Command {
		args[i] = expand(arg)
	}
	env := make(map[string]string, len(action.Env)+2)
	for key, value := range action.Env {
		env[key] = expand(value)
	}
	env["VMAKE_EXTERNAL_PRODUCER"] = provenance
	if action.Name != "" {
		env["VMAKE_EXTERNAL_ACTION"] = action.Name
	}
	name := expand(action.Command[0])
	if err := ctx.env.runIn(workDir, env, name, args[1:]...); err != nil {
		return fmt.Errorf("external action %s (%s): %w", action.Name, provenance, err)
	}
	return nil
}

func (ctx *BuildContext) resolveExternalActionPath(raw, base string) string {
	value := strings.TrimSpace(raw)
	value = strings.ReplaceAll(value, "{source}", ctx.SourceDir())
	value = strings.ReplaceAll(value, "{build}", ctx.BuildDir())
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	if base == "" {
		return value
	}
	return filepath.Clean(filepath.Join(base, filepath.FromSlash(value)))
}
