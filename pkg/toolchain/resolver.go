package toolchain

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	iexec "github.com/spock2300/vmake/internal/exec"
)

type ToolPath struct {
	Name, Program, Source, Candidate, Path string
	Err                                    error
}

func validateInstallPath(path string) error {
	if path == "" {
		return nil
	}
	for _, r := range path {
		if unicode.IsControl(r) {
			return fmt.Errorf("install_path %q must be an absolute path without NUL or control characters", path)
		}
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("install_path %q must be an absolute path", path)
	}
	if filepath.Clean(path) != path {
		return fmt.Errorf("install_path %q must be a clean absolute path", path)
	}
	return nil
}

func lookupTool(tool, installPath string) ToolPath {
	result := ToolPath{Program: tool, Source: "PATH", Candidate: tool}
	if installPath != "" {
		if err := validateInstallPath(installPath); err != nil {
			result.Source = "install"
			result.Candidate = ""
			result.Err = err
			return result
		}
	}
	if filepath.IsAbs(tool) {
		result.Source = "absolute"
	} else if installPath != "" {
		result.Source = "install"
		result.Candidate = filepath.Join(installPath, "bin", tool)
	}
	result.Path, result.Err = iexec.LookPath(result.Candidate)
	if result.Err != nil && result.Source == "PATH" {
		result.Path = ""
	}
	return result
}

func ResolveToolPath(tool string, installPath string) (string, error) {
	item := lookupTool(tool, installPath)
	return item.Path, item.Err
}

type toolCheck int

const (
	checkDefinition toolCheck = iota
	checkExecutables
	inspectExecutables
)

func ValidateToolchainDefinition(tc *Toolchain) error {
	_, errs := inspectToolPaths(tc, checkDefinition)
	return errors.Join(errs...)
}

func InspectToolPaths(tc *Toolchain) ([]ToolPath, []error) {
	return inspectToolPaths(tc, inspectExecutables)
}

type StaticToolCheck struct {
	Name        string
	Program     string
	State       string
	Source      string
	ProgramPath string
	Reason      string
}

// InspectStaticTools checks required and explicitly configured tool entries
// without executing any program or installation handler.
func InspectStaticTools(tc *Toolchain) []StaticToolCheck {
	if tc == nil {
		return nil
	}
	checks := make([]StaticToolCheck, 0, 4)
	for _, entry := range tc.Tools.Entries() {
		if !entry.Required && *entry.Value == "" {
			continue
		}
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

func staticToolReason(err error) string {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		return "not found"
	}
	return err.Error()
}

func ValidateToolchain(tc *Toolchain) []error {
	_, errs := inspectToolPaths(tc, checkExecutables)
	return errs
}

func inspectToolPaths(tc *Toolchain, check toolCheck) ([]ToolPath, []error) {
	if tc == nil {
		return nil, []error{errors.New("toolchain is nil")}
	}
	if err := validateInstallPath(tc.InstallPath); err != nil {
		return nil, []error{err}
	}
	var paths []ToolPath
	var errs []error
	for _, entry := range tc.Tools.Entries() {
		var item ToolPath
		switch {
		case *entry.Value != "":
			if check == checkDefinition {
				continue
			}
			item = lookupTool(*entry.Value, tc.InstallPath)
			if item.Err != nil {
				errs = append(errs, fmt.Errorf("%s %q: %w", strings.ToLower(entry.Name), item.Program, item.Err))
			}
		case entry.Required:
			errs = append(errs, errors.New(strings.ToLower(entry.Name)+" is not configured"))
		case check == inspectExecutables && entry.Name == "MAKE":
			item = lookupTool(tc.MakeTool(), "")
		}
		if check == inspectExecutables {
			item.Name = entry.Name
			paths = append(paths, item)
		}
	}
	return paths, errs
}
