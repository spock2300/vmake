package buildscript

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/pathseg"
	"github.com/spock2300/vmake/pkg/api"
)

const CodeVisibilityConfig = "VMAKE_E_VISIBILITY_CONFIG"

var (
	visibilityTopFields  = []string{"default", "groups", "rules"}
	visibilityRuleFields = []string{"name", "from", "allow", "deny"}
)

type VisibilityConfigError struct {
	Path   string
	Detail string
}

func (e *VisibilityConfigError) Error() string {
	if e.Path != "" {
		return fmt.Sprintf("%s: %s: %s", CodeVisibilityConfig, e.Path, e.Detail)
	}
	return fmt.Sprintf("%s: %s", CodeVisibilityConfig, e.Detail)
}

type VisibilityPolicy struct {
	Default string              `json:"default"`
	Groups  map[string][]string `json:"groups,omitempty"`
	Rules   []VisibilityRule    `json:"rules,omitempty"`
}

type VisibilityRule struct {
	Name     string   `json:"name"`
	From     []string `json:"from"`
	HasAllow bool     `json:"-"`
	Allow    []string `json:"allow,omitempty"`
	Deny     []string `json:"deny,omitempty"`
}

type VisibilityDecision struct {
	Rule   string
	Reason string
}

func decodeVisibilityPolicy(path string, raw json.RawMessage) (*VisibilityPolicy, error) {
	visErr := func(format string, args ...any) error {
		return &VisibilityConfigError{Path: path, Detail: fmt.Sprintf(format, args...)}
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, visErr("visibility must be a JSON object")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, visErr("visibility: %v", err)
	}
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		if !slices.Contains(visibilityTopFields, key) {
			return nil, visErr("visibility: unknown field %q (allowed: %s)", key, strings.Join(visibilityTopFields, ", "))
		}
	}

	defRaw, ok := obj["default"]
	if !ok {
		return nil, visErr("visibility.default is required (must be \"allow\" or \"deny\")")
	}
	defVal, err := decodeStrictJSONString(defRaw)
	if err != nil {
		return nil, visErr("visibility.default must be \"allow\" or \"deny\"")
	}
	if defVal != "allow" && defVal != "deny" {
		return nil, visErr("visibility.default %q is invalid (must be \"allow\" or \"deny\")", defVal)
	}

	policy := &VisibilityPolicy{Default: defVal}

	if groupsRaw, ok := obj["groups"]; ok {
		gTrim := bytes.TrimSpace(groupsRaw)
		if len(gTrim) == 0 || gTrim[0] != '{' {
			return nil, visErr("visibility.groups must be a JSON object")
		}
		var rawGroups map[string]json.RawMessage
		if err := json.Unmarshal(gTrim, &rawGroups); err != nil {
			return nil, visErr("visibility.groups: %v", err)
		}
		policy.Groups = make(map[string][]string, len(rawGroups))
		for _, gName := range slices.Sorted(maps.Keys(rawGroups)) {
			if err := validateVisibilityGroupName(gName); err != nil {
				return nil, visErr("visibility.groups[%q]: %v", gName, err)
			}
			pats, err := decodeStrictJSONStringSlice(rawGroups[gName])
			if err != nil {
				return nil, visErr("visibility.groups[%q]: %v", gName, err)
			}
			for _, pat := range pats {
				if strings.HasPrefix(pat, "group:") {
					return nil, visErr("visibility.groups[%q]: nested group reference %q is not allowed", gName, pat)
				}
				if err := ValidateVisibilityPackagePattern(pat); err != nil {
					return nil, visErr("visibility.groups[%q]: %v", gName, err)
				}
			}
			policy.Groups[gName] = pats
		}
	}

	if rulesRaw, ok := obj["rules"]; ok {
		rTrim := bytes.TrimSpace(rulesRaw)
		if len(rTrim) == 0 || rTrim[0] != '[' {
			return nil, visErr("visibility.rules must be a JSON array")
		}
		var rawRules []json.RawMessage
		if err := json.Unmarshal(rTrim, &rawRules); err != nil {
			return nil, visErr("visibility.rules: %v", err)
		}
		policy.Rules = make([]VisibilityRule, 0, len(rawRules))
		seenNames := make(map[string]bool, len(rawRules))
		for i, ruleRaw := range rawRules {
			ruleTrim := bytes.TrimSpace(ruleRaw)
			if len(ruleTrim) == 0 || ruleTrim[0] != '{' {
				return nil, visErr("visibility.rules[%d] must be a JSON object", i)
			}
			var rObj map[string]json.RawMessage
			if err := json.Unmarshal(ruleTrim, &rObj); err != nil {
				return nil, visErr("visibility.rules[%d]: %v", i, err)
			}
			for _, key := range slices.Sorted(maps.Keys(rObj)) {
				if !slices.Contains(visibilityRuleFields, key) {
					return nil, visErr("visibility.rules[%d]: unknown field %q (allowed: %s)", i, key, strings.Join(visibilityRuleFields, ", "))
				}
			}

			nameRaw, ok := rObj["name"]
			if !ok {
				return nil, visErr("visibility.rules[%d].name is required", i)
			}
			name, err := decodeStrictJSONString(nameRaw)
			if err != nil || strings.TrimSpace(name) == "" {
				return nil, visErr("visibility.rules[%d].name must be a non-empty string", i)
			}
			if seenNames[name] {
				return nil, visErr("visibility.rules[%d].name %q is duplicated", i, name)
			}
			seenNames[name] = true

			fromRaw, ok := rObj["from"]
			if !ok {
				return nil, visErr("visibility.rules[%d] (%q): field \"from\" is required", i, name)
			}
			fromPats, err := decodeStrictJSONStringSlice(fromRaw)
			if err != nil {
				return nil, visErr("visibility.rules[%d] (%q).from: %v", i, name, err)
			}
			if len(fromPats) == 0 {
				return nil, visErr("visibility.rules[%d] (%q).from must not be empty", i, name)
			}
			for _, pat := range fromPats {
				if err := validateVisibilityRulePattern(pat, policy.Groups); err != nil {
					return nil, visErr("visibility.rules[%d] (%q).from: %v", i, name, err)
				}
			}

			rule := VisibilityRule{Name: name, From: fromPats}

			if allowRaw, ok := rObj["allow"]; ok {
				allowPats, err := decodeStrictJSONStringSlice(allowRaw)
				if err != nil {
					return nil, visErr("visibility.rules[%d] (%q).allow: %v", i, name, err)
				}
				for _, pat := range allowPats {
					if err := validateVisibilityRulePattern(pat, policy.Groups); err != nil {
						return nil, visErr("visibility.rules[%d] (%q).allow: %v", i, name, err)
					}
				}
				rule.HasAllow = true
				rule.Allow = allowPats
			}

			if denyRaw, ok := rObj["deny"]; ok {
				denyPats, err := decodeStrictJSONStringSlice(denyRaw)
				if err != nil {
					return nil, visErr("visibility.rules[%d] (%q).deny: %v", i, name, err)
				}
				for _, pat := range denyPats {
					if err := validateVisibilityRulePattern(pat, policy.Groups); err != nil {
						return nil, visErr("visibility.rules[%d] (%q).deny: %v", i, name, err)
					}
				}
				rule.Deny = denyPats
			}

			policy.Rules = append(policy.Rules, rule)
		}
	}

	return policy, nil
}

