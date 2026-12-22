package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	quietpkg "github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/resolver"
)

// inspectionRequest is the project the command inspects plus how quiet the
// preamble should be. Project fields live in projectOptions so the request can
// express everything openProject accepts.
type inspectionRequest struct {
	project         projectOptions
	quiet           bool
	execQuiet       bool
	facts           bool
	units           []string
	includeAll      bool
	includeTargets  bool
	auditBoundaries bool
	configOnly      bool
	staticReadiness bool
	initializeRoot  bool
	quietScripts    bool
	readOnlyInspect *bool
}

type inspectionSession struct {
	ctx     *RuntimeContext
	project *pipeline.ProjectInspection
	restore func()
}

const (
	stageOverride = "override"
	stageOpen     = "open"
	stageInspect  = "inspect"
)

func openFailure(stage string, err error) *pipeline.InspectionFailure {
	if local, ok := errors.AsType[*optionOverrideError](err); ok {
		stage, err = stageOverride, local.err
	} else if override, ok := errors.AsType[*pipeline.OverrideError](err); ok {
		stage, err = stageOverride, override.Err
	}
	kind := pipeline.Classify(err)
	if stage == stageOverride {
		kind = pipeline.FailureUsage
	}
	return &pipeline.InspectionFailure{Kind: kind, Stage: stage, Cause: err}
}

func (app *cliApp) openInspection(req inspectionRequest) (*inspectionSession, *pipeline.InspectionFailure) {
	policy := resolver.LockPolicy{ReadOnlyScripts: true}
	if req.project.policy != nil {
		policy = *req.project.policy
		policy.ReadOnlyScripts = true
	}
	policy.QuietScripts = req.quietScripts
	req.project.policy = &policy
	req.project.skipGitignore = true
	req.project.noStorageLocks = true
	restore := quietpkg.ProbeScope(req.quiet, req.execQuiet)
	overrides := req.project.overrides
	if overrides == nil {
		var err error
		overrides, err = parseInspectOverrides(app.currentCommandSession().setFlags)
		if err != nil {
			restore()
			return nil, openFailure(stageOverride, err)
		}
		req.project.overrides = overrides
	}
	ctx, err := app.openProject(req.project)
	if err != nil {
		restore()
		return nil, openFailure(stageOpen, err)
	}
	root := ""
	if ctx.Paths != nil {
		root = ctx.Paths.ProjectDir
	}
	readOnlyInspect := ctx.LockPolicy.ReadOnly
	if req.readOnlyInspect != nil {
		readOnlyInspect = *req.readOnlyInspect
	}
	proj, err := pipeline.InspectProject(ctx, pipeline.ProjectInspectOptions{
		Units:     req.units,
		Overrides: inspectOverridesToEphemeral(overrides),
		Inspect: pipeline.InspectOptions{
			FilterDeps:         true,
			Facts:              req.facts,
			IncludeAll:         req.includeAll,
			ConfigOnly:         req.configOnly,
			ReadOnly:           readOnlyInspect,
			StaticReadiness:    req.staticReadiness,
			PluginFlagsUnknown: app.pluginFlagsUnknown,
			BuildReport:        buildreport.ReportPath(root),
			TestReport:         buildreport.TestReportPath(root),
			Overrides:          inspectOverrideValues(overrides),
		},
		IncludeTargets:  req.includeTargets,
		AuditBoundaries: req.auditBoundaries,
	})
	if err != nil {
		closeProject(ctx)
		restore()
		return nil, openFailure(stageInspect, err)
	}
	if req.initializeRoot && inspectionRootHasMarker(root) {
		if err := ensureGitignore(root); err != nil {
			closeProject(ctx)
			restore()
			return nil, openFailure(stageInspect, err)
		}
		if err := os.MkdirAll(filepath.Join(root, ".vmake"), 0755); err != nil {
			closeProject(ctx)
			restore()
			return nil, openFailure(stageInspect, err)
		}
	}
	return &inspectionSession{ctx: ctx, project: proj, restore: restore}, nil
}

func inspectionRootHasMarker(root string) bool {
	for _, name := range []string{".git", ".vmake"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			return true
		}
	}
	return false
}

func (s *inspectionSession) Close() {
	if s != nil {
		closeProject(s.ctx)
		if s.restore != nil {
			s.restore()
		}
	}
}

func inspectOverridesToEphemeral(overrides []inspectOverride) []pipeline.EphemeralOverride {
	if len(overrides) == 0 {
		return nil
	}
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

func resolveUnitQuery(raw string, units []string) (query, unitQuery string, resolved []string, err error) {
	query, unitQuery, err = splitUnitQuery(raw)
	if err != nil {
		return "", "", nil, err
	}
	resolved = append([]string(nil), units...)
	if unitQuery != "" {
		if len(resolved) > 0 && !slices.Contains(resolved, unitQuery) {
			return "", "", nil, fmt.Errorf("query unit %q conflicts with --unit %s", unitQuery, strings.Join(resolved, ","))
		}
		resolved = []string{unitQuery}
	}
	return query, unitQuery, resolved, nil
}

// lockPolicyFor is the single construction of a command's lock policy: a
// locked build is also a strict-wrapper build.
func lockPolicyFor(dryRun, locked, offline bool) resolver.LockPolicy {
	return resolver.LockPolicy{DryRun: dryRun, Locked: locked, StrictWrapper: locked, Offline: offline}
}
