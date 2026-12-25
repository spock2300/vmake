package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	exec "github.com/spock2300/vmake/internal/exec"
	quietpkg "github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/config"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/resolver"
)

type inspectionRequest struct {
	project         projectOptions
	quiet           bool
	execQuiet       bool
	silenceStdout   bool
	silenceStderr   bool
	discardLogs     bool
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
	ctx           *RuntimeContext
	project       *pipeline.ProjectInspection
	locks         *storage.Session
	restoreOnce   sync.Once
	restoreOutput func()
}

const (
	stageOverride = "override"
	stageOpen     = "open"
	stageInspect  = "inspect"
)

func openFailure(stage string, err error) *pipeline.InspectionFailure {
	if override, ok := errors.AsType[*pipeline.OverrideError](err); ok {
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

	restoreStdout := func() {}
	if req.silenceStdout {
		restoreStdout = quietpkg.SilenceStdout()
	}
	restoreStderr := func() {}
	if req.silenceStderr {
		restoreStderr = quietpkg.SilenceStderr()
	}
	origOut, origErr := app.stdout, app.stderr
	if req.discardLogs {
		vlog.SetOutput(io.Discard)
		vlog.SetErrorOutput(io.Discard)
		exec.SetOutput(io.Discard)
		exec.SetErrorOutput(io.Discard)
	}
	restoreProbe := quietpkg.ProbeScope(req.quiet, req.execQuiet)
	restoreAll := func() {
		restoreProbe()
		restoreStdout()
		restoreStderr()
		if req.discardLogs {
			vlog.SetOutput(origOut)
			vlog.SetErrorOutput(origErr)
			exec.SetOutput(origOut)
			exec.SetErrorOutput(origErr)
		}
	}

	root := req.project.root
	if root == "" {
		resolvedRoot, err := app.resolveProjectRoot()
		if err != nil {
			restoreAll()
			return nil, openFailure(stageOpen, err)
		}
		root = resolvedRoot
		req.project.root = root
	}

	overrides := req.project.overrides
	if overrides == nil {
		var err error
		overrides, err = pipeline.ParseEphemeralOverrides(app.ephemeralSetFlags)
		if err != nil {
			restoreAll()
			return nil, openFailure(stageOverride, err)
		}
		req.project.overrides = overrides
	}

	var inspectLocks *storage.Session
	if policy.ReadOnly {
		var err error
		inspectLocks, err = storage.Inspect(root)
		if err != nil {
			restoreAll()
			return nil, openFailure(stageOpen, err)
		}
		req.project.locks = inspectLocks
	}
	abort := func(stage string, err error) (*inspectionSession, *pipeline.InspectionFailure) {
		if inspectLocks != nil {
			_ = inspectLocks.Close()
		}
		restoreAll()
		return nil, openFailure(stage, err)
	}

	ctx, err := app.openProject(req.project)
	if err != nil {
		return abort(stageOpen, err)
	}
	if ctx.Paths != nil && ctx.Paths.ProjectDir != "" {
		root = ctx.Paths.ProjectDir
	}
	readOnlyInspect := ctx.LockPolicy.ReadOnly
	if req.readOnlyInspect != nil {
		readOnlyInspect = *req.readOnlyInspect
	}
	proj, err := pipeline.InspectProject(ctx, pipeline.ProjectInspectOptions{
		Units: req.units,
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
			Overrides:          ctx.Workspace().AppliedOverrides(),
		},
		IncludeTargets:  req.includeTargets,
		AuditBoundaries: req.auditBoundaries,
	})
	if err != nil {
		closeProject(ctx)
		return abort(stageInspect, err)
	}
	if req.initializeRoot && inspectionRootHasMarker(root) {
		if err := ensureGitignore(root); err != nil {
			closeProject(ctx)
			return abort(stageInspect, err)
		}
		if err := os.MkdirAll(filepath.Join(root, ".vmake"), 0755); err != nil {
			closeProject(ctx)
			return abort(stageInspect, err)
		}
	}
	return &inspectionSession{
		ctx:           ctx,
		project:       proj,
		locks:         inspectLocks,
		restoreOutput: restoreAll,
	}, nil
}

func inspectionRootHasMarker(root string) bool {
	for _, name := range []string{".git", ".vmake"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			return true
		}
	}
	return false
}

func (s *inspectionSession) RestoreOutput() {
	if s != nil && s.restoreOutput != nil {
		s.restoreOnce.Do(s.restoreOutput)
	}
}

func (s *inspectionSession) Close() {
	if s != nil {
		closeProject(s.ctx)
		if s.locks != nil {
			_ = s.locks.Close()
			s.locks = nil
		}
		s.RestoreOutput()
	}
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
