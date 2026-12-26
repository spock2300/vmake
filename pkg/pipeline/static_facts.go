package pipeline

import (
	"maps"

	"github.com/spock2300/vmake/pkg/api"
)

type staticPackageFacts struct {
	options             map[string]map[string]*api.Option
	sourceOnlyOptions   map[string]map[string]*api.Option
	rejectRules         map[string][]api.BindRejectRule
	unitRequires        map[string][]api.BindUnitRequire
	flagRules           map[string][]api.BindGlobalFlagRule
	visibilityRules     map[string][]api.BindVisibilityRule
	kconfigs            map[string][]*api.KConfigEntry
	pkgChipProfiles     map[string]api.ChipProfile
	hostFlags           map[string]bool
	visibilityHidden    map[string]bool
	compilerIndependent map[string]bool
	chipProfiles        map[string]api.ChipProfile
	globalOptions       map[string]*api.Option
	configGlobalFlags   map[string]api.BindGlobalFlags
}

func newStaticPackageFacts() *staticPackageFacts {
	return &staticPackageFacts{
		options:             make(map[string]map[string]*api.Option),
		sourceOnlyOptions:   make(map[string]map[string]*api.Option),
		rejectRules:         make(map[string][]api.BindRejectRule),
		unitRequires:        make(map[string][]api.BindUnitRequire),
		flagRules:           make(map[string][]api.BindGlobalFlagRule),
		visibilityRules:     make(map[string][]api.BindVisibilityRule),
		kconfigs:            make(map[string][]*api.KConfigEntry),
		pkgChipProfiles:     make(map[string]api.ChipProfile),
		hostFlags:           make(map[string]bool),
		visibilityHidden:    make(map[string]bool),
		compilerIndependent: make(map[string]bool),
		chipProfiles:        make(map[string]api.ChipProfile),
		configGlobalFlags:   make(map[string]api.BindGlobalFlags),
	}
}

func cloneStaticFacts(in *staticPackageFacts) *staticPackageFacts {
	if in == nil {
		return newStaticPackageFacts()
	}
	out := *in
	return &out
}

func (ctx *RuntimeContext) facts() *staticPackageFacts {
	if ctx == nil {
		return newStaticPackageFacts()
	}
	if ctx.staticFacts == nil {
		if ctx.ws != nil && ctx.ws.staticFacts != nil {
			ctx.staticFacts = ctx.ws.staticFacts
		} else {
			ctx.staticFacts = newStaticPackageFacts()
			if ctx.ws != nil {
				ctx.ws.staticFacts = ctx.staticFacts
			}
		}
	}
	return ctx.staticFacts
}

func (ctx *RuntimeContext) detachFacts() *staticPackageFacts {
	if ctx == nil {
		return nil
	}
	clone := cloneStaticFacts(ctx.facts())
	clone.globalOptions = maps.Clone(clone.globalOptions)
	ctx.staticFacts = clone
	if ctx.ws != nil && ctx.ws.root == ctx {
		ctx.ws.staticFacts = clone
	}
	return clone
}

func (ctx *RuntimeContext) cloneKConfigFacts() {
	if ctx == nil {
		return
	}
	clone := cloneStaticFacts(ctx.facts())
	if clone.kconfigs != nil {
		clone.kconfigs = maps.Clone(clone.kconfigs)
	}
	ctx.staticFacts = clone
	if ctx.ws != nil && ctx.ws.root == ctx {
		ctx.ws.staticFacts = clone
	}
}
