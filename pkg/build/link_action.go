package build

import (
	"fmt"
	"path/filepath"
	"runtime"

	"github.com/spock2300/vmake/pkg/api"
)

func (s *Scheduler) planLink(resolved *ResolvedTarget, objs []string) (*plannedAction, error) {
	target := resolved.Node.Target
	info := s.pkgInfo(resolved.Node.PkgName)
	prof := s.profileFor(resolved.Node.PkgName)
	workDir := info.RecipeDir
	env := actionEnvironment(prof.commandEnv())
	policy := LinkPolicy{
		TargetOS:      s.targetOS(resolved.Node.PkgName),
		VersionScript: resolved.VersionScript,
		ExcludeLibs:   resolved.ExcludeLibs,
		SymbolBinding: resolved.SymbolBinding,
	}
	buildInputs := append(append(append([]string{}, objs...), resolved.DepArtifacts...), resolved.ObjectInputs...)
	action := &plannedAction{
		Kind:       "link",
		Target:     resolved.Node.FullName,
		WorkDir:    workDir,
		TargetOS:   policy.TargetOS,
		Tools:      prof.toolIdentity(),
		RecordPath: resolveWorkPath(workDir, info.OutputPath(filepath.Join("state", pathKey(target.Name())+".link.json"))),
		Inputs:     append([]string{}, buildInputs...),
		StatInputs: buildInputs,
		Outputs:    []string{resolved.OutputPath},
	}
	var linkCommand commandSpec
	var err error
	if target.Prebuilt() != "" {
		source := info.ResolvePath(target.Prebuilt())
		action.Inputs = append(action.Inputs, source)
		operation := "copy"
		if runtime.GOOS != "windows" {
			if len(api.BindTargetPostLinkSteps(target)) == 0 {
				operation = "symlink"
			}
			if buildProductPath(info, workDir, source) {
				action.StatInputs = append(action.StatInputs, source)
			}
		}
		linkCommand = commandSpec{Program: operation, Args: []string{source, resolved.OutputPath}}
	} else {
		if target.Kind() == api.TargetBinary || target.Kind() == api.TargetShared {
			policy.CXX, err = s.needsCXXLink(resolved.Node, resolved.SourceFiles)
			if err != nil {
				return nil, err
			}
		}
		allObjs := append(append([]string{}, objs...), resolved.DepArtifacts...)
		switch target.Kind() {
		case api.TargetBinary:
			linkCommand, err = prof.linker.binaryCommand(binaryLinkInput{
				objs:         allObjs,
				libs:         resolved.AllLinks,
				ldflags:      resolved.AllLdFlags,
				outputPath:   resolved.OutputPath,
				linkerScript: resolved.LinkerScript,
			}, policy, workDir)
		case api.TargetStatic:
			objects := selectStaticArchiveInputs(objs, resolved.ObjectInputs, resolved.DepArtifacts)
			linkCommand, err = prof.linker.staticCommand(objects, resolved.OutputPath, workDir)
		case api.TargetShared:
			flags := append([]string{}, resolved.AllLdFlags...)
			for _, link := range resolved.AllLinks {
				flags = append(flags, "-l"+link)
			}
			linkCommand, err = prof.linker.sharedCommand(allObjs, flags, resolved.OutputPath, policy, workDir)
		case api.TargetObject:
			inputs, inErr := selectObjectLinkInputs(objs, resolved.ObjectInputs)
			if inErr != nil {
				return nil, inErr
			}
			linkCommand, err = prof.linker.objectCommand(inputs, resolved.AllCFlags, resolved.AllLdFlags, resolved.OutputPath, workDir)
		default:
			return nil, fmt.Errorf("target %s has unknown kind %q", resolved.Node.FullName, target.Kind())
		}
		if err != nil {
			return nil, err
		}
		if target.Kind() == api.TargetBinary || target.Kind() == api.TargetShared {
			libraries := externalLinkInputs(workDir, policy.TargetOS, env["LIBRARY_PATH"], resolved.AllLinks, resolved.AllLdFlags)
			action.Inputs = append(action.Inputs, libraries...)
			if runtime.GOOS == "windows" {
				s.hashes.evict(workDir, libraries)
			}
		}
		linkCommand, err = linkCommandForHost(runtime.GOOS, workDir, resolveWorkPath(workDir, info.RspDir()), linkCommand)
		if err != nil {
			return nil, err
		}
		if importLibrary := resolved.Placement.ImportLib; importLibrary != "" {
			action.Outputs = append(action.Outputs, importLibrary)
		}
	}
	action.Inputs = append(action.Inputs, resolved.VersionScript, resolved.LinkerScript)
	for _, consumed := range api.BindTargetConsumedOutputs(target) {
		resolvedConsumed, inErr := s.expandTargetInput(info.EffectiveBuildDir(), consumed)
		if inErr != nil {
			return nil, inErr
		}
		action.Inputs = append(action.Inputs, resolvedConsumed)
		if s.isAnyBuildProductPath(workDir, resolvedConsumed) {
			action.StatInputs = append(action.StatInputs, resolvedConsumed)
		}
	}
	for _, dep := range api.BindTargetPostLinkDeps(target) {
		action.Inputs = append(action.Inputs, expandBuildDirToken(info.EffectiveBuildDir(), dep))
	}
	action.Outputs = append(action.Outputs, postLinkOutputPaths(target, workDir, resolved.OutputPath)...)
	postCommands, err := s.postLinkCommands(prof, target, workDir, resolved.OutputPath)
	if err != nil {
		return nil, err
	}
	action.Commands = append([]commandSpec{linkCommand}, postCommands...)
	action.SignatureInputs = append([]string{}, action.Inputs...)
	action.Environment, err = digestValue(env)
	if err != nil {
		return nil, err
	}
	return action, nil
}

func linkCommandForHost(hostOS, workDir, rspDir string, command commandSpec) (commandSpec, error) {
	dir := responseFileDir(hostOS, rspDir)
	if dir == "" || len(command.Args) == 0 {
		return command, nil
	}
	file := responseFileFor(dir, command.Args)
	rspArg, err := responseFileArg(hostOS, workDir, file)
	if err != nil {
		return commandSpec{}, err
	}
	return commandSpec{Program: command.Program, Args: []string{rspArg}, response: file}, nil
}

// buildProductPath reports whether path was produced by the package's build.
func buildProductPath(info *PkgInfo, workDir, path string) bool {
	if info == nil || path == "" {
		return false
	}
	clean := filepath.Clean(path)
	for _, dir := range []string{info.EffectiveBuildDir(), info.StagingDir} {
		if dir == "" {
			continue
		}
		if hasPathPrefix(clean, filepath.Clean(resolveWorkPath(workDir, dir))) {
			return true
		}
	}
	return false
}
