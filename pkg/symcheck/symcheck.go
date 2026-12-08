package symcheck

import (
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type Artifact struct {
	Unit              string
	Package           string
	Target            string
	Kind              api.TargetKind
	OutputPath        string
	VersionScript     string
	VersionScriptPath string
	Toolchain         *toolchain.Toolchain
}

func (a Artifact) Subject() string {
	if a.Unit != "" {
		return "@" + a.Unit + ":" + a.Package + ":" + a.Target
	}
	return a.Package + ":" + a.Target
}

type Finding struct {
	Category string
	Severity string
	Subject  string
	Symbol   string
	Detail   string
}

type ReadExportsFunc func(artifact Artifact) ([]string, error)

var CategoryOrder = []string{
	"not-applicable",
	"missing-artifact",
	"tool-error",
	"duplicate-export",
	"mangled-leak",
	"reserved-prefix",
	"version-script-violation",
	"no-version-script",
}

var (
	ErrMissingArtifact  = errors.New("build output not found")
	ErrNoDynamicSymbols = errors.New("not applicable: ELF artifact has no dynamic symbol table")
	ErrNonELF           = errors.New("not applicable: artifact is not ELF; PE/Mach-O export analysis is not supported")

	crtSymbols = map[string]bool{
		"_init": true, "_fini": true,
		"_GLOBAL_OFFSET_TABLE_": true,
		"__bss_start":           true, "_edata": true, "_end": true,
		"_DYNAMIC": true, "_PROCEDURE_LINKAGE_TABLE_": true,
		"_Jv_RegisterClasses": true,
	}

	mangledRe = regexp.MustCompile(`^_Z`)

	reservedPrefixes = []string{
		"__libc_",
		"_IO_",
		"_Jv_",
		"_ITM_",
		"__cxa_",
		"__gxx_",
		"__gnu_",
	}
)

type scannedArtifact struct {
	Artifact
	exports []string
}

func Audit(artifacts []Artifact, readExports ReadExportsFunc) []Finding {
	if readExports == nil {
		readExports = ReadELFExports
	}
	var findings []Finding
	var scanned []scannedArtifact

	for _, a := range artifacts {
		exports, err := readExports(a)
		if err != nil {
			switch {
			case errors.Is(err, ErrMissingArtifact):
				findings = append(findings, Finding{
					Category: "missing-artifact",
					Severity: "error",
					Subject:  a.Subject(),
					Detail:   fmt.Sprintf("build output not found: %s", a.OutputPath),
				})
			case errors.Is(err, ErrNoDynamicSymbols) || errors.Is(err, ErrNonELF):
				findings = append(findings, Finding{
					Category: "not-applicable",
					Severity: "info",
					Subject:  a.Subject(),
					Detail:   err.Error(),
				})
			default:
				findings = append(findings, Finding{
					Category: "tool-error",
					Severity: "error",
					Subject:  a.Subject(),
					Detail:   err.Error(),
				})
			}
			continue
		}
		scanned = append(scanned, scannedArtifact{
			Artifact: a,
			exports:  exports,
		})
	}

	findings = append(findings, detectMangledLeaks(scanned)...)
	findings = append(findings, detectReservedPrefixes(scanned)...)
	findings = append(findings, detectVersionScriptViolations(scanned)...)
	findings = append(findings, detectNoVersionScript(scanned)...)
	findings = append(findings, detectDuplicateExports(scanned)...)
	return findings
}

func HasStrictFindings(findings []Finding) bool {
	for _, f := range findings {
		if f.Severity == "warn" || f.Severity == "error" {
			return true
		}
	}
	return false
}

func ReadELFExports(a Artifact) ([]string, error) {
	if _, err := os.Stat(a.OutputPath); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrMissingArtifact, a.OutputPath)
	}
	if err := checkDynamicSymbols(a.OutputPath); err != nil {
		return nil, err
	}
	if a.Toolchain == nil {
		return nil, errors.New("package has no resolved toolchain")
	}
	nm, err := toolchain.ResolveToolPath(a.Toolchain.Tools.NM, a.Toolchain.InstallPath)
	if err != nil {
		return nil, fmt.Errorf("resolve nm %q: %w", a.Toolchain.Tools.NM, err)
	}
	return readNMExports(nm, a.OutputPath)
}

func readNMExports(nm, path string) ([]string, error) {
	out, err := iexec.RunWithOptions(nm, []string{"-D", "--defined-only", path}, iexec.RunOptions{Quiet: true})
	if err != nil {
		return nil, err
	}
	return parseNMExports(string(out)), nil
}

func checkDynamicSymbols(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	var magic [4]byte
	if _, err := io.ReadFull(file, magic[:]); err != nil {
		return fmt.Errorf("read artifact header %s: %w", path, err)
	}
	if string(magic[:]) != elf.ELFMAG {
		return ErrNonELF
	}
	f, err := elf.NewFile(file)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, section := range f.Sections {
		if section.Type == elf.SHT_DYNSYM && section.Size > 0 {
			return nil
		}
	}
	return ErrNoDynamicSymbols
}

