package buildscript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectScriptOptionsVmakeJSON(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "buildlib", "layout"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "vmake.json"), []byte(`{
		"roots": ["//"],
		"script": {"module": "example.com/app", "root": "."}
	}`), 0644); err != nil {
		t.Fatal(err)
	}
	opts, err := DetectScriptOptions(filepath.Join(root, "buildlib"), root)
	if err != nil {
		t.Fatal(err)
	}
	if opts.ProjectDir != root || opts.ModulePath != "example.com/app" ||
		opts.ModuleRoot != root {
		t.Fatalf("options = %+v", opts)
	}
}

func TestDetectScriptOptionsIgnoresGoModAndScriptJSON(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".vmake"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/fromgomod\n\ngo 1.26\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".vmake", "script.json"), []byte(`{"script":{"module":"example.com/fromscriptjson"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	opts, err := DetectScriptOptions(root, root)
	if err != nil {
		t.Fatal(err)
	}
	if opts.ModulePath != "" || opts.ModuleRoot != "" {
		t.Fatalf("expected non-vmake.json files to be ignored, got options = %+v", opts)
	}
}

func TestScanSubPackagesAttachesScriptOptions(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "vmake.json"), []byte(`{
		"script": {"module": "example.com/app"}
	}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "build.go"),
		[]byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	src, err := LoadPackageSource(root, "repo/parent", "sub", true)
	if err != nil {
		t.Fatal(err)
	}
	if src.Script.ModulePath != "example.com/app" ||
		src.Script.ModuleRoot != root {
		t.Fatalf("script options = %+v", src.Script)
	}
}

func TestDetectScriptOptionsNoConfig(t *testing.T) {
	root := t.TempDir()
	opts, err := DetectScriptOptions(root, root)
	if err != nil {
		t.Fatal(err)
	}
	if opts.ModulePath != "" || opts.ModuleRoot != "" {
		t.Fatalf("options = %+v", opts)
	}
}

func TestDetectScriptOptionsRejectsEscape(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "vmake.json"), []byte(`{
		"script": {"module": "example.com/app", "root": ".."}
	}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := DetectScriptOptions(root, root); err == nil ||
		!strings.Contains(err.Error(), "leaves") {
		t.Fatalf("escape accepted: %v", err)
	}
}

func TestDetectScriptOptionsRejectsUnknownVmakeJSONTopLevelField(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "vmake.json"), []byte(`{
		"roots": ["//"],
		"script": {"module": "example.com/app"},
		"unknownTopKey": true
	}`), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := DetectScriptOptions(root, root)
	if err == nil || !strings.Contains(err.Error(), `unknown top-level field "unknownTopKey"`) {
		t.Fatalf("unknown top-level field accepted: %v", err)
	}
}
