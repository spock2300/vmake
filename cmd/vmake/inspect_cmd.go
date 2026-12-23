package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	exec "github.com/spock2300/vmake/internal/exec"
	quietpkg "github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/resolver"
)

const inspectSchemaVersion = 1

type inspectEnvelope struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Command       string              `json:"command"`
	Batch         bool                `json:"batch,omitempty"`
	ID            string              `json:"id,omitempty"`
	Status        string              `json:"status"`
	Data          *inspectData        `json:"data,omitempty"`
	Diagnostics   []inspectDiagnostic `json:"diagnostics"`
}

type inspectBatchRequest struct {
	ID                 string
	Config             string
	Set                []string
	Units              []string
	NoTargets          bool
	ToolchainReadiness bool
}

type inspectEvalRequest struct {
	root               string
	rootErr            error
	configOverride     string
	setFlags           []string
	units              []string
	includeTargets     bool
	strictReadOnly     bool
	toolchainReadiness bool
	batch              bool
	id                 string
}

type inspectEvalResult struct {
	envelope *inspectEnvelope
	err      error
	usageErr bool
}

type inspectDiagnostic struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Unit     string `json:"unit,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Package  string `json:"package,omitempty"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	Rule     string `json:"rule,omitempty"`
	Fix      string `json:"fix,omitempty"`
}

type inspectBuildEnv struct {
	Optimization  string            `json:"optimization"`
	DebugInfo     bool              `json:"debugInfo"`
	Assertions    bool              `json:"assertions"`
	Toolchain     string            `json:"toolchain"`
	ToolchainInfo *inspectToolchain `json:"toolchainInfo,omitempty"`
}

type inspectGlobalFlags struct {
	GlobalOptionDefs map[string]inspectOptionDef `json:"globalOptionDefs,omitempty"`
	GlobalCFlags     []string                    `json:"globalCFlags,omitempty"`
	GlobalCxxFlags   []string                    `json:"globalCxxFlags,omitempty"`
	GlobalLdFlags    []string                    `json:"globalLdFlags,omitempty"`
	GlobalLinks      []string                    `json:"globalLinks,omitempty"`
	GlobalDefines    []string                    `json:"globalDefines,omitempty"`
}

type inspectUnit struct {
	Name      string   `json:"name"`
	Install   bool     `json:"install"`
	Roots     []string `json:"roots"`
	DependsOn []string `json:"dependsOn,omitempty"`
	inspectBuildEnv
	Global map[string]any `json:"global"`
	inspectGlobalFlags
	Packages []inspectPackage `json:"packages"`
	Graph    []inspectEdge    `json:"graph"`
}

type inspectData struct {
	Root         string `json:"root"`
	ConfigFile   string `json:"configFile"`
	ConfigSHA256 string `json:"configSha256"`
	inspectBuildEnv
	Global map[string]any `json:"global,omitempty"`
	inspectGlobalFlags
	Overrides              map[string]any               `json:"overrides,omitempty"`
	Roots                  []string                     `json:"roots,omitempty"`
	Containers             []inspectContainer           `json:"containers,omitempty"`
	Packages               []inspectPackage             `json:"packages,omitempty"`
	Graph                  []inspectEdge                `json:"graph"`
	Units                  []inspectUnit                `json:"units,omitempty"`
	InactiveUnits          []string                     `json:"inactiveUnits,omitempty"`
	CompileDatabase        string                       `json:"compileDatabase"`
	CompileDatabasePresent bool                         `json:"compileDatabasePresent"`
	BuildReport            string                       `json:"buildReport"`
	BuildReportPresent     bool                         `json:"buildReportPresent"`
	TestReport             string                       `json:"testReport"`
	TestReportPresent      bool                         `json:"testReportPresent"`
	InstallPrefix          string                       `json:"installPrefix"`
	InstallManifest        string                       `json:"installManifest"`
	ToolchainReadiness     *pipeline.ToolchainReadiness `json:"toolchainReadiness,omitempty"`
}

type inspectToolchain struct {
	Name         string `json:"name"`
	TargetOS     string `json:"targetOs,omitempty"`
	TargetTriple string `json:"targetTriple,omitempty"`
	InstallPath  string `json:"installPath,omitempty"`
	CC           string `json:"cc,omitempty"`
	CXX          string `json:"cxx,omitempty"`
	AR           string `json:"ar,omitempty"`
	LD           string `json:"ld,omitempty"`
}

type inspectCondition struct {
	Op       string             `json:"op"`
	Option   string             `json:"option,omitempty"`
	Values   []any              `json:"values,omitempty"`
	Children []inspectCondition `json:"children,omitempty"`
}

type inspectRejectRule struct {
	Condition inspectCondition `json:"condition"`
	Reason    string           `json:"reason"`
}

type inspectUnitRequire struct {
	Condition *inspectCondition `json:"condition,omitempty"`
	Units     []string          `json:"units"`
}

type inspectOptionDef struct {
	Type        string            `json:"type"`
	Default     any               `json:"default,omitempty"`
	Min         *int              `json:"min,omitempty"`
	Max         *int              `json:"max,omitempty"`
	ShowIf      *inspectCondition `json:"showIf,omitempty"`
	Description string            `json:"description,omitempty"`
	Values      []string          `json:"values,omitempty"`
	Group       string            `json:"group,omitempty"`
	Internal    bool              `json:"internal,omitempty"`
	Advanced    bool              `json:"advanced,omitempty"`
}

type inspectContainer struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	Repo         string   `json:"repo,omitempty"`
	Version      string   `json:"version,omitempty"`
	Commit       string   `json:"commit,omitempty"`
	URL          string   `json:"url,omitempty"`
	Dir          string   `json:"dir,omitempty"`
	Linked       bool     `json:"linked,omitempty"`
	LinkPath     string   `json:"linkPath,omitempty"`
	ScriptModule string   `json:"scriptModule,omitempty"`
	Usages       []string `json:"usages,omitempty"`
}

