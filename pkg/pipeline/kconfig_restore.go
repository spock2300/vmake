package pipeline

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
)

func (s *sourceStage) restoreKConfigs() error {
	return restoreKConfigFiles(s.rc.ctx, s.pkgDirs, s.conf.needed)
}

func restoreKConfigFiles(ctx *RuntimeContext, pkgDirs map[string]*api.PkgDirs, needed NeededSet) error {
	plan := make(kconfigPlan)
	if err := plan.addUnit("", ctx, pkgDirs, needed); err != nil {
		return err
	}
	if ctx.kconfigPlan != nil {
		for path, c := range plan {
			if err := ctx.kconfigPlan.add(path, c.unit, c.pkg, c.entry, ctx.Config.Entries[c.pkg]); err != nil {
				return err
			}
		}
	}
	return plan.restore()
}

func restoreKConfig(path string, claim *kconfigClaim) error {
	text := claim.intent.text
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(claim.entry.Patches()) == 0 && string(existing) == text {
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
	if err := api.ApplyKConfigPatches(f.Name(), claim.entry.Patches()); err != nil {
		return err
	}
	patched, err := os.ReadFile(f.Name())
	if err != nil {
		return err
	}
	if string(patched) == string(existing) {
		return nil
	}
	if err := fs.RenameRetry(f.Name(), path); err != nil {
		return err
	}
	vlog.Info("Restored .config for %s (%d bytes)", claim.pkg, len(text))
	return nil
}
