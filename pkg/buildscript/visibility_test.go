package buildscript

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempManifest(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ManifestFileName), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestVisibilityConfigValidationFailClosed(t *testing.T) {
	badCases := []struct {
		name string
		body string
		want string
	}{
		{"null_visibility", `{"visibility": null}`, "JSON object"},
		{"array_visibility", `{"visibility": []}`, "JSON object"},
		{"unknown_top_field", `{"visibility": {"default": "allow", "extra": 1}}`, `unknown field "extra"`},
		{"missing_default", `{"visibility": {"rules": []}}`, "visibility.default is required"},
		{"invalid_default", `{"visibility": {"default": "warn"}}`, "invalid"},
		{"non_string_default", `{"visibility": {"default": true}}`, "visibility.default"},
		{"null_groups", `{"visibility": {"default": "allow", "groups": null}}`, "JSON object"},
		{"empty_group_name", `{"visibility": {"default": "allow", "groups": {"": ["//app"]}}}`, "non-empty"},
		{"colon_in_group_name", `{"visibility": {"default": "allow", "groups": {"a:b": ["//app"]}}}`, "invalid group name"},
		{"non_array_group", `{"visibility": {"default": "allow", "groups": {"g": "//app"}}}`, "array of strings"},
		{"nested_group", `{"visibility": {"default": "allow", "groups": {"a": ["//a"], "b": ["group:a"]}}}`, "nested group"},
		{"illegal_group_pattern_target", `{"visibility": {"default": "allow", "groups": {"g": ["//app:main"]}}}`, "target-level"},
		{"illegal_group_pattern_star", `{"visibility": {"default": "allow", "groups": {"g": ["//app/*"]}}}`, "wildcard"},
		{"illegal_group_pattern_dots", `{"visibility": {"default": "allow", "groups": {"g": ["//foo..."]}}}`, "visibility pattern"},
		{"illegal_group_pattern_root_slash", `{"visibility": {"default": "allow", "groups": {"g": ["/..."]}}}`, "visibility pattern"},
		{"illegal_group_pattern_triple_slash", `{"visibility": {"default": "allow", "groups": {"g": ["///..."]}}}`, "visibility pattern"},
		{"null_rules", `{"visibility": {"default": "allow", "rules": null}}`, "JSON array"},
		{"non_object_rule", `{"visibility": {"default": "allow", "rules": ["x"]}}`, "JSON object"},
		{"unknown_rule_field", `{"visibility": {"default": "allow", "rules": [{"name": "r", "from": ["//..."], "to": ["//lib"]}]}}`, `unknown field "to"`},
		{"missing_rule_name", `{"visibility": {"default": "allow", "rules": [{"from": ["//..."]}]}}`, "name is required"},
		{"empty_rule_name", `{"visibility": {"default": "allow", "rules": [{"name": "  ", "from": ["//..."]}]}}`, "non-empty string"},
		{"duplicate_rule_name", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": ["//a"]}, {"name": "r1", "from": ["//b"]}]}}`, "duplicated"},
		{"missing_from", `{"visibility": {"default": "allow", "rules": [{"name": "r1"}]}}`, `"from" is required`},
		{"empty_from", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": []}]}}`, "must not be empty"},
		{"undefined_group_in_from", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": ["group:missing"]}]}}`, "undefined group"},
		{"undefined_group_in_allow", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": ["//..."], "allow": ["group:missing"]}]}}`, "undefined group"},
		{"undefined_group_in_deny", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": ["//..."], "deny": ["group:missing"]}]}}`, "undefined group"},
		{"null_allow", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": ["//..."], "allow": null}]}}`, "array of strings"},
		{"null_deny", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": ["//..."], "deny": null}]}}`, "array of strings"},
		{"non_string_allow_elem", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": ["//..."], "allow": [123]}]}}`, "string"},
		{"target_pattern_in_allow", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": ["//..."], "allow": ["//lib:a"]}]}}`, "target-level"},
		{"unit_pattern_in_from", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": ["@app://app"]}]}}`, "visibility pattern"},
		{"bare_word_pattern", `{"visibility": {"default": "allow", "rules": [{"name": "r1", "from": ["app"]}]}}`, "visibility pattern"},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTempManifest(t, tc.body)
			_, _, err := LoadManifest(dir)
			if err == nil {
				t.Fatalf("LoadManifest(%s) succeeded, want %s", tc.body, CodeVisibilityConfig)
			}
			var visErr *VisibilityConfigError
			if !errors.As(err, &visErr) {
				t.Fatalf("err type = %T (%v), want *VisibilityConfigError", err, err)
			}
			if !strings.Contains(err.Error(), CodeVisibilityConfig) {
				t.Fatalf("err %q missing %s", err.Error(), CodeVisibilityConfig)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %q missing %q", err.Error(), tc.want)
			}
		})
	}
}

func TestContainerManifestIgnoresVisibility(t *testing.T) {
	dir := writeTempManifest(t, `{
		"visibility": {"default": "deny", "rules": [{"name": "block", "from": ["..."], "allow": []}]}
	}`)
	m, found, err := LoadContainerManifest(dir)
	if err != nil || !found {
		t.Fatalf("LoadContainerManifest = (%v, %v, %v)", m, found, err)
	}
	if m.Visibility != nil {
		t.Fatalf("non-root container manifest should ignore visibility, got %+v", m.Visibility)
	}

	rootM, found, err := LoadManifest(dir)
	if err != nil || !found || rootM.Visibility == nil {
		t.Fatalf("LoadManifest = (%+v, %v, %v)", rootM, found, err)
	}
}

func TestVisibilityPatternMatchingBoundaries(t *testing.T) {
	cases := []struct {
		pat  string
		pkg  string
		want bool
	}{
		{"...", "//", true},
		{"...", "//app", true},
		{"...", "hl/sdk/sys", true},
		{"//...", "//", true},
		{"//...", "//app", true},
		{"//...", "//a/b/c", true},
		{"//...", "hl/sdk", false},
		{"//", "//", true},
		{"//", "//app", false},
		{"//foo/...", "//foo", true},
		{"//foo/...", "//foo/bar", true},
		{"//foo/...", "//foo/a/b", true},
		{"//foo/...", "//foobar", false},
		{"//foo/...", "//", false},
		{"hl/...", "hl/sdk", true},
		{"hl/...", "hl/sdk/sys", true},
		{"hl/...", "hl2/sdk", false},
		{"hl/...", "//hl/sdk", false},
		{"hl/hl-soc-sdk/...", "hl/hl-soc-sdk", true},
		{"hl/hl-soc-sdk/...", "hl/hl-soc-sdk/system", true},
		{"hl/hl-soc-sdk/...", "hl/hl-soc-sdk2/system", false},
		{"hl/hl-soc-sdk/system", "hl/hl-soc-sdk/system", true},
		{"hl/hl-soc-sdk/system", "hl/hl-soc-sdk/system/sub", false},
	}
	for _, tc := range cases {
		if err := ValidateVisibilityPackagePattern(tc.pat); err != nil {
			t.Fatalf("ValidateVisibilityPackagePattern(%q) unexpected err: %v", tc.pat, err)
		}
		if got := MatchVisibilityPattern(tc.pat, tc.pkg); got != tc.want {
			t.Errorf("MatchVisibilityPattern(%q, %q) = %v, want %v", tc.pat, tc.pkg, got, tc.want)
		}
	}
}

func TestVisibilityPolicySemantics(t *testing.T) {
	dir := writeTempManifest(t, `{
		"visibility": {
			"default": "deny",
			"groups": {
				"apps": ["//app/..."],
				"core": ["//core/..."],
				"hal": ["//hal/..."],
				"sdk": ["hl/hl-soc-sdk/..."]
			},
			"rules": [
				{
					"name": "wide-local",
					"from": ["//..."],
					"allow": ["..."]
				},
				{
					"name": "app-narrow",
					"from": ["group:apps"],
					"allow": ["group:core", "group:sdk"],
					"deny": ["//core/secret"]
				},
				{
					"name": "deny-only",
					"from": ["//tools/..."],
					"deny": ["group:hal"]
				},
				{
					"name": "empty-allow",
					"from": ["//isolated"],
					"allow": []
				},
				{
					"name": "remote-explicit",
					"from": ["hl/hl-soc-sdk/strict"],
					"deny": ["//app/..."]
				}
			]
		}
	}`)
	m, _, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := m.Visibility

	// Same package exempt.
	if got := p.EvaluateEdge("//isolated", "//isolated"); len(got) != 0 {
		t.Fatalf("same package should be exempt, got %+v", got)
	}
	// Multi-rule AND: wide-local allows everything, but app-narrow blocks //hal.
	if got := p.EvaluateEdge("//app/main", "//hal/gpio"); len(got) != 1 || got[0].Rule != "app-narrow" {
		t.Fatalf("wide rule bypassed narrow rule: got %+v", got)
	}
	// Deny wins over allow inside app-narrow.
	if got := p.EvaluateEdge("//app/main", "//core/secret"); len(got) != 1 || got[0].Rule != "app-narrow" || !strings.Contains(got[0].Reason, "deny") {
		t.Fatalf("deny did not win over allow: got %+v", got)
	}
	// Allowed by both wide-local and app-narrow.
	if got := p.EvaluateEdge("//app/main", "//core/log"); len(got) != 0 {
		t.Fatalf("expected allowed, got %+v", got)
	}
	if got := p.EvaluateEdge("//app/main", "hl/hl-soc-sdk/sys"); len(got) != 0 {
		t.Fatalf("expected group:sdk allowed, got %+v", got)
	}
	// allow omitted (deny-only): does not fallback to default:deny!
	if got := p.EvaluateEdge("//tools/gen", "//core/log"); len(got) != 0 {
		t.Fatalf("deny-only rule should allow non-denied target without fallback to default: %+v", got)
	}
	if got := p.EvaluateEdge("//tools/gen", "//hal/uart"); len(got) != 1 || got[0].Rule != "deny-only" {
		t.Fatalf("deny-only rule should deny hal: %+v", got)
	}
	// allow: [] explicitly denies all targets.
	if got := p.EvaluateEdge("//isolated", "//core/log"); len(got) != 1 || got[0].Rule != "empty-allow" {
		t.Fatalf("empty allow should deny target: %+v", got)
	}
	// Remote source without matching rule: default-exempt even with default:deny!
	if got := p.EvaluateEdge("hl/hl-soc-sdk/a", "hl/hl-soc-sdk/b"); len(got) != 0 {
		t.Fatalf("remote source with no matching rule should be exempt, got %+v", got)
	}
	// Remote source with explicit matching rule: enforced!
	if got := p.EvaluateEdge("hl/hl-soc-sdk/strict", "//app/ui"); len(got) != 1 || got[0].Rule != "remote-explicit" {
		t.Fatalf("remote explicit rule not enforced: %+v", got)
	}
	if got := p.EvaluateEdge("hl/hl-soc-sdk/strict", "//core/log"); len(got) != 0 {
		t.Fatalf("remote explicit deny-only rule should allow non-denied: %+v", got)
	}
	// Root package // matches //....
	if got := p.EvaluateEdge("//", "//core/log"); len(got) != 0 {
		t.Fatalf("root // should match //... rule: %+v", got)
	}

	// Default deny with no matching rule for local source.
	denyOnlyDir := writeTempManifest(t, `{"visibility": {"default": "deny", "rules": []}}`)
	dm, _, err := LoadManifest(denyOnlyDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := dm.Visibility.EvaluateEdge("//app", "//lib"); len(got) != 1 || got[0].Rule != "default" {
		t.Fatalf("local source with default:deny should fail with rule=default, got %+v", got)
	}
	if got := dm.Visibility.EvaluateEdge("vendor/sdk/a", "vendor/sdk/b"); len(got) != 0 {
		t.Fatalf("remote source with default:deny and empty rules should be exempt, got %+v", got)
	}

	// Default allow with no matching rule for local source.
	allowOnlyDir := writeTempManifest(t, `{"visibility": {"default": "allow"}}`)
	am, _, err := LoadManifest(allowOnlyDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := am.Visibility.EvaluateEdge("//app", "//lib"); len(got) != 0 {
		t.Fatalf("default:allow should allow unmatched local edge, got %+v", got)
	}
}