type inspectPackage struct {
	Name          string                      `json:"name"`
	Kind          string                      `json:"kind"`
	Container     string                      `json:"container,omitempty"`
	Repo          string                      `json:"repo,omitempty"`
	Version       string                      `json:"version,omitempty"`
	Commit        string                      `json:"commit,omitempty"`
	URL           string                      `json:"url,omitempty"`
	Path          string                      `json:"path,omitempty"`
	PackageDir    string                      `json:"packageDir,omitempty"`
	SrcDir        string                      `json:"srcDir,omitempty"`
	SourceDir     string                      `json:"sourceDir,omitempty"`
	SourcePresent bool                        `json:"sourcePresent"`
	Linked        bool                        `json:"linked,omitempty"`
	LinkPath      string                      `json:"linkPath,omitempty"`
	BuildDir      string                      `json:"buildDir,omitempty"`
	BuildKey      string                      `json:"buildKey,omitempty"`
	Needed        bool                        `json:"needed"`
	Host          bool                        `json:"host,omitempty"`
	Description   string                      `json:"description,omitempty"`
	Toolchain     string                      `json:"toolchain,omitempty"`
	Platform      *inspectPlatform            `json:"platform,omitempty"`
	Options       map[string]any              `json:"options,omitempty"`
	DerivedFrom   map[string]string           `json:"derivedFrom,omitempty"`
	ExplicitScope map[string]string           `json:"explicitScope,omitempty"`
	OptionDefs    map[string]inspectOptionDef `json:"optionDefs,omitempty"`
	RejectRules   []inspectRejectRule         `json:"rejectRules,omitempty"`
	UnitRequires  []inspectUnitRequire        `json:"unitRequires,omitempty"`
	Deps          []string                    `json:"deps"`
	Targets       []inspectTarget             `json:"targets,omitempty"`
}

type inspectPlatform struct {
	TargetOS     string `json:"targetOs"`
	TargetTriple string `json:"targetTriple"`
}

type inspectTarget struct {
	Name              string                    `json:"name"`
	Kind              string                    `json:"kind"`
	Default           bool                      `json:"default"`
	Test              bool                      `json:"test"`
	Files             []string                  `json:"files,omitempty"`
	ExcludedFiles     []string                  `json:"excludedFiles,omitempty"`
	Includes          []string                  `json:"includes,omitempty"`
	PublicIncludes    []string                  `json:"publicIncludes,omitempty"`
	Defines           []string                  `json:"defines,omitempty"`
	PublicDefines     []string                  `json:"publicDefines,omitempty"`
	CFlags            []string                  `json:"cFlags,omitempty"`
	PublicCFlags      []string                  `json:"publicCFlags,omitempty"`
	CxxFlags          []string                  `json:"cxxFlags,omitempty"`
	PublicCxxFlags    []string                  `json:"publicCxxFlags,omitempty"`
	LdFlags           []string                  `json:"ldFlags,omitempty"`
	PublicLdFlags     []string                  `json:"publicLdFlags,omitempty"`
	Links             []string                  `json:"links,omitempty"`
	PublicLinks       []string                  `json:"publicLinks,omitempty"`
	Deps              []string                  `json:"deps,omitempty"`
	PrivateDeps       []string                  `json:"privateDeps,omitempty"`
	ObjectInputs      []string                  `json:"objectInputs,omitempty"`
	UnitDeps          []api.CrossUnitOutputEdge `json:"unitDeps,omitempty"`
	LinkerScript      string                    `json:"linkerScript,omitempty"`
	KeepGlobalSymbols string                    `json:"keepGlobalSymbols,omitempty"`
	Inputs            []string                  `json:"inputs,omitempty"`
	Outputs           []string                  `json:"outputs,omitempty"`
	NamedOutputs      map[string]string         `json:"namedOutputs,omitempty"`
	Meta              map[string]any            `json:"meta,omitempty"`
	ActionInputs      map[string]any            `json:"actionInputs,omitempty"`
	PostLinkOutputs   []string                  `json:"postLinkOutputs,omitempty"`
	Output            string                    `json:"output,omitempty"`
	InstallDir        string                    `json:"installDir,omitempty"`
	NoInstall         bool                      `json:"noInstall,omitempty"`
	Installs          []inspectInstall          `json:"installs,omitempty"`
	InstallPath       string                    `json:"installPath,omitempty"`
	InstallPaths      []string                  `json:"installPaths,omitempty"`
}

type inspectInstall struct {
	Source string `json:"source"`
	Dest   string `json:"dest"`
}

type inspectEdge struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Kinds []string `json:"kinds,omitempty"`
	Via   []string `json:"via,omitempty"`
}

type inspectOverride struct {
	unitName string
	pkgName  string
	optName  string
	raw      string
	value    any
}

