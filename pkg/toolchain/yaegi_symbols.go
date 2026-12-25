package toolchain

import (
	"reflect"

	"github.com/spock2300/vmake/internal/scriptcall"
)

func YaegiSymbols() map[string]reflect.Value {
	return map[string]reflect.Value{
		"Toolchain":          reflect.ValueOf((*Toolchain)(nil)),
		"ToolchainDef":       reflect.ValueOf((*ToolchainDef)(nil)),
		"DefinitionError":    reflect.ValueOf((*DefinitionError)(nil)),
		"Tools":              reflect.ValueOf((*Tools)(nil)),
		"InstallConfig":      reflect.ValueOf((*InstallConfig)(nil)),
		"ToolchainSource":    reflect.ValueOf((*ToolchainSource)(nil)),
		"Manager":            reflect.ValueOf((*Manager)(nil)),
		"OnMissingToolchain": reflect.ValueOf((*OnMissingToolchain)(nil)),

		"GetManager":         reflect.ValueOf(GetManager),
		"Install":            reflect.ValueOf(Install),
		"GetBuiltinHost":     reflect.ValueOf(GetBuiltinHost),
		"ResolveToolPath":    reflect.ValueOf(ResolveToolPath),
		"ValidateToolchain":  reflect.ValueOf(ValidateToolchain),
		"LoadToolchainDef":   reflect.ValueOf(LoadToolchainDef),
		"ScanRepoToolchains": reflect.ValueOf(ScanRepoToolchains),
	}
}

var readOnlyAllowedFuncs = map[string]bool{
	"GetBuiltinHost":     true,
	"LoadToolchainDef":   true,
	"ResolveToolPath":    true,
	"ScanRepoToolchains": true,
	"ValidateToolchain":  true,
}

var readOnlyDeniedFuncs = map[string]bool{
	"GetManager": true,
	"Install":    true,
}

func BindReadOnlyYaegiSymbols() map[string]reflect.Value {
	syms := YaegiSymbols()
	syms["Manager"] = reflect.ValueOf((*readOnlyManager)(nil))
	for name, val := range syms {
		if val.Kind() == reflect.Func && !readOnlyAllowedFuncs[name] {
			syms[name] = scriptcall.DenyReadOnlyFunc(val, "github.com/spock2300/vmake/pkg/toolchain."+name)
		}
	}
	return syms
}

type readOnlyManager struct{}

func (*readOnlyManager) AddGlobalCFlags(...string) {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.AddGlobalCFlags"))
}

func (*readOnlyManager) AddGlobalCxxFlags(...string) {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.AddGlobalCxxFlags"))
}

func (*readOnlyManager) AddGlobalLdFlags(...string) {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.AddGlobalLdFlags"))
}

func (*readOnlyManager) AddGlobalLinks(...string) {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.AddGlobalLinks"))
}

func (*readOnlyManager) GetDefaultToolchain() string {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.GetDefaultToolchain"))
}

func (*readOnlyManager) GetGlobalCFlags() []string {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.GetGlobalCFlags"))
}

func (*readOnlyManager) GetGlobalCxxFlags() []string {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.GetGlobalCxxFlags"))
}

func (*readOnlyManager) GetGlobalLdFlags() []string {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.GetGlobalLdFlags"))
}

func (*readOnlyManager) GetGlobalLinks() []string {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.GetGlobalLinks"))
}

func (*readOnlyManager) GetToolchain(string) (*Toolchain, error) {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.GetToolchain"))
}

func (*readOnlyManager) ListToolchains() (map[string]*Toolchain, error) {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.ListToolchains"))
}

func (*readOnlyManager) RegisterRepo(string, string) {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.RegisterRepo"))
}

func (*readOnlyManager) RegisterToolchain(string, *Toolchain) error {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.RegisterToolchain"))
}

func (*readOnlyManager) ResolveToolPath(*Toolchain, string) (string, error) {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.ResolveToolPath"))
}

func (*readOnlyManager) SelectToolchain(string) (*Toolchain, error) {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.SelectToolchain"))
}

func (*readOnlyManager) SetOnMissing(string, OnMissingToolchain) {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.SetOnMissing"))
}

func (*readOnlyManager) ToolchainErrors() []*DefinitionError {
	panic(scriptcall.ReadOnlyDenied("toolchain.Manager.ToolchainErrors"))
}
