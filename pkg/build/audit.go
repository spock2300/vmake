package build

import (
	"sync"

	"github.com/spock2300/vmake/pkg/api"
)

// HeaderAuditEnv holds the inputs required for header and path boundary auditing.
// It is deliberately smaller than a Scheduler so CheckExistingBuildBoundaries
// does not have to construct a partially initialized scheduler.
type HeaderAuditEnv struct {
	Graph          *BuildGraph
	Pkgs           map[string]*PkgInfo
	Packages       map[string]*api.Package
	BuildCtxs      map[string]*api.BuildContext
	PackageSrcDirs map[string]string
	WorkspaceDirs  map[string]string
	RootDir        string
	canonCache     *pathCanonCache
}

// HeaderAuditor enforces cross-package header visibility and declared-path
// boundaries using directory-cached symlink resolution and a unified inclusion
// stream for both depfile and static #include scanning.
type HeaderAuditor struct {
	env              HeaderAuditEnv
	headerOwnersOnce sync.Once
	headerOwners     *headerOwnerIndex
}

// NewHeaderAuditor constructs a HeaderAuditor for the given audit environment.
func NewHeaderAuditor(env HeaderAuditEnv) *HeaderAuditor {
	if env.canonCache == nil {
		env.canonCache = newPathCanonCache()
	}
	return &HeaderAuditor{env: env}
}
