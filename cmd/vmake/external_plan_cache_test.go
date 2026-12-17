package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExternalBuildPlanActionSignatureAndCacheable(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	counter := filepath.Join(state, "runs.log")
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"input.txt":            "input\n",
		"build.sh": `#!/bin/sh
set -eu
counter="$1"
output="$2"
tag="$3"
echo run >> "$counter"
mkdir -p "$(dirname "$output")"
printf '%s:%s\n' "$tag" "${TAG:-}" > "$output"
`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) { ctx.ImportExternalBuildPlan("plan.json") })
}
`,
	})
	writePlan := func(producerDigest, tag, envTag, actionName string, metadata bool, cacheable *bool) {
		meta := ""
		if metadata {
			meta = `,"provenance":{"source":"gn"},"metadata":{"variant":"b"}`
		}
		cache := ""
		if cacheable != nil {
			cache = fmt.Sprintf(`,"cacheable":%t`, *cacheable)
		}
		plan := fmt.Sprintf(`{
			"schemaVersion": 1,
			"producer": {"id": "fixture", "version": "1", "digest": %q},
			"targets": [{
				"name": "artifact",
				"kind": "void",
				"install": true%s,
				"actions": [{
					"name": %q,
					"command": ["sh", "{source}/build.sh", %q, "{output}", %q],
					"env": {"TAG": %q},
					"inputs": ["input.txt"],
					"outputs": ["artifact.txt"]%s
				}]
			}]
		}`, producerDigest, meta, actionName, counter, tag, envTag, cache)
		if err := os.WriteFile(filepath.Join(root, "plan.json"), []byte(plan), 0644); err != nil {
			t.Fatal(err)
		}
	}
	runCount := func() int {
		data, err := os.ReadFile(counter)
		if err != nil {
			if os.IsNotExist(err) {
				return 0
			}
			t.Fatal(err)
		}
		return len(strings.Fields(string(data)))
	}
	build := func(step string) {
		t.Helper()
		if out, stderr, code := runCLI(t, root, state, nil, "build", "-i"); code != 0 {
			t.Fatalf("%s failed code=%d stdout=%s stderr=%s", step, code, out, stderr)
		}
	}
	installed := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, "install", "artifact.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	writePlan("digest-a", "v1", "one", "copy", false, nil)
	build("initial build")
	if got := runCount(); got != 1 {
		t.Fatalf("initial run count = %d, want 1", got)
	}
	if got := installed(); got != "v1:one\n" {
		t.Fatalf("initial artifact = %q", got)
	}

	writePlan("digest-a", "v2", "one", "copy", false, nil)
	build("command change build")
	if got := runCount(); got != 2 {
		t.Fatalf("command change run count = %d, want 2", got)
	}
	if got := installed(); got != "v2:one\n" {
		t.Fatalf("command change artifact = %q", got)
	}

	writePlan("digest-a", "v2", "two", "copy", false, nil)
	build("env change build")
	if got := runCount(); got != 3 {
		t.Fatalf("env change run count = %d, want 3", got)
	}
	if got := installed(); got != "v2:two\n" {
		t.Fatalf("env change artifact = %q", got)
	}

	writePlan("digest-b", "v2", "two", "copy", true, nil)
	build("metadata-only build")
	if got := runCount(); got != 3 {
		t.Fatalf("metadata-only build reran: run count = %d, want 3", got)
	}

	writePlan("digest-b", "v2", "two", "renamed", true, nil)
	build("action rename build")
	if got := runCount(); got != 3 {
		t.Fatalf("action rename reran: run count = %d, want 3", got)
	}

	falseValue := false
	writePlan("digest-b", "v2", "two", "copy", true, &falseValue)
	build("uncacheable build")
	if got := runCount(); got != 4 {
		t.Fatalf("uncacheable build run count = %d, want 4", got)
	}
	build("uncacheable repeat build")
	if got := runCount(); got != 5 {
		t.Fatalf("uncacheable repeat run count = %d, want 5", got)
	}
}
