package externalplan

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

const SchemaVersion = 1

type Producer struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
	Digest  string `json:"digest,omitempty"`
}

type Action struct {
	Name      string            `json:"name,omitempty"`
	Command   []string          `json:"command"`
	Env       map[string]string `json:"env,omitempty"`
	WorkDir   string            `json:"workDir,omitempty"`
	Inputs    []string          `json:"inputs,omitempty"`
	Outputs   []string          `json:"outputs,omitempty"`
	Cacheable *bool             `json:"cacheable,omitempty"`
}

type Target struct {
	Name           string            `json:"name"`
	Kind           string            `json:"kind"`
	Sources        []string          `json:"sources,omitempty"`
	Includes       []string          `json:"includes,omitempty"`
	PublicIncludes []string          `json:"publicIncludes,omitempty"`
	Defines        []string          `json:"defines,omitempty"`
	PublicDefines  []string          `json:"publicDefines,omitempty"`
	CFlags         []string          `json:"cflags,omitempty"`
	PublicCFlags   []string          `json:"publicCflags,omitempty"`
	CxxFlags       []string          `json:"cxxflags,omitempty"`
	PublicCxxFlags []string          `json:"publicCxxflags,omitempty"`
	LdFlags        []string          `json:"ldflags,omitempty"`
	PublicLdFlags  []string          `json:"publicLdflags,omitempty"`
	Links          []string          `json:"links,omitempty"`
	PublicLinks    []string          `json:"publicLinks,omitempty"`
	Deps           []string          `json:"deps,omitempty"`
	PrivateDeps    []string          `json:"privateDeps,omitempty"`
	Inputs         []string          `json:"inputs,omitempty"`
	Outputs        []string          `json:"outputs,omitempty"`
	Actions        []Action          `json:"actions,omitempty"`
	Opaque         bool              `json:"opaque,omitempty"`
	Install        bool              `json:"install,omitempty"`
	InstallDir     string            `json:"installDir,omitempty"`
	Provenance     map[string]string `json:"provenance,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

type Plan struct {
	SchemaVersion int      `json:"schemaVersion"`
	Producer      Producer `json:"producer"`
	Targets       []Target `json:"targets"`
}

func Load(path string) (*Plan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read external build plan %s: %w", path, err)
	}
	plan, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("external build plan %s: %w", path, err)
	}
	return plan, nil
}

func Parse(data []byte) (*Plan, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var plan Plan
	if err := dec.Decode(&plan); err != nil {
		return nil, fmt.Errorf("decode external build plan: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("decode external build plan: trailing data")
		}
		return nil, fmt.Errorf("decode external build plan: %w", err)
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	return &plan, nil
}

func (p *Plan) Validate() error {
	if p == nil {
		return fmt.Errorf("plan is nil")
	}
	if p.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schemaVersion %d (supported: %d)", p.SchemaVersion, SchemaVersion)
	}
	if strings.TrimSpace(p.Producer.ID) == "" {
		return fmt.Errorf("producer.id is required")
	}
	if len(p.Targets) == 0 {
		return fmt.Errorf("targets must not be empty")
	}
	seen := make(map[string]bool, len(p.Targets))
	for i := range p.Targets {
		t := &p.Targets[i]
		if err := validateTarget(t); err != nil {
			return fmt.Errorf("target[%d] %q: %w", i, t.Name, err)
		}
		if seen[t.Name] {
			return fmt.Errorf("duplicate target name %q", t.Name)
		}
		seen[t.Name] = true
	}
	return nil
}

func validateTarget(t *Target) error {
	if strings.TrimSpace(t.Name) == "" {
		return fmt.Errorf("name is required")
	}
	if strings.ContainsAny(t.Name, " \t\r\n/:") {
		return fmt.Errorf("invalid target name %q", t.Name)
	}
	switch t.Kind {
	case "binary", "static", "shared", "object", "void":
	default:
		return fmt.Errorf("unsupported kind %q", t.Kind)
	}
	if len(t.Actions) > 0 && len(t.Sources) > 0 {
		return fmt.Errorf("actions cannot be combined with sources")
	}
	if len(t.Actions) > 0 && t.Kind != "void" {
		return fmt.Errorf("action targets must use kind void, got %q", t.Kind)
	}
	if t.Opaque && len(t.Actions) == 0 {
		return fmt.Errorf("opaque target requires actions")
	}
	for _, dep := range append(append([]string{}, t.Deps...), t.PrivateDeps...) {
		if strings.TrimSpace(dep) == "" {
			return fmt.Errorf("dependency must not be empty")
		}
	}
	for field, values := range map[string][]string{
		"sources":        t.Sources,
		"includes":       t.Includes,
		"publicIncludes": t.PublicIncludes,
		"inputs":         t.Inputs,
		"outputs":        t.Outputs,
	} {
		for _, value := range values {
			if err := validateTemplate(field, value, tokenScopePath, tokenCounts{}); err != nil {
				return err
			}
		}
	}
	for j, action := range t.Actions {
		if err := validateAction(action); err != nil {
			return fmt.Errorf("action[%d]: %w", j, err)
		}
	}
	for _, out := range t.Outputs {
		if strings.TrimSpace(out) == "" {
			return fmt.Errorf("output path must not be empty")
		}
	}
	return nil
}

func validateAction(a Action) error {
	if len(a.Command) == 0 || strings.TrimSpace(a.Command[0]) == "" {
		return fmt.Errorf("command is required")
	}
	if len(a.Outputs) == 0 {
		return fmt.Errorf("outputs are required")
	}
	for _, out := range a.Outputs {
		if strings.TrimSpace(out) == "" {
			return fmt.Errorf("output path must not be empty")
		}
	}
	switch a.WorkDir {
	case "", "build", "source":
	default:
		return fmt.Errorf("unsupported workDir %q (use build or source)", a.WorkDir)
	}
	counts := tokenCounts{inputs: len(a.Inputs), outputs: len(a.Outputs)}
	for _, value := range a.Inputs {
		if err := validateTemplate("inputs", value, tokenScopeAction, counts); err != nil {
			return err
		}
	}
	for _, value := range a.Outputs {
		if err := validateTemplate("outputs", value, tokenScopeAction, counts); err != nil {
			return err
		}
	}
	for _, value := range a.Command {
		if err := validateTemplate("command", value, tokenScopeAction, counts); err != nil {
			return err
		}
	}
	keys := make([]string, 0, len(a.Env))
	for key := range a.Env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := validateTemplate("env."+key, a.Env[key], tokenScopeAction, counts); err != nil {
			return err
		}
	}
	return nil
}

// IsCacheable reports whether the action may reuse its incremental record.
func (a Action) IsCacheable() bool {
	return a.Cacheable == nil || *a.Cacheable
}
