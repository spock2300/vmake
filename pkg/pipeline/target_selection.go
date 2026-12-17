package pipeline

import (
	"fmt"

	"github.com/spock2300/vmake/pkg/build"
)

type unitClosures struct {
	Build   build.TargetClosure
	Install build.TargetClosure
}

func targetFilterForOptions(opts BuildOptions) build.TargetFilter {
	return build.TargetFilter{Packages: opts.Packages, Targets: opts.Targets}
}

func selectUnitClosures(unitOrder []string, graphs map[string]*build.BuildGraph, includeTests bool, filter build.TargetFilter) (map[string]unitClosures, error) {
	if filter.Empty() {
		buildClosures := resolveUnitClosures(unitOrder, graphs, includeTests)
		installClosures := resolveUnitClosures(unitOrder, graphs, false)
		return pairClosures(unitOrder, buildClosures, installClosures), nil
	}
	selection, err := filter.Selection()
	if err != nil {
		return nil, err
	}
	baseBuild := resolveUnitClosures(unitOrder, graphs, includeTests)
	baseInstall := resolveUnitClosures(unitOrder, graphs, false)
	buildRoots := make(map[string][]string, len(unitOrder))
	installRoots := make(map[string][]string, len(unitOrder))
	for _, unit := range unitOrder {
		graph := graphs[unit]
		base := baseBuild[unit]
		if graph == nil {
			continue
		}
		buildRoots[unit] = selection.Match(graph, base)
		for _, fullName := range buildRoots[unit] {
			if baseInstall[unit].Active[fullName] {
				installRoots[unit] = append(installRoots[unit], fullName)
			}
		}
	}
	if err := selection.Validate(); err != nil {
		return nil, err
	}
	buildClosures, err := filteredUnitClosures(unitOrder, graphs, baseBuild, buildRoots)
	if err != nil {
		return nil, err
	}
	installClosures, err := filteredUnitClosures(unitOrder, graphs, baseInstall, installRoots)
	if err != nil {
		return nil, err
	}
	return pairClosures(unitOrder, buildClosures, installClosures), nil
}

func pairClosures(unitOrder []string, buildClosures, installClosures map[string]build.TargetClosure) map[string]unitClosures {
	out := make(map[string]unitClosures, len(unitOrder))
	for _, unit := range unitOrder {
		out[unit] = unitClosures{Build: buildClosures[unit], Install: installClosures[unit]}
	}
	return out
}

func filteredUnitClosures(unitOrder []string, graphs map[string]*build.BuildGraph, base map[string]build.TargetClosure, selected map[string][]string) (map[string]build.TargetClosure, error) {
	closures := make(map[string]build.TargetClosure, len(unitOrder))
	extras := make(map[string][]string)
	for _, unit := range unitOrder {
		closures[unit] = build.SelectClosure(graphs[unit], base[unit], selected[unit])
	}
	for i := len(unitOrder) - 1; i >= 0; i-- {
		unit := unitOrder[i]
		graph := graphs[unit]
		if len(extras[unit]) > 0 {
			roots := append(append([]string(nil), selected[unit]...), extras[unit]...)
			closures[unit] = build.SelectClosure(graph, base[unit], roots)
		}
		for _, edge := range closures[unit].CrossUnitDeps {
			if edge.Unit == unit {
				continue
			}
			upstreamGraph := graphs[edge.Unit]
			if upstreamGraph == nil {
				return nil, fmt.Errorf("target filter: cross-unit dependency %s:%s targets unknown unit %q", edge.Package, edge.Target, edge.Unit)
			}
			fullName := edge.Package + ":" + edge.Target
			if !base[edge.Unit].Active[fullName] || upstreamGraph.Nodes[fullName] == nil {
				return nil, fmt.Errorf("target filter: cross-unit dependency %s from unit %q is not active in unit %q", fullName, unit, edge.Unit)
			}
			extras[edge.Unit] = appendUniqueString(extras[edge.Unit], fullName)
		}
	}
	for _, unit := range unitOrder {
		if closures[unit].Active == nil {
			closures[unit] = build.TargetClosure{Active: map[string]bool{}, Activation: map[string]build.ActivationKind{}}
		}
	}
	return closures, nil
}

func appendUniqueString(list []string, value string) []string {
	for _, existing := range list {
		if existing == value {
			return list
		}
	}
	return append(list, value)
}
