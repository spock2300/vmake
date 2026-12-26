package plugin

import (
	"github.com/spf13/cobra"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type Info struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Entry       string `json:"entry"`
	SourceDir   string `json:"sourceDir,omitempty"`
	APIVersion  int    `json:"apiVersion,omitempty"`
	Enabled     bool   `json:"enabled"`
}

type Context struct {
	VMakeDir    string
	PluginDir   string
	RepoDir     string
	CommandName string

	AddSubCommand     func(cmd *cobra.Command)
	RegisterToolchain func(name string, tc *toolchain.Toolchain) error
	GetToolchains     func() map[string]*toolchain.Toolchain
	SetOnMissing      func(toolchainName string, onMissing func(name string) (*toolchain.Toolchain, error))
	AddGlobalCFlags   func(flags ...string)
	AddGlobalCxxFlags func(flags ...string)
	AddGlobalLdFlags  func(flags ...string)
	AddGlobalLinks    func(links ...string)
	DownloadFile      func(url, dest string) error
	ExtractToDir      func(archive, dest, format string) error
	RunGitLFS         func(repoDir string, args ...string) error
}

type MainFunc func(ctx *Context)
