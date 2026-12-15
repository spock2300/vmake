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
	actionRan := false
	for _, action := range actions {
		planned, prepared, err := s.planExternalAction(resolved, pkgInfo, prof, spec, action)
		if err != nil {
			return false, err
		}
		upToDate, _, err := s.runPlannedAction(s.ctx, planned, func(ctx context.Context) ([]string, error) {
			release, err := s.acquireExecutionSlot(ctx)
			if err != nil {
				return nil, err
			}
			defer release()
			if s.stats != nil {
				s.stats.RecordCallback()
			}
			return nil, s.runExternalAction(ctx, resolved, prof, spec, prepared)
		})
		if err != nil {
			return false, err
		}
		if !upToDate {
			actionRan = true
		}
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
	signatureEnv := filteredActionEnvironment(prof.toolchainEnv(), envKeys)
	for key, value := range prepared.env {
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		signatureEnv[key] = value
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
	program := expandBuildDirToken(buildDir, action.Command[0])
	resolvedProgram, err := resolveExternalProgram(prof, spec, program)
	if err != nil {
		return nil, err
	}
	prepared.program = resolvedProgram
	prepared.args = make([]string, len(action.Command)-1)
	for i, arg := range action.Command[1:] {
		prepared.args[i] = expandBuildDirToken(buildDir, arg)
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
	for key, value := range action.Env {
		prepared.env[key] = expandBuildDirToken(buildDir, value)
	}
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

func (s *Scheduler) runExternalAction(ctx context.Context, resolved *ResolvedTarget, prof *toolProfile, spec PackageSpec, prepared *preparedExternalAction) error {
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
	env := make(map[string]string)
	if !spec.CompilerIndependent && prof != nil {
		for key, value := range prof.toolchainEnv() {
			env[key] = value
		}
	}
	for key, value := range prepared.env {
		if runtime.GOOS == "windows" && strings.EqualFold(key, "PATH") {
			key = "PATH"
		}
		env[key] = value
	}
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
