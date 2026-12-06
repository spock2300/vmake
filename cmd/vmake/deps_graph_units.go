package main

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/pipeline"
)

type depsWhyUnit struct {
	Name string `json:"name"`
	pipeline.WhyResult
}

func inspectOverridesToEphemeral(overrides []inspectOverride) []pipeline.EphemeralOverride {
	out := make([]pipeline.EphemeralOverride, len(overrides))
	for i, o := range overrides {
		out[i] = pipeline.EphemeralOverride{Unit: o.unitName, Pkg: o.pkgName, Opt: o.optName, Raw: o.raw}
	}
	return out
}

func splitUnitQuery(raw string) (query, unitName string, err error) {
	query = strings.TrimSpace(raw)
	if !strings.HasPrefix(query, "@") {
		return query, "", nil
	}
	unitName, query, ok := strings.Cut(strings.TrimPrefix(query, "@"), ":")
	if !ok || unitName == "" || query == "" {
		return "", "", fmt.Errorf("invalid unit-qualified query %q (expected @<unit>:<pkg|pkg:target>)", raw)
	}
	if err := config.ValidateUnitName(unitName); err != nil {
		return "", "", err
	}
	return query, unitName, nil
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func depsGraphFacts(view *depsInspection) (pipeline.GraphFacts, error) {
	if view.Multi == nil {
		return view.Inspection.GraphFacts(), nil
	}
	return multiUnitGraphFacts(view.Multi)
}

func multiUnitGraphFacts(mu *pipeline.MultiUnitInspection) (pipeline.GraphFacts, error) {
	facts := pipeline.GraphFacts{Needed: pipeline.NeededSet{}}
	for _, u := range mu.Units {
		if u.GraphErr != nil {
			return facts, u.GraphErr
		}
		if u.Graph == nil {
			continue
		}
		f := u.Graph.Facts()
		prefix := "@" + u.Name + ":"
		for _, n := range f.Roots {
			facts.Roots = append(facts.Roots, prefix+n)
		}
		for _, n := range f.Packages {
			facts.Packages = append(facts.Packages, prefix+n)
			if f.Needed[n] {
				facts.Needed[prefix+n] = true
			}
		}
		for _, e := range f.PackageEdges {
			facts.PackageEdges = append(facts.PackageEdges, pipeline.PackageEdge{
				From: prefix + e.From, To: prefix + e.To, Kinds: e.Kinds, Via: e.Via,
			})
		}
		for _, n := range f.Targets {
			facts.Targets = append(facts.Targets, prefix+n)
		}
		for _, e := range f.TargetEdges {
			facts.TargetEdges = append(facts.TargetEdges, pipeline.TargetEdge{From: prefix + e.From, To: prefix + e.To})
		}
		for _, iss := range f.Issues {
			if iss.Package != "" {
				iss.Package = prefix + iss.Package
			}
			if iss.Target != "" {
				iss.Target = prefix + iss.Target
			}
			facts.Issues = append(facts.Issues, iss)
		}
	}
	sort.Strings(facts.Roots)
	sort.Strings(facts.Packages)
	sort.Strings(facts.Targets)
	sort.Slice(facts.PackageEdges, func(i, j int) bool {
		if facts.PackageEdges[i].From != facts.PackageEdges[j].From {
			return facts.PackageEdges[i].From < facts.PackageEdges[j].From
		}
		return facts.PackageEdges[i].To < facts.PackageEdges[j].To
	})
	sort.Slice(facts.TargetEdges, func(i, j int) bool {
		if facts.TargetEdges[i].From != facts.TargetEdges[j].From {
			return facts.TargetEdges[i].From < facts.TargetEdges[j].From
		}
		return facts.TargetEdges[i].To < facts.TargetEdges[j].To
	})
	sort.SliceStable(facts.Issues, func(i, j int) bool {
		return facts.Issues[i].Message < facts.Issues[j].Message
	})
	return facts, nil
}

func multiUnitNames(mu *pipeline.MultiUnitInspection) []string {
	names := make([]string, 0, len(mu.Units))
	for _, u := range mu.Units {
		names = append(names, u.Name)
	}
	return names
}

func warnMultiUnitTargetDeclareIssues(w io.Writer, mu *pipeline.MultiUnitInspection) {
	for _, u := range mu.Units {
		facts := u.Inspection.GraphFacts()
		for _, iss := range facts.Issues {
			if iss.Kind != "target-declare" || !facts.Needed.Has(iss.Package) {
				continue
			}
			fmt.Fprintf(w, "Warning: unit %s: %s\n", u.Name, iss.Message)
		}
	}
}

func multiUnitWhy(mu *pipeline.MultiUnitInspection, query string, allPaths bool) ([]depsWhyUnit, error) {
	results := make([]depsWhyUnit, 0, len(mu.Units))
	for _, u := range mu.Units {
		if u.GraphErr != nil {
			return nil, u.GraphErr
		}
		res := pipeline.WhyQuery(u.Ctx, u.Graph, query, allPaths)
		results = append(results, depsWhyUnit{Name: u.Name, WhyResult: prefixWhyResult(*res, u.Name)})
	}
	return results, nil
}

func prefixWhyResult(res pipeline.WhyResult, unit string) pipeline.WhyResult {
	prefix := "@" + unit + ":"
	res.Query = prefix + res.Query
	paths := make([][]string, len(res.Paths))
	for i, path := range res.Paths {
		paths[i] = make([]string, len(path))
		for j, node := range path {
			paths[i][j] = prefix + node
		}
	}
	res.Paths = paths
	steps := make([][]pipeline.WhyStep, len(res.Steps))
	for i, step := range res.Steps {
		steps[i] = make([]pipeline.WhyStep, len(step))
		for j, s := range step {
			steps[i][j] = pipeline.WhyStep{From: prefix + s.From, To: prefix + s.To, Via: s.Via}
		}
	}
	res.Steps = steps
	return res
}

func renderMultiUnitWhy(w, warn io.Writer, jsonOut bool, mu *pipeline.MultiUnitInspection, results []depsWhyUnit, query string) error {
	if jsonOut {
		merged := pipeline.WhyResult{Query: query}
		var issues []pipeline.GraphIssue
		for _, u := range mu.Units {
			issues = append(issues, u.Inspection.GraphFacts().Issues...)
		}
		for _, r := range results {
			merged.Exists = merged.Exists || r.Exists
			merged.Needed = merged.Needed || r.Needed
			merged.IsRoot = merged.IsRoot || r.IsRoot
			merged.Paths = append(merged.Paths, r.Paths...)
			merged.Steps = append(merged.Steps, r.Steps...)
			if merged.Kind == "" {
				merged.Kind = r.Kind
			}
		}
		if !merged.Exists {
			merged.Reason = fmt.Sprintf("%s was not found in any active build unit", query)
		}
		env := &depsWhyEnvelope{
			SchemaVersion: 1,
			Command:       "deps why",
			Query:         merged.Query,
			Kind:          merged.Kind,
			Exists:        merged.Exists,
			Needed:        merged.Needed,
			IsRoot:        merged.IsRoot,
			Paths:         merged.Paths,
			Steps:         merged.Steps,
			Reason:        merged.Reason,
			Issues:        issues,
			Units:         results,
		}
		if err := writeDepsJSON(w, env); err != nil {
			return err
		}
		if !merged.Exists {
			return errors.New(merged.Reason)
		}
		return nil
	}
	warnMultiUnitTargetDeclareIssues(warn, mu)
	var chosen []int
	for i := range results {
		if results[i].Needed || results[i].IsRoot {
			chosen = append(chosen, i)
		}
	}
	if len(chosen) == 0 {
		for i := range results {
			if results[i].Exists {
				chosen = append(chosen, i)
				break
			}
		}
	}
	if len(chosen) == 0 {
		return fmt.Errorf("%s was not found in any active build unit", query)
	}
	for i, idx := range chosen {
		if i > 0 {
			fmt.Fprintln(w)
		}
		renderDepsWhy(w, &results[idx].WhyResult)
	}
	return nil
}
