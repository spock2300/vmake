package externalplan

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Paths struct {
	PlanDir       string
	SourceDir     string
	BuildDir      string
	BuildDirReady bool
}

type tokenKind string

const (
	tokenSource tokenKind = "source"
	tokenBuild  tokenKind = "build"
	tokenPlan   tokenKind = "plan"
	tokenInput  tokenKind = "input"
	tokenOutput tokenKind = "output"
)

type tokenScope uint8

const (
	tokenScopePath tokenScope = 1 << iota
	tokenScopeInput
	tokenScopeOutput
)

const tokenScopeAction = tokenScopePath | tokenScopeInput | tokenScopeOutput

type tokenCounts struct {
	inputs  int
	outputs int
}

type resolvedToken struct {
	kind  tokenKind
	index int
}

const tokenNameChars = "abcdefghijklmnopqrstuvwxyz0123456789_:"

func looksLikeToken(name string) bool {
	if strings.HasPrefix(name, "input:") || strings.HasPrefix(name, "output:") {
		return true
	}
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		if strings.IndexByte(tokenNameChars, name[i]) < 0 {
			return false
		}
	}
	return true
}

func parseTokenName(name string) (resolvedToken, error) {
	base, suffix, indexed := strings.Cut(name, ":")
	switch base {
	case "source", "build", "plan":
		if indexed {
			return resolvedToken{}, fmt.Errorf("unknown token {%s}", name)
		}
		return resolvedToken{kind: tokenKind(base)}, nil
	case "output":
		if !indexed {
			return resolvedToken{kind: tokenOutput, index: -1}, nil
		}
		index, err := parseTokenIndex(suffix)
		if err != nil {
			return resolvedToken{}, fmt.Errorf("unknown token {%s}", name)
		}
		return resolvedToken{kind: tokenOutput, index: index}, nil
	case "input":
		if !indexed {
			return resolvedToken{}, fmt.Errorf("token {input} requires an index")
		}
		index, err := parseTokenIndex(suffix)
		if err != nil {
			return resolvedToken{}, fmt.Errorf("unknown token {%s}", name)
		}
		return resolvedToken{kind: tokenInput, index: index}, nil
	default:
		return resolvedToken{}, fmt.Errorf("unknown token {%s}", name)
	}
}

func parseTokenIndex(raw string) (int, error) {
	if raw == "" {
		return 0, fmt.Errorf("empty index")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, fmt.Errorf("invalid index")
		}
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("invalid index")
	}
	return value, nil
}

func tokenAllowed(tok resolvedToken, scope tokenScope) bool {
	switch tok.kind {
	case tokenSource, tokenBuild, tokenPlan:
		return scope&tokenScopePath != 0
	case tokenInput:
		return scope&tokenScopeInput != 0
	case tokenOutput:
		return scope&tokenScopeOutput != 0
	default:
		return false
	}
}

func tokenDisplay(tok resolvedToken) string {
	if tok.index >= 0 && (tok.kind == tokenInput || tok.kind == tokenOutput) {
		return string(tok.kind) + ":" + strconv.Itoa(tok.index)
	}
	return string(tok.kind)
}

func checkTokenRange(field string, tok resolvedToken, counts tokenCounts) error {
	switch tok.kind {
	case tokenInput:
		if tok.index < 0 || tok.index >= counts.inputs {
			return fmt.Errorf("%s: token {%s} references input %d, but the action has %d inputs", field, tokenDisplay(tok), tok.index, counts.inputs)
		}
	case tokenOutput:
		if tok.index < 0 {
			if counts.outputs == 0 {
				return fmt.Errorf("%s: token {output} requires the action to declare outputs", field)
			}
			return nil
		}
		if tok.index >= counts.outputs {
			return fmt.Errorf("%s: token {%s} references output %d, but the action has %d outputs", field, tokenDisplay(tok), tok.index, counts.outputs)
		}
	}
	return nil
}

func walkTemplate(value string, visit func(start, end int, tok resolvedToken, raw string) error) error {
	for i := 0; i < len(value); {
		if value[i] != '{' {
			i++
			continue
		}
		rel := strings.IndexByte(value[i+1:], '}')
		if rel < 0 {
			break
		}
		end := i + 1 + rel
		name := value[i+1 : end]
		if !looksLikeToken(name) {
			i = end + 1
			continue
		}
		tok, err := parseTokenName(name)
		if err != nil {
			return err
		}
		if err := visit(i, end+1, tok, "{"+name+"}"); err != nil {
			return err
		}
		i = end + 1
	}
	return nil
}

