package pipeline

import (
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type DoctorToolchainTarget struct {
	Name     string
	Units    []string
	Conflict string
	Err      error
}

func appendDoctorToolchainTarget(targets *[]DoctorToolchainTarget, idxByName map[string]int, tcName, unit string) {
	if idx, ok := idxByName[tcName]; ok {
		(*targets)[idx].Units = append((*targets)[idx].Units, unit)
		return
	}
	idxByName[tcName] = len(*targets)
	*targets = append(*targets, DoctorToolchainTarget{
		Name:  tcName,
		Units: []string{unit},
	})
}

func ResolveDoctorToolchains(ctx *RuntimeContext) []DoctorToolchainTarget {
	if ctx == nil {
		return []DoctorToolchainTarget{{Name: toolchain.GetManager().GetDefaultToolchain()}}
	}
	resolved, unitsByName, _, err := ctx.Workspace().prepareUnitContexts(EvaluateOptions{
		Resolved: ctx.ResolvedConfig,
	})
	if err != nil {
		return []DoctorToolchainTarget{{Err: err}}
	}
	if resolved != nil && resolved.MultiUnit && len(resolved.Units) > 0 {
		var targets []DoctorToolchainTarget
		idxByName := make(map[string]int)
		for _, u := range resolved.Units {
			uCtx := unitsByName[u.Name]
			if err := Configure(uCtx); err != nil {
				targets = append(targets, DoctorToolchainTarget{
					Units: []string{u.Name},
					Err:   err,
				})
				continue
			}
			ec := evalDisplayEffectiveConfig(uCtx)
			if conflict := ec.ChipConflict(); conflict != "" {
				targets = append(targets, DoctorToolchainTarget{
					Units:    []string{u.Name},
					Conflict: conflict,
				})
				continue
			}
			appendDoctorToolchainTarget(&targets, idxByName, ec.Toolchain(), u.Name)
		}
		return targets
	}
	uCtx := ctx
	if resolved != nil && len(resolved.Units) == 1 {
		if prepared := unitsByName[resolved.Units[0].Name]; prepared != nil {
			if err := Configure(prepared); err == nil {
				uCtx = prepared
			}
		}
	}
	ec := evalDisplayEffectiveConfig(uCtx)
	if conflict := ec.ChipConflict(); conflict != "" {
		return []DoctorToolchainTarget{{Conflict: conflict}}
	}
	return []DoctorToolchainTarget{{Name: ec.Toolchain()}}
}

func ResolveDoctorToolchainsFromConfig(resolved *config.ResolvedProjectConfig, fallbackCfg *config.ConfigFile) []DoctorToolchainTarget {
	return ResolveDoctorToolchainsFromConfigFor(nil, resolved, fallbackCfg)
}

func ResolveDoctorToolchainsFromConfigFor(mgr *toolchain.Manager, resolved *config.ResolvedProjectConfig, fallbackCfg *config.ConfigFile) []DoctorToolchainTarget {
	if resolved != nil && resolved.MultiUnit && len(resolved.Units) > 0 {
		var targets []DoctorToolchainTarget
		idxByName := make(map[string]int)
		for _, u := range resolved.Units {
			appendDoctorToolchainTarget(&targets, idxByName, ResolveToolchainNameFor(mgr, u.Config, "", ""), u.Name)
		}
		return targets
	}
	return []DoctorToolchainTarget{{Name: ResolveToolchainNameFor(mgr, fallbackCfg, "", "")}}
}
