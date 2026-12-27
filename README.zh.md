# VMake

> [English](README.md)

VMake 是一个 agent-first 的 C/C++ 构建系统，使用 Go 开发。构建由按阶段隔离的纯声明式 Go 脚本（`build.go`，由 Yaegi 直接解释执行）描述，双层依赖模型在任何编译发生前即可输出为结构化 JSON。随二进制内置的 AI 技能让编码智能体与开发者无需修改 `PATH` 或导出编译器环境变量即可完成构建、配置、测试与交付安装。

## 核心特性

- **五阶段闭环脚本模型**：`Main` → `OnConfig` → `OnConfigureDeps` → `OnBuild` → `ActionContext` / `CleanContext` 单向职责生命周期，配合只读解释器支持零副作用巡检（`vmake inspect`）。
- **双层模块与目标 DAG**：严格区分模块容器（`vmake.json`）与构建包（`build.go`），在构建与静态审计期统一强制双层无环、Go 风格 `internal/` 可见性、根 `visibility` 架构边界，以及基于 `.d` 依赖文件的跨包 `#include` 直接依赖校验。
- **显式工具链与多单元协同构建**：单次调用即可按 `units` 协同构建宿主生成工具、Bootloader 与应用固件；通过 `ChipProfile` 与 `toolchain.json` 按需下载与命令级隔离解析编译器，绝不依赖全局环境中的 `CC`/`CFLAGS`。
- **动作签名增量构建与内置 Kconfig**：基于输入内容摘要与命令指纹的编译/链接/后处理原子记录（`--explain`），内置纯 Go Linux 家族 Kconfig 解析求值器（`pkg/kconfig`）与外部 `menuconfig`/defconfig 双模式支持，以及五层 ELF 动态符号审计（`vmake check-symbols`）。

## 安装与初始化

### 前置要求

- **Go 1.26+**（用于从源码安装 `vmake`）
- **目标平台 C/C++ 工具链**：
  - **Linux**：GCC/G++（内置 `host` 工具链查找 `gcc`/`g++`；纯 Clang 环境或交叉编译器通过 `toolchain.json` 声明）。
  - **macOS**：Xcode Command Line Tools（`xcode-select --install`，提供 Apple `cc`/`c++` 与 Mach-O `@rpath` 链接，原生构建无需 GNU binutils；仅在驱动 Linux/U-Boot 外部 Kconfig Makefile 时需通过 `gmake` 提供 GNU Make 3.82+）。
  - **Windows**：**完整版 Git for Windows**（勿用 MinGit；VMake 启动时自动定位其内置 MSYS 用户态工具并强制所有 Git 操作使用 `core.autocrlf=false`/`core.eol=lf`），以及目标平台工具链（裸机固件与 CMake 使用 ARM GNU Toolchain + Ninja；Windows 原生程序使用 MinGW-w64）。

> **工具链原则**：将 `$(go env GOPATH)/bin`（或 `$GOBIN`）加入 `PATH` 仅用于让终端找到 `vmake` 本身，**切勿**为了构建去把交叉编译器目录塞进 `PATH` 或导出 `CC`/`CFLAGS`。编译器由所选工具链（`--toolchain` / `ChipProfile` / `toolchain.json`）在命令内部精确解析。

### 四步完成配置

```bash
# 1. 安装 vmake 二进制
go install github.com/spock2300/vmake/cmd/vmake@latest

# 2. 安装命令行补全（自动识别 bash/zsh/fish；PowerShell 请运行 vmake completion powershell）
vmake completion install

# 3. 安装内置 AI 技能（写入 ~/.agents/skills/vmake 与 ~/.gemini/config/skills/vmake）
#    加 --project . 可同时安装到当前仓库的 .agents/skills/vmake/
vmake skill install

# 4. 验证宿主环境与工具链解析路径
vmake doctor
vmake toolchain show host
```

每次升级 `vmake` 后请重新执行 `vmake skill install`（技能副本过期时 `vmake doctor` 会明确提示）。

## 最小工程示例

在项目根目录创建 `vmake.json` 与 `build.go`：

