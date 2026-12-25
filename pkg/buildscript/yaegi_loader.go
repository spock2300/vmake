package buildscript

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"

	"github.com/traefik/yaegi/interp"

	"github.com/spock2300/vmake/internal/gosrc"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/internal/scriptfs"
	"github.com/spock2300/vmake/internal/yaegibase"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

var ErrNoEntryPoint = errors.New("build script has no Main function")

func yaegiExports(readOnly bool, checkToolAccess func(string)) interp.Exports {
	var apiSyms, tools map[string]reflect.Value
	if readOnly {
		apiSyms = api.BindReadOnlyYaegiSymbols()
		tools = toolchain.BindReadOnlyYaegiSymbols()
	} else {
		apiSyms = api.YaegiSymbols()
		tools = toolchain.YaegiSymbols()
	}
	for _, name := range []string{"GetManager", "GetBuiltinHost", "Install", "ResolveToolPath", "ValidateToolchain"} {
		if readOnly && (name == "GetManager" || name == "Install") {
			continue
		}
		fn := tools[name]
		toolName := "toolchain." + name
		tools[name] = reflect.MakeFunc(fn.Type(), func(args []reflect.Value) []reflect.Value {
			checkToolAccess(toolName)
			return fn.Call(args)
		})
	}
	return interp.Exports{
		"github.com/spock2300/vmake/pkg/api/api":             apiSyms,
		"github.com/spock2300/vmake/pkg/toolchain/toolchain": tools,
	}
}

// ScriptTrustChecker decides whether scripts from a remote repository may be
// executed. Trust is bound to the repository identity, not to a resolved
// commit.
type ScriptTrustChecker func(src Source) error

// LoadBuildScript loads a buildscript without a trust checker. Remote sources
// are rejected by LoadBuildScriptWithTrust; use that entry point for remote
// packages.
func LoadBuildScript(src Source) (*api.Package, error) {
	return LoadBuildScriptWithTrust(src, nil)
}

// LoadBuildScriptWithTrust gates remote scripts on a trust decision before
// interpretation. Remote scripts without a repository identity or a trust
// checker are refused rather than executed by default.
func LoadBuildScriptWithTrust(src Source, trustChecker ScriptTrustChecker) (*api.Package, error) {
	return LoadBuildScriptWithTrustMeta(&src, trustChecker)
}

func LoadBuildScriptWithTrustMeta(src *Source, trustChecker ScriptTrustChecker) (*api.Package, error) {
	return loadWithTrust(src, trustChecker, false, nil)
}

// InspectBuildScript preserves source identity and trust checks while restricting
// the interpreter bindings used during configuration.
func InspectBuildScript(src *Source, trustChecker ScriptTrustChecker) (*api.Package, error) {
	return loadWithTrust(src, trustChecker, true, io.Discard)
}

// InspectBuildScriptWithOutput preserves source identity and trust checks while
// restricting interpreter bindings; script stdout is written to stdout.
func InspectBuildScriptWithOutput(src *Source, trustChecker ScriptTrustChecker, stdout io.Writer) (*api.Package, error) {
	if stdout == nil {
		stdout = io.Discard
	}
	return loadWithTrust(src, trustChecker, true, stdout)
}

func loadWithTrust(src *Source, trustChecker ScriptTrustChecker, readOnly bool, stdout io.Writer) (*api.Package, error) {
	if src == nil {
		return nil, fmt.Errorf("buildscript source is nil")
	}
	if src.IsRemote() && !(src.Link != nil && src.Link.Native) {
		if src.Repo == "" {
			return nil, fmt.Errorf("remote buildscript %q has no repository identity", src.Name)
		}
		if trustChecker == nil {
			return nil, fmt.Errorf("remote buildscript %q has no trust checker", src.Name)
		}
		if err := trustChecker(*src); err != nil {
			return nil, fmt.Errorf("untrusted repository %q: %w", src.Repo, err)
		}
	}
	return loadBuildScript(src, trustChecker, readOnly, stdout)
}

var removedRequireSymbol = regexp.MustCompile(`undefined selector:? (?:OnRequire|(?:github\.com/spock2300/vmake/pkg/api\.)?(?:RequireContext|RequireFunc|NewRequireContextForConfig))\b`)

func loadBuildScript(src *Source, trustChecker ScriptTrustChecker, readOnly bool, stdout io.Writer) (_ *api.Package, err error) {
	defer scriptcall.Recover(&err)
	allowedPkgs, importedContainers, boundModules, err := checkScriptImports(*src, trustChecker)
	if err != nil {
		return nil, err
	}
	src.Script.ImportedScriptContainers = importedContainers
	scriptDigest, err := computeScriptDigest(*src, allowedPkgs)
	if err != nil {
		return nil, err
	}
	interpOpts := interp.Options{Stderr: io.Discard}
	if readOnly {
		interpOpts.Stdout = stdout
	}
	if len(allowedPkgs) > 0 {
		projectDir := src.Script.ProjectDir
		if projectDir == "" {
			projectDir = src.Script.ModuleRoot
		}
		if projectDir == "" {
			projectDir = src.Dir
		}
		goPath := filepath.Join(projectDir, ".vmake", "script-gopath")
		interpOpts.GoPath = goPath
		interpOpts.SourcecodeFilesystem = newWhitelistModuleFS(goPath, allowedPkgs)
	}
	checkToolAccess, bindToolAccess := api.BindScriptToolAccess(src.Name)
	scriptFS := scriptfs.New(src.Dir)
	newInterpreter := yaegibase.NewWithOptions
	if readOnly {
		newInterpreter = yaegibase.NewReadOnly
	}
	i, err := newInterpreter(interpOpts, yaegiExports(readOnly, checkToolAccess), scriptFS.Exports())
	if err != nil {
		return nil, err
	}

	merged, err := gosrc.MergeGoSources(src.Dir)
	if err != nil {
		return nil, fmt.Errorf("merge go files in %s: %w", src.Dir, err)
	}

	if err := yaegibase.EvalSource(i, merged); err != nil {
		if removedRequireSymbol.MatchString(err.Error()) {
			return nil, fmt.Errorf("yaegi eval %s: OnRequire was removed; declare dependencies in Main with AddRequires, AddRequiresIf or AddRequiresBy: %w", src.Name, err)
		}
		return nil, fmt.Errorf("yaegi eval %s: %w", src.Name, err)
	}

	v, err := i.Eval("Main")
	if err != nil {
		return nil, fmt.Errorf("%w: yaegi lookup Main in %s: %w", ErrNoEntryPoint, src.Name, err)
	}
	mainFunc, ok := v.Interface().(func(*api.Package))
	if !ok {
		return nil, fmt.Errorf("yaegi: Main in %s has wrong signature: %T", src.Name, v.Interface())
	}

	pkg := api.NewPackage()
	if readOnly {
		api.BindScriptDirScope(pkg, scriptFS.WithDir)
		api.BindScriptReadOnly(pkg, true)
	}
	scriptFS.SetBaseFunc(func() string {
		if dir, err := os.Getwd(); err == nil {
			return dir
		}
		return src.Dir
	})
	if err := api.BindInitScriptPackage(pkg, src.Name, src.Dir, scriptDigest, boundModules, mainFunc); err != nil {
		return nil, err
	}

	pkg.OnConfig(bindToolAccess)
	return pkg, nil
}
