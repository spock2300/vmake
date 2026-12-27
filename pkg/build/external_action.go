package build

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/externalplan"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type preparedExternalAction struct {
	name    string
	program string
	args    []string
	env     map[string]string
	workDir string
	inputs  []string
	outputs []string
}

func (s *Scheduler) finalizeExternalActions(resolved *ResolvedTarget, pkgInfo *PkgInfo, actions []externalplan.Action) (bool, error) {
	target := resolved.Node.Target
	if target.Kind() != api.TargetVoid {
		return false, fmt.Errorf("target %s: external actions require TargetVoid", resolved.Node.FullName)
	}
	if err := ensureOutputParentDirs("output parent dir", api.BindTargetVoidOutputs(target), pkgInfo.ResolvePath); err != nil {
		return false, err
	}
	prof := s.profileFor(resolved.Node.PkgName)
	spec := s.packages[resolved.Node.PkgName]
	actionInputs, actionOutputs := map[string]bool{}, map[string]bool{}
	for _, action := range actions {
		for _, input := range action.Inputs {
			actionInputs[input] = true
		}
		for _, output := range action.Outputs {
			actionOutputs[output] = true
		}
	}
	notIn := func(items []string, seen map[string]bool) []string {
		var out []string
		for _, item := range items {
			if !seen[item] {
				out = append(out, item)
			}
		}
		return out
	}
	extraInputs, err := s.expandTargetInputs(resolved.Node.FullName, resolved.Node.PkgName, resolved.DeclaredDepPkgs, notIn(target.Inputs(), actionInputs), pkgInfo)
	if err != nil {
		return false, err
	}
	extraOutputs := notIn(api.BindTargetVoidOutputs(target), actionOutputs)
	actionRan := false
	var products []string
	for i, action := range actions {
		action.Inputs = append(action.Inputs, extraInputs...)
		if i == len(actions)-1 {
			action.Outputs = append(action.Outputs, extraOutputs...)
		}
		planned, prepared, err := s.planExternalAction(resolved, pkgInfo, prof, spec, action)
		if err != nil {
			return false, err
		}
		products = append(products, prepared.outputs...)
		upToDate, _, err := s.runPlannedAction(s.ctx, planned, func(ctx context.Context) ([]string, error) {
			if s.stats != nil {
				s.stats.RecordCallback()
			}
			if err := s.runExternalAction(ctx, resolved, prepared); err != nil {
				return nil, err
			}
			for _, path := range prepared.outputs {
				if _, err := statRegularFile(path); err != nil {
					return nil, fmt.Errorf("external target %s output %s: %v", resolved.Node.FullName, path, err)
				}
			}
			return nil, nil
		})
		if err != nil {
			return false, err
		}
		if !upToDate {
			actionRan = true
		}
	}
	if len(api.BindTargetPostLinkSteps(target)) != 0 || len(api.BindTargetPostLinkOutputs(target)) != 0 {
		postRan, err := s.finalizeIncrementalVoid(resolved, pkgInfo, products)
		return actionRan || postRan, err
	}
	return actionRan, nil
}

func (s *Scheduler) planExternalAction(
	resolved *ResolvedTarget,
	pkgInfo *PkgInfo,
	prof *toolProfile,
	spec PackageSpec,
	action externalplan.Action,
) (*plannedAction, *preparedExternalAction, error) {
	buildDir := pkgInfo.EffectiveBuildDir()
	sourceDir := pkgInfo.RecipeDir
	prepared, err := prepareExternalAction(prof, spec, action, buildDir, sourceDir)
	if err != nil {
		return nil, nil, fmt.Errorf("target %s: external action %s: %w", resolved.Node.FullName, action.Name, err)
	}
	environment, err := environmentSignature(prepared.env)
	if err != nil {
		return nil, nil, err
	}
	outputs := append([]string(nil), prepared.outputs...)
	slices.Sort(outputs)
	recordKey := fmt.Sprintf("%s:external:%s", resolved.Node.Target.Name(), pathKey(strings.Join(outputs, "\x00")))
	planned := &plannedAction{
		Kind:            "external-plan",
		Target:          resolved.Node.FullName,
		Subject:         resolved.Node.FullName + ":" + action.Name,
		WorkDir:         prepared.workDir,
		TargetOS:        s.targetOS(resolved.Node.PkgName),
		Tools:           prof.toolIdentity(),
		Environment:     environment,
		Commands:        []commandSpec{{Program: prepared.program, Args: prepared.args}},
		Inputs:          prepared.inputs,
		SignatureInputs: append([]string{}, prepared.inputs...),
		Outputs:         prepared.outputs,
		RecordPath:      resolveWorkPath(sourceDir, pkgInfo.OutputPath(filepath.Join("state", pathKey(recordKey)+".json"))),
	}
	if err := s.populateScriptActionMeta(planned, spec, resolved.Node.Target, pkgInfo.RecipeDir); err != nil {
		return nil, nil, err
	}
	if !action.IsCacheable() {
		planned.Force = true
		planned.ForceReason = "external action is not cacheable"
	}
	return planned, prepared, nil
}