func decodeStrictJSONString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("must be a string")
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", err
	}
	return s, nil
}

func decodeStrictJSONStringSlice(raw json.RawMessage) ([]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, fmt.Errorf("must be an array of strings")
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return nil, fmt.Errorf("must be an array of strings: %v", err)
	}
	out := make([]string, len(elems))
	for i, elem := range elems {
		s, err := decodeStrictJSONString(elem)
		if err != nil {
			return nil, fmt.Errorf("element %d %v", i, err)
		}
		out[i] = s
	}
	return out, nil
}

func validateVisibilityGroupName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("group name must be non-empty")
	}
	if strings.ContainsAny(name, " \t\r\n:") {
		return fmt.Errorf("invalid group name %q (whitespace and ':' are not allowed)", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid group name %q (control characters are not allowed)", name)
		}
	}
	return nil
}

func validateVisibilityRulePattern(pat string, groups map[string][]string) error {
	if gName, ok := strings.CutPrefix(pat, "group:"); ok {
		if err := validateVisibilityGroupName(gName); err != nil {
			return fmt.Errorf("invalid group reference %q: %v", pat, err)
		}
		if _, defined := groups[gName]; !defined {
			return fmt.Errorf("undefined group %q in pattern %q", gName, pat)
		}
		return nil
	}
	return ValidateVisibilityPackagePattern(pat)
}