func validateTemplate(field, value string, scope tokenScope, counts tokenCounts) error {
	return walkTemplate(value, func(_, _ int, tok resolvedToken, raw string) error {
		if !tokenAllowed(tok, scope) {
			return fmt.Errorf("%s: token %s is not allowed in this field", field, raw)
		}
		return checkTokenRange(field, tok, counts)
	})
}

type tokenResolver func(tok resolvedToken) (string, error)

func expandTemplate(field, value string, resolve tokenResolver) (string, error) {
	if !strings.ContainsRune(value, '{') {
		return value, nil
	}
	var out strings.Builder
	last := 0
	err := walkTemplate(value, func(start, end int, tok resolvedToken, raw string) error {
		replacement, err := resolve(tok)
		if err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		out.WriteString(value[last:start])
		out.WriteString(replacement)
		last = end
		return nil
	})
	if err != nil {
		return "", err
	}
	if last == 0 {
		return value, nil
	}
	out.WriteString(value[last:])
	return out.String(), nil
}

func (paths Paths) lookup(tok resolvedToken) (string, error) {
	var dir string
	switch tok.kind {
	case tokenSource:
		dir = paths.SourceDir
	case tokenBuild:
		dir = paths.BuildDir
	case tokenPlan:
		dir = paths.PlanDir
	default:
		return "", fmt.Errorf("token {%s} is not a path token", tokenDisplay(tok))
	}
	if dir == "" {
		return "", fmt.Errorf("token {%s} requires a %s directory", tok.kind, tok.kind)
	}
	return dir, nil
}

func resolvePathTemplate(field, raw, base string, resolve tokenResolver) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	leadingToken := strings.HasPrefix(raw, "{") && strings.IndexByte(raw, '}') > 0
	expanded, err := expandTemplate(field, raw, resolve)
	if err != nil {
		return "", err
	}
	if expanded == "" {
		return "", nil
	}
	if leadingToken {
		return filepath.Clean(filepath.FromSlash(expanded)), nil
	}
	if filepath.IsAbs(expanded) {
		return filepath.Clean(expanded), nil
	}
	if base == "" {
		if field == "outputs" {
			return "", fmt.Errorf("relative output %q requires a build directory", raw)
		}
		return filepath.Clean(filepath.FromSlash(expanded)), nil
	}
	return filepath.Clean(filepath.Join(base, filepath.FromSlash(expanded))), nil
}

func (p *Plan) Resolve(paths Paths) (*Plan, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	out := &Plan{
		SchemaVersion: p.SchemaVersion,
		Producer:      p.Producer,
		Targets:       make([]Target, len(p.Targets)),
	}
	owners := make(map[string]string)
	for i, target := range p.Targets {
		resolved, err := resolveTarget(target, paths)
		if err != nil {
			return nil, fmt.Errorf("target[%d] %q: %w", i, target.Name, err)
		}
		for j, action := range resolved.Actions {
			owner := fmt.Sprintf("%s action[%d]", target.Name, j)
			for _, path := range action.Outputs {
				if prev, ok := owners[path]; ok && prev != owner {
					return nil, fmt.Errorf("duplicate action output %q: %s and %s", path, prev, owner)
				}
				owners[path] = owner
			}
		}
		out.Targets[i] = resolved
	}
	return out, nil
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), values...)
}

func cloneMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	out := make(map[string]string, len(values))
	for k, v := range values {
		out[k] = v
	}
	return out
}

func uniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func resolveTarget(t Target, paths Paths) (Target, error) {
	rt := t
	rt.Sources = cloneStrings(t.Sources)
	rt.Includes = cloneStrings(t.Includes)
	rt.PublicIncludes = cloneStrings(t.PublicIncludes)
	rt.Defines = cloneStrings(t.Defines)
	rt.PublicDefines = cloneStrings(t.PublicDefines)
	rt.CFlags = cloneStrings(t.CFlags)
	rt.PublicCFlags = cloneStrings(t.PublicCFlags)
	rt.CxxFlags = cloneStrings(t.CxxFlags)
	rt.PublicCxxFlags = cloneStrings(t.PublicCxxFlags)
	rt.LdFlags = cloneStrings(t.LdFlags)
	rt.PublicLdFlags = cloneStrings(t.PublicLdFlags)
	rt.Links = cloneStrings(t.Links)
	rt.PublicLinks = cloneStrings(t.PublicLinks)
	rt.Deps = cloneStrings(t.Deps)
	rt.PrivateDeps = cloneStrings(t.PrivateDeps)
	rt.Provenance = cloneMap(t.Provenance)
	rt.Metadata = cloneMap(t.Metadata)

	resolveList := func(field string, values []string, base string) ([]string, error) {
		out := make([]string, len(values))
		for i, raw := range values {
			resolved, err := resolvePathTemplate(field, raw, base, paths.lookup)
			if err != nil {
				return nil, err
			}
			out[i] = resolved
		}
		return out, nil
	}
	var err error
	if rt.Sources, err = resolveList("sources", t.Sources, paths.PlanDir); err != nil {
		return Target{}, err
	}
	if rt.Includes, err = resolveList("includes", t.Includes, paths.PlanDir); err != nil {
		return Target{}, err
	}
	if rt.PublicIncludes, err = resolveList("publicIncludes", t.PublicIncludes, paths.PlanDir); err != nil {
		return Target{}, err
	}
	targetInputs, err := resolveList("inputs", t.Inputs, paths.PlanDir)
	if err != nil {
		return Target{}, err
	}
	targetOutputs, err := resolveList("outputs", t.Outputs, paths.BuildDir)
	if err != nil {
		return Target{}, err
	}
	rt.Actions = make([]Action, len(t.Actions))
	var actionInputs, actionOutputs []string
	for i, action := range t.Actions {
		resolved, err := resolveAction(action, paths)
		if err != nil {
			return Target{}, fmt.Errorf("action[%d]: %w", i, err)
		}
		rt.Actions[i] = resolved
		actionInputs = append(actionInputs, resolved.Inputs...)
		actionOutputs = append(actionOutputs, resolved.Outputs...)
	}
	rt.Inputs = uniqueStrings(append(targetInputs, actionInputs...))
	rt.Outputs = uniqueStrings(append(targetOutputs, actionOutputs...))
	return rt, nil
}

type actionResolver struct {
	paths           Paths
	inputs, outputs actionPaths
}

type actionPaths struct {
	kind, base  string
	raw, values []string
	visiting    []bool
}

func newActionPaths(kind, base string, raw []string) actionPaths {
	return actionPaths{kind: kind, base: base, raw: raw, values: make([]string, len(raw)), visiting: make([]bool, len(raw))}
}

func (r *actionResolver) lookup(tok resolvedToken) (string, error) {
	switch tok.kind {
	case tokenInput:
		return r.inputs.resolve(tok.index, r)
	case tokenOutput:
		index := tok.index
		if index < 0 {
			index = 0
		}
		return r.outputs.resolve(index, r)
	default:
		return r.paths.lookup(tok)
	}
}

func (p *actionPaths) resolve(index int, r *actionResolver) (string, error) {
	if index < 0 || index >= len(p.raw) {
		return "", fmt.Errorf("%s index %d out of range", p.kind, index)
	}
	if p.values[index] != "" {
		return p.values[index], nil
	}
	if p.visiting[index] {
		return "", fmt.Errorf("circular token reference involving %s %d", p.kind, index)
	}
	p.visiting[index] = true
	resolved, err := resolvePathTemplate(p.kind+"s", p.raw[index], p.base, r.lookup)
	p.visiting[index] = false
	if err != nil {
		return "", fmt.Errorf("%s[%d]: %w", p.kind, index, err)
	}
	p.values[index] = resolved
	return resolved, nil
}

func resolveAction(action Action, paths Paths) (Action, error) {
	ra := action
	ra.Command = cloneStrings(action.Command)
	ra.Env = cloneMap(action.Env)
	resolver := &actionResolver{paths: paths, inputs: newActionPaths("input", paths.PlanDir, action.Inputs), outputs: newActionPaths("output", paths.BuildDir, action.Outputs)}
	for _, group := range []*actionPaths{&resolver.inputs, &resolver.outputs} {
		for i := range group.raw {
			if _, err := group.resolve(i, resolver); err != nil {
				return Action{}, err
			}
		}
	}
	ra.Inputs = resolver.inputs.values
	ra.Outputs = resolver.outputs.values
	for i, value := range action.Command {
		expanded, err := expandTemplate("command", value, resolver.lookup)
		if err != nil {
			return Action{}, err
		}
		ra.Command[i] = expanded
	}
	keys := make([]string, 0, len(action.Env))
	for key := range action.Env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		expanded, err := expandTemplate("env."+key, action.Env[key], resolver.lookup)
		if err != nil {
			return Action{}, err
		}
		ra.Env[key] = expanded
	}
	switch action.WorkDir {
	case "source":
		ra.WorkDir = paths.SourceDir
	default:
		if !paths.BuildDirReady || paths.BuildDir == "" {
			ra.WorkDir = paths.SourceDir
		} else {
			ra.WorkDir = paths.BuildDir
		}
	}
	return ra, nil
}
