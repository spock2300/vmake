package api

// KConfigResult is the configuration a package's Kconfig tree resolved to.
//
// It is plain data: the host builds it from the parser and the build script
// reads it, so the parser's own types never enter the script contract. Values
// and Types are keyed by symbol name without the .config prefix and are never
// nil.
type KConfigResult struct {
	Values   map[string]string
	Types    map[string]KConfigType
	Config   string
	Autoconf string
	Warnings []string
}

// AttachKConfigResult is the host-side setter for BuildContext.KConfigResult.
// Scripts only read the result; the values are filled in by the pipeline.
func AttachKConfigResult(ctx *BuildContext, name string, result *KConfigResult) {
	if ctx == nil {
		return
	}
	if ctx.kconfigs == nil {
		ctx.kconfigs = make(map[string]*KConfigResult)
	}
	ctx.kconfigs[name] = result
}

// KConfigRenderText calls the entry's OnRenderText hook, or returns text
// unchanged. It is host-only: the built-in renderer uses it, scripts do not.
func KConfigRenderText(entry *KConfigEntry, values map[string]string, text string) RenderResult {
	if entry == nil || entry.renderTextFn == nil {
		return RenderResult{Text: text}
	}
	return entry.renderTextFn(values, text)
}
