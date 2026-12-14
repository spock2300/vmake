package main

import (
	"strings"
	"testing"
)

func TestBuildConfigPathRejectsEscapes(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.KConfig("cfg").SetRoot(".").SetBuildConfigPath("../outside.config")
	})
}
`,
	})
	out, stderr, code := runCLI(t, root, state, nil, "build")
	if code == 0 || !strings.Contains(out+stderr, "BuildDir()") {
		t.Fatalf("escaping build config path accepted: code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}
