package yaegibase

import "github.com/spock2300/vmake/pkg/toolchain"

type inspectionManager struct{}

func (*inspectionManager) AddGlobalCFlags(...string) {
	panic(inspectionDenied("toolchain.Manager.AddGlobalCFlags"))
}

func (*inspectionManager) AddGlobalCxxFlags(...string) {
	panic(inspectionDenied("toolchain.Manager.AddGlobalCxxFlags"))
}

func (*inspectionManager) AddGlobalLdFlags(...string) {
	panic(inspectionDenied("toolchain.Manager.AddGlobalLdFlags"))
}

func (*inspectionManager) AddGlobalLinks(...string) {
	panic(inspectionDenied("toolchain.Manager.AddGlobalLinks"))
}

func (*inspectionManager) GetDefaultToolchain() string {
	panic(inspectionDenied("toolchain.Manager.GetDefaultToolchain"))
}

func (*inspectionManager) GetGlobalCFlags() []string {
	panic(inspectionDenied("toolchain.Manager.GetGlobalCFlags"))
}

func (*inspectionManager) GetGlobalCxxFlags() []string {
	panic(inspectionDenied("toolchain.Manager.GetGlobalCxxFlags"))
}

func (*inspectionManager) GetGlobalLdFlags() []string {
	panic(inspectionDenied("toolchain.Manager.GetGlobalLdFlags"))
}

func (*inspectionManager) GetGlobalLinks() []string {
	panic(inspectionDenied("toolchain.Manager.GetGlobalLinks"))
}

func (*inspectionManager) GetToolchain(string) (*toolchain.Toolchain, error) {
	panic(inspectionDenied("toolchain.Manager.GetToolchain"))
}

func (*inspectionManager) ListToolchains() (map[string]*toolchain.Toolchain, error) {
	panic(inspectionDenied("toolchain.Manager.ListToolchains"))
}

func (*inspectionManager) RegisterRepo(string, string) {
	panic(inspectionDenied("toolchain.Manager.RegisterRepo"))
}

func (*inspectionManager) RegisterRepoNamed(string, string, string) {
	panic(inspectionDenied("toolchain.Manager.RegisterRepoNamed"))
}

func (*inspectionManager) RegisterToolchain(string, *toolchain.Toolchain) error {
	panic(inspectionDenied("toolchain.Manager.RegisterToolchain"))
}

func (*inspectionManager) RegisterToolchainError(string, string, error) *inspectionManager {
	panic(inspectionDenied("toolchain.Manager.RegisterToolchainError"))
}

func (*inspectionManager) ResolveToolPath(*toolchain.Toolchain, string) (string, error) {
	panic(inspectionDenied("toolchain.Manager.ResolveToolPath"))
}

func (*inspectionManager) SelectToolchain(string) (*toolchain.Toolchain, error) {
	panic(inspectionDenied("toolchain.Manager.SelectToolchain"))
}

func (*inspectionManager) SetOnMissing(string, toolchain.OnMissingToolchain) {
	panic(inspectionDenied("toolchain.Manager.SetOnMissing"))
}

func (*inspectionManager) ToolchainErrors() []*toolchain.DefinitionError {
	panic(inspectionDenied("toolchain.Manager.ToolchainErrors"))
}

func (*inspectionManager) ToolchainInstallation(string) (toolchain.InstallationReadiness, bool) {
	panic(inspectionDenied("toolchain.Manager.ToolchainInstallation"))
}

func (*inspectionManager) ToolchainReadinessView(string) (*toolchain.Toolchain, toolchain.InstallationReadiness, bool) {
	panic(inspectionDenied("toolchain.Manager.ToolchainReadinessView"))
}

func (*inspectionManager) ToolchainSource(string) toolchain.ToolchainSource {
	panic(inspectionDenied("toolchain.Manager.ToolchainSource"))
}

func (*inspectionManager) ToolchainGlobalFlags() [4][]string {
	panic(inspectionDenied("toolchain.Manager.ToolchainGlobalFlags"))
}
