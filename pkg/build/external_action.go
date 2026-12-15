package build

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/spock2300/vmake/internal/envsig"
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
	for _, rawOut := range target.Outputs() {
		outPath := pkgInfo.ResolvePath(rawOut)
		parent := filepath.Dir(outPath)
		if parent != "" && parent != "." {
			if err := os.MkdirAll(parent, 0755); err != nil {
				return false, fmt.Errorf("create output parent dir %s: %w", parent, err)
			}
		}
	}
	prof := s.profileFor(resolved.Node.PkgName)
	spec := s.packages[resolved.Node.PkgName]
	var extraInputs, extraOutputs []string
	actionInputs, actionOutputs := map[string]bool{}, map[string]bool{}
	for _, action := range actions {
		for _, input := range action.Inputs {
			actionInputs[input] = true
		}
		for _, output := range action.Outputs {
			actionOutputs[output] = true
		}
	}
	for _, input := range target.Inputs() {
		if !actionInputs[input] {
			extraInputs = append(extraInputs, input)
		}
	}
	for _, output := range target.Outputs() {
		if !actionOutputs[output] {
			extraOutputs = append(extraOutputs, output)
		}
	}
	extraInputs, err := s.expandTargetInputs(resolved.Node.FullName, extraInputs, pkgInfo)
	if err != nil {
		return false, err
	}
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
	if len(target.PostLinkSteps()) != 0 || len(target.PostLinkOutputs()) != 0 {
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
	sourceDir := pkgInfo.SourceDir
	prepared, err := prepareExternalAction(prof, spec, action, buildDir, sourceDir)
	if err != nil {
		return nil, nil, fmt.Errorf("target %s: external action %s: %w", resolved.Node.FullName, action.Name, err)
	}
	envKeys := envsig.Allowed
	signatureEnv := filteredActionEnvironment(prepared.env, envKeys)
	for key := range action.Env {
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		signatureEnv[key] = prepared.env[key]
	}
	environment, err := digestValue(signatureEnv)
	if err != nil {
		return nil, nil, err
	}
	var statInputs []string
	if !spec.CompilerIndependent {
		for _, input := range prepared.inputs {
			if s.isAnyBuildProductPath(pkgInfo.SourceDir, input) {
				statInputs = append(statInputs, input)
			}
		}
	}
	var scriptDigest string
	if pkg := spec.Pkg; pkg != nil {
		scriptDigest = api.BindPackageInfo(pkg).ScriptDigest
	}
	actionInputsDigest, err := canonicalActionInputsDigest(resolved.Node.Target.ActionInputs())
	if err != nil {
		return nil, nil, err
	}
	outputs := append([]string(nil), prepared.outputs...)
	sort.Strings(outputs)
	recordKey := fmt.Sprintf("%s:external:%s", resolved.Node.Target.Name(), pathKey(strings.Join(outputs, "\x00")))
	planned := &plannedAction{
		Kind:               "external-plan",
		Target:             resolved.Node.FullName,
		Subject:            resolved.Node.FullName + ":" + action.Name,
		WorkDir:            prepared.workDir,
		TargetOS:           s.targetOS(resolved.Node.PkgName),
		Tools:              prof.toolIdentity(),
		Environment:        environment,
		ScriptDigest:       scriptDigest,
		ActionInputsDigest: actionInputsDigest,
		Commands:           []commandSpec{{Program: prepared.program, Args: prepared.args}},
		Inputs:             prepared.inputs,
		StatInputs:         unique(statInputs),
		SignatureInputs:    append([]string{}, prepared.inputs...),
		Outputs:            prepared.outputs,
		RecordPath:         resolveWorkPath(sourceDir, pkgInfo.OutputPath(filepath.Join("state", pathKey(recordKey)+".json"))),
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
		for key, value := range prof.toolchainEnv() {
			prepared.env[key] = value
		}
	}
	for key, value := range action.Env {
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		prepared.env[key] = expandBuildDirToken(buildDir, value)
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
	preparePaths := func(values []string) []string {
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
	prepared.inputs = preparePaths(action.Inputs)
	prepared.outputs = preparePaths(action.Outputs)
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
	for _, output := range prepared.outputs {
		parent := filepath.Dir(resolveWorkPath(prepared.workDir, output))
		if parent != "" && parent != "." {
			if err := os.MkdirAll(parent, 0755); err != nil {
				return fmt.Errorf("create external action output parent dir %s: %w", parent, err)
			}
		}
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