func parseNMExports(output string) []string {
	seen := make(map[string]bool)
	var syms []string
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		typ := fields[1]
		if typ == "A" || typ == "a" {
			continue
		}
		sym := fields[len(fields)-1]
		if idx := strings.Index(sym, "@"); idx >= 0 {
			sym = sym[:idx]
		}
		if sym == "" || seen[sym] || crtSymbols[sym] {
			continue
		}
		seen[sym] = true
		syms = append(syms, sym)
	}
	return syms
}

func detectMangledLeaks(artifacts []scannedArtifact) []Finding {
	var findings []Finding
	for i := range artifacts {
		a := &artifacts[i]
		for _, sym := range a.exports {
			if mangledRe.MatchString(sym) {
				findings = append(findings, Finding{
					Category: "mangled-leak",
					Severity: "warn",
					Subject:  a.Subject(),
					Symbol:   sym,
					Detail:   "C++ mangled symbol detected (missing visibility=hidden or version-script?)",
				})
			}
		}
	}
	return findings
}

func detectReservedPrefixes(artifacts []scannedArtifact) []Finding {
	var findings []Finding
	for i := range artifacts {
		a := &artifacts[i]
		for _, sym := range a.exports {
			for _, pfx := range reservedPrefixes {
				if strings.HasPrefix(sym, pfx) {
					findings = append(findings, Finding{
						Category: "reserved-prefix",
						Severity: "warn",
						Subject:  a.Subject(),
						Symbol:   sym,
						Detail:   fmt.Sprintf("reserved/internal prefix %q (likely runtime leak)", pfx),
					})
					break
				}
			}
		}
	}
	return findings
}

func detectVersionScriptViolations(artifacts []scannedArtifact) []Finding {
	var findings []Finding
	for i := range artifacts {
		a := &artifacts[i]
		if a.VersionScript == "" && a.VersionScriptPath == "" {
			continue
		}
		scriptPath := a.VersionScriptPath
		if scriptPath == "" {
			scriptPath = a.VersionScript
		}
		display := a.VersionScript
		if display == "" {
			display = scriptPath
		}
		declared, err := ParseVersionScriptGlobals(scriptPath)
		if err != nil {
			findings = append(findings, Finding{
				Category: "version-script-violation",
				Severity: "warn",
				Subject:  a.Subject(),
				Detail:   fmt.Sprintf("could not parse %s: %v", display, err),
			})
			continue
		}
		if declared == nil {
			continue
		}
		for _, sym := range a.exports {
			if !declared[sym] {
				findings = append(findings, Finding{
					Category: "version-script-violation",
					Severity: "warn",
					Subject:  a.Subject(),
					Symbol:   sym,
					Detail:   fmt.Sprintf("exported but not in %s global section", display),
				})
			}
		}
	}
	return findings
}

func detectNoVersionScript(artifacts []scannedArtifact) []Finding {
	var findings []Finding
	for i := range artifacts {
		a := &artifacts[i]
		if a.Kind == api.TargetShared && a.VersionScript == "" && a.VersionScriptPath == "" {
			findings = append(findings, Finding{
				Category: "no-version-script",
				Severity: "info",
				Subject:  a.Subject(),
				Detail:   "TargetShared without version-script; consider adding one to restrict exports",
			})
		}
	}
	return findings
}

func detectDuplicateExports(artifacts []scannedArtifact) []Finding {
	owners := make(map[string][]string)
	for i := range artifacts {
		a := &artifacts[i]
		for _, sym := range a.exports {
			owners[sym] = append(owners[sym], a.Subject())
		}
	}
	syms := make([]string, 0, len(owners))
	for sym, list := range owners {
		if len(list) > 1 {
			syms = append(syms, sym)
		}
	}
	sort.Strings(syms)
	var findings []Finding
	for _, sym := range syms {
		list := owners[sym]
		sort.Strings(list)
		findings = append(findings, Finding{
			Category: "duplicate-export",
			Severity: "warn",
			Symbol:   sym,
			Detail:   strings.Join(list, ", "),
		})
	}
	return findings
}

func ParseVersionScriptGlobals(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	content := string(data)
	inGlobal := false
	result := make(map[string]bool)
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "/*") || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "global:") || strings.Contains(line, "global:") {
			inGlobal = true
			rest := strings.SplitN(line, "global:", 2)[1]
			collectGlobalSymbols(rest, result)
			continue
		}
		if strings.HasPrefix(line, "local:") || strings.Contains(line, "local:") {
			inGlobal = false
			continue
		}
		if strings.HasPrefix(line, "};") || strings.HasPrefix(line, "}") {
			inGlobal = false
			continue
		}
		if inGlobal {
			collectGlobalSymbols(line, result)
		}
	}
	return result, nil
}

func collectGlobalSymbols(line string, result map[string]bool) {
	line = strings.TrimRight(line, ";")
	line = strings.TrimSpace(line)
	if line == "" || line == "*" {
		return
	}
	if strings.ContainsAny(line, " \t{};\"") {
		for _, tok := range strings.FieldsFunc(line, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '{' || r == '}' || r == ';' || r == '"'
		}) {
			if tok != "" && tok != "*" {
				result[tok] = true
			}
		}
		return
	}
	result[line] = true
}
