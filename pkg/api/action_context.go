package api

import (
	"context"
	"maps"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spock2300/vmake/pkg/toolchain"
)

type ActionFunc func(act *ActionContext) error

type BindActionInput struct {
	BuildCtx            *BuildContext
	Package             *Package
	Name                string
	RecipeDir           string
	SourceDir           string
	BuildDir            string
	Toolchain           *toolchain.Toolchain
	Platform            Platform
	GlobalFlags         [4][]string
	HostPackage         bool
	CompilerIndependent bool
	VisibilityHidden    bool
	Context             context.Context
}

type ActionContext struct {
	configReader
	execRuntimeBase
	kconfigs map[string]*KConfigResult
}

func BindNewActionContext(bctx *BuildContext, sourceDir, buildDir string) *ActionContext {
	return BindNewActionContextForTarget(BindActionInput{
		BuildCtx:  bctx,
		SourceDir: sourceDir,
		BuildDir:  buildDir,
	})
}

func BindNewActionContextForTarget(in BindActionInput) *ActionContext {
	bctx := in.BuildCtx
	pkgName := in.Name
	var cfgVals map[string]any
	var opts map[string]*Option
	var lookup func(string, string) (any, *Option, error)
	if bctx != nil {
		if bctx.PackageName() != "" {
			pkgName = bctx.PackageName()
		}
		cfgVals = maps.Clone(bctx.cfgVals)
		opts = BindCloneOptions(bctx.options)
		lookup = bctx.lookup
	} else if pkgName == "" && in.Package != nil {
		pkgName = in.Package.fullName()
	}
	act := &ActionContext{
		configReader:    newLockedConfigReader(pkgName, cfgVals, opts),
		execRuntimeBase: execRuntimeBase{dirRuntimeBase{newRuntimeBase(pkgName, cfgVals)}},
		kconfigs:        make(map[string]*KConfigResult),
	}
	act.lookup = lookup
	if bctx != nil {
		act.pkg = bctx.pkg
		act.env = bctx.env
		act.env.declaringBuild = false
		act.env.cfgVals = act.cfgVals
		maps.Copy(act.kconfigs, bctx.kconfigs)
	} else {
		act.pkg = in.Package
		act.env.pkgName = pkgName
		act.env.pkg = in.Package
		act.env.dirs = PkgDirs{
			RecipeDir: in.RecipeDir,
			BuildDir:  in.BuildDir,
		}
		act.env.explicitSourceDir = in.SourceDir
		act.env.tc = in.Toolchain
		act.env.platform = in.Platform
		act.env.globalCFlags = in.GlobalFlags[0]
		act.env.globalCxxFlags = in.GlobalFlags[1]
		act.env.globalLdFlags = in.GlobalFlags[2]
		act.env.globalLinks = in.GlobalFlags[3]
		act.env.hostPackage = in.HostPackage
		act.env.compilerIndependent = in.CompilerIndependent
		act.env.defaultVisibilityHidden = in.VisibilityHidden
		if in.Package != nil && in.Package.scriptReadOnly {
			act.env.readOnlyScripts = true
		}
	}
	if in.Package != nil && act.pkg == nil {
		act.pkg = in.Package
	}
	if in.RecipeDir != "" && act.env.dirs.RecipeDir == "" {
		act.env.dirs.RecipeDir = in.RecipeDir
	}
	if in.SourceDir != "" {
		act.env.explicitSourceDir = in.SourceDir
	}
	if in.BuildDir != "" {
		act.env.dirs.BuildDir = in.BuildDir
	}
	if in.Context != nil {
		act.env.buildContext = in.Context
	}
	return act
}

func (act *ActionContext) KConfigResult(name string) (*KConfigResult, bool) {
	result, ok := act.kconfigs[name]
	return result, ok
}

func (act *ActionContext) ProjectRoot() string {
	return act.env.projectRoot
}

func (act *ActionContext) OptionSource(name string) string {
	if act.env.optionSource == nil {
		return ""
	}
	return act.env.optionSource(strings.TrimSpace(name))
}

func (act *ActionContext) resolveTool(op, label string, pick func(toolchain.Tools) string) string {
	tc := act.env.validateHostCToolchain(op)
	configured := strings.TrimSpace(pick(tc.Tools))
	if configured == "" {
		fatalScript(act.PackageName(), op, "tool %s is not configured for toolchain %q", label, tc.Name)
	}
	resolved, err := toolchain.ResolveToolPath(configured, tc.InstallPath)
	if err != nil {
		fatalScript(act.PackageName(), op, "resolve %s %q: %v", label, configured, err)
	}
	return filepath.Clean(resolved)
}

