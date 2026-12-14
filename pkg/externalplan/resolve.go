package externalplan

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Paths supplies the three roots used by plan tokens. BuildDir may be the
// internal build-dir placeholder when a plan is resolved for inspection, so
// BuildDirReady records whether WorkDir can really resolve to a build tree.
type Paths struct {
	PlanDir       string
	SourceDir     string
	BuildDir      string
	BuildDirReady bool
}

type tokenKind uint8

const (
	tokenSource tokenKind = iota + 1
	tokenBuild
	tokenPlan
	tokenInput
	tokenOutput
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
		kind := map[string]tokenKind{"source": tokenSource, "build": tokenBuild, "plan": tokenPlan}[base]
		return resolvedToken{kind: kind}, nil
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
	switch tok.kind {
	case tokenSource:
		return "source"
	case tokenBuild:
		return "build"
	case tokenPlan:
		return "plan"
	case tokenInput:
		return "input:" + strconv.Itoa(tok.index)
	case tokenOutput:
		if tok.index < 0 {
			return "output"
		}
		return "output:" + strconv.Itoa(tok.index)
	default:
		return "unknown"
	}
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

func pathTokenValues(paths Paths) map[tokenKind]string {
	return map[tokenKind]string{
		tokenSource: paths.SourceDir,
		tokenBuild:  paths.BuildDir,
		tokenPlan:   paths.PlanDir,
	}
}

func pathTokenLookup(paths Paths, tok resolvedToken) (string, error) {
	switch tok.kind {
	case tokenSource:
		if paths.SourceDir == "" {
			return "", fmt.Errorf("token {source} requires a source directory")
		}
		return paths.SourceDir, nil
	case tokenBuild:
		if paths.BuildDir == "" {
			return "", fmt.Errorf("token {build} requires a build directory")
		}
		return paths.BuildDir, nil
	case tokenPlan:
		if paths.PlanDir == "" {
			return "", fmt.Errorf("token {plan} requires a plan directory")
		}
		return paths.PlanDir, nil
	default:
		return "", fmt.Errorf("token {%s} is not a path token", tokenDisplay(tok))
	}
}

func resolvePathTemplate(field, raw, base string, paths Paths, resolveDynamic tokenResolver) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	leadingToken := strings.HasPrefix(raw, "{") && strings.IndexByte(raw, '}') > 0
	resolve := func(tok resolvedToken) (string, error) {
		switch tok.kind {
		case tokenSource, tokenBuild, tokenPlan:
			return pathTokenLookup(paths, tok)
		default:
			return resolveDynamic(tok)
		}
	}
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
		return filepath.Clean(filepath.FromSlash(expanded)), nil
	}
	return filepath.Clean(filepath.Join(base, filepath.FromSlash(expanded))), nil
}

// Resolve validates p and returns a copy whose paths, action inputs/outputs,
// commands and environment have all plan tokens expanded.
func (p *Plan) Resolve(paths Paths) (*Plan, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	out := &Plan{
		SchemaVersion: p.SchemaVersion,
		Producer:      p.Producer,
		Targets:       make([]Target, len(p.Targets)),
	}
	for i, target := range p.Targets {
		resolved, err := resolveTarget(target, paths)
		if err != nil {
			return nil, fmt.Errorf("target[%d] %q: %w", i, target.Name, err)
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

	outputBase := paths.BuildDir
	if outputBase == "" {
		outputBase = paths.PlanDir
	}
	resolveList := func(field string, values []string, base string) ([]string, error) {
		out := make([]string, len(values))
		for i, raw := range values {
			resolved, err := resolvePathTemplate(field, raw, base, paths, nil)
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
	targetOutputs, err := resolveList("outputs", t.Outputs, outputBase)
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
	paths       Paths
	rawInputs   []string
	rawOutputs  []string
	inputs      []string
	outputs     []string
	inputState  []uint8
	outputState []uint8
	inputErr    []error
	outputErr   []error
	counts      tokenCounts
}

func (r *actionResolver) lookup(tok resolvedToken) (string, error) {
	switch tok.kind {
	case tokenSource, tokenBuild, tokenPlan:
		return pathTokenLookup(r.paths, tok)
	case tokenInput:
		return r.input(tok.index)
	case tokenOutput:
		index := tok.index
		if index < 0 {
			index = 0
		}
		return r.output(index)
	default:
		return "", fmt.Errorf("unknown token {%s}", tokenDisplay(tok))
	}
}

func (r *actionResolver) input(index int) (string, error) {
	if index < 0 || index >= len(r.rawInputs) {
		return "", fmt.Errorf("input index %d out of range", index)
	}
	if r.inputState[index] == 2 {
		return r.inputs[index], r.inputErr[index]
	}
	if r.inputState[index] == 1 {
		return "", fmt.Errorf("circular token reference involving input %d", index)
	}
	r.inputState[index] = 1
	resolved, err := resolvePathTemplate("inputs", r.rawInputs[index], r.paths.PlanDir, r.paths, r.lookup)
	if err != nil {
		err = fmt.Errorf("input[%d]: %w", index, err)
	}
	r.inputs[index], r.inputErr[index], r.inputState[index] = resolved, err, 2
	return resolved, err
}

func (r *actionResolver) output(index int) (string, error) {
	if index < 0 || index >= len(r.rawOutputs) {
		return "", fmt.Errorf("output index %d out of range", index)
	}
	if r.outputState[index] == 2 {
		return r.outputs[index], r.outputErr[index]
	}
	if r.outputState[index] == 1 {
		return "", fmt.Errorf("circular token reference involving output %d", index)
	}
	r.outputState[index] = 1
	outputBase := r.paths.BuildDir
	if outputBase == "" {
		outputBase = r.paths.PlanDir
	}
	resolved, err := resolvePathTemplate("outputs", r.rawOutputs[index], outputBase, r.paths, r.lookup)
	if err != nil {
		err = fmt.Errorf("output[%d]: %w", index, err)
	}
	r.outputs[index], r.outputErr[index], r.outputState[index] = resolved, err, 2
	return resolved, err
}

func resolveAction(action Action, paths Paths) (Action, error) {
	ra := action
	ra.Command = cloneStrings(action.Command)
	ra.Env = cloneMap(action.Env)
	ra.Inputs = cloneStrings(action.Inputs)
	ra.Outputs = cloneStrings(action.Outputs)
	counts := tokenCounts{inputs: len(action.Inputs), outputs: len(action.Outputs)}
	resolver := &actionResolver{
		paths:       paths,
		rawInputs:   action.Inputs,
		rawOutputs:  action.Outputs,
		inputs:      make([]string, len(action.Inputs)),
		outputs:     make([]string, len(action.Outputs)),
		inputState:  make([]uint8, len(action.Inputs)),
		outputState: make([]uint8, len(action.Outputs)),
		inputErr:    make([]error, len(action.Inputs)),
		outputErr:   make([]error, len(action.Outputs)),
		counts:      counts,
	}
	for i := range action.Inputs {
		if _, err := resolver.input(i); err != nil {
			return Action{}, err
		}
	}
	for i := range action.Outputs {
		if _, err := resolver.output(i); err != nil {
			return Action{}, err
		}
	}
	ra.Inputs = cloneStrings(resolver.inputs)
	ra.Outputs = cloneStrings(resolver.outputs)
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