func (app *cliApp) newInspectCmd() *cobra.Command {
	var setFlags []string
	var unitFlags []string
	var noTargets bool
	var toolchainReadiness bool
	var batchPath string
	cmd := &cobra.Command{
		Use:   "inspect",
		Short: "Print a machine-readable project model",
		Long: `Print the resolved project model as one JSON document (schemaVersion 1).

The document reports the project root, active configuration, build mode,
toolchain, effective global values, roots, packages, targets, package
dependency graph, the compile-database and build/test-report paths and
presence, and each needed package's active build directory when known. Every target reports
its declared file patterns and its own declared cFlags, cxxFlags and ldFlags
when non-empty, in declaration order: raw AddCFlags, AddCxxFlags and AddLdFlags
values without package/global flags, toolchain defaults or action signatures.
Top-level globalCFlags, globalCxxFlags, globalLdFlags, globalLinks and
globalDefines report merged AddGlobal* values from needed packages (not target
flags or toolchain defaults). Diagnostics is always an array.

All script phases run with the restricted read-only interpreter: file writes
and deletes, process execution, network clients, working-directory changes
(os.Chdir and os.File.Chdir), os.Exit/syscall and side-effecting api helpers
are rejected with a read-only inspection error. OnBuild must still stay
declarative: declare targets and deferred actions (WriteBuildFile, GenerateFile,
Generate, SetBuildFunc) instead of writing files or running commands; move side
effects into SetBuildFunc or generators for real builds. A package whose target
declaration fails for another reason has its targets omitted and is warned; a
read-only violation fails inspection with VMAKE_E_INSPECT. The interpreter is a
capability limit, not an OS sandbox; inspect only trusted projects. vmake's own
state files are unaffected.

--set overrides a configuration option for this run only; nothing is written to
configs/default.json. Values are coerced by the declared option type: bool accepts
true/false, on/off, and 1/0; int requires an integer; string and choice values
keep their raw text, so a string can be "42" or "true". Unknown packages, unknown
options, wrong value types and invalid choice values are rejected.

With --toolchain-readiness, data.toolchainReadiness reports a static,
read-only readiness model without executing compilers or tools, reading
archives, installing or downloading toolchains, plugin code, network requests
or state writes. It is computed from static definitions and executable-bit /
PATH checks only and adds no tool probes even with targets enabled. The report
includes preSelection checks for every evaluated unit using the build's
default-toolchain binding and target-graph demand calculation (including
host package target-kind upgrades), additive toolchain.installation state
(installed/required/indeterminate), and an advisory ifCompilerRequired check for
host packages whose compiler demand depends on unavailable target declaration.
Host packages whose compiler demand depends on target declarations that are
unavailable (for example with --no-targets or failed declaration) and
unavailable dynamic/plugin toolchains are reported as indeterminate with a
reason instead of being guessed or reported missing. Preflight renders the
build validation gates statically: pre-bound CompilerTools validates required
fields and configured/required tools, NoCompilerTools validates required
definition fields, HostCompilerOptional only requires the toolchain to be
loadable (host void targets do not report missing required fields), and a
host target-graph upgrade to CompilerTools checks build ResolveTools' tool set
(CC/CXX/AR plus configured optional tools; an unconfigured ld does not block).
For static manifest toolchains the exact host/version installation directory is
re-statted read-only per request, so --batch requests see directories created
or removed between requests like a fresh single inspect, while toolchain
definitions, trust records and manifest contents remain the process-start
snapshot. The flag may be combined with -c/--config, -s/--set, --unit,
--no-targets, -C and --batch; without the flag inspect output and behavior are
unchanged and data.toolchainReadiness is absent.

With --no-targets, OnBuild target declaration is skipped for every package, so
data.packages[].targets is omitted and no VMAKE_W_TARGET_DECLARE
diagnostics are produced. Package, option, graph, source-presence and directory
data are still reported. This mode reads existing trusted sources only. It does
not fetch, update project state, run extension plugins or probe compilers; only
static toolchain definitions are loaded, so plugin-registered toolchains and
global flags are unavailable. Configuration callbacks still use the same
restricted read-only interpreter, which is not an OS sandbox; inspect only
trusted projects.
Build directories and keys are reported only for compiler-independent packages
with known inputs. Skipped plugins can supply global flags, making keys unknown.
Missing required local dependencies yield VMAKE_E_SOURCE_REQUIRED.
With --unit, this mode reports just the named units:
upstream artifact edges are only known after target declaration.

With --batch <requests.jsonl|->, inspect reads one JSON request object per line
from a file or stdin and writes one compact JSON response envelope per line to
stdout in strict input order (flushed per line) with "batch": true and "id".
The token immediately after --batch is the file path or '-' for stdin, so put
other flags after it (for example: inspect --batch - --toolchain-readiness <
requests.jsonl); '--batch --toolchain-readiness' treats the flag as a path.
Each request supports id (required, non-empty, unique), config, set, units,
noTargets, and toolchainReadiness (boolean, default false).
--toolchain-readiness with --batch (after the path or '-') enables readiness
for every request; responses include
data.toolchainReadiness only when the CLI flag or the request field is true. Batch mode is strictly read-only and offline: it never creates or
modifies .vmake/, .gitignore, lock or trust files, and never fetches or
materializes missing sources. Batch never executes extension plugin code (Main
or hooks) and loads only trusted static extension definitions (such as
toolchain.json); toolchains and global flags registered dynamically by a plugin
are unsupported. In batch results buildDir and buildKey are computed from
static definitions only; if a plugin relies on dynamic registration, batch
output can differ from single inspect (declare the needed definitions
statically or use single inspect). Readiness installation directory existence
is re-statted read-only per request; definitions, trust and manifest contents
stay the startup snapshot. Batch adds no batch-only warnings and keeps the same
diagnostics as single inspect when static definitions suffice. --batch cannot
be combined with -c/--config, -s/--set, --unit, or --no-targets. Exit
codes: 0 if all requests succeed, 1 if any request returns status "error", 2
for CLI, JSON, protocol, or duplicate-id errors.

On success the envelope has status "ok". Inspection failures have status "error"
with diagnostics and a human-readable error on stderr. A bad --set exits 1;
using --unit in a single-unit configuration exits 2.`,
		Args: cobra.NoArgs,
	}
	addConfigFlag(cmd)
	cmd.Flags().StringArrayVarP(&setFlags, "set", "s", nil, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	cmd.Flags().StringArrayVar(&unitFlags, "unit", nil, "select build unit(s) (repeatable; includes upstream dependencies when targets are declared)")
	cmd.Flags().BoolVar(&noTargets, "no-targets", false, "read existing configuration without writes or OnBuild")
	cmd.Flags().StringVar(&batchPath, "batch", "", "read JSONL inspect requests from a file path or '-' for stdin")
	cmd.Flags().BoolVar(&toolchainReadiness, "toolchain-readiness", false, "include static read-only toolchain readiness in data.toolchainReadiness")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("batch") {
			if strings.TrimSpace(batchPath) == "" {
				return &usageError{err: fmt.Errorf("--batch requires a file path or '-'")}
			}
			var conflicts []string
			if cmd.Flags().Changed("config") || strings.TrimSpace(configFlag) != "" {
				conflicts = append(conflicts, "-c/--config")
			}
			if cmd.Flags().Changed("set") {
				conflicts = append(conflicts, "-s/--set")
			}
			if cmd.Flags().Changed("unit") {
				conflicts = append(conflicts, "--unit")
			}
			if cmd.Flags().Changed("no-targets") {
				conflicts = append(conflicts, "--no-targets")
			}
			if len(conflicts) > 0 {
				return &usageError{err: fmt.Errorf("--batch cannot be combined with %s", strings.Join(conflicts, ", "))}
			}
			if app.loadPlugins {
				loadPlugins(app, true)
			}
			return app.runInspectBatch(cmd.Context(), cmd.InOrStdin(), batchPath, toolchainReadiness)
		}
		if app.loadPlugins {
			loadPlugins(app, noTargets || toolchainReadiness)
		}
		return app.runInspect(cmd.Context(), setFlags, unitFlags, !noTargets, toolchainReadiness)
	}
	return cmd
}

