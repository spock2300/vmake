package pipeline

import (
	"github.com/spock2300/vmake/pkg/config"
)

func DisplayPackageValues(ctx *RuntimeContext, name string, globalValues map[string]any) map[string]any {
	return evalEffectiveConfig(ctx, nil).DisplayPackageValuesWithBase(name, globalValues)
}

func applyGlobalValues(ctx *RuntimeContext, needed NeededSet) map[string]any {
	return evalEffectiveConfigForApply(ctx, needed).ApplyGlobalValues()
}

var _ = config.NewConfigEngine
