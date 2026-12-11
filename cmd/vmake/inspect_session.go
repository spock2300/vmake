package main

import (
	"errors"
	"fmt"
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
	project        projectOptions
	quiet          bool
	execQuiet      bool
	facts          bool
	units          []string
	includeAll     bool
	includeTargets bool
	includeGraph   bool
	configOnly     bool
}

type inspectionSession struct {
	ctx     *RuntimeContext
	project *pipeline.ProjectInspection
	restore func()
}

type inspectionStageError struct {
	err error
}

func (e *inspectionStageError) Error() string { return e.err.Error() }
func (e *inspectionStageError) Unwrap() error { return e.err }

func (app *cliApp) openInspection(req inspectionRequest) (*inspectionSession, error) {
	restore := quietpkg.ProbeScope(req.quiet, req.execQuiet)
	overrides := req.project.overrides
	if overrides == nil {
		var err error
		overrides, err = parseInspectOverrides(app.currentCommandSession().setFlags)
		if err != nil {
			restore()
			return nil, &optionOverrideError{err: err}
		}
		req.project.overrides = overrides
	}
	ctx, err := app.openProject(req.project)
	if err != nil {
		restore()
		return nil, err
	}
	root := ""
	if ctx.Paths != nil {
		root = ctx.Paths.ProjectDir
	}
	proj, err := pipeline.InspectProject(ctx, pipeline.ProjectInspectOptions{
		Units:     req.units,
		Overrides: inspectOverridesToEphemeral(overrides),
		Inspect: pipeline.InspectOptions{
			FilterDeps:  true,
			Facts:       req.facts,
			IncludeAll:  req.includeAll,
			ConfigOnly:  req.configOnly,
			BuildReport: buildreport.ReportPath(root),
			TestReport:  buildreport.TestReportPath(root),
			Overrides:   inspectOverrideValues(overrides),
		},
		IncludeTargets: req.includeTargets,
	})
	if err != nil {
		closeProject(ctx)
		restore()
		var ovErr *pipeline.OverrideError
		if errors.As(err, &ovErr) {
			return nil, &optionOverrideError{err: ovErr.Err}
		}
		return nil, &inspectionStageError{err: &pipeline.InspectionFailure{
			Kind:  pipeline.Classify(err),
			Stage: "open",
			Cause: err,
		}}
	}
	return &inspectionSession{ctx: ctx, project: proj, restore: restore}, nil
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

// lockPolicyFor is the single construction of a command's lock policy: a
// locked build is also a strict-wrapper build.
func lockPolicyFor(dryRun, locked, offline bool) resolver.LockPolicy {
	return resolver.LockPolicy{DryRun: dryRun, Locked: locked, StrictWrapper: locked, Offline: offline}
}