func (app *cliApp) runInspect(execution context.Context, setFlags []string, unitFlags []string, includeTargets, toolchainReadiness bool) error {
	root, err := resolveProjectRoot()
	if err != nil && !errors.Is(err, errNotInProject) {
		fatalUsage("%v", err)
	}
	res := app.evaluateInspectRequest(execution, inspectEvalRequest{
		root:               root,
		rootErr:            err,
		setFlags:           setFlags,
		units:              unitFlags,
		includeTargets:     includeTargets,
		toolchainReadiness: toolchainReadiness,
	})
	if writeErr := app.writeInspectEnvelope(res.envelope); writeErr != nil {
		return writeErr
	}
	if res.err != nil {
		if res.usageErr {
			return &usageError{err: res.err}
		}
		return res.err
	}
	for _, diagnostic := range res.envelope.Diagnostics {
		if diagnostic.Severity == "error" {
			app.errorf("Error: %s\n", diagnostic.Message)
		} else {
			app.errorf("Warning: %s\n", diagnostic.Message)
		}
	}
	return nil
}

func (app *cliApp) runInspectBatch(execution context.Context, stdin io.Reader, batchPath string, toolchainReadiness bool) error {
	var input io.Reader
	if batchPath == "-" {
		input = stdin
		if input == nil {
			input = os.Stdin
		}
	} else {
		f, err := os.Open(batchPath)
		if err != nil {
			return &usageError{err: fmt.Errorf("open batch file %q: %w", batchPath, err)}
		}
		defer f.Close()
		input = f
	}

	root, rootErr := resolveProjectRoot()
	if rootErr != nil && !errors.Is(rootErr, errNotInProject) {
		return &usageError{err: rootErr}
	}

	realStdout := app.stdout
	flusher, _ := realStdout.(interface{ Flush() error })
	reader := bufio.NewReader(input)
	seenIDs := make(map[string]bool)
	lineNo := 0
	total := 0
	failed := 0

	for {
		rawLine, readErr := reader.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return &usageError{err: fmt.Errorf("read batch input: %w", readErr)}
		}
		if errors.Is(readErr, io.EOF) && len(rawLine) == 0 {
			break
		}
		lineNo++
		line := strings.TrimRight(string(rawLine), "\r\n")
		req, err := parseInspectBatchRequest(line, lineNo)
		if err != nil {
			return &usageError{err: err}
		}
		if seenIDs[req.ID] {
			return &usageError{err: fmt.Errorf("line %d: duplicate batch request id %q", lineNo, req.ID)}
		}
		seenIDs[req.ID] = true
		total++

		res := app.evaluateInspectRequest(execution, inspectEvalRequest{
			root:               root,
			rootErr:            rootErr,
			configOverride:     req.Config,
			setFlags:           req.Set,
			units:              req.Units,
			includeTargets:     !req.NoTargets,
			strictReadOnly:     true,
			toolchainReadiness: toolchainReadiness || req.ToolchainReadiness,
			batch:              true,
			id:                 req.ID,
		})
		if res.envelope.Status != "ok" {
			failed++
		}
		if err := writeInspectBatchLine(realStdout, flusher, res.envelope); err != nil {
			return err
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}

	if failed > 0 {
		return fmt.Errorf("batch inspect: %d of %d request(s) failed", failed, total)
	}
	return nil
}

func writeInspectBatchLine(w io.Writer, flusher interface{ Flush() error }, envelope *inspectEnvelope) error {
	raw, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if _, err := w.Write(raw); err != nil {
		return err
	}
	if flusher != nil {
		return flusher.Flush()
	}
	return nil
}