func prepareExternalAction(prof *toolProfile, spec PackageSpec, action externalplan.Action, buildDir, sourceDir string) (*preparedExternalAction, error) {
	if len(action.Command) == 0 || strings.TrimSpace(action.Command[0]) == "" {
		return nil, fmt.Errorf("command is required")
	}
	prepared := &preparedExternalAction{
		name: action.Name,
		env:  make(map[string]string, len(action.Env)),
	}
	workDir := expandBuildDirToken(buildDir, action.WorkDir)
	if workDir == "" {
		workDir = sourceDir
	} else if !filepath.IsAbs(workDir) {
		workDir = resolveWorkPath(sourceDir, workDir)
	}
	prepared.workDir = workDir
	if !spec.CompilerIndependent {
		maps.Copy(prepared.env, prof.toolchainEnv())
	}
	for key, value := range action.Env {
		prepared.env[envKey(key)] = expandBuildDirToken(buildDir, value)
	}
	program := expandBuildDirToken(buildDir, action.Command[0])
	resolvedProgram, err := resolveExternalProgram(prof, spec, program)
	if err != nil {
		return nil, err
	}
	prepared.program, err = iexec.ResolveProgram(workDir, prepared.env, resolvedProgram)
	if err != nil {
		return nil, err
	}
	prepared.args = make([]string, len(action.Command)-1)
	tool := strings.TrimSuffix(strings.ToLower(filepath.Base(prepared.program)), ".exe")
	for i, arg := range action.Command[1:] {
		arg = expandBuildDirToken(buildDir, arg)
		switch tool {
		case "sh", "bash", "make", "tar", "curl":
			if filepath.IsAbs(arg) {
				arg = filepath.ToSlash(arg)
			}
		}
		prepared.args[i] = arg
	}
	prepareInputs := func(values []string) []string {
		out := make([]string, len(values))
		for i, raw := range values {
			value := expandBuildDirToken(buildDir, raw)
			if value != "" && !filepath.IsAbs(value) {
				value = resolveWorkPath(sourceDir, value)
			}
			out[i] = value
		}
		return unique(out)
	}
	prepareOutputs := func(values []string) []string {
		out := make([]string, len(values))
		for i, raw := range values {
			out[i] = resolveOutputPath(sourceDir, buildDir, raw)
		}
		return unique(out)
	}
	prepared.inputs = prepareInputs(action.Inputs)
	prepared.outputs = prepareOutputs(action.Outputs)
	return prepared, nil
}

func resolveExternalProgram(prof *toolProfile, spec PackageSpec, program string) (string, error) {
	if prof == nil || prof.toolchain == nil || program == "" {
		return program, nil
	}
	for _, tool := range prof.toolchain.Tools.Entries() {
		configured := *tool.Value
		if configured == "" || program != configured {
			continue
		}
		if spec.CompilerIndependent {
			return "", fmt.Errorf("compiler-independent package cannot request the toolchain tool %q", program)
		}
		return toolchain.ResolveToolPath(configured, prof.toolchain.InstallPath)
	}
	return program, nil
}

func externalActionProvenance(target *api.Target) string {
	meta := target.Meta()
	id, _ := meta["external.producer"].(string)
	if id == "" {
		return ""
	}
	version, _ := meta["external.version"].(string)
	if version != "" {
		return id + "@" + version
	}
	return id
}

func (s *Scheduler) runExternalAction(ctx context.Context, resolved *ResolvedTarget, prepared *preparedExternalAction) error {
	if prepared.workDir != "" {
		if err := os.MkdirAll(prepared.workDir, 0755); err != nil {
			return fmt.Errorf("create external action work dir: %w", err)
		}
	}
	if err := ensureOutputParentDirs("external action output parent dir", prepared.outputs, func(out string) string {
		return resolveWorkPath(prepared.workDir, out)
	}); err != nil {
		return err
	}
	env := prepared.env
	provenance := externalActionProvenance(resolved.Node.Target)
	if provenance != "" {
		env["VMAKE_EXTERNAL_PRODUCER"] = provenance
	}
	if prepared.name != "" {
		env["VMAKE_EXTERNAL_ACTION"] = prepared.name
	}
	vlog.Info("  %s %s", filepath.Base(prepared.program), strings.Join(prepared.args, " "))
	if err := iexec.RunWithEnvContext(ctx, prepared.workDir, env, prepared.program, prepared.args...); err != nil {
		if provenance != "" {
			return fmt.Errorf("external action %s (%s): %w", prepared.name, provenance, err)
		}
		return fmt.Errorf("external action %s: %w", prepared.name, err)
	}
	return nil
}
