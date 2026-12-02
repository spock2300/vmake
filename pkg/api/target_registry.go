package api

type TargetRegistry struct {
	targets         map[string]*Target
	ownerPkg        string
	ownerCtx        *BuildContext
	defaultCFlags   []string
	defaultCxxFlags []string
	defaultLdFlags  []string
}

func NewTargetRegistry() *TargetRegistry {
	return &TargetRegistry{
		targets: make(map[string]*Target),
	}
}

func newOwnedTargetRegistry(pkgName string) *TargetRegistry {
	return &TargetRegistry{
		targets:  make(map[string]*Target),
		ownerPkg: pkgName,
	}
}

func (r *TargetRegistry) SetDefaultFlags(cflags, cxxflags, ldflags []string) {
	r.defaultCFlags = append([]string{}, cflags...)
	r.defaultCxxFlags = append([]string{}, cxxflags...)
	r.defaultLdFlags = append([]string{}, ldflags...)
}

func (r *TargetRegistry) Target(name string) *Target {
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

func (r *TargetRegistry) GetTargets() map[string]*Target {
	return r.targets
}
