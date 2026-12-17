package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestDoctorReportsSymbolicLinksAsOptional(t *testing.T) {
	for _, finding := range checkHostPlatform() {
		if finding.Category != "symlink" {
			continue
		}
		if (finding.Severity != "ok" && finding.Severity != "warn") ||
			(finding.Severity == "warn" && !strings.Contains(strings.ToLower(finding.Message), "optional")) ||
			strings.Contains(strings.ToLower(finding.Message), "developer mode") {
			t.Fatalf("general capability check: %+v", finding)
		}
		return
	}
	t.Fatal("missing symlink capability in doctor output")
}

func TestDoctorChecksSelectedToolsWithoutNativeGCC(t *testing.T) {
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	tc := &toolchain.Toolchain{
		Name:  "arm",
		Tools: toolchain.Tools{CC: program, CXX: program, AR: program, LD: program, MAKE: program},
	}
	findings := checkToolchain(tc, "", nil)
	for _, finding := range findings {
		if finding.Severity != "ok" {
			t.Fatalf("unexpected native tool requirement: %+v", finding)
		}
	}
	tc.Tools.CC = filepath.Join(t.TempDir(), "missing-arm-gcc")
	findings = checkToolchain(tc, "", nil)
	for _, finding := range findings {
		if finding.Severity == "error" && strings.Contains(finding.Message, "missing-arm-gcc") {
			return
		}
	}
	t.Fatalf("selected compiler failure missing: %+v", findings)
}
