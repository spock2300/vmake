package pipeline

import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
)

func (s *sourceStage) sourceSpecFor(name string, node *resolver.PackageNode) (repo.SourceSpec, error) {
	spec := packageSourceSpec(s.rc.ctx, name, node)
	if spec.Kind != repo.SourceSpecGit {
		return spec, nil
	}
	version, ref, expected, err := s.resolvePackageSourceVersion(name, node)
	if err != nil {
		return repo.SourceSpec{}, err
	}
	spec.Version = version
	spec.Ref = ref
	spec.Commit = expected
	spec.PatchHash = s.patchHashes[name]
	spec.Submodules = api.BindPackageSubmodules(node.Pkg)
	spec.Refresh = s.rc.ctx.isLockIgnoredFor(name)
	if spec.Version == "" && spec.Commit == "" {
		spec.Ref = ""
		if len(spec.URLs) > 0 {
			spec.Refresh = spec.Refresh || repo.IsLocalGitURL(spec.URLs[0])
		}
	}
	return spec, nil
}
