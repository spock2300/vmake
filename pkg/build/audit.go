package build

import (
	"sync"

	"github.com/spock2300/vmake/pkg/api"
)

// headerAuditEnv holds the inputs required for header and path boundary auditing.
// It is deliberately smaller than a Scheduler so CheckExistingBuildBoundaries
// does not have to construct a partially initialized scheduler.
type headerAuditEnv struct {
	Graph          *BuildGraph
	Pkgs           map[string]*PkgInfo
	Packages       map[string]*api.Package
	BuildCtxs      map[string]*api.BuildContext
	PackageSrcDirs map[string]string
	WorkspaceDirs  map[string]string
	RootDir        string
	canonCache     *pathCanonCache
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
