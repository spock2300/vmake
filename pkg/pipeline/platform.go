package pipeline

import (
	"fmt"
	"runtime"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func ProjectGlobalValues(ctx *RuntimeContext) map[string]any {
	values := make(map[string]any)
	for name, opt := range ctx.globalOptions {
		values[name] = opt.Default()
	}
	for name, value := range config.BuildGlobalValues(ctx.Config) {
		if value == nil {
			continue
		}
		if value == "" && isTargetOption(name) {
			continue
		}
		values[name] = value
	}
	return values
}

func ReportGlobalValues(ctx *RuntimeContext) map[string]any {
	values := ProjectGlobalValues(ctx)
	values[api.ToolchainOptionName] = ResolveToolchainName(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain)
	return values
}

func isTargetOption(name string) bool {
	return name == api.TargetOSOptionName || name == api.TargetTripleOptionName
}

func platformFromValues(values map[string]any) api.Platform {
	os, _ := values[api.TargetOSOptionName].(string)
	triple, _ := values[api.TargetTripleOptionName].(string)
	if os == "" || os == "host" {
		os = runtime.GOOS
	}
	return api.Platform{OS: os, Triple: triple}
}

func toolchainTargetDefaults(name string) (string, string) {
	if name == "" || name == "host" {
		return "", ""
	}
	tc, err := toolchain.GetManager().GetToolchain(name)
	if err != nil || tc == nil {
		return "", ""
	}
	return tc.TargetOS, tc.TargetTriple
}

func ToolchainTargetDefaults(name string) map[string]any {
	os, triple := toolchainTargetDefaults(name)
	defaults := make(map[string]any, 2)
	if os != "" {
		defaults[api.TargetOSOptionName] = os
	}
	if triple != "" {
		defaults[api.TargetTripleOptionName] = triple
	}
	return defaults
}

func fillTargetDefaults(values map[string]any, os, triple string) {
	for name, def := range map[string]string{
		api.TargetOSOptionName:     os,
		api.TargetTripleOptionName: triple,
	} {
		if def == "" {
			continue
		}
		if value, ok := values[name]; ok && value != nil && value != "" {
			continue
		}
		values[name] = def
	}
}

func ProjectPlatform(ctx *RuntimeContext) (api.Platform, error) {
	values := ProjectGlobalValues(ctx)
	tcName := ResolveToolchainName(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain)
	if ctx.chipProfile.Name != "" && chipTargetsApply(ctx.chipProfile, tcName) {
		fillTargetDefaults(values, ctx.chipProfile.TargetOS, ctx.chipProfile.TargetTriple)
	}
	targetOS, triple := toolchainTargetDefaults(tcName)
	fillTargetDefaults(values, targetOS, triple)
	return checkedPlatform(values, "project")
}

func checkedPlatform(values map[string]any, owner string) (api.Platform, error) {
	for _, name := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if value := values[name]; value != nil {
			if _, ok := value.(string); !ok {
				return api.Platform{}, fmt.Errorf("%s option %s must be a string", owner, name)
			}
		}
	}
	return platformFromValues(values), nil
}

func PackagePlatform(ctx *RuntimeContext, name string) (api.Platform, error) {
	values := ProjectGlobalValues(ctx)
	values[api.ToolchainOptionName] = ResolveToolchainName(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain)
	if _, err := checkedPlatform(values, "project"); err != nil {
		return api.Platform{}, err
	}
	return checkedPlatform(packagePlatformValues(ctx, name, values), "package "+name)
}

func hostPlatformValues() map[string]any {
	return map[string]any{
		api.TargetOSOptionName:     runtime.GOOS,
		api.TargetTripleOptionName: "",
	}
}

func HostPlatform() api.Platform {
	return api.Platform{OS: runtime.GOOS}
}

func IsHostCompatibleToolchain(tc *toolchain.Toolchain) bool {
	if tc == nil {
		return false
	}
	if tc.TargetTriple != "" {
		return false
	}
	if tc.TargetOS != "" && tc.TargetOS != "host" && tc.TargetOS != runtime.GOOS {
		return false
	}
	return true
}

func validateHostToolchain(pkgName, tcName string) error {
	if tcName == "" || tcName == "host" {
		return nil
	}
	tc, err := toolchain.GetManager().GetToolchain(tcName)
	if err != nil {
		return nil
	}
	if !IsHostCompatibleToolchain(tc) {
		return fmt.Errorf("host package %s cannot use toolchain %q (declares target_os=%q, target_triple=%q); host packages require a host-compatible toolchain",
			pkgName, tcName, tc.TargetOS, tc.TargetTriple)
	}
	return nil
}

func packagePlatformValues(ctx *RuntimeContext, name string, base map[string]any) map[string]any {
	if isHostPackage(ctx, name) {
		return hostPlatformValues()
	}
	values := map[string]any{api.TargetOSOptionName: "", api.TargetTripleOptionName: ""}
	opts := ctx.allOptions[name]
	if opts == nil && ctx.DepGraph != nil {
		if node := ctx.DepGraph.Packages[name]; node != nil && node.Pkg != nil {
			opts = node.Pkg.GetOptions()
		}
	}
	for _, key := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if value := base[key]; value != nil && value != "" {
			values[key] = value
		}
		if opt := opts[key]; opt != nil && !opt.IsGlobal() {
			if def := opt.Default(); def != nil && def != "" {
				values[key] = def
			}
		}
		if value := config.GetEntry(ctx.Config, name).Options[key]; value != nil && value != "" {
			values[key] = value
		}
	}
	defaultTC := ResolveToolchainName(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain)
	if tc, ok := base[api.ToolchainOptionName].(string); ok && tc != "" {
		defaultTC = tc
	}
	packageTC := resolvePkgToolchain(ctx, name, defaultTC)
	if ctx.chipProfile.Name != "" && chipTargetsApply(ctx.chipProfile, packageTC) {
		fillTargetDefaults(values, ctx.chipProfile.TargetOS, ctx.chipProfile.TargetTriple)
	}
	targetOS, triple := toolchainTargetDefaults(packageTC)
	fillTargetDefaults(values, targetOS, triple)
	return values
}