```json
{
  "roots": ["//"]
}
```

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.Option("WithBanner").
            SetType(api.OptionBool).
            SetDefault(true).
            SetDescription("启用启动横幅")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        t := ctx.Target("app").
            SetKind(api.TargetBinary).
            AddFiles("src/main.c")
        if ctx.Bool("WithBanner") {
            t.AddDefines("ENABLE_BANNER=1")
        }
    })
}
```

常用构建、测试、巡检与交付命令：

```bash
vmake build                         # 构建默认目标（发布 build/vmake-build.json）
vmake build -i -p ./install         # 构建并原子事务安装（生成 <prefix>/manifest.json）
vmake test                          # 构建并并发运行 SetTest(true) 目标（发布 build/vmake-test.json）
vmake inspect                       # 输出机器可读的工程与目标 JSON 模型（schemaVersion 2）
vmake deps check                    # 静态审计双层 DAG、可见性策略与跨包头文件边界
```

## 配置、包仓库与扩展

- **多配置管理（`configs/*.json`）**：采用稀疏显式意图存储，统一使用 `"roots": ["//..."]`、`extends` 继承与多镜像 `units`。通过 `vmake config`（交互式 TUI 或无头 `--set`/`--unset`）、`vmake config list|use|copy|describe`、`vmake config explain <pkg> [--goal active --check]` 与 `vmake config check --all` 管理并预检配置。
- **包仓库与依赖锁**：支持第三方包装仓库（`vmake repo add <name> <url>`）与 VMake 原生模块仓库（`vmake repo add --native <name> "https://.../{name}.git"`）。首次使用执行 `vmake repo trust <name>` 绑定仓库 URL 信任；版本约束集中声明在 `vmake.json`（`modules` / `sources`），通过 `vmake deps status|sync|update|pin|unpin|prune|fetch` 管理 `.vmake/vmake.lock`，开发联调时可用 `vmake pkg link|unlink` 指向本地 Git 工作树。
- **扩展插件与工具链仓库**：通过 `vmake ext add <name> <url>` 与 `vmake ext trust <name>` 接入 CLI 扩展插件和声明式 `toolchain.json`。工具链在首次构建命中时自动下载安装，也可通过 `vmake ext provision <name>` 提前预装。

## 关键环境变量

| 变量 | 说明 |
|------|------|
| `VMAKE_HOME` | 全局数据根目录（默认 `~/.vmake`），每次调用重新读取 |
| `VMAKE_CACHE` | 共享缓存根目录覆盖（默认 `$VMAKE_HOME/cache`） |
| `VMAKE_GIT_CACHE=off` | 关闭跨工程共享的内容寻址 Git 对象缓存 |
| `VMAKE_GIT_TIMEOUT` | 网络 Git 操作超时秒数（默认 `1800`） |
| `VMAKE_GIT_NONINTERACTIVE=1` | 强制所有 Git 子进程非交互运行（禁用 credential helper/askpass 并剥离 `GIT_CONFIG*` 配置注入） |
| `VMAKE_ENV_EXTRA` | 逗号分隔的额外环境变量名，纳入编译/链接/CMake 增量指纹 |
| `VMAKE_TRUST_ALL=1` | 仅限隔离 CI/测试使用；要求 `VMAKE_HOME` 为已存在且不同于 `$HOME/.vmake` 的绝对路径，否则 fail-closed 报错 |

> **嵌套 `.vmake/` 标记排查**：包子目录中误留的 `.vmake/` 会遮蔽外层工程根；未显式传入 `-C <root>` 时 VMake 会以退出码 2 直接拒绝执行。删除多余的 `<subdir>/.vmake`，或用 `-C` 显式指定目标工程根。

## 文档导航

- **内置 `vmake` 技能**（`cmd/vmake/skills/vmake/`，执行 `vmake skill install` 安装）：唯一的 `build.go` API 参考、自动派生的 CLI 手册、`inspect` 与构建/测试报告 JSON schema、四目录与 `BuildKey` 规则及可运行示例集。
- [GLOSSARY.md](GLOSSARY.md) — 核心领域术语表。
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — 五阶段流水线、依赖图与可见性不变量、`$VMAKE_HOME` / `.vmake*` 目录布局、锁层级与安全契约。
- [docs/EXTENSION_PLUGIN.md](docs/EXTENSION_PLUGIN.md) — CLI 扩展插件与 `toolchain.json` 工具链仓库开发指南。
- [docs/KCONFIG_SYNTAX.md](docs/KCONFIG_SYNTAX.md) — Kconfig 语法、`.config` 求值规则与固件配置边界。
- [docs/GOALS.md](docs/GOALS.md) 与 [docs/adr/](docs/adr/) — 项目长期目标、验收标准与架构决策记录（ADR）。
- [test_data/README.md](test_data/README.md) — 集成测试工程与构建行为快照基准说明。

## 许可证

MIT 许可证，详见 [LICENSE](LICENSE)。
