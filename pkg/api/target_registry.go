package api

type targetRegistry struct {
	targets         map[string]*Target
	ownerPkg        string
	ownerCtx        *BuildContext
	defaultCFlags   []string
	defaultCxxFlags []string
	defaultLdFlags  []string
}

type TargetRegistry struct {
	targetRegistry
}

func NewTargetRegistry() *TargetRegistry {
	return &TargetRegistry{targetRegistry: *newOwnedTargetRegistry("")}
}

func newOwnedTargetRegistry(pkgName string) *targetRegistry {
	return &targetRegistry{
		targets:  make(map[string]*Target),
		ownerPkg: pkgName,
	}
}

func (r *targetRegistry) SetDefaultFlags(cflags, cxxflags, ldflags []string) {
	if r.ownerCtx != nil {
		r.ownerCtx.requireMutable("SetDefaultFlags")
	}
	r.defaultCFlags = append([]string{}, cflags...)
	r.defaultCxxFlags = append([]string{}, cxxflags...)
	r.defaultLdFlags = append([]string{}, ldflags...)
}

func (r *TargetRegistry) SetDefaultFlags(cflags, cxxflags, ldflags []string) *TargetRegistry {
	r.targetRegistry.SetDefaultFlags(cflags, cxxflags, ldflags)
	return r
}

func (r *targetRegistry) Target(name string) *Target {
	if r.ownerCtx != nil {
		r.ownerCtx.requireMutable("Target")
	}
	if t, ok := r.targets[name]; ok {
		return t
	}
	t := &Target{
		name:      name,
		pkgName:   r.ownerPkg,
		ownerCtx:  r.ownerCtx,
		kind:      TargetBinary,
		isDefault: true,
		cflags:    append([]string{}, r.defaultCFlags...),
		cxxflags:  append([]string{}, r.defaultCxxFlags...),
		ldflags:   append([]string{}, r.defaultLdFlags...),
	}
	r.targets[name] = t
	return t
}

func (r *targetRegistry) getTargets() map[string]*Target {
	return r.targets
}

func (r *TargetRegistry) GetTargets() map[string]*Target {
	return r.getTargets()
}
