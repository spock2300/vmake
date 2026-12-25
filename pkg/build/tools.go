package build

import (
	"context"
	"fmt"
	"runtime"
	"strings"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type ResolvedTools struct {
	CC       string
	CXX      string
	AR       string
	OBJCOPY  string
	SIZE     string
	OBJDUMP  string
	NM       string
	STRIP    string
	identity string
	targetOS string
	env      map[string]string

	CCVersion  string
	CXXVersion string
}

func (t *ResolvedTools) isClangCC() bool {
	return strings.Contains(strings.ToLower(t.CCVersion), "clang version")
}

type ToolDemand uint8

const (
	CompilerTools ToolDemand = iota
	HostCompilerOptional
	NoCompilerTools
)

func PackageToolDemand(host, independent bool) ToolDemand {
	switch {
	case independent:
		return NoCompilerTools
	case host:
		return HostCompilerOptional
	default:
		return CompilerTools
	}
}

func (d ToolDemand) Including(other ToolDemand) ToolDemand { return min(d, other) }

func (d ToolDemand) limitedTo(limit ToolDemand) ToolDemand { return max(d, limit) }

func (d ToolDemand) WithTargets(targets map[string]*api.Target) ToolDemand {
	for _, target := range targets {
		d = d.withTarget(target)
	}
	return d
}

func (d ToolDemand) withTarget(target *api.Target) ToolDemand {
	if d == HostCompilerOptional && target != nil && target.Kind() != api.TargetVoid {
		return CompilerTools
	}
	return d
}

// TargetDemandNode is one declared build target used to compute target-graph
// tool demand.
type TargetDemandNode struct {
	Package             string
	Host                bool
	CompilerIndependent bool
	Target              *api.Target
}

// TargetGraphToolDemands computes per-package tool demands from target nodes
// and the unit default demand after applying graphLimit. It is the single
// demand calculation shared by BuildJob and static readiness.
func TargetGraphToolDemands(nodes []TargetDemandNode, graphLimit ToolDemand) (map[string]ToolDemand, ToolDemand) {
	demands := make(map[string]ToolDemand)
	for _, node := range nodes {
		demand, ok := demands[node.Package]
		if !ok {
			demand = PackageToolDemand(node.Host, node.CompilerIndependent)
		}
		demands[node.Package] = demand.withTarget(node.Target)
	}
	baseDemand := graphLimit
	if len(demands) > 0 {
		graphDemand := NoCompilerTools
		for _, demand := range demands {
			graphDemand = graphDemand.Including(demand)
		}
		baseDemand = graphDemand.limitedTo(graphLimit)
	}
	return demands, baseDemand
}

func (d ToolDemand) Resolve(s *Session, tc *toolchain.Toolchain, platform api.Platform) (*ResolvedTools, error) {
	switch d {
	case NoCompilerTools:
		return &ResolvedTools{
			targetOS: platform.OSOrHost(),
			identity: fmt.Sprintf("no-compiler:%s/%s:%q:%q:%q", runtime.GOOS, runtime.GOARCH, tc.Name, platform.OSOrHost(), platform.Triple),
		}, nil
	case HostCompilerOptional:
		return VoidHostTools(), nil
	}
	return s.ResolveTools(tc, platform)
}

func VoidHostTools() *ResolvedTools {
	return &ResolvedTools{
		targetOS: runtime.GOOS,
		identity: "host:" + runtime.GOOS + "/" + runtime.GOARCH,
	}
}

func (t *ResolvedTools) CCKey() string {
	if t.CC == "" && t.identity != "" {
		return t.identity
	}
	if t.identity != "" {
		return t.CC + "@" + t.identity
	}
	if t.CCVersion == "" {
		return t.CC
	}
	return t.CC + "@" + t.CCVersion
}

func compilerVersion(path string, env map[string]string) (string, error) {
	return compilerVersionContext(context.Background(), path, env)
}

func compilerVersionContext(ctx context.Context, path string, env map[string]string) (string, error) {
	out, err := iexec.RunWithOptions(path, []string{"--version"}, iexec.RunOptions{Quiet: true, Env: env, Context: ctx})
	if err != nil {
		return "", fmt.Errorf("probe %s version: %w", path, err)
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", fmt.Errorf("probe %s version: empty output", path)
	}
	return v, nil
}

func ResolveTools(tc *toolchain.Toolchain, platform api.Platform) (*ResolvedTools, error) {
	return resolveTools(context.Background(), tc, platform)
}

func resolveTools(ctx context.Context, tc *toolchain.Toolchain, platform api.Platform) (*ResolvedTools, error) {
	platform.OS = platform.OSOrHost()
	resolved := &ResolvedTools{
		targetOS: platform.OS,
		env:      tc.CommandEnv(),
	}
	destByName := map[string]*string{
		"CC":      &resolved.CC,
		"CXX":     &resolved.CXX,
		"AR":      &resolved.AR,
		"OBJCOPY": &resolved.OBJCOPY,
		"SIZE":    &resolved.SIZE,
		"OBJDUMP": &resolved.OBJDUMP,
		"NM":      &resolved.NM,
		"STRIP":   &resolved.STRIP,
	}
	valueByName := make(map[string]string, 8)
	for _, entry := range toolchain.BindGateEntries(tc, toolchain.BindGateCompilerTools) {
		valueByName[entry.Name] = *entry.Value
	}
	for _, name := range toolchain.BindCompilerCoreTools() {
		path, err := resolveRequired(tc, valueByName[name], name)
		if err != nil {
			return nil, err
		}
		*destByName[name] = path
	}
	var err error
	if resolved.CCVersion, err = compilerVersionContext(ctx, resolved.CC, resolved.env); err != nil {
		return nil, err
	}
	if resolved.CXXVersion, err = compilerVersionContext(ctx, resolved.CXX, resolved.env); err != nil {
		return nil, err
	}
	for _, name := range toolchain.BindCompilerOptionalTools() {
		configured := valueByName[name]
		if configured == "" {
			continue
		}
		path, err := resolveRequired(tc, configured, name)
		if err != nil {
			return nil, err
		}
		*destByName[name] = path
	}
	digests := make(map[string]string)
	for _, path := range []string{resolved.CC, resolved.CXX, resolved.AR, resolved.OBJCOPY, resolved.SIZE, resolved.OBJDUMP, resolved.NM, resolved.STRIP} {
		if path == "" {
			continue
		}
		if _, ok := digests[path]; ok {
			continue
		}
		hash, err := FileHash(path)
		if err != nil {
			return nil, fmt.Errorf("fingerprint tool %s: %w", path, err)
		}
		digests[path] = hash
	}
	identity, err := digestValue(struct {
		HostOS    string
		HostArch  string
		Toolchain *toolchain.Toolchain
		Resolved  *ResolvedTools
		Platform  api.Platform
		Digests   map[string]string
	}{runtime.GOOS, runtime.GOARCH, tc, resolved, platform, digests})
	if err != nil {
		return nil, fmt.Errorf("toolchain identity: %w", err)
	}
	resolved.identity = identity
	return resolved, nil
}

func (p *toolProfile) incrementalVoidIdentity() (string, error) {
	if p.toolchain == nil {
		return p.toolIdentity(), nil
	}
	if p.voidIdentity != "" {
		return p.voidIdentity, nil
	}
	tc := p.toolchain
	type toolFile struct{ Name, Path, Hash string }
	var files []toolFile
	for _, tool := range []struct{ name, configured string }{{"LD", tc.Tools.LD}, {"RANLIB", tc.Tools.RANLIB}, {"MAKE", tc.Tools.MAKE}} {
		if tool.configured == "" {
			continue
		}
		path, err := toolchain.ResolveToolPath(tool.configured, tc.InstallPath)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", tool.name, err)
		}
		hash, err := FileHash(path)
		if err != nil {
			return "", fmt.Errorf("fingerprint %s %s: %w", tool.name, path, err)
		}
		files = append(files, toolFile{Name: tool.name, Path: path, Hash: hash})
	}
	identity, err := digestValue(struct {
		Compiler string
		Files    []toolFile
	}{p.toolIdentity(), files})
	if err == nil {
		p.voidIdentity = identity
	}
	return identity, err
}

func resolveRequired(tc *toolchain.Toolchain, tool, name string) (string, error) {
	path, err := toolchain.ResolveToolPath(tool, tc.InstallPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve %s: %w", name, err)
	}
	return path, nil
}