func ValidateVisibilityPackagePattern(pat string) error {
	if pat == "" {
		return fmt.Errorf("empty visibility pattern")
	}
	if strings.ContainsAny(pat, " \t\r\n") {
		return fmt.Errorf("invalid visibility pattern %q: whitespace is not allowed", pat)
	}
	if strings.Contains(pat, ":") {
		return fmt.Errorf("invalid visibility pattern %q: target-level patterns are not supported (package patterns only)", pat)
	}
	if strings.ContainsAny(pat, "*@><=~\\") {
		return fmt.Errorf("invalid visibility pattern %q: unsupported wildcard or special character", pat)
	}
	if pat == "..." || pat == "//..." {
		return nil
	}
	if prefix, ok := strings.CutSuffix(pat, "/..."); ok {
		if prefix == "" || prefix == "/" || prefix == "//" {
			return fmt.Errorf("invalid visibility pattern %q", pat)
		}
		if strings.HasPrefix(prefix, "//") {
			if err := api.ValidatePackageRef(prefix); err != nil {
				return fmt.Errorf("invalid visibility pattern %q: %v", pat, err)
			}
			return nil
		}
		if strings.HasPrefix(prefix, "/") || strings.HasSuffix(prefix, "/") || strings.Contains(prefix, "//") {
			return fmt.Errorf("invalid visibility pattern %q: malformed subtree prefix", pat)
		}
		for _, seg := range strings.Split(prefix, "/") {
			if err := pathseg.Validate(seg); err != nil {
				return fmt.Errorf("invalid visibility pattern %q: %v", pat, err)
			}
		}
		return nil
	}
	if strings.Contains(pat, "...") {
		return fmt.Errorf("invalid visibility pattern %q: '...' is only valid as '...', '//...', or '<prefix>/...'", pat)
	}
	if err := api.ValidatePackageRef(pat); err != nil {
		return fmt.Errorf("invalid visibility pattern %q: %v", pat, err)
	}
	return nil
}

func MatchVisibilityPattern(pat, pkgID string) bool {
	if pkgID == "" {
		return false
	}
	if pat == "..." {
		return true
	}
	if pat == "//..." {
		return api.IsLocalPackageID(pkgID)
	}
	if prefix, ok := strings.CutSuffix(pat, "/..."); ok {
		return pkgID == prefix || strings.HasPrefix(pkgID, prefix+"/")
	}
	return pkgID == pat
}

func (p *VisibilityPolicy) Matches(patterns []string, pkgID string) bool {
	if p == nil {
		return false
	}
	for _, pat := range patterns {
		if gName, ok := strings.CutPrefix(pat, "group:"); ok {
			for _, gp := range p.Groups[gName] {
				if MatchVisibilityPattern(gp, pkgID) {
					return true
				}
			}
			continue
		}
		if MatchVisibilityPattern(pat, pkgID) {
			return true
		}
	}
	return false
}

func (p *VisibilityPolicy) EvaluateEdge(fromPkg, toPkg string) []VisibilityDecision {
	if p == nil || fromPkg == "" || toPkg == "" || fromPkg == toPkg {
		return nil
	}
	var matched []VisibilityRule
	for _, rule := range p.Rules {
		if p.Matches(rule.From, fromPkg) {
			matched = append(matched, rule)
		}
	}
	if len(matched) == 0 {
		if !api.IsLocalPackageID(fromPkg) {
			return nil
		}
		if p.Default == "allow" {
			return nil
		}
		return []VisibilityDecision{{
			Rule:   "default",
			Reason: "denied by default visibility policy",
		}}
	}
	var denials []VisibilityDecision
	for _, rule := range matched {
		if p.Matches(rule.Deny, toPkg) {
			denials = append(denials, VisibilityDecision{
				Rule:   rule.Name,
				Reason: fmt.Sprintf("denied by visibility rule %q (deny)", rule.Name),
			})
			continue
		}
		if rule.HasAllow && !p.Matches(rule.Allow, toPkg) {
			denials = append(denials, VisibilityDecision{
				Rule:   rule.Name,
				Reason: fmt.Sprintf("not allowed by visibility rule %q (allow)", rule.Name),
			})
		}
	}
	return denials
}
