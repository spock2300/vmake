package api

import (
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/externalplan"
)

func SnapshotTarget(target *Target) *Target {
	copy := *target
	for _, p := range []*[]string{
		&copy.files, &copy.excludeFiles, &copy.includes, &copy.publicIncludes,
		&copy.defines, &copy.publicDefines, &copy.links, &copy.publicLinks,
		&copy.providedLibs, &copy.deps, &copy.privateDeps, &copy.objectInputs,
		&copy.cflags, &copy.publicCFlags, &copy.cxxflags, &copy.publicCxxFlags,
		&copy.ldflags, &copy.publicLdFlags, &copy.excludeLibs,
		&copy.postLinkDeps, &copy.inputs, &copy.consumedOutputs, &copy.outputs,
	} {
		*p = slices.Clone(*p)
	}
	copy.unitDeps = slices.Clone(target.unitDeps)
	copy.genRules = slices.Clone(target.genRules)
	copy.externalActions = cloneExternalActions(target.externalActions)
	copy.postLinks = slices.Clone(target.postLinks)
	for i := range copy.postLinks {
		copy.postLinks[i].Args = slices.Clone(copy.postLinks[i].Args)
	}
	copy.namedOutputs = maps.Clone(target.namedOutputs)
	copy.meta = maps.Clone(target.meta)
	copy.actionInputs = target.cloneActionInputs()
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
