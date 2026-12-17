package config

import "strings"

func FormatOptionSource(resolved ResolvedOption, pkg string) string {
	source := string(resolved.Provenance)
	if resolved.Owner != "" && resolved.Owner != pkg {
		return source + ":" + resolved.Owner
	}
	return source
}

func (ec *EffectiveConfig) OptionSource(pkg, raw string, canonical func(string) string) string {
	name := strings.TrimSpace(raw)
	if name == "" || ec == nil {
		return ""
	}
	if ref, opt, ok := strings.Cut(name, ":"); ok {
		target := ref
		if canonical != nil {
			target = canonical(ref)
		}
		if resolved, found := ec.PackageOption(target, opt); found {
			return FormatOptionSource(resolved, pkg)
		}
		if resolved, found := ec.GlobalOption(opt); found {
			return FormatOptionSource(resolved, pkg)
		}
		return ""
	}
	if resolved, found := ec.PackageOption(pkg, name); found {
		return FormatOptionSource(resolved, pkg)
	}
	if resolved, found := ec.GlobalOption(name); found {
		return FormatOptionSource(resolved, pkg)
	}
	return ""
}
