package toolchain

import (
	"cmp"
	"errors"
	"fmt"
	"runtime"
	"strings"
)

type BindDemandGate uint8

const (
	BindGateLoadable BindDemandGate = iota
	BindGateDefinition
	BindGateToolchain
	BindGateCompilerTools
)

type BindGateStatus string

const (
	BindGateStatusAvailable     BindGateStatus = "available"
	BindGateStatusMissing       BindGateStatus = "missing"
	BindGateStatusIndeterminate BindGateStatus = "indeterminate"
)

type BindGateDemandKind string

const (
	BindGateDemandDefinition    BindGateDemandKind = "definition"
	BindGateDemandExecutables   BindGateDemandKind = "executables"
	BindGateDemandIndeterminate BindGateDemandKind = "indeterminate"
)

type BindGateReport struct {
	DemandKind    BindGateDemandKind
	DemandReason  string
	RequiredTools []string
	Tools         []StaticToolCheck
	Status        BindGateStatus
	Reason        string
}

var bindCompilerCoreTools = []string{"CC", "CXX", "AR"}

var bindCompilerOptionalTools = []string{"OBJCOPY", "SIZE", "OBJDUMP", "NM", "STRIP"}

var bindCompilerAllowedSet = map[string]bool{
	"CC":      true,
	"CXX":     true,
	"AR":      true,
	"STRIP":   true,
	"OBJCOPY": true,
	"SIZE":    true,
	"OBJDUMP": true,
	"NM":      true,
}

var bindCompilerRequiredSet = map[string]bool{
	"CC":  true,
	"CXX": true,
	"AR":  true,
}

func BindCompilerCoreTools() []string {
	return append([]string(nil), bindCompilerCoreTools...)
}

func BindCompilerOptionalTools() []string {
	return append([]string(nil), bindCompilerOptionalTools...)
}

