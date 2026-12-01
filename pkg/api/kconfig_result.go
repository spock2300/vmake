package api

type KConfigResult struct {
	Values   map[string]string
	Types    map[string]KConfigType
	Config   string
	Autoconf string
	Warnings []string
}
