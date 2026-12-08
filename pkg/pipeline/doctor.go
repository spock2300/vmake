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
	if ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit && len(ctx.ResolvedConfig.Units) > 0 {
		var targets []DoctorToolchainTarget
		idxByName := make(map[string]int)
		for _, u := range ctx.ResolvedConfig.Units {
			uCtx := newUnitRuntimeContext(ctx, u)
			if err := Configure(uCtx); err != nil {
				targets = append(targets, DoctorToolchainTarget{
					Units: []string{u.Name},
					Err:   err,
				})
				continue
			}
			tcName, conflict := resolveToolchainFromChipState(uCtx.Config, uCtx.ToolchainOverride, uCtx.PreferredToolchain, resolveDisplayChipState(uCtx))
			if conflict != "" {
				targets = append(targets, DoctorToolchainTarget{
					Units:    []string{u.Name},
					Conflict: conflict,
				})
				continue
			}
			appendDoctorToolchainTarget(&targets, idxByName, tcName, u.Name)
		}
		return targets
	}
	tcName, conflict := resolveToolchainFromChipState(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain, resolveDisplayChipState(ctx))
	if conflict != "" {
		return []DoctorToolchainTarget{{Conflict: conflict}}
	}
	return []DoctorToolchainTarget{{Name: tcName}}
}

func ResolveDoctorToolchainsFromConfig(resolved *config.ResolvedProjectConfig, fallbackCfg *config.ConfigFile) []DoctorToolchainTarget {
	if resolved != nil && resolved.MultiUnit && len(resolved.Units) > 0 {
		var targets []DoctorToolchainTarget
		idxByName := make(map[string]int)
		for _, u := range resolved.Units {
			appendDoctorToolchainTarget(&targets, idxByName, ResolveToolchainName(u.Config, "", ""), u.Name)
		}
		return targets
	}
	return []DoctorToolchainTarget{{Name: ResolveToolchainName(fallbackCfg, "", "")}}
}