func BindGateEntries(tc *Toolchain, gate BindDemandGate) []ToolEntry {
	if tc == nil {
		return nil
	}
	raw := tc.Tools.Entries()
	entries := make([]ToolEntry, 0, len(raw))
	for _, entry := range raw {
		if gate == BindGateCompilerTools {
			if !bindCompilerAllowedSet[entry.Name] {
				continue
			}
			entry.Required = bindCompilerRequiredSet[entry.Name]
		}
		if !entry.Required && *entry.Value == "" {
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

func BindRequiredToolNames(tc *Toolchain, gate BindDemandGate) []string {
	if tc == nil {
		if gate == BindGateCompilerTools {
			return []string{"CC", "CXX", "AR"}
		}
		return []string{"CC", "CXX", "AR", "LD"}
	}
	entries := BindGateEntries(tc, gate)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	return names
}

func BindInspectGateTools(tc *Toolchain, gate BindDemandGate) []StaticToolCheck {
	if tc == nil {
		return nil
	}
	entries := BindGateEntries(tc, gate)
	checks := make([]StaticToolCheck, 0, len(entries))
	for _, entry := range entries {
		check := StaticToolCheck{Name: entry.Name, Program: *entry.Value}
		if *entry.Value == "" {
			check.State = "missing"
			check.Source = "PATH"
			check.Reason = "not configured"
			checks = append(checks, check)
			continue
		}
		item := lookupTool(*entry.Value, tc.InstallPath)
		check.Program = item.Program
		check.Source = item.Source
		if item.Err != nil {
			check.State = "missing"
			check.Reason = staticToolReason(item.Err)
		} else {
			check.State = "available"
			check.ProgramPath = item.Path
		}
		checks = append(checks, check)
	}
	return checks
}

func BindValidateDemandGate(tc *Toolchain, gate BindDemandGate) error {
	switch gate {
	case BindGateLoadable:
		return nil
	case BindGateDefinition:
		return ValidateToolchainDefinition(tc)
	case BindGateToolchain:
		return errors.Join(ValidateToolchain(tc)...)
	case BindGateCompilerTools:
		if tc == nil {
			return errors.New("toolchain is nil")
		}
		if err := validateInstallPath(tc.InstallPath); err != nil {
			return err
		}
		var errs []error
		for _, entry := range BindGateEntries(tc, BindGateCompilerTools) {
			if *entry.Value == "" {
				errs = append(errs, errors.New(strings.ToLower(entry.Name)+" is not configured"))
				continue
			}
			item := lookupTool(*entry.Value, tc.InstallPath)
			if item.Err != nil {
				errs = append(errs, fmt.Errorf("%s %q: %w", strings.ToLower(entry.Name), item.Program, item.Err))
			}
		}
		return errors.Join(errs...)
	default:
		return nil
	}
}

func BindCheckDemandGate(mgr *Manager, tcName string, tc *Toolchain, tcErr error, gate BindDemandGate) BindGateReport {
	if mgr == nil {
		mgr = GetManager()
	}
	tcName = cmp.Or(tcName, "host")
	switch gate {
	case BindGateLoadable:
		status, reason := checkLoadableState(mgr, tcName, tc, tcErr)
		report := BindGateReport{
			DemandKind: BindGateDemandDefinition,
			Tools:      make([]StaticToolCheck, 0),
			Status:     status,
			Reason:     reason,
		}
		if tc == nil && status == BindGateStatusIndeterminate {
			report.DemandKind = BindGateDemandIndeterminate
			report.DemandReason = reason
		}
		return report
	case BindGateDefinition:
		status, reason := checkDefinitionState(mgr, tcName, tc, tcErr)
		report := BindGateReport{
			DemandKind: BindGateDemandDefinition,
			Tools:      make([]StaticToolCheck, 0),
			Status:     status,
			Reason:     reason,
		}
		if tc == nil && status == BindGateStatusIndeterminate {
			report.DemandKind = BindGateDemandIndeterminate
			report.DemandReason = reason
		}
		return report
	default:
		if tc == nil {
			status, reason := checkDefinitionState(mgr, tcName, tc, tcErr)
			report := BindGateReport{
				DemandKind: BindGateDemandDefinition,
				Tools:      make([]StaticToolCheck, 0),
				Status:     status,
				Reason:     reason,
			}
			if status == BindGateStatusIndeterminate {
				report.DemandKind = BindGateDemandIndeterminate
				report.DemandReason = reason
			}
			return report
		}
		return checkExecutableGateState(mgr, tcName, tc, gate)
	}
}

func checkLoadableState(mgr *Manager, tcName string, tc *Toolchain, tcErr error) (BindGateStatus, string) {
	if tc != nil {
		return BindGateStatusAvailable, ""
	}
	for _, defErr := range mgr.ToolchainErrors() {
		if defErr.Name() == tcName {
			return BindGateStatusMissing, fmt.Sprintf("invalid toolchain %q: %v", tcName, defErr)
		}
	}
	if tcErr != nil && !strings.Contains(tcErr.Error(), "not found") {
		return BindGateStatusMissing, fmt.Sprintf("invalid toolchain %q: %v", tcName, tcErr)
	}
	return BindGateStatusIndeterminate, fmt.Sprintf("toolchain %q is unavailable in static readiness (plugin-registered toolchains require plugin loading)", tcName)
}

func checkDefinitionState(mgr *Manager, tcName string, tc *Toolchain, tcErr error) (BindGateStatus, string) {
	status, reason := checkLoadableState(mgr, tcName, tc, tcErr)
	if status != BindGateStatusAvailable {
		return status, reason
	}
	if err := ValidateToolchainDefinition(tc); err != nil {
		return BindGateStatusMissing, fmt.Sprintf("invalid toolchain %q: %v", tcName, err)
	}
	return BindGateStatusAvailable, ""
}

func checkExecutableGateState(mgr *Manager, tcName string, tc *Toolchain, gate BindDemandGate) BindGateReport {
	view, install, hasInstall := BindToolchainReadinessView(mgr, tcName)
	if view == nil {
		install, hasInstall = BindToolchainInstallation(mgr, tcName)
	} else {
		tc = view
	}
	entries := BindGateEntries(tc, gate)
	requiredTools := make([]string, 0, len(entries))
	for _, entry := range entries {
		requiredTools = append(requiredTools, entry.Name)
	}
	if hasInstall && install.State != InstallationInstalled {
		toolReason := "installation required"
		statusReason := fmt.Sprintf("toolchain %s requires installation for %s/%s before build; static readiness does not run installation", tcName, runtime.GOOS, runtime.GOARCH)
		if install.State == InstallationIndeterminate {
			toolReason = "installation state indeterminate"
			statusReason = fmt.Sprintf("toolchain %s installation state is indeterminate; static readiness cannot determine whether build would install", tcName)
		}
		tools := make([]StaticToolCheck, 0, len(entries))
		for _, entry := range entries {
			tools = append(tools, StaticToolCheck{
				Name:    entry.Name,
				Program: *entry.Value,
				State:   string(BindGateStatusIndeterminate),
				Source:  "install",
				Reason:  toolReason,
			})
		}
		if gate == BindGateToolchain {
			if err := ValidateToolchainDefinition(tc); err != nil {
				return BindGateReport{
					DemandKind:    BindGateDemandExecutables,
					RequiredTools: requiredTools,
					Tools:         tools,
					Status:        BindGateStatusMissing,
					Reason:        fmt.Sprintf("invalid toolchain %q: %v", tcName, err),
				}
			}
		}
		return BindGateReport{
			DemandKind:    BindGateDemandExecutables,
			RequiredTools: requiredTools,
			Tools:         tools,
			Status:        BindGateStatusIndeterminate,
			Reason:        statusReason,
		}
	}

	checks := BindInspectGateTools(tc, gate)
	missingReason := ""
	for _, check := range checks {
		if check.State == string(BindGateStatusMissing) && missingReason == "" {
			if check.Program == "" {
				missingReason = fmt.Sprintf("required tool not configured: %s", check.Name)
			} else {
				missingReason = fmt.Sprintf("required executable not found: %s %s", check.Name, check.Program)
			}
		}
	}
	if gate == BindGateToolchain {
		if err := ValidateToolchainDefinition(tc); err != nil {
			return BindGateReport{
				DemandKind:    BindGateDemandExecutables,
				RequiredTools: requiredTools,
				Tools:         checks,
				Status:        BindGateStatusMissing,
				Reason:        fmt.Sprintf("invalid toolchain %q: %v", tcName, err),
			}
		}
	}
	if missingReason != "" {
		return BindGateReport{
			DemandKind:    BindGateDemandExecutables,
			RequiredTools: requiredTools,
			Tools:         checks,
			Status:        BindGateStatusMissing,
			Reason:        missingReason,
		}
	}
	return BindGateReport{
		DemandKind:    BindGateDemandExecutables,
		RequiredTools: requiredTools,
		Tools:         checks,
		Status:        BindGateStatusAvailable,
	}
}
