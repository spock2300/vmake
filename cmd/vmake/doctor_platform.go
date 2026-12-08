package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/gitusr"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func checkHostPlatform() []doctorFinding {
	var findings []doctorFinding

	if fs.SymlinksSupported() {
		findings = append(findings, doctorFinding{
			Severity: "ok",
			Category: "symlink",
			Message:  "symbolic links can be created",
		})
	} else {
		findings = append(findings, doctorFinding{
			Severity: "warn",
			Category: "symlink",
			Message:  "could not create a symbolic link in the temporary directory (optional capability for operations that create links)",
		})
	}

	if runtime.GOOS == "windows" {
		if dir, ok := gitusr.UsrBin(); ok {
			findings = append(findings, doctorFinding{
				Severity: "ok",
				Category: "gitusr",
				Message:  "Git for Windows userland found at " + dir,
			})
		} else {
			findings = append(findings, doctorFinding{
				Severity: "warn",
				Category: "gitusr",
				Message:  "Git for Windows userland not found; sh/tar/unzip/curl may be unresolvable (install the full Git for Windows, not MinGit)",
			})
		}
	}

	return findings
}

func checkToolchain(tc *toolchain.Toolchain, unitSuffix string, checkedMake map[string]bool) []doctorFinding {
	var findings []doctorFinding
	makeInstallPath := ""
	if tc.Tools.MAKE != "" {
		makeInstallPath = tc.InstallPath
	}
	makeKey := tc.MakeTool() + "\x00" + makeInstallPath
	if checkedMake == nil || !checkedMake[makeKey] {
		if checkedMake != nil {
			checkedMake[makeKey] = true
		}
		if path, err := toolchain.ResolveToolPath(tc.MakeTool(), makeInstallPath); err == nil {
			findings = append(findings, doctorFinding{
				Severity: "ok",
				Category: "make",
				Message:  "make found at " + path,
			})
			if runtime.GOOS == "darwin" {
				if major, minor, ok := gnuMakeVersion(path); ok && (major < 3 || major == 3 && minor < 82) {
					findings = append(findings, doctorFinding{
						Severity: "warn",
						Category: "make",
						Message:  fmt.Sprintf("make at %s is GNU Make %d.%d; Kconfig/kernel/U-Boot builds need GNU Make 3.82+ (install with 'brew install make' and point the toolchain's make at gmake)", path, major, minor),
					})
				}
			}
		} else {
			findings = append(findings, doctorFinding{
				Severity: "warn",
				Category: "make",
				Message:  fmt.Sprintf("make %q: %v; p.Make(), preset generation and default make menuconfig require this tool%s", tc.MakeTool(), err, toolHint()),
			})
		}
	}

	if errs := toolchain.ValidateToolchain(tc); len(errs) == 0 {
		message := fmt.Sprintf("selected toolchain %q%s: all configured tools found", tc.Name, unitSuffix)
		if summary := resolvedToolSummary(tc); summary != "" {
			message += " (" + summary + ")"
		}
		findings = append(findings, doctorFinding{
			Severity: "ok",
			Category: "binutils",
			Message:  message,
		})
	} else {
		for _, err := range errs {
			findings = append(findings, doctorFinding{
				Severity: "error",
				Category: "binutils",
				Message:  fmt.Sprintf("selected toolchain %q%s: %v", tc.Name, unitSuffix, err),
			})
		}
	}

	return findings
}

func resolvedToolSummary(tc *toolchain.Toolchain) string {
	var parts []string
	for _, item := range []struct {
		name  string
		value string
	}{
		{"CC", tc.Tools.CC},
		{"CXX", tc.Tools.CXX},
		{"AR", tc.Tools.AR},
		{"LD", tc.Tools.LD},
	} {
		if item.value == "" {
			continue
		}
		path, err := toolchain.ResolveToolPath(item.value, tc.InstallPath)
		if err == nil {
			parts = append(parts, item.name+"="+filepath.ToSlash(path))
		}
	}
	return strings.Join(parts, ", ")
}

func toolHint() string {
	if runtime.GOOS == "windows" {
		return " (Git for Windows bundles neither a C toolchain nor make; install MinGW-w64 or MSYS2)"
	}
	if runtime.GOOS == "darwin" {
		return " (macOS ships GNU Make 3.81; install GNU Make 4.x with 'brew install make' for Kconfig/kernel/U-Boot builds)"
	}
	return ""
}

var gnuMakeVersionRe = regexp.MustCompile(`GNU Make (\d+)\.(\d+)`)

func gnuMakeVersion(path string) (major, minor int, ok bool) {
	out, err := iexec.RunWithOptions(path, []string{"--version"}, iexec.RunOptions{Quiet: true, Timeout: 10 * time.Second})
	if err != nil {
		return 0, 0, false
	}
	match := gnuMakeVersionRe.FindSubmatch(out)
	if match == nil {
		return 0, 0, false
	}
	major, _ = strconv.Atoi(string(match[1]))
	minor, _ = strconv.Atoi(string(match[2]))
	return major, minor, true
}
