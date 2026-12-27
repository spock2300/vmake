# VMake 扩展插件指南

扩展插件通过 [Yaegi](https://github.com/traefik/yaegi) Go 解释器动态加载，用于扩展 VMake 自身的能力。扩展仓库存储在 `$VMAKE_HOME/extensions/<repo>/`（默认 `~/.vmake/extensions/<repo>/`，存储根与锁层级见 [ARCHITECTURE.md](ARCHITECTURE.md)），启动时即时解释执行，无需编译 `.so`。

扩展的职责严格限定为三件事：

1. 注册新的 CLI 子命令以驱动外部工具（烧录、串口监控、打包上传等）
2. 注册与具体工程无关的全局编译/链接标志
3. 按宿主 OS/架构声明、按需下载并注册交叉工具链

“编译哪些包、使用什么 CPU/ABI 与宏”完全由工程的 `build.go` 决定。扩展不介入编译调度，也不向构建脚本暴露 API（`github.com/spock2300/vmake/pkg/toolchain` 的值类型仅对扩展插件解释器挂载，构建脚本与 `script.module` 辅助包禁止导入）。

## 快速开始

一个最小插件由 `plugin.json` 与 `src/main.go` 组成：

```json
{
  "name": "hello",
  "version": "1.0.0",
  "description": "Hello extension plugin",
  "apiVersion": 1,
  "sourceDir": "src",
  "enabled": true
}
```

```go
package main

import (
    "fmt"

    "github.com/spf13/cobra"
    "github.com/spock2300/vmake/pkg/plugin"
)

func Main(ctx *plugin.Context) {
    ctx.AddSubCommand(&cobra.Command{
        Use:   "world",
        Short: "Print hello world",
        Run: func(cmd *cobra.Command, args []string) {
            fmt.Println("Hello from extension plugin!")
        },
    })
}
```

接入并运行：

```bash
vmake ext add myext https://git.example.com/myorg/myext.git
vmake ext trust myext
vmake hello world
```

## 信任门禁与按需获取

扩展代码拥有完整宿主权限，VMake 仅加载**仓库身份已被信任**的扩展：

- **URL 身份绑定**：`vmake ext add` 可交互确认信任，非交互环境使用 `-y` 或显式执行 `vmake ext trust <name>`。信任记录在 `$VMAKE_HOME/trust.json`（`version: 2`）中绑定扩展仓库的非空 `origin` URL；`vmake ext update` 拉取的新提交保持信任，而 `origin` URL 变更、缺失或读取失败一律 **fail-closed** 拒绝加载与 `ext provision`。`vmake ext untrust` / `ext remove` 撤销信任。
- **隔离测试开关**：`VMAKE_TRUST_ALL=1` 仅在设置了已存在、绝对且不同于 `$HOME/.vmake` 的隔离 `VMAKE_HOME` 时生效（向 stderr 打印一次警告），否则直接报错拒绝。
- **按需下载与主动预热**：`vmake ext add` 与 `vmake ext update` 仅拉取普通 Git 文件与 LFS 指针，不自动下载大体积工具链归档。构建首次命中未安装工具链时才按当前宿主 `OS/arch` 下载解压；需要提前预装（如桌面端或离线镜像构建）时执行 `vmake ext provision <repo>`（要求扩展已信任，不执行插件 Go 代码）。内置 `vmake ext` 与 `vmake cache` 命令始终跳过插件执行，确保损坏的插件可被更新或移除。

## 扩展仓库目录结构

每个扩展仓库是一个独立 Git 仓库，根目录下任意子目录可作为插件（含 `plugin.json`）或声明式工具链（含 `toolchain.json`）。仅提供编译器的仓库无需编写任何插件代码：

```
~/.vmake/extensions/<repo-name>/
├── flash/                        # 插件子目录 → 注册 `vmake flash ...`
│   ├── plugin.json
│   └── src/main.go
├── arm-gcc-12.2/                 # 声明式工具链子目录（无需插件代码）
│   └── toolchain.json
└── assets/toolchains/            # 可选 Git LFS 工具链归档
    └── arm-gcc-12.2.0.tar.gz
```

## `plugin.json` 规范

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `name` | string | 是 | 插件名与顶级子命令名（`vmake <name>`），必须为单个合法路径段 |
| `version` | string | 否 | 语义版本号，展示于 `vmake ext list` |
| `description` | string | 否 | 简短说明，展示于 `vmake ext list` |
| `sourceDir` | string | 二选一 | 推荐：插件 Go 源码相对目录（如 `"src"`），不得逃逸插件目录 |
| `entry` | string | 二选一 | 入口 Go 文件相对路径（如 `"src/main.go"`），加载器合并其所在目录内符合当前宿主 `GOOS`/`GOARCH` 的非测试 Go 文件 |
| `apiVersion` | int | 否 | 插件契约版本，当前仅支持 `1`（缺省为 `1`，更高版本拒绝加载） |
| `enabled` | bool | 否 | 设为 `true` 时启用该插件（默认 `false`） |

## `plugin.Context` 接口

插件入口 `func Main(ctx *plugin.Context)` 在每进程初始化阶段执行一次，所有注册均采用事务暂存：若 `Main` 返回前报错或 panic，该插件注册的命令、工具链与全局标志整体回滚，不影响其他扩展。插件解释器仅挂载 `toolchain.Toolchain` 与 `toolchain.Tools` 值类型，不暴露 `toolchain.Manager` 或全局单例获取函数。

### 只读上下文字段与工作目录规则

| 字段 | 类型 | 说明 |
|------|------|------|
| `VMakeDir` | `string` | 当前解析后的 `$VMAKE_HOME` 绝对路径 |
| `PluginDir` | `string` | 当前插件目录绝对路径 |
| `RepoDir` | `string` | 当前扩展仓库根目录绝对路径 |
| `CommandName` | `string` | 当前插件命令名（`plugin.json` `name`） |

**工作目录（ScriptFS）**：插件解释器的相对路径基准固定为**调用 `vmake` 时的进程当前工作目录**（用户项目或调用目录）。访问随插件发布的模板、脚本或归档资源时，必须基于 `ctx.PluginDir` 或 `ctx.RepoDir` 拼接绝对路径；`os.Exit`、`syscall`、`flag`、`testing` 与 `os.File.Chdir` 均被静态与运行时策略禁止。

### 核心方法

- **`AddSubCommand(cmd *cobra.Command)`**：在自动创建的 `vmake <plugin-name>` 根命令下挂载子命令。`Run`/`PreRun`/`PostRun`/`Args`/`Help`/`Usage`/`ValidArgsFunction`/`FlagErrorFunc` 均受脚本超时 watchdog 保护。
- **`RegisterToolchain(name string, tc *toolchain.Toolchain) error`**：动态注册工具链。`name` 须与 `tc.Name` 一致、不得为 `"host"` 且不得重名；`tc.InstallPath` 须为空或规范绝对路径（拒绝相对路径、`..` 与控制字符）。常规静态工具链优先使用 `toolchain.json`。
- **`GetToolchains() map[string]*toolchain.Toolchain`**：读取当前已注册工具链映射（含内置 `host`）。
- **`SetOnMissing(toolchainName string, fn func(name string) (*toolchain.Toolchain, error))`**：为动态工具链注册按需安装回调（含 `installations` 的 `toolchain.json` 已由 VMake 自动绑定安装回调）。
- **`AddGlobalCFlags(flags ...string)` / `AddGlobalCxxFlags(flags ...string)` / `AddGlobalLdFlags(flags ...string)` / `AddGlobalLinks(links ...string)`**：注入与具体工程无关的全局编译/链接标志与链接库（`-l` 按序去重）。
- **`DownloadFile(url, dest string) error`**：通过 `curl -fL -o` 下载文件并自动创建父目录。
- **`ExtractToDir(archive, dest, format string) error`**：解压 `tar.gz`、`tar.xz`、`tar.bz2` 或 `zip`（`format` 为空时按扩展名识别）。
- **`RunGitLFS(repoDir string, args ...string) error`**：在扩展仓库执行按需 `git lfs` 拉取（例如 `ctx.RunGitLFS(ctx.RepoDir, "pull", "--include=assets/foo.bin", "--exclude=")`）。

## 声明式工具链（`toolchain.json`）

### `toolchain.Toolchain` 与 `toolchain.Tools`

工具链回答“调用哪些可执行程序”，并可提供 `target_os` / `target_triple` 默认值：

- **`Toolchain` 字段**：`Name`、`DisplayName`、`Prefix`（作为 `CROSS_COMPILE` 传给外部构建；若设置了 `InstallPath` 且 `Prefix` 为裸前缀，`ActionContext.Env()` 自动展开为 `<InstallPath>/bin/<Prefix>` 斜杠路径，但 `Tools` 中仍须填写完整可执行文件名）、`TargetOS`、`TargetTriple`、`Tools`、`InstallPath`（空字符串表示从 `PATH` 或显式绝对工具路径解析；非空时必须为规范绝对路径，严格限定在 `<InstallPath>/bin` 内查找相对工具名，绝不回退 `PATH` 或调用者当前目录）。
- **`Tools` 字段**：必填语义项 `CC`、`CXX`、`AR`、`LD`（在选中或构建校验时由 `ValidateToolchain` 强制检查），可选项 `STRIP`、`RANLIB`、`OBJCOPY`、`SIZE`、`OBJDUMP`、`NM`、`MAKE`（为空时按需解析 `make`）。
- **子进程隔离环境**：`CommandEnv()` 仅在单条构建子进程环境中将合法绝对 `InstallPath/bin` 及绝对路径 `CC`/`CXX` 所在目录前置到子进程 `PATH`，绝不修改 `vmake` 进程级 `PATH`。

### `toolchain.json` Schema

JSON 解码拒绝所有未知字段（`default_flags` 属于项目配置，写入 `toolchain.json` 直接报错）：

```json
{
  "name": "arm-none-eabi",
  "version": "12.2.0",
  "display_name": "ARM GNU Toolchain 12.2.0",
  "prefix": "arm-none-eabi-",
  "target_os": "none",
  "target_triple": "arm-none-eabi",
  "tools": {
    "cc": "arm-none-eabi-gcc",
    "cxx": "arm-none-eabi-g++",
    "ar": "arm-none-eabi-ar",
    "ld": "arm-none-eabi-gcc",
    "objcopy": "arm-none-eabi-objcopy",
    "size": "arm-none-eabi-size",
    "nm": "arm-none-eabi-nm"
  },
  "installations": {
    "linux/amd64": {
      "method": "lfs",
      "file": "arm-gcc-12.2.0-linux-x64.tar.gz",
      "format": "tar.gz",
      "root_dir": "arm-gnu-toolchain-12.2.rel1-x86_64-arm-none-eabi"
    },
    "windows/amd64": {
      "method": "http",
      "url": "https://downloads.example.com/arm-gcc-12.2.0-win64.zip",
      "file": "arm-gcc-12.2.0-win64.zip",
      "format": "zip",
      "sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "root_dir": "arm-gnu-toolchain-12.2.rel1-mingw-w64-i686-arm-none-eabi"
    }
  }
}
```

- **顶层字段**：`name`（必填）、`version`（存在 `installations` 时必填）、`display_name`、`prefix`（非空时须以 `-` 结尾）、`target_os`（裸机填 `"none"`）、`target_triple`、`tools`（必填）、`installations`（按 `<GOOS>/<GOARCH>` 键映射）。
- **`installations[<os>/<arch>]` 字段**：
  - `method`：`"lfs"`（从扩展仓库 `assets/toolchains/<file>` 单文件精确执行 `git -c lfs.fetchrecentalways=false lfs pull`，`file` 禁止含逗号、通配符 `*?[]` 或首尾空白）或 `"http"`（强制 `https://` URL、禁止降级重定向，且必填 64 位十六进制 `sha256`）。
  - `file`（必填）、`url`（`"http"` 必填）、`format`（可选，`tar.gz`/`tar.xz`/`tar.bz2`/`zip`）、`sha256`（`"http"` 必填）、`root_dir`（必填，归档内工具链根目录，`.` 表示归档根）。
- **安装与故障隔离**：下载校验后在暂存目录解压，持有文件锁原子重命名至 `$VMAKE_HOME/toolchains/<os>/<arch>/<name>/<version>/`。查询、诊断、`clean` 与 `deps` 命令不会隐式触发工具链下载。单个 `toolchain.json` 损坏、重名或缺少当前宿主条目仅标记该工具链不可用（`vmake toolchain list` 可见原因），不影响其他健康工具链；选中失效工具链直接报错，绝不静默回退 `host`。

### 目标平台默认值优先级

平台值优先级从高到低为：包级 `entries.<pkg>.options` 显式配置 > 包级选项默认值 > 全局选项/`global.options` 或活动 `ChipProfile` > 工具链 `target_os`/`target_triple` 默认值 > 宿主 OS 回退。`target_os` 决定产物扩展名、链接器参数与 CMake `CMAKE_SYSTEM_NAME`（`"none"` 映射为 `Generic`）；`target_triple` 注入 Autotools `--host=` 与 `CMAKE_*_COMPILER_TARGET`；`-mcpu`/`-mthumb`/`--specs` 等 CPU/ABI 标志由工程芯片包或根包通过 `ConfigContext.AddGlobal*` 声明。

## 实战示例：带自定义命令与动态工具链的插件

```go
package main

import (
    "fmt"
    "path/filepath"

    "github.com/spf13/cobra"
    "github.com/spock2300/vmake/pkg/plugin"
    "github.com/spock2300/vmake/pkg/toolchain"
)

func Main(ctx *plugin.Context) {
    installDir := filepath.Join(ctx.VMakeDir, "toolchains", "riscv32-13.2")
    if err := ctx.RegisterToolchain("riscv32", &toolchain.Toolchain{
        Name:         "riscv32",
        DisplayName:  "RISC-V 32 Bare-Metal GCC 13.2",
        Prefix:       "riscv32-unknown-elf-",
        TargetOS:     "none",
        TargetTriple: "riscv32-unknown-elf",
        Tools: toolchain.Tools{
            CC:      "riscv32-unknown-elf-gcc",
            CXX:     "riscv32-unknown-elf-g++",
            AR:      "riscv32-unknown-elf-ar",
            LD:      "riscv32-unknown-elf-gcc",
            OBJCOPY: "riscv32-unknown-elf-objcopy",
            SIZE:    "riscv32-unknown-elf-size",
            NM:      "riscv32-unknown-elf-nm",
        },
        InstallPath: installDir,
    }); err != nil {
        panic(err)
    }

    ctx.SetOnMissing("riscv32", func(name string) (*toolchain.Toolchain, error) {
        relArchive := "assets/toolchains/riscv32-13.2.tar.gz"
        if err := ctx.RunGitLFS(ctx.RepoDir, "pull", "--include="+relArchive, "--exclude="); err != nil {
            return nil, err
        }
        if err := ctx.ExtractToDir(filepath.Join(ctx.RepoDir, relArchive), installDir, "tar.gz"); err != nil {
            return nil, err
        }
        return ctx.GetToolchains()[name], nil
    })

    ctx.AddSubCommand(&cobra.Command{
        Use:   "flash <elf>",
        Short: "Flash ELF image via OpenOCD",
        Args:  cobra.ExactArgs(1),
        Run: func(cmd *cobra.Command, args []string) {
            cfg := filepath.Join(ctx.PluginDir, "openocd.cfg")
            fmt.Fprintf(cmd.OutOrStdout(), "Flashing %s with %s\n", args[0], cfg)
        },
    })
}
```
