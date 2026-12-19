package pipeline

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func ProjectGlobalValues(ctx *RuntimeContext) map[string]any {
	return ctx.Values().GlobalValues()
}

func ReportGlobalValues(ctx *RuntimeContext) map[string]any {
	return globalValuesProjection(ctx, false)
}

func preliminaryGlobalValues(ctx *RuntimeContext) map[string]any {
	return globalValuesProjection(ctx, true)
}

func globalValuesProjection(ctx *RuntimeContext, keepMacroErrors bool) map[string]any {
	values := ctx.Values().BuildGlobalValues()
	for name, val := range values {
		switch name {
		case api.ToolchainOptionName:
			continue
		case api.TargetOSOptionName, api.TargetTripleOptionName:
			if _, ok := val.(string); !ok {
				delete(values, name)
			}
		default:
			opt := ctx.facts().globalOptions[name]
			if opt == nil {
				delete(values, name)
				continue
			}
			if err := validateDeclaredOptionValue(opt, val); err != nil {
				if keepMacroErrors && strings.HasPrefix(err.Error(), "invalid C macro name") {
					continue
				}
				delete(values, name)
			}
		}
	}
	return values
}

func platformFromValues(values map[string]any) api.Platform {
	os, _ := values[api.TargetOSOptionName].(string)
	triple, _ := values[api.TargetTripleOptionName].(string)
	if os == "" || os == "host" {
		os = runtime.GOOS
	}
	return api.Platform{OS: os, Triple: triple}
}

func lookupToolchainInfo(name string) config.ToolchainInfo {
	if name == "" || name == "host" {
		return config.ToolchainInfo{Available: true, HostCompatible: true}
	}
	tc, err := toolchain.GetManager().GetToolchain(name)
	if err != nil || tc == nil {
		return config.ToolchainInfo{Available: false, Err: err}
	}
	return config.ToolchainInfo{
		Available:      true,
		TargetOS:       tc.TargetOS,
		TargetTriple:   tc.TargetTriple,
		HostCompatible: IsHostCompatibleToolchain(tc),
	}
}

func ToolchainTargetDefaults(name string) map[string]any {
	info := lookupToolchainInfo(name)
	defaults := make(map[string]any, 2)
	if info.TargetOS != "" {
		defaults[api.TargetOSOptionName] = info.TargetOS
	}
	if info.TargetTriple != "" {
		defaults[api.TargetTripleOptionName] = info.TargetTriple
	}
	return defaults
}

func ProjectPlatform(ctx *RuntimeContext) (api.Platform, error) {
	return ctx.Values().ProjectPlatform()
}

func PackagePlatform(ctx *RuntimeContext, name string) (api.Platform, error) {
	return ctx.Values().PackagePlatform(name)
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
