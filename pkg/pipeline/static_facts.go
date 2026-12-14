package pipeline

import (
	"maps"

	"github.com/spock2300/vmake/pkg/api"
)

// staticPackageFacts is the immutable package-definition fact set collected
// once per workspace from OnConfig. Unit contexts read this single value
// instead of keeping parallel copied maps.
type staticPackageFacts struct {
	options             map[string]map[string]*api.Option
	kconfigs            map[string][]*api.KConfigEntry
	pkgChipProfiles     map[string]api.ChipProfile
	hostFlags           map[string]bool
	visibilityHidden    map[string]bool
	linkerScripts       map[string]string
	compilerIndependent map[string]bool
	chipProfiles        map[string]api.ChipProfile
	globalOptions       map[string]*api.Option
	configGlobalFlags   map[string]api.BindGlobalFlags
}

func newStaticPackageFacts() *staticPackageFacts {
	return &staticPackageFacts{
		options:             make(map[string]map[string]*api.Option),
		kconfigs:            make(map[string][]*api.KConfigEntry),
		pkgChipProfiles:     make(map[string]api.ChipProfile),
		hostFlags:           make(map[string]bool),
		visibilityHidden:    make(map[string]bool),
		linkerScripts:       make(map[string]string),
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

// detachFacts gives this context a private copy of the mutable derived
// global-options map while keeping the other static maps shared read-only.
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

// cloneKConfigFacts isolates a context's Kconfig rebase from the canonical
// workspace fact value and from other build units.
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
