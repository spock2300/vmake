package api

import (
	"fmt"
	"strings"
)

type DepRef struct {
	Raw       string
	Unit      string
	Pkg       string
	Target    string
	Wildcard  bool
	Qualified bool
}

func ParseCrossUnitOutputRef(ref string) (*DepRef, error) {
	if !strings.HasPrefix(ref, "@") {
		return nil, nil
	}
	if strings.ContainsAny(ref, " \t\r\n") {
		return nil, fmt.Errorf("invalid cross-unit reference %q: whitespace not allowed", ref)
	}
	rest := ref[1:]
	unit, tail, ok := strings.Cut(rest, ":")
	if !ok || unit == "" || tail == "" {
		return nil, fmt.Errorf("invalid cross-unit reference %q (expected @<unit>:<pkg>:<target>)", ref)
	}
	pkg, target, ok := strings.Cut(tail, ":")
	if !ok || pkg == "" || target == "" || strings.Contains(target, ":") {
		return nil, fmt.Errorf("invalid cross-unit reference %q (expected @<unit>:<pkg>:<target>)", ref)
	}
	if target == "*" {
		return nil, fmt.Errorf("invalid cross-unit reference %q: wildcard target is not allowed", ref)
	}
	if err := ValidatePackageRef(pkg); err != nil {
		return nil, fmt.Errorf("invalid cross-unit reference %q: %w", ref, err)
	}
	return &DepRef{
		Raw:       ref,
		Unit:      unit,
		Pkg:       pkg,
		Target:    target,
		Qualified: true,
	}, nil
}

func ParseDepRef(ref string) (*DepRef, error) {
	if ref == "" {
		return nil, fmt.Errorf("empty dependency reference")
	}
	if strings.HasPrefix(ref, "@") {
		return nil, fmt.Errorf("cross-unit reference %q is not allowed in AddDeps; use UseTargetOutput instead", ref)
	}
	if strings.ContainsAny(ref, " \t\r\n") {
		return nil, fmt.Errorf("invalid dependency reference %q: whitespace not allowed", ref)
	}

	pkg, target, hasTarget := strings.Cut(ref, ":")
	if hasTarget {
		if strings.Contains(pkg, ":") || strings.Contains(target, ":") {
			return nil, fmt.Errorf("invalid dependency reference %q: multiple ':'", ref)
		}
		if target == "" {
			return nil, fmt.Errorf("invalid dependency reference %q: empty target after ':'", ref)
		}
		if pkg == "" {
			if target == "*" {
				return nil, fmt.Errorf("invalid dependency reference %q: wildcard requires a package before ':'", ref)
			}
			return &DepRef{Raw: ref, Pkg: "", Target: target, Qualified: true}, nil
		}
		if err := ValidatePackageRef(pkg); err != nil {
			return nil, fmt.Errorf("invalid dependency reference %q: %w", ref, err)
		}
		return &DepRef{Raw: ref, Pkg: pkg, Target: target, Wildcard: target == "*", Qualified: true}, nil
	}

	if ref == LocalContainerID || strings.HasPrefix(ref, LocalContainerID) || strings.Contains(ref, "/") {
		if err := ValidatePackageRef(ref); err != nil {
			return nil, fmt.Errorf("invalid dependency reference %q: %w", ref, err)
		}
		return &DepRef{Raw: ref, Pkg: ref, Qualified: false}, nil
	}

	return &DepRef{Raw: ref, Pkg: ref, Qualified: false}, nil
}
