package pipeline

import (
	"context"
	"fmt"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
)

type ConfigMutation struct {
	Publish   func(*config.ResolvedProjectConfig) error
	Ephemeral bool
	Sets      []SetItem
	Unsets    []UnsetItem
}

type SetItem = config.SetEdit

type UnsetItem = config.UnsetEdit

type AppliedChange = config.AppliedEdit

func packageContainerID(ctx *RuntimeContext, pkgName string) string {
	if ctx != nil && ctx.DepGraph != nil {
		if node := ctx.DepGraph.Packages[pkgName]; node != nil && node.Container != "" {
			return node.Container
		}
	}
	if api.IsLocalPackageID(pkgName) {
		return api.LocalContainerID
	}
	return ""
}

func isExternalInternalOption(ctx *RuntimeContext, pkgName string, opt *api.Option) bool {
	if opt == nil || !opt.IsInternal() {
		return false
	}
	return packageContainerID(ctx, pkgName) != api.LocalContainerID
}

func ResolveSetPackageOption(ctx *RuntimeContext, pkgName, optName string) (string, *api.Option, error) {
	var globals map[string]*api.Option
	var allOpts map[string]map[string]*api.Option
	if ctx != nil {
		globals = ctx.facts().globalOptions
		allOpts = ctx.facts().options
	}
	return config.ResolveOptionWith(config.OptionLookup{
		GlobalOptions: globals,
		AllOptions:    allOpts,
		InGraph: func(pkg string) bool {
			return ctx != nil && ctx.DepGraph != nil && ctx.DepGraph.Packages[pkg] != nil
		},
		IsHost: func(pkg string) bool {
			return isHostPackage(ctx, pkg)
		},
		VisibilityError: func(pkg string) error {
			return checkPackageVisibility(ctx, "@local", pkg)
		},
		InternalContainer: func(pkg string, opt *api.Option) string {
			if isExternalInternalOption(ctx, pkg, opt) {
				return packageContainerID(ctx, pkg)
			}
			return ""
		},
		ValidateHost: func(pkg, opt string, val any) error {
			return validateHostPackageOption(ctx, pkg, opt, val)
		},
	}, pkgName, optName)
}

func MutateConfig(ctx *RuntimeContext, req ConfigMutation) ([]AppliedChange, error) {
	if ctx == nil || ctx.Config == nil {
		return nil, fmt.Errorf("project configuration is not initialized")
	}
	session := ctx.editSession()
	changes, err := editConfig(ctx, session, req)
	if err != nil {
		return nil, err
	}
	if err := CommitConfig(ctx, session, req.Publish); err != nil {
		return nil, err
	}
	if req.Ephemeral && req.Publish == nil && !session.MultiUnit() {
		ctx.appendCLIOverrideTier(changes)
	}
	return changes, nil
}

func editConfig(_ *RuntimeContext, session *config.ConfigSession, req ConfigMutation) ([]AppliedChange, error) {
	return session.ApplyBatch(config.BatchEdit{
		Sets:   req.Sets,
		Unsets: req.Unsets,
	})
}

func CommitConfig(ctx *RuntimeContext, session *config.ConfigSession, publish func(*config.ResolvedProjectConfig) error) error {
	if publish != nil && session.Ports().CheckDraft == nil {
		if err := kconfig.CheckRecovery(ctx.WorkDir); err != nil {
			return err
		}
		write := publish
		publish = func(next *config.ResolvedProjectConfig) error {
			if len(ctx.facts().kconfigs) != 0 {
				if err := checkDraftKConfigs(ctx, next); err != nil {
					return err
				}
			}
			return write(next)
		}
	}
	execCtx := context.Background()
	if ctx != nil && ctx.Context != nil {
		execCtx = ctx.Context
	}
	leaf, err := session.CommitContext(execCtx, publish)
	if err != nil {
		return err
	}
	ctx.ResolvedConfig = session.Resolved()
	ctx.Config = leaf
	if r := ctx.ResolvedConfig; r != nil {
		if !r.MultiUnit {
			ctx.Config = r.Units[0].Config
		}
		if publish != nil {
			ctx.ConfigDigest = r.Digest()
		}
	}
	ctx.invalidateConfigValues()
	if !session.MultiUnit() && ctx.Workspace().staticCollected {
		resolvePreviewDerivedOptions(ctx)
		computeUnitKConfigPresets(ctx)
	}
	return nil
}
