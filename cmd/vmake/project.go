package main

import (
	"context"
	"errors"

	"github.com/spock2300/vmake/internal/storage"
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
	if !opts.noStorageLocks {
		locks = sess.storageLocksAt(root)
	}
	ignoreLock := opts.policy != nil && opts.policy.IgnoreAll
	selector := opts.configOverride
	if selector == "" {
		selector = sess.configSelector
	}
	params, err := app.loadResolveParamsAt(root, ignoreLock, opts.softGitignore, opts.skipGitignore, selector)
	if err != nil {
		return nil, err
	}
	if opts.pins != nil {
		params.Pins = opts.pins
	}
	ctx := newRuntimeContext(params, locks)
	ctx.Context = opts.execution
	if ctx.Context == nil {
		ctx.Context = context.Background()
	}
	if opts.policy != nil {
		ctx.LockPolicy = *opts.policy
	}
	if ignoreLock {
		ctx.LockPolicy.IgnoreAll = true
	}
	if sess.locked {
		ctx.LockPolicy.StrictWrapper = true
		ctx.LockPolicy.Locked = true
	}
	if sess.offline {
		ctx.LockPolicy.Offline = true
	}
	var overrideErr error
	isMultiUnit := ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit
	if len(overrides) > 0 && !isMultiUnit {
		ctx.OnOptionsCollected = func(c *RuntimeContext) error {
			overrideErr = applyEphemeralOverrides(c, overrides)
			return overrideErr
		}
	}
	if err := pipeline.Require(ctx); err != nil {
		closeProject(ctx)
		return nil, &projectResolveError{ctx: ctx, err: err}
	}
	if err := pipeline.Configure(ctx); err != nil {
		closeProject(ctx)
		if overrideErr != nil {
			return nil, &optionOverrideError{err: overrideErr}
		}
		return nil, err
	}
	pipeline.ResolveActiveChipForDisplay(ctx)
	return ctx, nil
}

func (app *cliApp) openProjectBestEffort(opts projectOptions) (*RuntimeContext, bool) {
	ctx, err := app.openProject(opts)
	if err != nil {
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
	if ctx != nil && ctx.Resolver != nil {
		ctx.Resolver.Close()
		ctx.Resolver = nil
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
