package pipeline

import (
	"maps"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type Invocation = ResolveParams

func (ctx *RuntimeContext) AllOptions() map[string]map[string]*api.Option {
	if ctx == nil || ctx.facts().options == nil {
		return nil
	}
	out := make(map[string]map[string]*api.Option, len(ctx.facts().options))
	for name, opts := range ctx.facts().options {
		out[name] = api.BindCloneOptions(opts)
	}
	return out
}

func (ctx *RuntimeContext) PackageOptions(pkg string) map[string]*api.Option {
	if ctx == nil || ctx.facts().options == nil {
		return nil
	}
	return api.BindCloneOptions(ctx.facts().options[pkg])
}

// GlobalDefines returns the configuration's macro defines.
func (ctx *RuntimeContext) GlobalDefines() []string {
	if ctx == nil {
		return nil
	}
	return append([]string(nil), ctx.globalMacroDefines...)
}

func (ctx *RuntimeContext) GlobalOptions() map[string]*api.Option {
	if ctx == nil || ctx.facts().globalOptions == nil {
		return nil
	}
	return api.BindCloneOptions(ctx.facts().globalOptions)
}

func (ctx *RuntimeContext) DerivedOptions() map[string]map[string]any {
	if ctx == nil || ctx.derivedOptions == nil {
		return nil
	}
	return config.CloneNestedMap(ctx.derivedOptions)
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
		out[name] = api.BindCloneKConfigs(entries)
	}
	return out
}
