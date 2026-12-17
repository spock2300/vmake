package api

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type Version struct {
	Major int
	Minor int
	Patch int
	Pre   string
}

type Constraint struct {
	Op      string
	Version Version
}

var (
	semverPattern     = regexp.MustCompile(`^v?(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:-(.+))?$`)
	constraintPattern = regexp.MustCompile(`^(>=|<=|>|<|=|~)?\s*(.+)$`)
)

func ParseVersion(s string) (Version, bool) {
	matches := semverPattern.FindStringSubmatch(s)
	if matches == nil {
		return Version{}, false
	}

	v := Version{}
	v.Major, _ = strconv.Atoi(matches[1])
	if matches[2] != "" {
		v.Minor, _ = strconv.Atoi(matches[2])
	}
	if matches[3] != "" {
		v.Patch, _ = strconv.Atoi(matches[3])
	}
	if len(matches) > 4 && matches[4] != "" {
		v.Pre = matches[4]
	}

	return v, true
}

func (v Version) Compare(other Version) int {
	if v.Major != other.Major {
		return v.Major - other.Major
	}
	if v.Minor != other.Minor {
		return v.Minor - other.Minor
	}
	if v.Patch != other.Patch {
		return v.Patch - other.Patch
	}
	if v.Pre != "" && other.Pre == "" {
		return -1
	}
	if v.Pre == "" && other.Pre != "" {
		return 1
	}
	return comparePreIdentifiers(v.Pre, other.Pre)
}

func comparePreIdentifiers(a, b string) int {
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	for i := 0; i < len(aParts) && i < len(bParts); i++ {
		aNum, aIsNum := strconv.Atoi(aParts[i])
		bNum, bIsNum := strconv.Atoi(bParts[i])
		if aIsNum == nil && bIsNum == nil {
			if aNum != bNum {
				return aNum - bNum
			}
			continue
		}
		if aIsNum != nil && bIsNum == nil {
			return 1
		}
		if aIsNum == nil && bIsNum != nil {
			return -1
		}
		if cmp := strings.Compare(aParts[i], bParts[i]); cmp != 0 {
			return cmp
		}
	}
	return len(aParts) - len(bParts)
}

func (v Version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

func ParseConstraint(s string) (Constraint, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "*" {
		return Constraint{Op: ">=", Version: Version{0, 0, 0, ""}}, true
	}

	matches := constraintPattern.FindStringSubmatch(s)
	if matches == nil {
		return Constraint{}, false
	}

	op := matches[1]
	if op == "" {
		op = ">="
	}

	version, ok := ParseVersion(matches[2])
	if !ok {
		return Constraint{}, false
	}

	return Constraint{Op: op, Version: version}, true
}

func (c Constraint) Match(v Version) bool {
	cmp := v.Compare(c.Version)
	switch c.Op {
	case ">=", ">":
		if cmp < 0 || (c.Op == ">" && cmp == 0) {
			return false
		}
		return c.Version.Major == 0 || v.Major == c.Version.Major
	case "<=":
		return cmp <= 0
	case "<":
		return cmp < 0
	case "=":
		return cmp == 0
	case "~":
		return v.Major == c.Version.Major && v.Minor == c.Version.Minor && cmp >= 0
	}
	return false
}

func prereleaseAllowed(v Version, constraints []Constraint) bool {
	if v.Pre == "" {
		return true
	}
	for _, c := range constraints {
		a := c.Version
		if a.Pre != "" && a.Major == v.Major && a.Minor == v.Minor && a.Patch == v.Patch {
			return true
		}
	}
	return false
}

func matchConstraints(available []string, constraints []Constraint) (string, bool) {
	best := ""
	var bestV Version
	have := false
	for _, s := range available {
		v, ok := ParseVersion(s)
		if !ok || !prereleaseAllowed(v, constraints) {
			continue
		}
		matched := true
		for _, c := range constraints {
			if !c.Match(v) {
				matched = false
				break
			}
		}
		if matched && (!have || v.Compare(bestV) > 0) {
			best, bestV, have = s, v, true
		}
	}
	return best, have
}

func MatchVersion(available []string, constraint string) (string, bool) {
	c, ok := ParseConstraint(constraint)
	if !ok {
		return "", false
	}
	return matchConstraints(available, []Constraint{c})
}
