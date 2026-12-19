package pipeline

import (
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/kconfig"
	vlog "github.com/spock2300/vmake/pkg/log"
)

func (s *sourceStage) restoreKConfigs() error {
	return restoreKConfigFiles(s.rc.ctx, s.pkgDirs, s.conf.needed)
}

func restoreKConfigFiles(ctx *RuntimeContext, pkgDirs map[string]*api.PkgDirs, needed NeededSet) error {
	plan := make(kconfigPlan)
	if err := plan.addUnit(ctx.effectiveUnitName(), ctx, pkgDirs, needed); err != nil {
		return err
	}
	if ctx.kconfigPlan != nil {
		for _, key := range slices.Sorted(maps.Keys(plan)) {
			if err := ctx.kconfigPlan.add(plan[key]); err != nil {
				return err
			}
		}
	}
	return plan.restore()
}

func restoreKConfig(path string, claim *kconfig.Claim) error {
	if err := claim.ValidatePath(path); err != nil {
		return err
	}
	text := api.BindPatchedKConfig(claim.Intent().Text, claim.Entry().Patches())
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if string(existing) == text {
		return nil
	}
	if err := fs.EnsureParentDir(path); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".vmake-kconfig-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(text); err == nil {
		err = f.Chmod(0644)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := fs.RenameRetry(f.Name(), path); err != nil {
		return err
	}
	vlog.Info("Restored .config for %s (%d bytes)", claim.Package(), len(text))
	return nil
}
