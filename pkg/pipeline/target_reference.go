package pipeline

import (
	"fmt"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

type targetRefMode uint8

const (
	targetRefDeclaration targetRefMode = iota
	targetRefStrict
)

type targetRefOp uint8

const (
	targetRefOpTarget targetRefOp = iota
	targetRefOpOutput
	targetRefOpMeta
)

type targetCrossEnv struct {
	multiUnit    bool
	unitExists   func(unit string) bool
	unitActive   func(unit, pkg string) bool
	unitCtx      func(unit string) *RuntimeContext
	loadTargets  func(callerPkg string, callerTarget *api.Target, rawRef, outName string, output bool, unit string) (map[string]map[string]*api.Target, error)
	dirs         func(unit, pkg string) (*api.PkgDirs, string)
	onDepUnit    func(callerPkg, unit string)
	absentOutput func(callerPkg string, callerTarget *api.Target, rawRef, outName string, err error)
}

type targetRefInput struct {
	Mode         targetRefMode
	Op           targetRefOp
	Ctx          *RuntimeContext
	CallerUnit   string
	CallerPkg    string
	CallerCtx    *api.BuildContext
	CallerTarget *api.Target
	RawRef       string
	OutputName   string
	MetaKey      string
	KnownTargets map[string]map[string]*api.Target
	PkgDirs      func(pkg string) *api.PkgDirs
	TargetOS     func(pkg string) string
	Cross        *targetCrossEnv
}

type targetReference struct {
	Unit       string
	Package    string
	TargetName string
	Target     *api.Target
	CrossUnit  bool
	Found      bool
	Token      string
	OutputPath string
	MetaValue  any
	MetaFound  bool
}

func formatTargetOutputToken(canonicalPkg, targetName, outputName string) string {
	if outputName != "" {
		return api.BindTargetOutputTokenPrefix() + canonicalPkg + ":" + targetName + "#" + outputName + ")"
	}
	return api.BindTargetOutputTokenPrefix() + canonicalPkg + ":" + targetName + ")"
}

func formatCrossUnitTargetOutputToken(unitName, canonicalPkg, targetName, outputName string) string {
	if outputName != "" {
		return api.BindTargetOutputTokenPrefix() + "@" + unitName + ":" + canonicalPkg + ":" + targetName + "#" + outputName + ")"
	}
	return api.BindTargetOutputTokenPrefix() + "@" + unitName + ":" + canonicalPkg + ":" + targetName + ")"
}

func resolveTargetReference(in targetRefInput) (targetReference, error) {
	if in.Op == targetRefOpTarget && strings.HasPrefix(in.RawRef, "@") {
		return targetReference{}, nil
	}
	if strings.HasPrefix(in.RawRef, "@") {
		return resolveCrossTargetReference(in)
	}
	return resolveIntraTargetReference(in)
}

func resolveCrossTargetReference(in targetRefInput) (targetReference, error) {
	if in.Cross == nil || !in.Cross.multiUnit {
		return targetReference{}, fmt.Errorf("cross-unit reference %q is not valid in a single-unit configuration", in.RawRef)
	}
	parsed, err := api.ParseCrossUnitOutputRef(in.RawRef)
	if err != nil {
		return targetReference{}, err
	}
	if parsed.Unit == in.CallerUnit {
		return targetReference{}, fmt.Errorf("unit %q cannot reference itself via %q; use an intra-unit reference instead", in.CallerUnit, in.RawRef)
	}
	if in.Cross.unitExists == nil || !in.Cross.unitExists(parsed.Unit) {
		return targetReference{}, fmt.Errorf("unknown build unit %q referenced by %s (%q)", parsed.Unit, in.CallerPkg, in.RawRef)
	}
	var upTargets map[string]map[string]*api.Target
	if in.Cross.loadTargets != nil {
		upTargets, err = in.Cross.loadTargets(in.CallerPkg, in.CallerTarget, in.RawRef, in.OutputName, in.Op == targetRefOpOutput, parsed.Unit)
		if err != nil {
			return targetReference{}, err
		}
	}
	if in.Cross.unitActive == nil || !in.Cross.unitActive(parsed.Unit, parsed.Pkg) {
		return targetReference{}, fmt.Errorf("package %q is not active in build unit %q (referenced by unit %q %s via %q)", parsed.Pkg, parsed.Unit, in.CallerUnit, in.CallerPkg, in.RawRef)
	}
	var targetUnitCtx *RuntimeContext
	if in.Cross.unitCtx != nil {
		targetUnitCtx = in.Cross.unitCtx(parsed.Unit)
	}
	if err := checkPackageVisibility(targetUnitCtx, in.CallerPkg, parsed.Pkg); err != nil {
		return targetReference{}, err
	}
	if isHostPackage(in.Ctx, in.CallerPkg) && !isHostPackage(targetUnitCtx, parsed.Pkg) {
		return targetReference{}, fmt.Errorf("host package %q in unit %q cannot depend on non-host target %q in unit %q", in.CallerPkg, in.CallerUnit, parsed.Pkg+":"+parsed.Target, parsed.Unit)
	}
	var upTarget *api.Target
	if upTargets != nil {
		if pkgTargets := upTargets[parsed.Pkg]; pkgTargets != nil {
			upTarget = pkgTargets[parsed.Target]
			if upTarget == nil {
				return targetReference{}, fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
			}
			if upTarget.IsTest() && (in.CallerTarget == nil || !in.CallerTarget.IsTest()) {
				return targetReference{}, fmt.Errorf("non-test target in unit %q (%s) cannot reference test target %q in unit %q", in.CallerUnit, in.CallerPkg, parsed.Pkg+":"+parsed.Target, parsed.Unit)
			}
		}
	}
	requireTarget := in.Mode == targetRefStrict || in.Op == targetRefOpMeta
	if requireTarget && upTarget == nil {
		return targetReference{}, fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
	}
	res := targetReference{
		Unit:       parsed.Unit,
		Package:    parsed.Pkg,
		TargetName: parsed.Target,
		Target:     upTarget,
		CrossUnit:  true,
		Found:      upTarget != nil,
	}
	return applyTargetOperation(in, res)
}

func parseIntraTargetRef(ctx *RuntimeContext, currentPkg, rawRef string, allowPackagePath bool) (pkgName, targetName string, samePkg bool, err error) {
	if rawRef == "" && allowPackagePath {
		return "", "", false, nil
	}
	parsed, err := api.ParseDepRef(rawRef)
	if err != nil {
		return "", "", false, err
	}
	if parsed.Wildcard {
		return "", "", false, fmt.Errorf("wildcard target reference %q is not supported", rawRef)
	}
	if parsed.Qualified {
		if parsed.Pkg == "" {
			return currentPkg, parsed.Target, true, nil
		}
		resolved := canonicalPkgRef(ctx, currentPkg, parsed.Pkg)
		return resolved, parsed.Target, resolved == currentPkg, nil
	}
	if allowPackagePath && (api.IsLocalPackageID(parsed.Pkg) || strings.Contains(parsed.Pkg, "/")) {
		resolved := canonicalPkgRef(ctx, currentPkg, parsed.Pkg)
		return resolved, "", resolved == currentPkg, nil
	}
	if api.IsLocalPackageID(parsed.Pkg) || strings.Contains(parsed.Pkg, "/") {
		return "", "", false, fmt.Errorf("target reference %q must include ':target'", rawRef)
	}
	return currentPkg, parsed.Pkg, true, nil
}

func resolveIntraTargetReference(in targetRefInput) (targetReference, error) {
	pkgName, targetName, samePkg, err := parseIntraTargetRef(in.Ctx, in.CallerPkg, in.RawRef, in.Op == targetRefOpTarget)
	if err != nil {
		return targetReference{}, err
	}
	if pkgName == "" {
		return targetReference{}, nil
	}
	var pd *api.PkgDirs
	if in.PkgDirs != nil {
		pd = in.PkgDirs(pkgName)
	}
	if in.Op == targetRefOpTarget && in.PkgDirs != nil && pd == nil {
		return targetReference{}, nil
	}
	if !samePkg {
		if in.Op != targetRefOpTarget && !hasDirectNodeDep(in.Ctx, in.CallerPkg, pkgName) {
			return targetReference{}, fmt.Errorf("package %q is not a direct dependency of %q (add AddRequires(%q))", pkgName, in.CallerPkg, pkgName)
		}
		if err := checkPackageVisibility(in.Ctx, in.CallerPkg, pkgName); err != nil {
			return targetReference{}, err
		}
	}
	var targets map[string]*api.Target
	if samePkg && in.CallerCtx != nil {
		targets = in.CallerCtx.GetTargets()
	} else if in.KnownTargets != nil {
		targets = in.KnownTargets[pkgName]
	}
	if targetName == "" && len(targets) == 1 {
		for name := range targets {
			targetName = name
		}
	}
	if in.Op == targetRefOpTarget {
		if targetName == "" {
			return targetReference{}, nil
		}
		target := targets[targetName]
		if target == nil {
			return targetReference{}, nil
		}
		return targetReference{Unit: in.CallerUnit, Package: pkgName, TargetName: targetName, Target: target, Found: true}, nil
	}
	if samePkg && targetName == "" {
		return targetReference{}, fmt.Errorf("target %q not declared yet in package %q (declare it before referencing)", targetName, in.CallerPkg)
	}
	var target *api.Target
	if targets != nil {
		target = targets[targetName]
	}
	if !samePkg && in.Mode == targetRefDeclaration && target == nil {
		node := in.Ctx.DepGraph.Packages[pkgName]
		if node == nil || node.Pkg == nil || !IsPackageSourcePresent(in.Ctx, pkgName, node) {
			return applyTargetOperation(in, targetReference{Unit: in.CallerUnit, Package: pkgName, TargetName: targetName})
		}
		if in.KnownTargets == nil {
			return applyTargetOperation(in, targetReference{Unit: in.CallerUnit, Package: pkgName, TargetName: targetName})
		}
		if _, ok := in.KnownTargets[pkgName]; !ok {
			return applyTargetOperation(in, targetReference{Unit: in.CallerUnit, Package: pkgName, TargetName: targetName})
		}
		return targetReference{}, fmt.Errorf("target %q not found in package %q", targetName, pkgName)
	}
	if target == nil {
		if samePkg {
			return targetReference{}, fmt.Errorf("target %q not declared yet in package %q (declare it before referencing)", targetName, in.CallerPkg)
		}
		if in.Mode == targetRefDeclaration && in.KnownTargets == nil {
			return applyTargetOperation(in, targetReference{Unit: in.CallerUnit, Package: pkgName, TargetName: targetName})
		}
		return targetReference{}, fmt.Errorf("target %q not found in package %q", targetName, pkgName)
	}
	res := targetReference{
		Unit:       in.CallerUnit,
		Package:    pkgName,
		TargetName: targetName,
		Target:     target,
		Found:      true,
	}
	return applyTargetOperation(in, res)
}

func applyTargetOperation(in targetRefInput, res targetReference) (targetReference, error) {
	switch in.Op {
	case targetRefOpTarget:
		return res, nil
	case targetRefOpOutput:
		if in.Mode == targetRefDeclaration {
			if res.Target != nil {
				var err error
				switch {
				case res.CrossUnit:
					_, err = build.SelectTargetOutput(res.Target, in.OutputName)
					if err != nil && in.Cross != nil && in.Cross.absentOutput != nil && api.BindIsNamedOutputNotFound(err) {
						in.Cross.absentOutput(in.CallerPkg, in.CallerTarget, in.RawRef, in.OutputName, err)
					}
				case res.Package == in.CallerPkg && in.CallerTarget != nil && in.CallerCtx != nil:
					_, err = bindLocalOutput(in.CallerCtx, in.CallerTarget, res.Target, in.OutputName, in.CallerCtx.SourceDir(), in.CallerCtx.BuildPath(), in.CallerCtx.TargetOS())
				default:
					_, err = build.SelectTargetOutput(res.Target, in.OutputName)
				}
				if err != nil {
					return targetReference{}, err
				}
			}
			if res.CrossUnit {
				res.Token = formatCrossUnitTargetOutputToken(res.Unit, res.Package, res.TargetName, in.OutputName)
				if in.Cross != nil && in.Cross.onDepUnit != nil {
					in.Cross.onDepUnit(in.CallerPkg, res.Unit)
				}
			} else {
				res.Token = formatTargetOutputToken(res.Package, res.TargetName, in.OutputName)
			}
			return res, nil
		}
		if res.Target == nil {
			return targetReference{}, fmt.Errorf("target %q not found in package %q", res.TargetName, res.Package)
		}
		var pd *api.PkgDirs
		var targetOS string
		if res.CrossUnit {
			if in.Cross == nil || in.Cross.dirs == nil {
				return targetReference{}, fmt.Errorf("build directories not available for package %q in unit %q", res.Package, res.Unit)
			}
			pd, targetOS = in.Cross.dirs(res.Unit, res.Package)
			if pd == nil {
				return targetReference{}, fmt.Errorf("build directories not available for package %q in unit %q", res.Package, res.Unit)
			}
		} else {
			if in.PkgDirs == nil {
				return targetReference{}, fmt.Errorf("build directories not available for package %q", res.Package)
			}
			pd = in.PkgDirs(res.Package)
			if pd == nil {
				return targetReference{}, fmt.Errorf("build directories not available for package %q", res.Package)
			}
			if in.TargetOS != nil {
				targetOS = in.TargetOS(res.Package)
			}
		}
		var outPath string
		var err error
		if !res.CrossUnit && res.Package == in.CallerPkg && in.CallerTarget != nil && in.CallerCtx != nil {
			outPath, err = bindLocalOutput(in.CallerCtx, in.CallerTarget, res.Target, in.OutputName, pd.SourceDir, pd.BuildDir, targetOS)
		} else {
			outPath, err = build.ResolveTargetOutputPath(res.Target, in.OutputName, pd.SourceDir, pd.BuildDir, targetOS)
		}
		if err != nil {
			return targetReference{}, err
		}
		if res.CrossUnit && in.Cross != nil && in.Cross.onDepUnit != nil {
			in.Cross.onDepUnit(in.CallerPkg, res.Unit)
		}
		res.OutputPath = outPath
		return res, nil
	case targetRefOpMeta:
		if res.Target == nil {
			return res, nil
		}
		if !res.CrossUnit {
			if err := validateMetaAccess(in.Ctx, in.CallerPkg, res.Package, res.Target); err != nil {
				return targetReference{}, err
			}
		}
		if res.CrossUnit && in.Cross != nil && in.Cross.onDepUnit != nil {
			in.Cross.onDepUnit(in.CallerPkg, res.Unit)
		}
		res.MetaValue, res.MetaFound = res.Target.Meta()[in.MetaKey]
		return res, nil
	default:
		return targetReference{}, fmt.Errorf("unknown target reference operation")
	}
}

func validateMetaAccess(ctx *RuntimeContext, currentPkg, targetPkg string, target *api.Target) error {
	if currentPkg != targetPkg && isHostPackage(ctx, currentPkg) && !isHostPackage(ctx, targetPkg) {
		return fmt.Errorf("host package %q cannot read metadata of non-host target %q", currentPkg, targetPkg+":"+target.Name())
	}
	if target != nil && target.IsTest() {
		return fmt.Errorf("non-test context in %s cannot read metadata of test target %q", currentPkg, targetPkg+":"+target.Name())
	}
	return nil
}

func bindLocalOutput(ctx *api.BuildContext, caller, target *api.Target, name, sourceDir, buildDir, targetOS string) (string, error) {
	resolve := func(t *api.Target) (string, error) {
		return build.ResolveTargetOutputPath(t, name, sourceDir, buildDir, targetOS)
	}
	path, err := resolve(target)
	if err == nil {
		api.BindRecordTargetOutput(ctx, caller, target, name, path, resolve)
	}
	return path, err
}
