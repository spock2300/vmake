package main

import (
	"context"
	"errors"

	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/lockfile"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/resolver"
)

type projectOptions struct {
	root           string
	execution      context.Context
	policy         *resolver.LockPolicy
	pins           map[string]string
	overrides      []inspectOverride
	configOverride string
	softGitignore  bool
	skipGitignore  bool
	noStorageLocks bool
}

type projectResolveError struct {
	ctx *RuntimeContext
	err error
}

func (e *projectResolveError) Error() string { return e.err.Error() }
func (e *projectResolveError) Unwrap() error { return e.err }

type optionOverrideError struct {
	err error
}

func (e *optionOverrideError) Error() string { return e.err.Error() }
func (e *optionOverrideError) Unwrap() error { return e.err }

func (app *cliApp) openProject(opts projectOptions) (*RuntimeContext, error) {
	sess := app.currentCommandSession()
	overrides := opts.overrides
	if overrides == nil {
		var err error
		overrides, err = parseInspectOverrides(sess.setFlags)
		if err != nil {
			return nil, err
		}
	}
	root := opts.root
	if root == "" {
		root = findProjectDir()
	}
	var locks *storage.Session
	readOnly := opts.policy != nil && opts.policy.ReadOnly
	if readOnly {
		var err error
		locks, err = storage.Inspect(root)
		if err != nil {
			return nil, err
		}
		sess.storage, sess.storageRoot = locks, root
	} else if !opts.noStorageLocks {
		locks = sess.storageLocksAt(root)
	}
	ignoreLock := opts.policy != nil && opts.policy.IgnoreAll
	selector := opts.configOverride
	if selector == "" {
		selector = sess.configSelector
	}
	params, err := app.loadResolveParamsAt(root, ignoreLock, opts.softGitignore, readOnly || opts.skipGitignore, selector)
	if err != nil {
		return nil, err
	}
	if opts.pins != nil {
		params.Pins = opts.pins
	}
	if opts.policy != nil {
		params.LockPolicy = *opts.policy
	}
	if readOnly {
		params.TrustChecker = func(src buildscript.Source) error {
			return app.checkScriptTrust(src, true)
		}
	}
	if ignoreLock {
		params.LockPolicy.IgnoreAll = true
	}
	if sess.locked {
		params.LockPolicy.StrictWrapper = true
		params.LockPolicy.Locked = true
	}
	if sess.offline {
		params.LockPolicy.Offline = true
	}
	execCtx := opts.execution
	if execCtx == nil {
		execCtx = context.Background()
	}
	ws, err := pipeline.LoadWorkspace(execCtx, params, locks)
	if err != nil {
		var resolveErr *pipeline.ResolveError
		if errors.As(err, &resolveErr) {
			var failedCtx *RuntimeContext
			if ws != nil {
				failedCtx = ws.RootContext()
			}
			return nil, &projectResolveError{ctx: failedCtx, err: resolveErr}
		}
		return nil, err
	}
	ctx := ws.RootContext()
	isMultiUnit := ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit
	if len(overrides) > 0 && !isMultiUnit {
		if err := applyEphemeralOverrides(ctx, overrides); err != nil {
			closeProject(ctx)
			return nil, &optionOverrideError{err: err}
		}
	}
	if err := pipeline.ApplyConfigured(ctx); err != nil {
		closeProject(ctx)
		return nil, err
	}
	pipeline.ResolveActiveChipForDisplay(ctx)
	return ctx, nil
}

func (app *cliApp) openCleanProject(all bool) (*RuntimeContext, bool) {
	ctx, err := app.openProject(projectOptions{softGitignore: true})
	if err != nil {
		if all && errors.Is(err, lockfile.ErrUnsupportedVersion) {
			vlog.Info("Skipping OnClean: %v", err)
			root := findProjectDir()
			return newRuntimeContext(pipeline.ResolveParams{WorkDir: root, Paths: pipelinePathsAt(root)}, app.commandStorageLocks()), false
		}
		var resolveErr *projectResolveError
		if errors.As(err, &resolveErr) {
			return resolveErr.ctx, false
		}
		fatalErr(err)
	}
	return ctx, true
}

func (app *cliApp) mustOpenProject(opts projectOptions) *RuntimeContext {
	ctx, err := app.openProject(opts)
	fatalErr(err)
	return ctx
}

func closeProject(ctx *RuntimeContext) {
	if ctx != nil {
		ctx.Close()
	}
}

func applyEphemeralOverrides(ctx *RuntimeContext, overrides []inspectOverride) error {
	sets := make([]pipeline.SetItem, len(overrides))
	for i, o := range overrides {
		sets[i] = pipeline.SetItem{Unit: o.unitName, Pkg: o.pkgName, Opt: o.optName, Raw: o.raw}
	}
	changes, err := pipeline.MutateConfig(ctx, pipeline.ConfigMutation{Sets: sets})
	if err != nil {
		return err
	}
	for i := range overrides {
		overrides[i].pkgName = changes[i].Pkg
		overrides[i].value = changes[i].Value
	}
	return nil
}

func (app *cliApp) currentBuildOverrides() ([]pipeline.EphemeralOverride, error) {
	parsed, err := parseInspectOverrides(app.currentCommandSession().setFlags)
	if err != nil {
		return nil, err
	}
	out := make([]pipeline.EphemeralOverride, len(parsed))
	for i, o := range parsed {
		out[i] = pipeline.EphemeralOverride{
			Unit: o.unitName,
			Pkg:  o.pkgName,
			Opt:  o.optName,
			Raw:  o.raw,
		}
	}
	return out, nil
}
