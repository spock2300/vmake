package build

import "sync"

// headerAuditEnv holds the inputs required for header and path boundary auditing.
// It is deliberately smaller than a Scheduler so CheckExistingBuildBoundaries
// does not have to construct a partially initialized scheduler.
type headerAuditEnv struct {
	Graph      *BuildGraph
	Packages   map[string]PackageSpec
	RootDir    string
	canonCache *pathCanonCache
}

// headerAuditor enforces cross-package header visibility and declared-path
// boundaries using directory-cached symlink resolution and a unified inclusion
// stream for both depfile and static #include scanning.
type headerAuditor struct {
	env              headerAuditEnv
	headerOwnersOnce sync.Once
	headerOwners     *headerOwnerIndex
}

// newHeaderAuditor constructs a headerAuditor for the given audit environment.
func newHeaderAuditor(env headerAuditEnv) *headerAuditor {
	if env.canonCache == nil {
		env.canonCache = newPathCanonCache()
	}
	return &headerAuditor{env: env}
}
