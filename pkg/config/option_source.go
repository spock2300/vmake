package config

import "strings"

// FormatOptionSource renders the public provenance label for one resolved
// option, appending the owning package when it differs from the reader.
func FormatOptionSource(resolved ResolvedOption, pkg string) string {
	source := string(resolved.Provenance)
	if resolved.Owner != "" && resolved.Owner != pkg {
		return source + ":" + resolved.Owner
	}
	return source
}

// OptionSource looks up the provenance label for a bare or package:option
// reference using this immutable effective configuration snapshot. canonical
// maps a package reference written relative to pkg into its canonical ID.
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
