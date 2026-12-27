package pipeline

import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type OptionValue = config.OptionValue

type OptionProjection struct {
	Values map[string]any
	Defs   map[string]*api.Option
}

func (p OptionProjection) Project() []OptionValue {
	return config.ProjectPackageOptions(p.Values, p.Defs)
}
