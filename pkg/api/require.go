package api

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/issue"
)

type RequireInfo struct{ Name string }

type requirement struct {
	condition Condition
	branch    string
	deps      []RequireInfo
}
type Requires struct {
	declarations []requirement
	sealed       bool
}

func (r *Requires) prepareWrite(op string) {
	if r.sealed {
		fatalScript("", op, "declare package dependencies in Main or OnPackage, before discovery")
	}
	r.declarations = slices.Clip(r.declarations)
}

func (r *Requires) Add(deps ...any) { r.declare("", "", Condition{}, "", deps...) }
func (r *Requires) declare(owner, op string, c Condition, branch string, deps ...any) {
	r.prepareWrite(op)
	d := requirement{condition: c, branch: branch}
	for _, dep := range flattenAny(deps) {
		if dep == "" {
			continue
		}
		if op != "" {
			if err := ValidatePackageRef(dep); err != nil {
				fatalScript(owner, op, "%v", err)
			}
		}
		d.deps = append(d.deps, RequireInfo{Name: dep})
	}
	r.declarations = append(r.declarations, d)
}
func (r *Requires) Get() []RequireInfo {
	var deps []RequireInfo
	for _, d := range r.declarations {
		deps = append(deps, d.deps...)
	}
	return deps
}
func (r *Requires) AddInfos(infos ...RequireInfo) {
	r.prepareWrite("AddInfos")
	r.declarations = append(r.declarations, requirement{deps: slices.Clone(infos)})
}
func (r *Requires) Reset() {
	r.prepareWrite("Reset")
	r.declarations = nil
}

func BindVisitRequires(p *Package, visit func(string, Condition, string)) {
	if p == nil {
		return
	}
	for _, d := range p.requires.declarations {
		for _, dep := range d.deps {
			visit(dep.Name, d.condition, d.branch)
		}
	}
}

type BindConditionResult struct {
	Op       string
	Option   string
	Values   []any
	Children []Condition
	Matched  bool
}

func BindCondition(c Condition, values map[string]any, opts map[string]*Option) (BindConditionResult, error) {
	hit, err := c.matches(values, opts)
	return BindConditionResult{
		Op:       string(c.op),
		Option:   c.option,
		Values:   slices.Clone(c.values),
		Children: slices.Clone(c.children),
		Matched:  hit,
	}, err
}

func BindActiveRequires(p *Package, values map[string]any, opts map[string]*Option) ([]RequireInfo, error) {
	return activeRequiresList(p.requires.declarations, values, opts)
}

func BindActiveSourceRequires(p *Package, values map[string]any, opts map[string]*Option) ([]RequireInfo, error) {
	return activeRequiresList(p.sourceRequires.declarations, values, opts)
}

func activeRequiresList(decls []requirement, values map[string]any, opts map[string]*Option) ([]RequireInfo, error) {
	var deps []RequireInfo
	for _, d := range decls {
		hit, err := d.condition.matches(values, opts)
		if err != nil {
			return nil, err
		}
		if hit {
			deps = append(deps, d.deps...)
		}
	}
	return deps, nil
}

func CheckCycle(path []string, current string) error {
	for i, p := range path {
		if p == current {
			return fmt.Errorf("%w: %s -> %s", issue.ErrCircularDependency, strings.Join(path[i:], " -> "), current)
		}
	}
	return nil
}
