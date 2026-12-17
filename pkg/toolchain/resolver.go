package toolchain

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	iexec "github.com/spock2300/vmake/internal/exec"
)

type ToolPath struct {
	Name, Program, Source, Candidate, Path string
	Err                                    error
}

func lookupTool(tool, installPath string) ToolPath {
	result := ToolPath{Program: tool, Source: "PATH", Candidate: tool}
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

func ValidateToolchain(tc *Toolchain) []error {
	_, errs := inspectToolPaths(tc, checkExecutables)
	return errs
}

func inspectToolPaths(tc *Toolchain, check toolCheck) ([]ToolPath, []error) {
	if tc == nil {
		return nil, []error{errors.New("toolchain is nil")}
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
