package buildscript

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/traefik/yaegi/interp"

	"github.com/spock2300/vmake/internal/gosrc"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/internal/scriptfs"
	"github.com/spock2300/vmake/internal/yaegibase"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

var ErrNoEntryPoint = errors.New("build script has no Main function")

func yaegiExports() interp.Exports {
	return interp.Exports{
		"github.com/spock2300/vmake/pkg/api/api":             api.YaegiSymbols(),
		"github.com/spock2300/vmake/pkg/toolchain/toolchain": toolchain.YaegiSymbols(),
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
	if src.IsRemote() && !(src.Link != nil && src.Link.Native) {
		if src.Repo == "" {
			return nil, fmt.Errorf("remote buildscript %q has no repository identity", src.Name)
		}
		if trustChecker == nil {
			return nil, fmt.Errorf("remote buildscript %q has no trust checker", src.Name)
		}
		if err := trustChecker(src); err != nil {
			return nil, fmt.Errorf("untrusted repository %q: %w", src.Repo, err)
		}
	}
	return loadBuildScript(&src, trustChecker)
}

func LoadBuildScriptWithTrustMeta(src *Source, trustChecker ScriptTrustChecker) (*api.Package, error) {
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
	return loadBuildScript(src, trustChecker)
}

func loadBuildScript(src *Source, trustChecker ScriptTrustChecker) (_ *api.Package, err error) {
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
	i, err := yaegibase.NewWithOptions(interpOpts, yaegiExports())
	if err != nil {
		return nil, err
	}

	scriptFS := scriptfs.New(src.Dir)
	if src.Dir != "" {
		if err := i.Use(scriptFS.Exports()); err != nil {
			return nil, fmt.Errorf("use script fs %s: %w", src.Dir, err)
		}
	}

	merged, err := gosrc.MergeGoSources(src.Dir)
	if err != nil {
		return nil, fmt.Errorf("merge go files in %s: %w", src.Dir, err)
	}

	if _, err := i.Eval(merged); err != nil {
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
	scriptFS.SetBaseFunc(func() string {
		if dir := pkg.SourceDir(); dir != "" {
			return dir
		}
		return src.Dir
	})
	pkg.SetName(src.Name)
	if dir := src.Dir; dir != "" {
		pkg.SetScriptDir(dir)
	}
	if scriptDigest != "" {
		api.BindScriptDigest(pkg, scriptDigest)
	}
	if len(boundModules) > 0 {
		api.BindScriptModules(pkg, boundModules)
	}

	api.RunScriptSafe(src.Name, func() {
		mainFunc(pkg)
	})

	if fn := api.BindPackageGetPackageFunc(pkg); fn != nil {
		api.RunScriptSafe(src.Name, func() {
			fn(pkg)
		})
	}

	if len(api.BindPackageGetRequireFuncs(pkg)) > 0 {
		ctx := api.NewRequireContextForConfig(src.Name, nil, api.BindOptions(&pkg.ConfigAccessor), api.BindPackageGetRequireFuncs(pkg))
		for _, fn := range api.BindPackageGetRequireFuncs(pkg) {
			api.RunScriptSafe(src.Name, func() {
				fn(ctx)
			})
		}
		pkg.GetRequires().AddInfos(ctx.GetRequires()...)
	}

	return pkg, nil
}
