package config

import "github.com/spock2300/vmake/pkg/api"

func ChipTargetsApply(profile api.ChipProfile, toolchainName string, lookupTriple func(string) string) bool {
	if profile.Name == "" {
		return false
	}
	if profile.PreferredToolchain == "" || toolchainName == profile.PreferredToolchain {
		return true
	}
	if toolchainName == "" || toolchainName == "host" {
		return false
	}
	if lookupTriple == nil {
		return true
	}
	triple := lookupTriple(toolchainName)
	return triple == "" || triple == profile.TargetTriple
}
