package pipeline

func DisplayPackageValues(ctx *RuntimeContext, name string, globalValues map[string]any) map[string]any {
	return ctx.Values().DisplayPackageValuesWithBase(name, globalValues)
}