func parseInspectBatchRequest(line string, lineNo int) (inspectBatchRequest, error) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return inspectBatchRequest{}, fmt.Errorf("line %d: empty JSONL request", lineNo)
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	var raw map[string]json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return inspectBatchRequest{}, fmt.Errorf("line %d: invalid JSON request: %w", lineNo, err)
	}
	if raw == nil {
		return inspectBatchRequest{}, fmt.Errorf("line %d: request must be a JSON object", lineNo)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return inspectBatchRequest{}, fmt.Errorf("line %d: unexpected trailing JSON content", lineNo)
	}

	var req inspectBatchRequest
	hasID := false
	for key, val := range raw {
		vTrim := bytes.TrimSpace(val)
		switch key {
		case "id":
			hasID = true
			if len(vTrim) == 0 || vTrim[0] != '"' {
				return inspectBatchRequest{}, fmt.Errorf("line %d: field \"id\" must be a non-empty string", lineNo)
			}
			if err := json.Unmarshal(vTrim, &req.ID); err != nil {
				return inspectBatchRequest{}, fmt.Errorf("line %d: invalid field \"id\": %w", lineNo, err)
			}
		case "config":
			if len(vTrim) == 0 || vTrim[0] != '"' {
				return inspectBatchRequest{}, fmt.Errorf("line %d: field \"config\" must be a string", lineNo)
			}
			if err := json.Unmarshal(vTrim, &req.Config); err != nil {
				return inspectBatchRequest{}, fmt.Errorf("line %d: invalid field \"config\": %w", lineNo, err)
			}
		case "set":
			items, err := decodeStrictStringSlice(vTrim)
			if err != nil {
				return inspectBatchRequest{}, fmt.Errorf("line %d: field \"set\": %w", lineNo, err)
			}
			req.Set = items
		case "units":
			items, err := decodeStrictStringSlice(vTrim)
			if err != nil {
				return inspectBatchRequest{}, fmt.Errorf("line %d: field \"units\": %w", lineNo, err)
			}
			req.Units = items
		case "noTargets":
			if !bytes.Equal(vTrim, []byte("true")) && !bytes.Equal(vTrim, []byte("false")) {
				return inspectBatchRequest{}, fmt.Errorf("line %d: field \"noTargets\" must be a boolean", lineNo)
			}
			if err := json.Unmarshal(vTrim, &req.NoTargets); err != nil {
				return inspectBatchRequest{}, fmt.Errorf("line %d: invalid field \"noTargets\": %w", lineNo, err)
			}
		case "toolchainReadiness":
			if !bytes.Equal(vTrim, []byte("true")) && !bytes.Equal(vTrim, []byte("false")) {
				return inspectBatchRequest{}, fmt.Errorf("line %d: field \"toolchainReadiness\" must be a boolean", lineNo)
			}
			if err := json.Unmarshal(vTrim, &req.ToolchainReadiness); err != nil {
				return inspectBatchRequest{}, fmt.Errorf("line %d: invalid field \"toolchainReadiness\": %w", lineNo, err)
			}
		default:
			return inspectBatchRequest{}, fmt.Errorf("line %d: unknown request field %q (allowed: id, config, set, units, noTargets, toolchainReadiness)", lineNo, key)
		}
	}
	if !hasID || strings.TrimSpace(req.ID) == "" {
		return inspectBatchRequest{}, fmt.Errorf("line %d: field \"id\" is required and must be a non-empty string", lineNo)
	}
	return req, nil
}