func (act *ActionContext) CC() string {
	return act.resolveTool("CC", "CC", func(t toolchain.Tools) string { return t.CC })
}

func (act *ActionContext) CXX() string {
	return act.resolveTool("CXX", "CXX", func(t toolchain.Tools) string { return t.CXX })
}

func (act *ActionContext) AR() string {
	return act.resolveTool("AR", "AR", func(t toolchain.Tools) string { return t.AR })
}

func (act *ActionContext) ObjCopy() string {
	return act.resolveTool("ObjCopy", "OBJCOPY", func(t toolchain.Tools) string { return t.OBJCOPY })
}

func (act *ActionContext) ObjDump() string {
	return act.resolveTool("ObjDump", "OBJDUMP", func(t toolchain.Tools) string { return t.OBJDUMP })
}

func (act *ActionContext) NM() string {
	return act.resolveTool("NM", "NM", func(t toolchain.Tools) string { return t.NM })
}

func (act *ActionContext) Size() string {
	return act.resolveTool("Size", "SIZE", func(t toolchain.Tools) string { return t.SIZE })
}

func (act *ActionContext) ToolPrefix() string {
	tc := act.env.toolchainFor("ToolPrefix")
	if tc.Prefix != "" && tc.InstallPath != "" && !filepath.IsAbs(tc.Prefix) {
		return filepath.ToSlash(filepath.Join(tc.InstallPath, "bin", tc.Prefix))
	}
	return tc.Prefix
}

func (act *ActionContext) DefaultCFlags() []string {
	return append([]string(nil), DefaultBuildFlags(act.env.toolchainFor("DefaultCFlags").Name, act.env.targetOS()).CFlags...)
}

func (act *ActionContext) DefaultCxxFlags() []string {
	return append([]string(nil), DefaultBuildFlags(act.env.toolchainFor("DefaultCxxFlags").Name, act.env.targetOS()).CxxFlags...)
}

func (act *ActionContext) DefaultLdFlags() []string {
	return append([]string(nil), DefaultBuildFlags(act.env.toolchainFor("DefaultLdFlags").Name, act.env.targetOS()).LdFlags...)
}

func (act *ActionContext) GlobalCFlags() []string {
	return append([]string(nil), act.env.globalCFlags...)
}

func (act *ActionContext) GlobalCxxFlags() []string {
	return append([]string(nil), act.env.globalCxxFlags...)
}

func (act *ActionContext) GlobalLdFlags() []string {
	return append([]string(nil), act.env.globalLdFlags...)
}

func (act *ActionContext) GlobalLinks() []string {
	return append([]string(nil), act.env.globalLinks...)
}

func (act *ActionContext) MergedCFlags(extra ...string) string {
	return act.env.mergedCFlags(runtime.GOOS, extra...)
}

func (act *ActionContext) MergedCxxFlags(extra ...string) string {
	return act.env.mergedCxxFlags(runtime.GOOS, extra...)
}

func (act *ActionContext) MergedLdFlags(extra ...string) string {
	return act.env.mergedLdFlags(runtime.GOOS, extra...)
}

func (act *ActionContext) Env() map[string]string {
	return act.env.env()
}

func (act *ActionContext) EnsureConfig(srcDir string) bool {
	return act.env.ensureConfig(srcDir)
}

func (act *ActionContext) CMakeBuildDir() string {
	return act.env.cmakeBuildDirPath()
}

func (act *ActionContext) StagingDir() string {
	return act.env.stagingDirPath()
}

func (act *ActionContext) StagingPath(elem ...string) string {
	return act.env.stagingPath(elem...)
}

func (act *ActionContext) CMakeGlobalFlagsArgs() []string {
	return act.env.cmakeGlobalFlagsArgs(runtime.GOOS)
}

func (act *ActionContext) CMakeConfigure(extraArgs ...string) {
	act.env.cmakeConfigure(act.pkg, extraArgs...)
}

func (act *ActionContext) CMakeBuild(extraArgs ...string) {
	act.env.runCMakeStage(act.pkg, false, extraArgs...)
}

func (act *ActionContext) CMakeInstall(extraArgs ...string) {
	act.env.runCMakeStage(act.pkg, true, extraArgs...)
}
