package main

import (
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/symcheck"
)

func TestReportFindingsGroupsInCategoryOrder(t *testing.T) {
	findings := []symcheck.Finding{
		{Category: "mangled-leak", Severity: "warn", Subject: "app:app", Symbol: "_Z5hellov", Detail: "mangled"},
		{Category: "tool-error", Severity: "error", Subject: "app:app", Detail: "missing nm"},
		{Category: "duplicate-export", Severity: "warn", Subject: "app:app", Symbol: "dup", Detail: "a, b"},
	}
	app, stdout, _ := newTestApp(runEnv{VmakeDir: vmakeDir})
	app.reportSymbolFindings(findings, 1)
	output := stdout.String()

	toolError := strings.Index(output, "[tool-error]")
	duplicate := strings.Index(output, "[duplicate-export]")
	mangled := strings.Index(output, "[mangled-leak]")
	if toolError < 0 || duplicate < 0 || mangled < 0 {
		t.Fatalf("report is missing a category group:\n%s", output)
	}
	if !(toolError < duplicate && duplicate < mangled) {
		t.Fatalf("groups are out of order (tool-error=%d duplicate=%d mangled=%d):\n%s", toolError, duplicate, mangled, output)
	}
	if !strings.Contains(output, "3 finding(s) across 1 artifacts") {
		t.Fatalf("summary missing:\n%s", output)
	}
}
