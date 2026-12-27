package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPickLatestStableAcrossMajors(t *testing.T) {
	versions := []string{"v0.9.0", "v1.0.1", "v1.1.0", "v2.0.0", "v2.1.0", "v2.2.0-rc.1"}
	if got := pickLatestStable(versions); got != "v2.1.0" {
		t.Fatalf("pickLatestStable = %q, want v2.1.0", got)
	}
}

func TestInstallModulePathSIV(t *testing.T) {
	cases := []struct {
		root string
		ver  string
		want string
	}{
		{moduleRoot, "v0.9.0", "github.com/spock2300/vmake/cmd/vmake"},
		{moduleRoot, "v1.2.3", "github.com/spock2300/vmake/cmd/vmake"},
		{moduleRoot, "latest", "github.com/spock2300/vmake/cmd/vmake"},
		{moduleRoot, "v2.0.0", "github.com/spock2300/vmake/v2/cmd/vmake"},
		{moduleRoot, "v3.1.0-rc.1", "github.com/spock2300/vmake/v3/cmd/vmake"},
		{"github.com/spock2300/vmake/v2", "v1.4.0", "github.com/spock2300/vmake/cmd/vmake"},
		{"github.com/spock2300/vmake/v2", "v2.1.0", "github.com/spock2300/vmake/v2/cmd/vmake"},
	}
	for _, tc := range cases {
		if got := installModulePathForRoot(tc.root, tc.ver); got != tc.want {
			t.Errorf("installModulePathForRoot(%q, %q) = %q, want %q", tc.root, tc.ver, got, tc.want)
		}
	}
	if got := installModulePath("v2.0.0"); got != "github.com/spock2300/vmake/v2/cmd/vmake" {
		t.Fatalf("installModulePath(v2.0.0) = %q", got)
	}
}

func TestGoModuleMajorCompatible(t *testing.T) {
	tests := []struct {
		root  string
		major int
		want  bool
	}{
		{"example.com/demo", 0, true},
		{"example.com/demo", 1, true},
		{"example.com/demo", 2, false},
		{"example.com/demo/v2", 1, false},
		{"example.com/demo/v2", 2, true},
	}
	for _, tt := range tests {
		if got := goModuleMajorCompatible(tt.root, tt.major); got != tt.want {
			t.Errorf("goModuleMajorCompatible(%q, %d) = %v, want %v", tt.root, tt.major, got, tt.want)
		}
	}
}

func TestValidateTagVersion(t *testing.T) {
	nonGoDir := t.TempDir()
	for _, version := range []string{"v0.9.0", "v1.0.0", "v1.1.0", "v2.0.0", "v3.0.0"} {
		if err := validateTagVersion(nonGoDir, version); err != nil {
			t.Errorf("validateTagVersion(nonGoDir, %q) = %v, want nil", version, err)
		}
	}
	for _, version := range []string{"invalid", "1.0.0", "v1.0.0-rc.1"} {
		if err := validateTagVersion(nonGoDir, version); err == nil {
			t.Errorf("validateTagVersion(nonGoDir, %q) = nil, want error", version)
		}
	}

	goV1Dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(goV1Dir, "go.mod"), []byte("module example.com/demo\n\ngo 1.26\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateTagVersion(goV1Dir, "v1.2.0"); err != nil {
		t.Errorf("validateTagVersion(goV1Dir, v1.2.0) = %v, want nil", err)
	}
	if err := validateTagVersion(goV1Dir, "v2.0.0"); err == nil {
		t.Error("validateTagVersion(goV1Dir, v2.0.0) = nil, want Go SIV error")
	}

	goV2Dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(goV2Dir, "go.mod"), []byte("module example.com/demo/v2\n\ngo 1.26\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateTagVersion(goV2Dir, "v2.0.0"); err != nil {
		t.Errorf("validateTagVersion(goV2Dir, v2.0.0) = %v, want nil", err)
	}
	if err := validateTagVersion(goV2Dir, "v1.0.0"); err == nil {
		t.Error("validateTagVersion(goV2Dir, v1.0.0) = nil, want Go SIV error")
	}
}

func TestParseRemoteTagsAndSemverFilter(t *testing.T) {
	output := strings.Join([]string{
		"aaa\trefs/tags/v1.0.0",
		"bbb\trefs/tags/v1.0.0^{}",
		"ccc\trefs/tags/v1.1.0",
		"ddd\trefs/tags/v2.0.0",
		"eee\trefs/tags/latest",
		"fff\trefs/heads/master",
		"",
	}, "\n")
	parsed := parseRemoteTags(output)
	if got, want := strings.Join(parsed, " "), "v1.0.0 v1.1.0 v2.0.0 latest"; got != want {
		t.Fatalf("parseRemoteTags = %q, want %q", got, want)
	}
	if got, want := strings.Join(semverTags(parsed), " "), "v1.0.0 v1.1.0 v2.0.0"; got != want {
		t.Fatalf("semverTags = %q, want %q", got, want)
	}
}
