package api

import "runtime"

const (
	TargetOSOptionName     = "target_os"
	TargetTripleOptionName = "target_triple"
)

type Platform struct {
	OS     string
	Triple string
}

func (p Platform) OSOrHost() string {
	if p.OS == "" {
		return runtime.GOOS
	}
	return p.OS
}
