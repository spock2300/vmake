package main

import (
	"cmp"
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
	locks          *storage.Session
	pins           map[string]string
	overrides      []pipeline.EphemeralOverride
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

func (app *cliApp) openProject(opts projectOptions) (*RuntimeContext, error) {
	sess := app.effectiveCommandSession()
	setFlags := sess.setFlags
	configSelector := sess.configSelector
	locked := sess.locked
	offline := sess.offline
	overrides := opts.overrides
	if overrides == nil {
		var err error
		overrides, err = pipeline.ParseEphemeralOverrides(setFlags)
		if err != nil {
			return nil, err
		}
	}
	root := opts.root
	if root == "" {
		root = app.findProjectDir()
	}
	locks := opts.locks
	readOnly := opts.policy != nil && opts.policy.ReadOnly
	readOnlyScripts := opts.policy != nil && opts.policy.ReadOnlyScripts
	if locks == nil {
		if readOnly {
			sess := app.currentCommandSession()
			if sess.storage != nil {
				_ = sess.storage.Close()
				sess.storage = nil
			}
			var err error
			locks, err = storage.Inspect(root)
			if err != nil {
				return nil, err
			}
			sess.storage, sess.storageRoot = locks, root
		} else if !opts.noStorageLocks {
			locks = app.currentCommandSession().storageLocksAt(root)
		}
	}
	ignoreLock := opts.policy != nil && opts.policy.IgnoreAll
	selector := cmp.Or(opts.configOverride, configSelector)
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
	if readOnly || readOnlyScripts {
		params.TrustChecker = func(src buildscript.Source) error {
			return app.checkScriptTrust(src, true)
		}
	}
	if ignoreLock {
		params.LockPolicy.IgnoreAll = true
	}
	if locked {
		params.LockPolicy.StrictWrapper = true
		params.LockPolicy.Locked = true
	}
	if offline {
		params.LockPolicy.Offline = true
	}
	execCtx := opts.execution
	if execCtx == nil {
		execCtx = context.Background()
	}
	ws, err := pipeline.LoadWorkspace(execCtx, params, locks)
	if err != nil {
		if resolveErr, ok := errors.AsType[*pipeline.ResolveError](err); ok {
			var failedCtx *RuntimeContext
			if ws != nil {
				failedCtx = ws.RootContext()
			}
			return nil, &projectResolveError{ctx: failedCtx, err: resolveErr}
		}
		return nil, err
	}
	ctx := ws.RootContext()
	if len(overrides) > 0 {
		if _, err := ws.ApplyEphemeralOverrides(overrides); err != nil {
			closeProject(ctx)
			return nil, err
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
			root := app.findProjectDir()
			return newRuntimeContext(pipeline.ResolveParams{WorkDir: root, Paths: pipelinePathsAt(root)}, app.commandStorageLocks()), false
		}
		if resolveErr, ok := errors.AsType[*projectResolveError](err); ok {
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
