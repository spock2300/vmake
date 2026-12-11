package build

import "github.com/spock2300/vmake/pkg/api"

// cxxLinkSourceRule is the C++-link walk's dependency gate: a dependency only
// contributes its sources to the consumer's C++ decision when it is linkable,
// not prebuilt, is a static archive or object, and the consumer's kind can
// absorb it.
func cxxLinkSourceRule(consumerKind, depKind api.TargetKind, dep *api.Target) bool {
	if dep == nil || !dep.IsLinkable() || dep.Prebuilt() != "" {
		return false
	}
	if depKind != api.TargetStatic && depKind != api.TargetObject {
		return false
	}
	if consumerKind == api.TargetObject {
		return false
	}
	if consumerKind == api.TargetStatic && depKind != api.TargetObject {
		return false
	}
	return true
}

// linkArtifactRule is the artifact walk's gate: only linkable targets hand an
// artifact to the consumer's link line.
func linkArtifactRule(dep *api.Target) bool {
	return dep != nil && dep.IsLinkable()
}
