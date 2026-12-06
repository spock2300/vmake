package pipeline

import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type OptionProfile = config.OptionProfile

const (
	OptionProfileInspect = config.OptionProfileInspect
	OptionProfileQuery   = config.OptionProfileQuery
)

type OptionValue = config.OptionValue

type OptionProjection struct {
	Values       map[string]any
	Defs         map[string]*api.Option
	GlobalDefs   map[string]*api.Option
	GlobalValues map[string]any
}

func (p OptionProjection) Project(profile OptionProfile) []OptionValue {
	return config.ProjectPackageOptions(p.Values, p.Defs, p.GlobalDefs, p.GlobalValues, profile)
}
