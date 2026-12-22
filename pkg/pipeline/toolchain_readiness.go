package pipeline

import (
	"cmp"
	"fmt"
	"runtime"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type ToolchainReadiness struct {
	SchemaVersion int                   `json:"schemaVersion"`
	Mode          string                `json:"mode"`
	Config        string                `json:"config"`
	PreSelection  ReadinessPreSelection `json:"preSelection"`
	Units         []ReadinessUnit       `json:"units"`
}

type ReadinessPreSelection struct {
	Status string           `json:"status"`
	Reason string           `json:"reason,omitempty"`
	Checks []ReadinessCheck `json:"checks"`
}

type ReadinessCheck struct {
	Unit      string             `json:"unit"`
	Selected  bool               `json:"selected"`
	Toolchain ReadinessToolchain `json:"toolchain"`
	Demand    ReadinessDemand    `json:"demand"`
	Status    string             `json:"status"`
	Reason    string             `json:"reason,omitempty"`
	Tools     []ReadinessTool    `json:"tools"`
}

type ReadinessUnit struct {
	Name      string             `json:"name"`
	Toolchain ReadinessToolchain `json:"toolchain"`
	Demand    ReadinessDemand    `json:"demand"`
	Status    string             `json:"status"`
	Reason    string             `json:"reason,omitempty"`
	Packages  []ReadinessPackage `json:"packages"`
}

type ReadinessPackage struct {
	Name               string                `json:"name"`
	Needed             bool                  `json:"needed"`
	Toolchain          ReadinessToolchain    `json:"toolchain"`
	Demand             ReadinessDemand       `json:"demand"`
	Status             string                `json:"status"`
	Reason             string                `json:"reason,omitempty"`
	Tools              []ReadinessTool       `json:"tools"`
	IfCompilerRequired *ReadinessConditional `json:"ifCompilerRequired,omitempty"`
}

type ReadinessConditional struct {
	Demand ReadinessDemand `json:"demand"`
	Status string          `json:"status"`
	Reason string          `json:"reason,omitempty"`
	Tools  []ReadinessTool `json:"tools"`
}

type ReadinessToolchain struct {
	Name         string                 `json:"name"`
	Source       ReadinessSource        `json:"source"`
	TargetOS     string                 `json:"targetOs"`
	TargetTriple string                 `json:"targetTriple"`
	Installation *ReadinessInstallation `json:"installation,omitempty"`
}

type ReadinessInstallation struct {
	State  string `json:"state"`
	Method string `json:"method,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type ReadinessSource struct {
	Kind string `json:"kind"`
	Repo string `json:"repo,omitempty"`
	Path string `json:"path,omitempty"`
}

type ReadinessDemand struct {
	Kind          string   `json:"kind"`
	RequiredTools []string `json:"requiredTools,omitempty"`
	Reason        string   `json:"reason,omitempty"`
}

type ReadinessTool struct {
	Name        string `json:"name"`
	Program     string `json:"program"`
	State       string `json:"state"`
	Source      string `json:"source"`
	ProgramPath string `json:"programPath"`
	Reason      string `json:"reason"`
}

func (p *ProjectInspection) ToolchainReadiness() *ToolchainReadiness {
	if p == nil {
		return nil
	}
	out := &ToolchainReadiness{
		SchemaVersion: 1,
		Mode:          "static",
		Config:        p.ConfigFile,
		PreSelection:  ReadinessPreSelection{Status: "available", Checks: make([]ReadinessCheck, 0)},
		Units:         make([]ReadinessUnit, 0, len(p.Units)),
	}
	checks := p.readinessPreSelectionChecks()
	checkByUnit := make(map[string]ReadinessCheck, len(checks))
	for _, check := range checks {
		out.PreSelection.Checks = append(out.PreSelection.Checks, check)
		mergePreSelection(&out.PreSelection, check)
		checkByUnit[check.Unit] = check
	}
	for _, u := range p.Units {
		if u == nil || u.Inspection == nil {
			continue
		}
		unit := u.Inspection.readinessUnit(u.Name)
		if check, ok := checkByUnit[u.Name]; ok && check.Selected {
			unit.Status, unit.Reason = mergeReadinessStatus(unit.Status, unit.Reason, check.Status, check.Reason)
		}
		out.Units = append(out.Units, unit)
	}
	return out
}

func (p *ProjectInspection) readinessPreSelectionChecks() []ReadinessCheck {
	if p.MultiUnit && p.plan != nil {
		resolved := p.plan.Resolved
		if resolved == nil {
			resolved = p.Resolved
		}
		order := []string(nil)
		if resolved != nil {
			order = resolved.UnitOrder
		}
		checks := make([]ReadinessCheck, 0, len(order))
		for _, name := range order {
			state := p.plan.Units[name]
			if state == nil || state.Prelude == nil {
				continue
			}
			selected := p.UnitMap[name] != nil
			if selected {
				if ui := p.UnitMap[name]; ui != nil && ui.Inspection != nil {
					checks = append(checks, ui.Inspection.readinessDefaultCheck(name, true))
					continue
				}
			}
			checks = append(checks, readinessPreludeDefaultCheck(name, selected, state))
		}
		return checks
	}
	checks := make([]ReadinessCheck, 0, len(p.Units))
	for _, u := range p.Units {
		if u == nil || u.Inspection == nil {
			continue
		}
		checks = append(checks, u.Inspection.readinessDefaultCheck(u.Name, true))
	}
	return checks
}

func readinessPreludeDefaultCheck(name string, selected bool, state *BuildUnitState) ReadinessCheck {
	cfg := state.Prelude.cfg
	binding := unitToolchainBindingFromConfig(cfg)
	mgr := toolchain.GetManager()
	tc := cfg.Tc
	var tcErr error
	if tc == nil {
		tc, tcErr = mgr.GetToolchain(binding.Name)
	}
	osName, triple := "", ""
	if cfg != nil {
		osName, triple = cfg.Platform.OS, cfg.Platform.Triple
	}
	if osName == "" || osName == "host" {
		osName = runtime.GOOS
	}
	baseDemand := binding.Demand
	unknownReason := ""
	if binding.Demand == build.HostCompilerOptional {
		// Unselected units are never target-declared, so a host package's
		// target-kind dependent demand cannot be determined statically.
		needed := state.Prelude.needed
		for pkg := range needed {
			if state.Ctx != nil && packageToolDemand(state.Ctx, pkg) == build.HostCompilerOptional {
				unknownReason = readinessHostTargetsUnavailableReason(true)
				break
			}
		}
	}
	return readinessDefaultBindingCheck(name, selected, binding, baseDemand, unknownReason, tc, tcErr, osName, triple)
}

func (in *Inspection) readinessDefaultCheck(name string, selected bool) ReadinessCheck {
	mgr := toolchain.GetManager()
	tcName := cmp.Or(in.TcName, "host")
	tc := in.Tc
	var tcErr error
	if tc == nil {
		tc, tcErr = mgr.GetToolchain(tcName)
		if tc != nil && tc.Name != "" {
			tcName = tc.Name
		}
	}
	binding := unitToolchainBinding{Name: tcName, Demand: in.defaultToolDemand, GraphLimit: in.defaultToolLimit}
	osName, triple := in.readinessProjectPlatform()
	baseDemand := binding.Demand
	unknownReason := ""
	if binding.Demand == build.HostCompilerOptional {
		baseDemand, unknownReason = in.readinessTargetGraphDemand(binding)
	}
	return readinessDefaultBindingCheck(name, selected, binding, baseDemand, unknownReason, tc, tcErr, osName, triple)
}

func readinessDefaultBindingCheck(name string, selected bool, binding unitToolchainBinding, baseDemand build.ToolDemand, unknownReason string, tc *toolchain.Toolchain, tcErr error, targetOS, targetTriple string) ReadinessCheck {
	mgr := toolchain.GetManager()
	tcName := cmp.Or(binding.Name, "host")
	check := ReadinessCheck{
		Unit:      name,
		Selected:  selected,
		Toolchain: readinessToolchain(mgr, tcName, targetOS, targetTriple),
		Status:    "available",
		Tools:     make([]ReadinessTool, 0),
	}
	if unknownReason != "" {
		check.Demand = ReadinessDemand{Kind: "indeterminate", Reason: unknownReason}
		check.Status = "indeterminate"
		check.Reason = unknownReason
		return check
	}
	gate := bindingGate(buildTools, binding.Demand)
	if binding.Demand == build.HostCompilerOptional {
		if baseDemand == build.CompilerTools {
			gate = gateResolveTools
		} else {
			gate = gateLoadable
		}
	}
	check.Demand, check.Tools, check.Status, check.Reason = readinessDefaultGate(tcName, tc, tcErr, gate)
	return check
}

func readinessDefaultGate(tcName string, tc *toolchain.Toolchain, tcErr error, gate toolchainGate) (ReadinessDemand, []ReadinessTool, string, string) {
	tools := make([]ReadinessTool, 0)
	switch gate {
	case gateLoadable:
		status, reason := readinessLoadable(tcName, tc, tcErr)
		demand := ReadinessDemand{Kind: "definition"}
		if tc == nil && status == "indeterminate" {
			demand = ReadinessDemand{Kind: "indeterminate", Reason: reason}
		}
		return demand, tools, status, reason
	case gateDefinition:
		status, reason := readinessDefinition(tcName, tc, tcErr)
		demand := ReadinessDemand{Kind: "definition"}
		if tc == nil && status == "indeterminate" {
			demand = ReadinessDemand{Kind: "indeterminate", Reason: reason}
		}
		return demand, tools, status, reason
	case gateResolveTools:
		if tc == nil {
			status, reason := readinessDefinition(tcName, tc, tcErr)
			demand := ReadinessDemand{Kind: "definition"}
			if status == "indeterminate" {
				demand = ReadinessDemand{Kind: "indeterminate", Reason: reason}
			}
			return demand, tools, status, reason
		}
		checked, requiredTools, status, reason := readinessResolveToolsCheck(tcName, tc)
		return ReadinessDemand{Kind: "executables", RequiredTools: requiredTools}, checked, status, reason
	default: // gateValidateToolchain
		if tc == nil {
			status, reason := readinessDefinition(tcName, tc, tcErr)
			demand := ReadinessDemand{Kind: "definition"}
			if status == "indeterminate" {
				demand = ReadinessDemand{Kind: "indeterminate", Reason: reason}
			}
			return demand, tools, status, reason
		}
		checked, requiredTools, status, reason := readinessValidateToolchainCheck(tcName, tc)
		return ReadinessDemand{Kind: "executables", RequiredTools: requiredTools}, checked, status, reason
	}
}

func readinessPriority(status string) int {
	switch status {
	case "missing":
		return 2
	case "indeterminate":
		return 1
	default:
		return 0
	}
}

func mergePreSelection(ps *ReadinessPreSelection, check ReadinessCheck) {
	priority := readinessPriority(check.Status)
	current := readinessPriority(ps.Status)
	if priority > current {
		ps.Status = check.Status
		ps.Reason = readinessUnitAttribution(check)
	} else if priority == current && priority > 0 && ps.Reason == "" {
		ps.Reason = readinessUnitAttribution(check)
	}
}

func readinessUnitAttribution(check ReadinessCheck) string {
	reason := check.Reason
	if reason == "" {
		reason = "readiness check failed"
	}
	return fmt.Sprintf("unit %q: %s", check.Unit, reason)
}

func mergeReadinessStatus(status, reason, nextStatus, nextReason string) (string, string) {
	if readinessPriority(nextStatus) > readinessPriority(status) {
		return nextStatus, nextReason
	}
	return status, reason
}

func (in *Inspection) readinessUnit(name string) ReadinessUnit {
	mgr := toolchain.GetManager()
	unitTCName := cmp.Or(in.TcName, "host")
	unitTC := in.Tc
	if unitTC == nil {
		unitTC, _ = mgr.GetToolchain(unitTCName)
		if unitTC != nil && unitTC.Name != "" {
			unitTCName = unitTC.Name
		}
	}
	unitOS, unitTriple := in.readinessProjectPlatform()
	unit := ReadinessUnit{
		Name:      name,
		Toolchain: readinessToolchain(mgr, unitTCName, unitOS, unitTriple),
		Packages:  make([]ReadinessPackage, 0, len(in.Packages())),
	}
	for _, pkgName := range in.Packages() {
		unit.Packages = append(unit.Packages, in.readinessPackage(pkgName, unitOS, unitTriple))
	}
	var demandReason string
	hasExecutables := false
	for _, pkg := range unit.Packages {
		if !pkg.Needed {
			continue
		}
		switch pkg.Demand.Kind {
		case "executables":
			hasExecutables = true
		case "indeterminate":
			if demandReason == "" {
				demandReason = cmp.Or(pkg.Demand.Reason, pkg.Reason, "static readiness cannot determine tool demand")
			}
		}
	}
	switch {
	case hasExecutables:
		unit.Demand = ReadinessDemand{Kind: "executables", RequiredTools: readinessRequiredTools(unitTC)}
	case demandReason != "":
		unit.Demand = ReadinessDemand{Kind: "indeterminate", Reason: demandReason}
	default:
		unit.Demand = ReadinessDemand{Kind: "definition"}
	}
	for _, pkg := range unit.Packages {
		if pkg.Needed && pkg.Status == "missing" {
			unit.Status = "missing"
			unit.Reason = cmp.Or(pkg.Reason, "required toolchain definition or executable is missing")
			break
		}
	}
	if unit.Status == "" {
		if unit.Demand.Kind == "indeterminate" {
			unit.Status = "indeterminate"
			unit.Reason = cmp.Or(unit.Demand.Reason, "static readiness cannot determine tool demand")
		} else {
			for _, pkg := range unit.Packages {
				if pkg.Needed && pkg.Status == "indeterminate" {
					unit.Status = "indeterminate"
					unit.Reason = cmp.Or(pkg.Reason, "static readiness cannot determine tool availability")
					break
				}
			}
		}
	}
	if unit.Status == "" {
		unit.Status = "available"
	}
	return unit
}

func (in *Inspection) readinessPackageBaseDemand(name string) build.ToolDemand {
	if in.ctx != nil {
		return packageToolDemand(in.ctx, name)
	}
	if facts, ok := in.packageFacts[name]; ok {
		return build.PackageToolDemand(facts.Host, false)
	}
	return build.CompilerTools
}

func readinessHostTargetsUnavailableReason(declarationUnavailable bool) string {
	if declarationUnavailable {
		return "host package compiler demand depends on target declaration, which is unavailable for static readiness"
	}
	return "host package compiler demand depends on target kinds unavailable under --no-targets"
}

func (in *Inspection) readinessHostTargets(name string) ([]TargetFacts, string) {
	if !in.targetsDeclared {
		return nil, readinessHostTargetsUnavailableReason(false)
	}
	targets, declared := in.packageTargets[name]
	if !declared {
		return nil, readinessHostTargetsUnavailableReason(true)
	}
	return targets, ""
}

func readinessTargetsNeedCompiler(targets []TargetFacts) bool {
	for _, fact := range targets {
		if fact.Target != nil && fact.Target.Kind() != api.TargetVoid {
			return true
		}
	}
	return false
}

// readinessTargetGraphDemand aggregates declared target nodes with the shared
// build demand calculation. It returns an empty unknownReason when the demand
// is statically known; host package target declarations that are unavailable
// under --no-targets or failed declare the unit binding indeterminate.
func (in *Inspection) readinessTargetGraphDemand(binding unitToolchainBinding) (build.ToolDemand, string) {
	var nodes []build.TargetDemandNode
	for _, name := range in.Packages() {
		if !in.needed[name] {
			continue
		}
		base := in.readinessPackageBaseDemand(name)
		if base == build.HostCompilerOptional {
			targets, reason := in.readinessHostTargets(name)
			if reason != "" {
				return binding.GraphLimit, reason
			}
			for _, fact := range targets {
				if fact.Target != nil {
					nodes = append(nodes, build.TargetDemandNode{Package: name, Host: true, Target: fact.Target})
				}
			}
			continue
		}
		for _, fact := range in.packageTargets[name] {
			if fact.Target != nil {
				nodes = append(nodes, build.TargetDemandNode{
					Package:             name,
					CompilerIndependent: base == build.NoCompilerTools,
					Target:              fact.Target,
				})
			}
		}
	}
	_, baseDemand := build.TargetGraphToolDemands(nodes, binding.GraphLimit)
	return baseDemand, ""
}

func (in *Inspection) readinessPackage(name, unitOS, unitTriple string) ReadinessPackage {
	mgr := toolchain.GetManager()
	needed := in.needed[name]
	tcName := in.readinessPackageToolchainName(name)
	tc, tcErr := mgr.GetToolchain(tcName)
	targetOS, targetTriple := in.readinessPackagePlatform(name, unitOS, unitTriple)
	pkg := ReadinessPackage{
		Name:      name,
		Needed:    needed,
		Toolchain: readinessToolchain(mgr, tcName, targetOS, targetTriple),
		Tools:     make([]ReadinessTool, 0),
	}
	if !needed {
		pkg.Demand = ReadinessDemand{Kind: "definition"}
		pkg.Status, pkg.Reason = readinessDefinition(tcName, tc, tcErr)
		return pkg
	}
	baseDemand := in.readinessPackageBaseDemand(name)
	switch baseDemand {
	case build.NoCompilerTools:
		pkg.Demand = ReadinessDemand{Kind: "definition"}
		pkg.Status, pkg.Reason = readinessDefinition(tcName, tc, tcErr)
		return pkg
	case build.HostCompilerOptional:
		targets, reason := in.readinessHostTargets(name)
		if reason != "" {
			pkg.Demand = ReadinessDemand{Kind: "indeterminate", Reason: reason}
			pkg.Status = "indeterminate"
			pkg.Reason = reason
			pkg.IfCompilerRequired = readinessConditionalCompilerCheck(tcName, tc, tcErr)
			return pkg
		}
		if !readinessTargetsNeedCompiler(targets) {
			// Host packages with only void targets keep HostCompilerOptional:
			// build binds the toolchain without resolving tools or validating
			// required definition fields.
			pkg.Demand = ReadinessDemand{Kind: "definition"}
			pkg.Status, pkg.Reason = readinessLoadable(tcName, tc, tcErr)
			return pkg
		}
	}
	if tc == nil {
		status, reason := readinessDefinition(tcName, tc, tcErr)
		if status == "indeterminate" {
			pkg.Demand = ReadinessDemand{Kind: "indeterminate", Reason: reason}
		} else {
			pkg.Demand = ReadinessDemand{Kind: "definition"}
		}
		pkg.Status, pkg.Reason = status, reason
		return pkg
	}
	tools, requiredTools, status, reason := readinessValidateToolchainCheck(tcName, tc)
	pkg.Demand = ReadinessDemand{Kind: "executables", RequiredTools: requiredTools}
	pkg.Tools = tools
	pkg.Status, pkg.Reason = status, reason
	return pkg
}

func readinessConditionalCompilerCheck(tcName string, tc *toolchain.Toolchain, tcErr error) *ReadinessConditional {
	check := &ReadinessConditional{Tools: make([]ReadinessTool, 0)}
	if tc == nil {
		status, reason := readinessDefinition(tcName, tc, tcErr)
		if status == "indeterminate" {
			check.Demand = ReadinessDemand{Kind: "indeterminate", Reason: reason}
		} else {
			check.Demand = ReadinessDemand{Kind: "definition"}
		}
		check.Status, check.Reason = status, reason
		return check
	}
	tools, requiredTools, status, reason := readinessValidateToolchainCheck(tcName, tc)
	check.Demand = ReadinessDemand{Kind: "executables", RequiredTools: requiredTools}
	check.Tools = tools
	check.Status, check.Reason = status, reason
	return check
}

func readinessViewToolchain(tcName string, tc *toolchain.Toolchain) (*toolchain.Toolchain, toolchain.InstallationReadiness, bool) {
	view, install, ok := toolchain.GetManager().ToolchainReadinessView(tcName)
	if view != nil {
		return view, install, ok
	}
	inst, has := toolchain.GetManager().ToolchainInstallation(tcName)
	return tc, inst, has
}

func readinessValidateToolchainCheck(tcName string, tc *toolchain.Toolchain) (tools []ReadinessTool, requiredTools []string, status, reason string) {
	view, install, hasInstall := readinessViewToolchain(tcName, tc)
	if view != nil {
		tc = view
	}
	requiredTools = readinessRequiredTools(tc)
	if hasInstall && install.State != toolchain.InstallationInstalled {
		toolReason := "installation required"
		statusReason := installationRequiredReason(tcName)
		if install.State == toolchain.InstallationIndeterminate {
			toolReason = "installation state indeterminate"
			statusReason = fmt.Sprintf("toolchain %s installation state is indeterminate; static readiness cannot determine whether build would install", tcName)
		}
		tools = make([]ReadinessTool, 0, len(requiredTools))
		for _, entry := range tc.Tools.Entries() {
			if !entry.Required && *entry.Value == "" {
				continue
			}
			tools = append(tools, ReadinessTool{
				Name:        entry.Name,
				Program:     *entry.Value,
				State:       "indeterminate",
				Source:      "install",
				ProgramPath: "",
				Reason:      toolReason,
			})
		}
		if err := toolchain.ValidateToolchainDefinition(tc); err != nil {
			return tools, requiredTools, "missing", fmt.Sprintf("invalid toolchain %q: %v", tcName, err)
		}
		return tools, requiredTools, "indeterminate", statusReason
	}
	checks := toolchain.InspectStaticTools(tc)
	tools = make([]ReadinessTool, 0, len(checks))
	missingReason := ""
	for _, check := range checks {
		tools = append(tools, ReadinessTool{
			Name:        check.Name,
			Program:     check.Program,
			State:       check.State,
			Source:      check.Source,
			ProgramPath: check.ProgramPath,
			Reason:      check.Reason,
		})
		if check.State == "missing" && missingReason == "" {
			if check.Program == "" {
				missingReason = fmt.Sprintf("required tool not configured: %s", check.Name)
			} else {
				missingReason = fmt.Sprintf("required executable not found: %s %s", check.Name, check.Program)
			}
		}
	}
	if err := toolchain.ValidateToolchainDefinition(tc); err != nil {
		return tools, requiredTools, "missing", fmt.Sprintf("invalid toolchain %q: %v", tcName, err)
	}
	if missingReason != "" {
		return tools, requiredTools, "missing", missingReason
	}
	return tools, requiredTools, "available", ""
}

var readinessResolveToolNames = map[string]bool{
	"CC": true, "CXX": true, "AR": true,
	"STRIP": true, "OBJCOPY": true, "SIZE": true, "OBJDUMP": true, "NM": true,
}

var readinessResolveRequiredNames = map[string]bool{"CC": true, "CXX": true, "AR": true}

func readinessResolveToolsEntries(tc *toolchain.Toolchain) []toolchain.ToolEntry {
	entries := make([]toolchain.ToolEntry, 0, 8)
	for _, entry := range tc.Tools.Entries() {
		if !readinessResolveToolNames[entry.Name] {
			continue
		}
		if !readinessResolveRequiredNames[entry.Name] && *entry.Value == "" {
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

// readinessResolveToolsCheck mirrors build.ResolveTools' static tool set after
// a HostCompilerOptional default binding is upgraded to CompilerTools by the
// target graph: CC/CXX/AR plus configured optional OBJCOPY/SIZE/OBJDUMP/NM/STRIP
// tools. LD, RANLIB and MAKE are not resolved by ResolveTools and do not block.
func readinessResolveToolsCheck(tcName string, tc *toolchain.Toolchain) (tools []ReadinessTool, requiredTools []string, status, reason string) {
	view, install, hasInstall := readinessViewToolchain(tcName, tc)
	if view != nil {
		tc = view
	}
	entries := readinessResolveToolsEntries(tc)
	if hasInstall && install.State != toolchain.InstallationInstalled {
		toolReason := "installation required"
		statusReason := installationRequiredReason(tcName)
		if install.State == toolchain.InstallationIndeterminate {
			toolReason = "installation state indeterminate"
			statusReason = fmt.Sprintf("toolchain %s installation state is indeterminate; static readiness cannot determine whether build would install", tcName)
		}
		tools = make([]ReadinessTool, 0, len(entries))
		for _, entry := range entries {
			requiredTools = append(requiredTools, entry.Name)
			tools = append(tools, ReadinessTool{
				Name:        entry.Name,
				Program:     *entry.Value,
				State:       "indeterminate",
				Source:      "install",
				ProgramPath: "",
				Reason:      toolReason,
			})
		}
		return tools, requiredTools, "indeterminate", statusReason
	}
	allowed := make(map[string]bool, len(entries))
	for _, entry := range entries {
		allowed[entry.Name] = true
		requiredTools = append(requiredTools, entry.Name)
	}
	tools = make([]ReadinessTool, 0, len(entries))
	missingReason := ""
	for _, check := range toolchain.InspectStaticTools(tc) {
		if !allowed[check.Name] {
			continue
		}
		tools = append(tools, ReadinessTool{
			Name:        check.Name,
			Program:     check.Program,
			State:       check.State,
			Source:      check.Source,
			ProgramPath: check.ProgramPath,
			Reason:      check.Reason,
		})
		if check.State == "missing" && missingReason == "" {
			if check.Program == "" {
				missingReason = fmt.Sprintf("required tool not configured: %s", check.Name)
			} else {
				missingReason = fmt.Sprintf("required executable not found: %s %s", check.Name, check.Program)
			}
		}
	}
	if missingReason != "" {
		return tools, requiredTools, "missing", missingReason
	}
	return tools, requiredTools, "available", ""
}

func installationRequiredReason(tcName string) string {
	return fmt.Sprintf("toolchain %s requires installation for %s/%s before build; static readiness does not run installation", tcName, runtime.GOOS, runtime.GOARCH)
}

func readinessLoadable(tcName string, tc *toolchain.Toolchain, tcErr error) (string, string) {
	if tc != nil {
		return "available", ""
	}
	for _, defErr := range toolchain.GetManager().ToolchainErrors() {
		if defErr.Name() == tcName {
			return "missing", fmt.Sprintf("invalid toolchain %q: %v", tcName, defErr)
		}
	}
	if tcErr != nil && !strings.Contains(tcErr.Error(), "not found") {
		return "missing", fmt.Sprintf("invalid toolchain %q: %v", tcName, tcErr)
	}
	return "indeterminate", fmt.Sprintf("toolchain %q is unavailable in static readiness (plugin-registered toolchains require plugin loading)", tcName)
}

func readinessDefinition(tcName string, tc *toolchain.Toolchain, tcErr error) (string, string) {
	status, reason := readinessLoadable(tcName, tc, tcErr)
	if status != "available" {
		return status, reason
	}
	if err := toolchain.ValidateToolchainDefinition(tc); err != nil {
		return "missing", fmt.Sprintf("invalid toolchain %q: %v", tcName, err)
	}
	return "available", ""
}

func readinessToolchain(mgr *toolchain.Manager, name, targetOS, targetTriple string) ReadinessToolchain {
	name = cmp.Or(name, "host")
	source := mgr.ToolchainSource(name)
	readiness := ReadinessToolchain{
		Name: name,
		Source: ReadinessSource{
			Kind: source.Kind,
			Repo: source.Repo,
			Path: source.Path,
		},
		TargetOS:     targetOS,
		TargetTriple: targetTriple,
	}
	if installation, ok := mgr.ToolchainInstallation(name); ok {
		readiness.Installation = &ReadinessInstallation{
			State:  installation.State,
			Method: installation.Method,
			Reason: installation.Reason,
		}
	}
	return readiness
}

func readinessRequiredTools(tc *toolchain.Toolchain) []string {
	if tc == nil {
		return []string{"CC", "CXX", "AR", "LD"}
	}
	names := make([]string, 0, 4)
	for _, entry := range tc.Tools.Entries() {
		if entry.Required || *entry.Value != "" {
			names = append(names, entry.Name)
		}
	}
	return names
}

func (in *Inspection) readinessPackageToolchainName(name string) string {
	if in.effective != nil {
		if tcName := in.effective.PackageToolchainWithDefault(name, in.TcName); tcName != "" {
			return tcName
		}
	}
	if tc := in.packageToolchains[name]; tc != nil && tc.Name != "" {
		return tc.Name
	}
	if in.TcName != "" {
		return in.TcName
	}
	return "host"
}

func (in *Inspection) readinessProjectPlatform() (string, string) {
	osName, triple := "", ""
	if in.effective != nil {
		if platform, err := in.effective.ProjectPlatform(); err == nil {
			osName, triple = platform.OS, platform.Triple
		}
	}
	if osName == "" {
		osName, _ = in.GlobalValues["target_os"].(string)
	}
	if triple == "" {
		triple, _ = in.GlobalValues["target_triple"].(string)
	}
	if osName == "" && in.Tc != nil {
		osName = in.Tc.TargetOS
	}
	if triple == "" && in.Tc != nil {
		triple = in.Tc.TargetTriple
	}
	if osName == "" || osName == "host" {
		osName = runtime.GOOS
	}
	return osName, triple
}

func (in *Inspection) readinessPackagePlatform(name, fallbackOS, fallbackTriple string) (string, string) {
	if platform, ok := in.packagePlatforms[name]; ok {
		return platform.OSOrHost(), platform.Triple
	}
	if in.effective != nil {
		if platform, err := in.effective.PackagePlatformWithBase(name, in.GlobalValues); err == nil {
			return platform.OSOrHost(), platform.Triple
		}
	}
	return fallbackOS, fallbackTriple
}
