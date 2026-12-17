package api

import (
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/externalplan"
)

func SnapshotTarget(target *Target) *Target {
	copy := *target
	copy.files = slices.Clone(target.files)
	copy.excludeFiles = slices.Clone(target.excludeFiles)
	copy.includes = slices.Clone(target.includes)
	copy.publicIncludes = slices.Clone(target.publicIncludes)
	copy.defines = slices.Clone(target.defines)
	copy.publicDefines = slices.Clone(target.publicDefines)
	copy.links = slices.Clone(target.links)
	copy.publicLinks = slices.Clone(target.publicLinks)
	copy.providedLibs = slices.Clone(target.providedLibs)
	copy.deps = slices.Clone(target.deps)
	copy.privateDeps = slices.Clone(target.privateDeps)
	copy.objectInputs = slices.Clone(target.objectInputs)
	copy.unitDeps = slices.Clone(target.unitDeps)
	copy.cflags = slices.Clone(target.cflags)
	copy.publicCFlags = slices.Clone(target.publicCFlags)
	copy.cxxflags = slices.Clone(target.cxxflags)
	copy.publicCxxFlags = slices.Clone(target.publicCxxFlags)
	copy.ldflags = slices.Clone(target.ldflags)
	copy.publicLdFlags = slices.Clone(target.publicLdFlags)
	copy.excludeLibs = slices.Clone(target.excludeLibs)
	copy.postLinkDeps = slices.Clone(target.postLinkDeps)
	copy.postLinkOutputs = slices.Clone(target.postLinkOutputs)
	copy.inputs = slices.Clone(target.inputs)
	copy.outputs = slices.Clone(target.outputs)
	copy.genRules = slices.Clone(target.genRules)
	copy.externalActions = cloneExternalActions(target.externalActions)
	copy.postLinks = slices.Clone(target.postLinks)
	for i := range copy.postLinks {
		copy.postLinks[i].Args = slices.Clone(copy.postLinks[i].Args)
	}
	copy.namedOutputs = maps.Clone(target.namedOutputs)
	if target.meta != nil {
		copy.meta = make(map[string]any, len(target.meta))
		for key, val := range target.meta {
			copy.meta[key] = val
		}
	}
	if target.actionInputs != nil {
		copy.actionInputs = make(map[string]any, len(target.actionInputs))
		for key, val := range target.actionInputs {
			cloned, _ := cloneActionInputValue(val)
			copy.actionInputs[key] = cloned
		}
	}
	if target.includeRules != nil {
		copy.includeRules = make(map[string][]string, len(target.includeRules))
		for name, rules := range target.includeRules {
			copy.includeRules[name] = slices.Clone(rules)
		}
	}
	return &copy
}

func cloneExternalActions(actions []externalplan.Action) []externalplan.Action {
	if len(actions) == 0 {
		return nil
	}
	out := make([]externalplan.Action, len(actions))
	for i, action := range actions {
		out[i] = action
		out[i].Command = slices.Clone(action.Command)
		out[i].Env = maps.Clone(action.Env)
		out[i].Inputs = slices.Clone(action.Inputs)
		out[i].Outputs = slices.Clone(action.Outputs)
		if action.Cacheable != nil {
			value := *action.Cacheable
			out[i].Cacheable = &value
		}
	}
	return out
}
