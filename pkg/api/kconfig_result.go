package api

type KConfigResult struct {
	Values   map[string]string
	Types    map[string]string
	Config   string
	Autoconf string
	Warnings []string
}
