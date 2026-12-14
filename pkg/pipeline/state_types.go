package pipeline

import (
	"maps"

	"github.com/spock2300/vmake/pkg/api"
)

type Invocation = ResolveParams

func (ctx *RuntimeContext) AllOptions() map[string]map[string]*api.Option {
	if ctx == nil || ctx.facts().options == nil {
		return nil
	}
	return cloneOptionMap(ctx.facts().options)
}

func (ctx *RuntimeContext) PackageOptions(pkg string) map[string]*api.Option {
	if ctx == nil || ctx.facts().options == nil {
		return nil
	}
	opts := ctx.facts().options[pkg]
	if opts == nil {
		return nil
	}
	return maps.Clone(opts)
}

// GlobalDefines returns the configuration's macro defines.
func (ctx *RuntimeContext) GlobalDefines() []string {
	if ctx == nil {
		return nil
	}
	return append([]string(nil), ctx.globalMacroDefines...)
}

// GlobalOptions returns the project's global option definitions. Option
// values are shared read-only; the map itself is a copy.
func (ctx *RuntimeContext) GlobalOptions() map[string]*api.Option {
	if ctx == nil || ctx.facts().globalOptions == nil {
		return nil
	}
	return maps.Clone(ctx.facts().globalOptions)
}

func (ctx *RuntimeContext) DerivedOptions() map[string]map[string]any {
	if ctx == nil || ctx.derivedOptions == nil {
		return nil
	}
	return cloneNestedAny(ctx.derivedOptions)
}

// ChipProfiles returns the discovered chip profiles.
func (ctx *RuntimeContext) ChipProfiles() map[string]api.ChipProfile {
	if ctx == nil || ctx.facts().chipProfiles == nil {
		return nil
	}
	return maps.Clone(ctx.facts().chipProfiles)
}

// KConfigs returns the configuration's per-package Kconfig entries.
func (ctx *RuntimeContext) KConfigs() map[string][]*api.KConfigEntry {
	if ctx == nil || ctx.facts().kconfigs == nil {
		return nil
	}
	out := make(map[string][]*api.KConfigEntry, len(ctx.facts().kconfigs))
	for name, entries := range ctx.facts().kconfigs {
		out[name] = append([]*api.KConfigEntry(nil), entries...)
	}
	return out
}

func cloneOptionMap(in map[string]map[string]*api.Option) map[string]map[string]*api.Option {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]*api.Option, len(in))
	for pkg, opts := range in {
		out[pkg] = maps.Clone(opts)
	}
	return out
}

func cloneNestedAny(in map[string]map[string]any) map[string]map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]any, len(in))
	for k, v := range in {
		out[k] = maps.Clone(v)
	}
	return out
}

func cloneNestedString(in map[string]map[string]string) map[string]map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]string, len(in))
	for k, v := range in {
		out[k] = maps.Clone(v)
	}
	return out
}
