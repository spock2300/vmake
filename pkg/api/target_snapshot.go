package api

import (
	"maps"
	"slices"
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