func decodeStrictStringSlice(raw []byte) ([]string, error) {
	if len(raw) == 0 || raw[0] != '[' {
		return nil, fmt.Errorf("must be an array of strings")
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(raw, &elems); err != nil {
		return nil, fmt.Errorf("must be an array of strings: %w", err)
	}
	out := make([]string, len(elems))
	for i, elem := range elems {
		trimmed := bytes.TrimSpace(elem)
		if len(trimmed) == 0 || trimmed[0] != '"' {
			return nil, fmt.Errorf("element %d must be a string", i)
		}
		if err := json.Unmarshal(trimmed, &out[i]); err != nil {
			return nil, fmt.Errorf("element %d: %w", i, err)
		}
	}
	return out, nil
}

func (app *cliApp) evaluateInspectRequest(execution context.Context, req inspectEvalRequest) (res inspectEvalResult) {
	envelope := &inspectEnvelope{
		SchemaVersion: inspectSchemaVersion,
		Command:       "inspect",
		Batch:         req.batch,
		ID:            req.id,
		Status:        "ok",
		Diagnostics:   []inspectDiagnostic{},
	}
	res.envelope = envelope

	fail := func(code string, err error, usage bool) inspectEvalResult {
		message := inspectOneLine(err.Error())
		envelope.Status = "error"
		envelope.Data = nil
		envelope.Diagnostics = []inspectDiagnostic{{Severity: "error", Code: code, Message: message}}
		return inspectEvalResult{envelope: envelope, err: errors.New(message), usageErr: usage}
	}

	origCwd, cwdErr := os.Getwd()
	restoreStdout := quietpkg.SilenceStdout()
	restoreStderr := quietpkg.SilenceStderr()
	origOut, origErr := app.stdout, app.stderr
	if req.batch {
		vlog.SetOutput(io.Discard)
		vlog.SetErrorOutput(io.Discard)
		exec.SetOutput(io.Discard)
		exec.SetErrorOutput(io.Discard)
	}
	defer func() {
		restoreStdout()
		restoreStderr()
		if req.batch {
			vlog.SetOutput(origOut)
			vlog.SetErrorOutput(origErr)
			exec.SetOutput(origOut)
			exec.SetErrorOutput(origErr)
		}
		if cwdErr == nil && origCwd != "" {
			_ = os.Chdir(origCwd)
		}
		if req.strictReadOnly {
			_ = app.close()
		}
	}()
	defer func() {
		if r := recover(); r != nil {
			if !req.batch {
				if _, isExit := r.(*exitCodeError); isExit {
					panic(r)
				}
			}
			var err error
			if e, ok := r.(error); ok {
				err = fmt.Errorf("panic during inspect: %w", e)
			} else {
				err = fmt.Errorf("panic during inspect: %v", r)
			}
			res = fail("VMAKE_E_INSPECT", err, false)
		}
	}()

	overrides, err := parseInspectOverrides(req.setFlags)
	if err != nil {
		return fail("VMAKE_E_OPTION", err, false)
	}
	if req.rootErr != nil {
		return fail("VMAKE_E_INSPECT", req.rootErr, false)
	}

	staticReadiness := req.toolchainReadiness
	readOnlyInspect := !req.includeTargets || staticReadiness
	policy := &resolver.LockPolicy{
		ReadOnly:        req.strictReadOnly || !req.includeTargets || staticReadiness,
		Offline:         req.strictReadOnly || staticReadiness,
		ReadOnlyScripts: true,
	}
	session, failure := app.openInspection(inspectionRequest{
		project: projectOptions{
			execution:      execution,
			root:           req.root,
			configOverride: req.configOverride,
			overrides:      overrides,
			policy:         policy,
		},
		quiet:           true,
		execQuiet:       true,
		facts:           true,
		units:           req.units,
		includeAll:      true,
		includeTargets:  req.includeTargets,
		staticReadiness: req.toolchainReadiness,
		initializeRoot:  !req.strictReadOnly && req.includeTargets && !staticReadiness,
		quietScripts:    true,
		readOnlyInspect: &readOnlyInspect,
	})
	if failure != nil {
		if _, ok := errors.AsType[*buildscript.VisibilityConfigError](failure); ok {
			return fail(buildscript.CodeVisibilityConfig, failure, false)
		}
		if errors.Is(failure, resolver.ErrSourceRequired) {
			return fail("VMAKE_E_SOURCE_REQUIRED", failure, false)
		}
		if failure.Kind == pipeline.FailureUsage {
			return fail("VMAKE_E_OPTION", failure, !req.batch && failure.Stage != stageOverride)
		}
		return fail("VMAKE_E_INSPECT", failure, false)
	}
	defer session.Close()

	data, diagnostics := encodeProjectInspect(session.project, req.includeTargets)
	if req.toolchainReadiness {
		data.ToolchainReadiness = session.project.ToolchainReadiness()
	}
	envelope.Data = data
	envelope.Diagnostics = diagnostics
	return res
}

func encodeProjectInspect(proj *pipeline.ProjectInspection, includeTargets bool) (*inspectData, []inspectDiagnostic) {
	if !proj.MultiUnit {
		return encodeInspect(proj.Single().Inspection, includeTargets)
	}
	data := &inspectData{
		Root:                   proj.Root,
		ConfigFile:             proj.ConfigFile,
		ConfigSHA256:           proj.ConfigSHA256,
		Overrides:              proj.Overrides,
		CompileDatabase:        proj.CompileDatabase,
		CompileDatabasePresent: proj.CompileDatabasePresent,
		BuildReport:            proj.BuildReport,
		BuildReportPresent:     proj.BuildReportPresent,
		TestReport:             proj.TestReport,
		TestReportPresent:      proj.TestReportPresent,
		InstallPrefix:          proj.InstallPrefix,
		InstallManifest:        proj.InstallManifest,
		Containers:             encodeContainers(proj.Containers),
		Units:                  make([]inspectUnit, 0, len(proj.Units)),
		InactiveUnits:          append([]string(nil), proj.InactiveUnits...),
	}
	diagnostics := make([]inspectDiagnostic, 0)
	var visDiagnostics []inspectDiagnostic
	for _, u := range proj.Units {
		uData, uDiags := encodeInspect(u.Inspection, includeTargets)
		for _, d := range uDiags {
			d.Unit = u.Name
			if d.Code == pipeline.CodeVisibility {
				visDiagnostics = append(visDiagnostics, d)
			} else {
				diagnostics = append(diagnostics, d)
			}
		}
		if uData == nil {
			continue
		}
		data.Units = append(data.Units, inspectUnit{
			Name:               u.Name,
			Install:            u.Install,
			Roots:              append([]string(nil), u.Roots...),
			DependsOn:          append([]string(nil), u.DependsOn...),
			inspectBuildEnv:    uData.inspectBuildEnv,
			Global:             uData.Global,
			inspectGlobalFlags: uData.inspectGlobalFlags,
			Packages:           uData.Packages,
			Graph:              uData.Graph,
		})
	}
	if len(visDiagnostics) > 0 {
		slices.SortFunc(visDiagnostics, func(a, b inspectDiagnostic) int {
			return cmp.Or(
				cmp.Compare(a.Unit, b.Unit),
				cmp.Compare(a.From, b.From),
				cmp.Compare(a.To, b.To),
				cmp.Compare(a.Rule, b.Rule),
			)
		})
		diagnostics = append(diagnostics, visDiagnostics...)
	}
	return data, diagnostics
}

func encodeContainers(containers []pipeline.ContainerFacts) []inspectContainer {
	if len(containers) == 0 {
		return nil
	}
	out := make([]inspectContainer, len(containers))
	for i, c := range containers {
		out[i] = inspectContainer(c)
	}
	return out
}

func (app *cliApp) writeInspectEnvelope(envelope *inspectEnvelope) error {
	encoder := json.NewEncoder(app.stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(envelope)
}

func inspectOneLine(message string) string {
	return strings.Join(strings.Fields(message), " ")
}

func parseInspectOverrides(flags []string) ([]inspectOverride, error) {
	overrides := make([]inspectOverride, 0, len(flags))
	for _, flag := range flags {
		unitName, pkgName, optName, raw, err := config.ParseUnitSetFlag(flag)
		if err != nil {
			return nil, err
		}
		overrides = append(overrides, inspectOverride{unitName: unitName, pkgName: pkgName, optName: optName, raw: raw})
	}
	return overrides, nil
}

func (o inspectOverride) key() string {
	k := o.optName
	if o.pkgName != "" {
		k = o.pkgName + ":" + o.optName
	}
	if o.unitName != "" {
		return "@" + o.unitName + ":" + k
	}
	return k
}

func inspectOverrideValues(overrides []inspectOverride) map[string]any {
	if len(overrides) == 0 {
		return nil
	}
	values := make(map[string]any, len(overrides))
	for _, override := range overrides {
		values[override.key()] = override.value
	}
	return values
}

func encodeInspect(inspection *pipeline.Inspection, includeTargets bool) (*inspectData, []inspectDiagnostic) {
	if err := inspection.GraphError(); err != nil {
		return nil, []inspectDiagnostic{{
			Severity: "error",
			Code:     "VMAKE_E_INSPECT",
			Message:  err.Error(),
		}}
	}
	global := inspection.GlobalValues
	if global == nil {
		global = make(map[string]any)
	}
	data := &inspectData{
		Root:         inspection.Root,
		ConfigFile:   inspection.ConfigFile,
		ConfigSHA256: inspection.ConfigSHA256,
		inspectBuildEnv: inspectBuildEnv{
			Optimization:  inspection.Axes.Optimization,
			DebugInfo:     inspection.Axes.DebugInfo,
			Assertions:    inspection.Axes.Assertions,
			Toolchain:     inspection.TcName,
			ToolchainInfo: inspectToolchainInfo(inspection),
		},
		Global: global,
		inspectGlobalFlags: inspectGlobalFlags{
			GlobalOptionDefs: inspectOptionDefs(inspection.GlobalOptionDefs()),
			GlobalCFlags:     inspection.GlobalCFlags,
			GlobalCxxFlags:   inspection.GlobalCxxFlags,
			GlobalLdFlags:    inspection.GlobalLdFlags,
			GlobalLinks:      inspection.GlobalLinks,
			GlobalDefines:    inspection.GlobalMacroDefines,
		},
		Overrides:              inspection.Overrides,
		Roots:                  inspection.GraphRoots(),
		Containers:             encodeContainers(inspection.Containers()),
		Packages:               make([]inspectPackage, 0, len(inspection.Packages())),
		Graph:                  encodeEdges(inspection.GraphEdges()),
		CompileDatabase:        inspection.CompileDatabase,
		CompileDatabasePresent: inspection.CompileDatabasePresent,
		BuildReport:            inspection.BuildReport,
		BuildReportPresent:     inspection.BuildReportPresent,
		TestReport:             inspection.TestReport,
		TestReportPresent:      inspection.TestReportPresent,
		InstallPrefix:          inspection.InstallPrefix,
		InstallManifest:        inspection.InstallManifest,
	}
	for _, name := range inspection.Packages() {
		facts, ok := inspection.Facts(name)
		if !ok {
			continue
		}
		view, viewOK := inspection.Package(name)
		pkg := inspectPackage{
			Name:          name,
			Kind:          facts.Kind,
			Container:     facts.Container,
			Repo:          facts.Repo,
			Version:       facts.Version,
			Commit:        facts.Commit,
			URL:           facts.URL,
			Path:          facts.Path,
			PackageDir:    facts.PackageDir,
			SrcDir:        facts.SrcDir,
			SourceDir:     view.SourceDir(),
			SourcePresent: facts.SourcePresent,
			Linked:        facts.Linked,
			LinkPath:      facts.LinkPath,
			Needed:        view.Needed,
			Host:          facts.Host,
			Description:   facts.Description,
			Deps:          inspectSortedStrings(facts.Deps),
		}
		if view.Toolchain != nil {
			pkg.Toolchain = view.Toolchain.Name
		}
		pkg.Options = inspectPackageOptions(view)
		pkg.DerivedFrom = view.DerivedFrom()
		pkg.ExplicitScope = view.ExplicitScope()
		if view.Platform != nil {
			pkg.Platform = &inspectPlatform{TargetOS: view.Platform.OS, TargetTriple: view.Platform.Triple}
		}
		pkg.OptionDefs = inspectOptionDefs(view.OptionDefs())
		pkg.RejectRules = encodeInspectRejectRules(view.RejectRules())
		pkg.UnitRequires = encodeInspectUnitRequires(view.UnitRequires())
		if pkg.Needed {
			if viewOK && !view.Skipped && view.Dirs.BuildDir != "" {
				pkg.BuildDir = view.Dirs.BuildDir
				if view.Layout != nil {
					pkg.BuildKey = view.Layout.BuildKey
				}
			}
			if includeTargets && facts.SourcePresent {
				pkg.Targets = encodeTargets(inspection.Targets(name), inspection.Installs(name))
			}
		}
		data.Packages = append(data.Packages, pkg)
	}
	if includeTargets {
		for i := range data.Packages {
			data.Packages[i].Deps = inspectSortedStrings(inspection.PackageDeps(data.Packages[i].Name))
		}
	}
	diagnostics := make([]inspectDiagnostic, 0, len(inspection.Diagnostics()))
	for _, diagnostic := range inspection.Diagnostics() {
		diagnostics = append(diagnostics, inspectDiagnostic{
			Severity: diagnostic.Severity,
			Code:     diagnostic.Code,
			Message:  diagnostic.Message,
			Unit:     diagnostic.Unit,
			Fix:      diagnostic.Fix,
			Package:  diagnostic.Package,
			From:     diagnostic.From,
			To:       diagnostic.To,
			Rule:     diagnostic.Rule,
		})
	}
	return data, diagnostics
}

func encodeTargets(facts []pipeline.TargetFacts, installItems []api.InstallItem) []inspectTarget {
	if len(facts) == 0 {
		return nil
	}
	installs := make([]inspectInstall, 0, len(installItems))
	for _, item := range installItems {
		installs = append(installs, inspectInstall{Source: item.Src, Dest: item.Dest})
	}
	targets := make([]inspectTarget, 0, len(facts))
	for _, fact := range facts {
		target := fact.Target
		targets = append(targets, inspectTarget{
			Name:              target.Name(),
			Kind:              string(target.Kind()),
			Default:           target.IsDefault(),
			Test:              target.IsTest(),
			Files:             append([]string{}, target.Files()...),
			ExcludedFiles:     append([]string{}, target.ExcludedFiles()...),
			Includes:          append([]string{}, target.Includes()...),
			PublicIncludes:    append([]string{}, target.PublicIncludes()...),
			Defines:           append([]string{}, target.Defines()...),
			PublicDefines:     append([]string{}, target.PublicDefines()...),
			CFlags:            fact.CFlags,
			PublicCFlags:      append([]string{}, target.PublicCFlags()...),
			CxxFlags:          fact.CxxFlags,
			PublicCxxFlags:    append([]string{}, target.PublicCxxFlags()...),
			LdFlags:           fact.LdFlags,
			PublicLdFlags:     append([]string{}, target.PublicLdFlags()...),
			Links:             append([]string{}, target.Links()...),
			PublicLinks:       append([]string{}, target.PublicLinks()...),
			LinkerScript:      target.LinkerScript(),
			KeepGlobalSymbols: target.KeepGlobalSymbols(),
			Deps:              fact.Deps,
			PrivateDeps:       fact.PrivateDeps,
			ObjectInputs:      fact.ObjectInputs,
			UnitDeps:          api.BindTargetUnitDeps(target),
			Inputs:            append([]string{}, target.Inputs()...),
			Outputs:           append([]string{}, target.Outputs()...),
			NamedOutputs:      target.NamedOutputs(),
			Meta:              target.Meta(),
			ActionInputs:      target.ActionInputs(),
			PostLinkOutputs:   append([]string{}, target.PostLinkOutputs()...),
			InstallDir:        target.InstallDir(),
			NoInstall:         target.NoInstall(),
			Installs:          installs,
			InstallPath:       fact.InstallPath,
			InstallPaths:      fact.InstallPaths,
			Output:            fact.Output,
		})
	}
	return targets
}

func encodeEdges(edges []pipeline.PackageEdge) []inspectEdge {
	out := make([]inspectEdge, 0, len(edges))
	for _, pe := range edges {
		out = append(out, inspectEdge{From: pe.From, To: pe.To, Kinds: pe.Kinds, Via: pe.Via})
	}
	slices.SortFunc(out, func(a, b inspectEdge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	return out
}

func inspectPackageOptions(view pipeline.PackageView) map[string]any {
	projected := view.OptionValues(pipeline.OptionProfileInspect)
	out := make(map[string]any, len(projected))
	for _, option := range projected {
		if option.Resolved {
			out[option.Name] = option.Value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func inspectOptionDefs(opts map[string]*api.Option) map[string]inspectOptionDef {
	if len(opts) == 0 {
		return nil
	}
	defs := make(map[string]inspectOptionDef, len(opts))
	for optName, opt := range opts {
		if opt == nil {
			continue
		}
		var def any
		if opt.Default() != nil {
			def = api.NormalizeOptionValue(opt, opt.Default())
		}
		var minPtr, maxPtr *int
		if min, max, ok := opt.Range(); ok {
			minCopy, maxCopy := min, max
			minPtr, maxPtr = &minCopy, &maxCopy
		}
		var showIfPtr *inspectCondition
		if showCond, ok := opt.ShowIf(); ok {
			cond := encodeInspectCondition(showCond)
			showIfPtr = &cond
		}
		defs[optName] = inspectOptionDef{
			Type:        opt.Type().String(),
			Default:     def,
			Min:         minPtr,
			Max:         maxPtr,
			ShowIf:      showIfPtr,
			Description: opt.Description(),
			Values:      append([]string(nil), opt.Values()...),
			Group:       opt.Group(),
			Internal:    opt.IsInternal(),
			Advanced:    opt.IsAdvanced(),
		}
	}
	if len(defs) == 0 {
		return nil
	}
	return defs
}

func encodeInspectCondition(c api.Condition) inspectCondition {
	res, _ := api.BindCondition(c, nil, nil)
	out := inspectCondition{
		Op:     res.Op,
		Option: res.Option,
		Values: slices.Clone(res.Values),
	}
	if len(res.Children) > 0 {
		out.Children = make([]inspectCondition, len(res.Children))
		for i, child := range res.Children {
			out.Children[i] = encodeInspectCondition(child)
		}
	}
	return out
}

func encodeInspectRejectRules(rules []api.BindRejectRule) []inspectRejectRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]inspectRejectRule, len(rules))
	for i, r := range rules {
		out[i] = inspectRejectRule{
			Condition: encodeInspectCondition(r.Condition),
			Reason:    r.Reason,
		}
	}
	return out
}

func encodeInspectUnitRequires(rules []api.BindUnitRequire) []inspectUnitRequire {
	if len(rules) == 0 {
		return nil
	}
	out := make([]inspectUnitRequire, len(rules))
	for i, r := range rules {
		var condPtr *inspectCondition
		if cond := encodeInspectCondition(r.Condition); cond.Op != "" {
			condPtr = &cond
		}
		out[i] = inspectUnitRequire{
			Condition: condPtr,
			Units:     append([]string(nil), r.Units...),
		}
	}
	return out
}

func inspectToolchainInfo(inspection *pipeline.Inspection) *inspectToolchain {
	tc := inspection.Tc
	if tc == nil {
		return nil
	}
	return &inspectToolchain{
		Name:         cmp.Or(tc.Name, inspection.TcName),
		TargetOS:     cmp.Or(inspectStringValue(inspection.GlobalValues["target_os"]), tc.TargetOS),
		TargetTriple: cmp.Or(inspectStringValue(inspection.GlobalValues["target_triple"]), tc.TargetTriple),
		InstallPath:  tc.InstallPath,
		CC:           tc.Tools.CC,
		CXX:          tc.Tools.CXX,
		AR:           tc.Tools.AR,
		LD:           tc.Tools.LD,
	}
}

func inspectStringValue(value any) string {
	text, _ := value.(string)
	return text
}

func inspectSortedStrings(values []string) []string {
	out := append([]string{}, values...)
	slices.Sort(out)
	return slices.Compact(out)
}
