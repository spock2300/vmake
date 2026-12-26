# VMake

> [English 🇬🇧](README.md)

VMake 是一个 agent-first 的 C/C++ 构建系统，用 Go 语言开发。构建由声明式流式 API 描述，解析结果在编译前即可检查；随二进制附带的技能让 AI agent 在不改 `PATH`、不导出工具链环境变量的前提下完成构建、测试与安装。

## 功能特性

- **简洁的 API 设计**：通过方法链 (Fluent API) 实现声明式构建配置
- **灵活的选项系统**：支持布尔、字符串、整数和枚举类型的配置选项
- **条件构建支持**：通过声明式 `api.Condition`（`AddRequiresIf`、`ConfigContext.When` / `RejectIf`、`Option.SetShowIf`）及 `OnBuild` 中的 `ctx.Bool` / `ctx.String` / `ctx.Int` / `ctx.Matches` 实现条件依赖与条件编译
- **多模块支持**：原生支持多模块项目的构建管理
- **第三方包管理**：支持 Registry（包装 CMake/Autotools）和 Native（vmake 原生包）两种仓库类型，通过 AddRequires 声明依赖，自动下载、版本匹配和构建。CMake 工程优先使用 `CMakeConfigure`／`CMakeBuild`／`CMakeInstall`，由 API 管理工具链、目录、全局标志和并行规则。
- **扩展插件系统**：CLI 命令扩展和交叉编译工具链管理
- **增量构建**：以动作成功记录校验有序命令、工具、环境及输入输出内容，对象文件按 target 和源文件隔离。target 串行执行，`-j` 限制 target 内部编译及 Make/CMake helper 并行度；外部构建回调每会话执行一次，由外部构建系统负责增量判断
- **TUI 配置界面**：提供交互式终端用户界面，方便配置项目选项
- **工具链管理**：支持多种编译工具链的灵活切换，支持交叉编译
- **语义版本约束**：内置语义版本解析和约束匹配
- **符号管理**：通过 `SetDefaultVisibilityHidden` + `SetVersionScript` + 链接策略（`AddExcludeLibs`/`SetSymbolBinding`）+ `SetSymbolPrefix` + `vmake check-symbols` 五层防御，控制库的导出符号，避免复杂依赖图中的符号冲突和泄漏。默认符号隐藏仅影响声明它的包，依赖包保留自身的导出规则。

## 快速开始

### 安装

```bash
go install github.com/spock2300/vmake/cmd/vmake@latest
```

`go install` 在设置了 `$GOBIN` 时把二进制安装到该目录，否则安装到
`$(go env GOPATH)/bin`（默认为 `~/go/bin`）；Windows 上文件名为 `vmake.exe`。

### Windows

vmake 可在 Windows 上原生运行，并支持在 Windows 主机上进行 ARM 裸机构建。有两个前提 vmake 自身无法提供：

1. **Git for Windows** —— 请安装**完整版安装器**，不要用 MinGit。vmake 会自动定位其自带的
   MSYS 用户态工具（`sh`、coreutils、`sed`/`awk`/`grep`/`find`、`tar`、`unzip`、`curl`），
   并把对应目录前置到自己的 `PATH`。同时，vmake 对所有 git 调用强制
   `core.autocrlf=false`/`core.eol=lf`，因此无论安装器里"换行符转换"如何选择，缓存中的
   检出内容都与仓库逐字节一致。
2. **面向目标平台的工具链** —— 裸机固件请选择 ARM GNU 工具链，原生 Windows 二进制请选择
   MinGW-w64；ARM 构建不需要本机 MinGW C 编译器。请安装构建脚本会用到的宿主工具：
   Windows 上 CMake 默认使用 Ninja；`act.Make()`、preset 生成和默认 menuconfig 需要所选
   工具链的 `make` 程序。普通 C/C++ 构建，以及已有配置的自定义 menuconfig 程序，不需要
   默认 make；显式配置的 MAKE 仍会被校验。Git for Windows 既不带 C 编译器也不带 make。

运行 `vmake doctor` 可检查 Git 用户态工具、`make` 和所选 C 工具链。
它还会报告当前账户能否创建符号链接。只有需要创建链接的操作才用到这项能力。
本地 `SetGit` 包通过 `ctx.SourceDir()` 直接访问受管源码目录，无需建立 `src` 链接。用 `vmake doctor --toolchain NAME`
可诊断指定工具链。`vmake toolchain show <name>` 会打印每个工具解析后的绝对路径。
编译器由所选工具链解析，不要把编译器目录加进 `PATH`。

工具链描述要运行哪些程序，还可声明 `target_os`（裸机为 `none`）与 `target_triple`
（如 `arm-none-eabi`）默认值。项目在需要查看或覆盖这些值时声明对应的全局选项，并自行
负责匹配的 CPU/ABI 标志；显式的项目值始终优先于工具链默认值。芯片包可用
`ctx.SetChipProfile(...)` 同时声明首选工具链和平台默认值；vmake 按 FilterDeps 后实际
需要的芯片包选择 profile，因此多颗芯片可以使用相同或不同的编译器，TUI 切换 `chip`
时也会跟随切换工具链预览。目标 OS 独立于宿主 OS 决定产物命名、链接器标志和 CMake 设置。
`vmake test` 运行本机测试二进制；交叉编译的测试目标请使用 `vmake build --tests`。
`vmake check-symbols` 在任一宿主平台上都能用所选工具链的 `nm` 检查 ELF 动态符号；
PE 文件和不含动态符号表的 ELF 文件会报告为不适用。

GCC 与 Clang 汇编输入会同时跟踪汇编器 `.include` 文件和 `.S` 预处理头文件。Clang 需要其
驱动支持的外部 GNU 汇编器；请通过工具链标志配置目标与汇编器搜索路径（按需使用
`--target` 和 `-B`）。macOS 上 Apple 汇编器没有依赖文件选项，因此那里的 `.s`/`.S`
跟踪仅限 `.S` 预处理头文件。Clang 裸机支持不在本次验证范围内；Windows ARM 固件构建请
使用 GNU ARM GCC。

从 Linux 交叉构建 Windows 可执行文件（禁用 CGO）：

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o vmake.exe ./cmd/vmake
```

### macOS

vmake 可在 macOS 上原生运行，前提是安装 Xcode Command Line Tools
（`xcode-select --install`）：它提供 Apple clang（`cc`/`c++`）、`ar`、`ld`、
`strip`、`ranlib`、`nm` 与 `size`。常规构建不需要 GNU binutils，内置 host
工具链不会要求 `objcopy`/`objdump`；共享库产物为 `.dylib`。macOS 的
`target_os` 值就是 `darwin`，vmake 不做别名映射。

- Mach-O 链接没有 GNU 链接器组：依赖归档使用 `-force_load`，
  `TargetShared` 使用 `-dynamiclib` 链接并写入可重定位的
  `@rpath/<name>` install name；依赖 `.dylib` 的可执行文件会获得依赖目录、
  `@loader_path` 与 `@loader_path/../lib` 的 `-rpath`，共享库消费者只获得
  依赖目录和 `@loader_path`。因此源码树内运行和默认的
  `install/bin` + `install/lib` 布局都能解析到动态库。
- `SetVersionScript`、`AddExcludeLibs`、`SetSymbolBinding` 仅适用于 ELF，
  在 macOS 目标上会直接报错；`vmake check-symbols` 对原生 Mach-O 产物报告
  不适用（它只审计 ELF）。
- 需要 `objcopy` 的后处理（`AddPostLinkHex`/`AddPostLinkBin`、
  `SetSymbolPrefix`）要求所选工具链声明 `objcopy`：内置 macOS host 不会声明，
  因为 Apple 不提供 objcopy，且 GNU objcopy 无法改写 Mach-O（因此
  `SetSymbolPrefix` 实际是 ELF 专属）。ELF 固件的后处理请使用交叉工具链
  （例如 ARM GNU 工具链，vmake-tools 扩展已提供 macOS arm64 归档）。
  `AddPostLinkSize`/`AddPostLinkStrip` 使用系统 `size`/`strip`。
- Xcode 自带 GNU Make 3.81；Kconfig/Linux 内核/U-Boot 项目需要 GNU Make
  3.82+，可 `brew install make` 后把所选工具链的 `make` 指向 `gmake`。
  `vmake doctor` 会报告解析到的 make 路径；在 macOS 上检测到的 GNU Make
  低于 3.82 时会给出警告。

### 调试模式

build.go 由 yaegi 解释器直接执行，无需编译为插件。解释器使用运行中的
`vmake` 二进制内置的 API 符号表，因此修改 `pkg/api` 后需要重新构建；
扩展插件克隆到 `~/.vmake/extensions/`，启动时从那里解释执行：

```bash
cd /path/to/vmake
go build -o vmake ./cmd/vmake
./vmake build
```

### 基本用法

创建 `build.go` 文件：

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.Option("debug").
            SetType(api.OptionBool).
            SetDefault(true).
            SetDescription("Enable debug mode")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        t := ctx.Target("app").
            SetKind(api.TargetBinary).
            AddFiles("src/main.c")
        if ctx.Bool("debug") {
            t.AddDefines("DEBUG")
        }
    })
}
```

运行构建：

```bash
vmake build
```

## 项目结构

```
vmake/
├── cmd/vmake/           # CLI 命令入口
├── pkg/
│   ├── api/             # 核心构建 API（构建脚本可导入）
│   ├── plugin/          # 扩展插件系统（插件可导入）
│   ├── build/           # 编译、链接、缓存管理
│   ├── buildscript/     # 构建脚本扫描、解释、加载
│   ├── externalplan/    # 外部构建计划 schema、令牌降级与动作规格
│   ├── pipeline/        # 阶段编排（require/configure/build）
│   ├── config/          # 配置存储
│   ├── kconfig/         # 固件构建的 Kconfig 预设处理
│   ├── lockfile/        # .vmake/vmake.lock 读写（固定版本）
│   ├── resolver/        # 依赖解析
│   ├── repo/            # 包仓库管理
│   ├── toolchain/       # 工具链管理
│   ├── log/             # 日志输出
│   ├── tui/             # 终端用户界面
│   └── version/         # 版本信息
├── internal/
│   ├── assets/          # 工具链资源下载/解压（HTTP、Git LFS）
│   ├── buildruntime/    # make/CMake helper 的并行预算
│   ├── cmake/           # CMake configure/build 引擎
│   ├── exec/            # 命令执行
│   ├── flock/           # 文件锁（跨项目同步）
│   ├── fs/              # 文件系统工具
│   ├── gitcmd/          # 携带 vmake 所需 git 配置的参数
│   ├── gitstore/        # Git 仓库管理（共享基础设施）
│   ├── gitusr/          # Git for Windows 用户态工具发现
│   ├── glob/            # 文件匹配
│   ├── gosrc/           # Go 源码合并（buildscript + plugin 共用）
│   ├── jsonio/          # JSON 序列化
│   ├── scriptcall/      # 解释回调的 panic 恢复
│   ├── scriptfs/        # 解释代码的脚本相对文件 IO
│   ├── storage/         # 项目/缓存锁会话
│   ├── toposort/        # 拓扑排序
│   ├── yaegibase/       # yaegi 解释器初始化 helper
│   └── yaegisym/        # cobra/pflag 的 yaegi 符号表（go generate）
└── docs/                # 设计文档
```

## 包仓库

VMake 支持两种包仓库类型：

**Registry 仓库**：包装第三方 C/C++ 库（如 zlib、curl）。`build.go` 作为包装器调用 CMake/Autotools 构建源码，版本通过 `AddVersion()` 手动映射。

**Native 仓库**：VMake 原生包，用于跨项目共享。每个包是一个独立的 Git 仓库，`build.go` 位于仓库根目录，版本通过 git tag 自动识别。

| | Registry 仓库 | Native 仓库 |
|--|--|--|
| **用途** | 包装第三方 C/C++ 库 | VMake 原生包，跨项目共享 |
| **build.go** | 包装器（调用 CMake 等） | 真正的构建描述 |
| **版本来源** | `AddVersion()` 手动映射 | git tag（自动识别 semver） |
| **添加命令** | `vmake repo add name url` | `vmake repo add --native name "https://..../{name}.git"` |

### 使用流程

1. 添加仓库：

```bash
vmake repo add official https://github.com/user/vmake-packages    # Registry
vmake repo add --native myorg https://git.example.com/{name}.git   # Native
```

2. 在 `build.go` 中声明依赖：

```go
p.AddRequires("official/zlib")
```

3. 在 Target 中使用：

```go
ctx.Target("app").
    SetKind(api.TargetBinary).
    AddFiles("src/*.c").
    AddDeps("official/zlib")
```

## API 概览

### Option 类型

| 类型 | 说明 |
|------|------|
| `OptionBool` | 布尔类型 |
| `OptionString` | 字符串类型 |
| `OptionInt` | 整数类型 |
| `OptionChoice` | 枚举类型 |

### Target 类型

| 类型 | 说明 |
|------|------|
| `TargetBinary` | 可执行文件 |
| `TargetStatic` | 静态库 |
| `TargetShared` | 动态库 |
| `TargetObject` | 目标文件 |
| `TargetVoid` | 第三方包构建（配合 `SetBuildFunc`） |

### 核心方法

```go
// 在 OnConfig(ctx *api.ConfigContext) 中声明选项与条件规则
ctx.Option(name string) *api.Option
ctx.GlobalOption(name string) *api.Option
ctx.When(cond api.Condition, fn func(ctx *api.ConfigContext)) *api.ConfigContext

// 在 OnBuild(ctx *api.BuildContext) 中读取选项与声明目标
ctx.Bool(name string) bool
ctx.String(name string) string
ctx.Int(name string) int
ctx.Matches(cond api.Condition) bool
ctx.Target(name string) *api.Target
```

## 扩展插件

扩展插件通过 yaegi 解释器动态加载 Go 源码，无需编译，不产生 `.so` 文件。每个扩展仓库是一个 Git 仓库，仓库根目录下的每个子目录（含 `plugin.json`）是一个独立的插件。

### 扩展能力

- **CLI 命令扩展**：通过 `AddSubCommand` 添加自定义子命令
- **工具链管理**：VMake 从受信任的扩展仓库注册 `toolchain.json`，首次使用时自动安装工具链（Git LFS 或 HTTP），无需插件。
- **全局编译/链接标志**：通过 `AddGlobalCFlags`、`AddGlobalCxxFlags` 和 `AddGlobalLdFlags` 向所有构建注入 C/CXX/链接选项，`CMakeConfigure()` 自动继承；显式覆盖时可通过 `MergedCFlags()` 保留全局标志并追加项目选项。

### 使用流程

1. 添加扩展仓库：

```bash
vmake ext add <name> <git-url>
```

2. 插件在下次运行时自动发现并解释执行，重启 vmake 即可使用

工具链定义独立加载。无效或旧版 manifest，以及缺少当前主机对应安装项的定义，会由
`vmake toolchain list` 报告；健康的工具链仍可使用。选择无效工具链会以原始错误失败，
绝不会改选 host 工具链。内置 `vmake ext` 命令会跳过插件执行，因此损坏的扩展仍可更新或移除。

详见 [扩展插件指南](docs/EXTENSION_PLUGIN.md) 获取完整的插件编写教程、所有接口参考和实战示例。

## 命令行用法

### 构建命令

```bash
vmake build [--toolchain <name>] [--set <option>=<value>] [-i|--install] [-p|--prefix <dir>] [--install-type <type>] [--manifest <file>] [--tests] [--jobs/-j <n>] [--keep-going/-k] [--explain] [--locked] [--offline]
vmake test [--toolchain <name>] [--set <option>=<value>] [--manifest <file>] [--unit <name>] [--jobs/-j <n>] [--keep-going/-k] [--explain] [--locked] [--offline]
vmake clean [--all]
vmake distclean [--purge-sources]
vmake rebuild [构建/安装选项]
```

不带子命令运行 `vmake` 会以默认选项执行构建。`vmake build`/`vmake rebuild`
接受 `--package` 和 `--target` 过滤条件。`vmake test` 自动选择测试目标，多单元项目可用 `--unit` 选择单元。

### 配置命令

```bash
vmake config [--set [@unit:][pkg:]option=value]             # 交互式 TUI，或非交互地设置选项
vmake config list                                     # 列出配置文件及当前选择
vmake config explain //lib                            # 查看依赖条件与可达路径
vmake config explain //lib --goal active --check      # 试改并校验启用建议，不写入配置
vmake config use <file.json>                          # 选择已有配置
vmake config copy <file.json>                         # 复制当前配置但不切换
vmake config describe [text]                          # 打印或设置当前配置的描述
vmake config check --all                              # 严格检查所有已跟踪配置和目标声明
```

配置 JSON 对象会拒绝未知字段。生效包级 entry 或 `global.options` 中的未知选项会使 `build` 和 `inspect` 失败；全局选项须写在 `global.options`，而 shared entry 仍按单元生效范围过滤。迁移旧配置时，请删除已不再支持的 `entries.<pkg>.version`，修正改名的字段或选项，并将普通包级全局选项移至 `global.options`（包级 `toolchain` 及项目目标选项保持原有作用域）。依赖版本使用 `vmake deps pin`/`vmake deps update` 管理。使用 `vmake config check --all` 可预检所有已跟踪配置。

### 工具链管理

```bash
vmake toolchain list
vmake toolchain show [name]
```

### 包仓库管理

```bash
vmake repo add <name> <url>                # Registry 仓库
vmake repo add --native <name> <url>       # Native 仓库（URL 模板含 {name}）
vmake repo remove <name>
vmake repo list
vmake repo update <name>
vmake repo trust <name>                    # 信任仓库及其后续更新
vmake repo untrust <name>                  # 撤销信任
```

`repo trust` 对 registry 和 native 仓库都可用；native 信任不需要已解析的 package 或 commit。

### 包与依赖管理

```bash
vmake pkg list
vmake pkg search <keyword>
vmake pkg show <repo/name>[@version]           # 元数据、版本、依赖与 AddRequires 片段
vmake pkg clean <repo/name> [-a]              # -a 同时删除包的工作树
vmake pkg link <repo/name> <path>              # 使用本地 git 工作树作为包源码
vmake pkg unlink <repo/name>                   # 下一次构建使用 lock 中的源码

vmake deps status [--json]                                         # 检查锁文件、pin、约束与本地工作树对齐状态
vmake deps sync [--json]                                           # 补齐缺失 lock 条目并使本地工作树对齐 vmake.lock
vmake deps update [pkg[@ver|commit]...] [--dry-run] [--refresh-repos] [--json]  # 在约束内升级依赖并更新 vmake.lock
vmake deps pin <pkg>@<ver|commit> [--dry-run] [--json]             # 在 .vmake/project.json 中锁定版本或 40 位 commit SHA
vmake deps unpin <pkg> [--json]                                    # 取消项目级版本 pin（保留当前 lock 版本）
vmake deps fetch [pkg...] [--all] [--offline] [--json]             # 按 vmake.lock 物化依赖源码并填充共享 git 缓存
```

### 扩展管理

```bash
vmake ext add <name> <url>
vmake ext remove <name>
vmake ext list
vmake ext update [name]
vmake ext provision <name>                  # 安装当前宿主声明的工具链
vmake ext trust <name>                      # 信任仓库及其后续更新
vmake ext untrust <name>                    # 撤销信任
```

### 其他命令

```bash
vmake git tag [version] [--minor|--major] [--no-push] [-m|--message <msg>]   # 版本标签
vmake inspect [--no-targets] [--set [@unit:][pkg:]option=value]  # 输出机器可读的项目模型（JSON）
vmake check-symbols [--strict]                        # 审计本地默认目标的 ELF 动态符号
vmake cache list                                      # 列出共享 git 对象缓存
vmake cache remove <url>                              # 删除单个缓存命名空间
vmake init-editor [--local <path>] [--remove]         # 为 build.go 生成编辑器支持文件（go.mod）
vmake doctor [--toolchain <name>]                      # 诊断宿主环境能力与 build.go 模式
vmake toolchain list                                  # 列出可用工具链
vmake toolchain show [name]                           # 显示工具链详情与解析后的工具路径
vmake manifest show <path>                            # 显示清单内容
vmake manifest checkout <path> [name]                 # 按清单检出版本
vmake completion <shell>                              # 输出补全脚本 (bash|zsh|fish|powershell)
vmake completion install [--shell bash|zsh|fish]      # 自动安装补全（PowerShell 无自动安装器）
vmake update [version]                                # 自我更新
vmake version                                         # 版本信息
vmake skill install [--project <dir>]                 # 安装 AI 技能（同时安装到 <dir>/.agents/skills）
vmake skill uninstall                                 # 卸载 AI 技能
vmake skill path                                      # 显示安装路径
```

全局选项：`-v` (verbose), `-V` (very verbose), `-q` (quiet), `-y` (交互提示自动确认)。
`--version` 是根命令专用选项；`-h`/`--help` 可用于所有命令。

环境变量：`VMAKE_HOME`（存储根目录，默认 `~/.vmake`，每次调用重新读取）、
`VMAKE_CACHE`（共享缓存根目录）、`VMAKE_GIT_CACHE=off`（禁用共享 git 对象缓存）、
`VMAKE_GIT_TIMEOUT`（网络 git 操作超时秒数）、`VMAKE_GIT_NONINTERACTIVE=1`
（可选：让所有 git 子进程以非交互方式运行，禁用 credential helper/askpass
和终端提示；见 [目录结构](docs/VMAKE_HOME.md#git-非交互契约)）、
`VMAKE_ENV_EXTRA`（逗号分隔的额外环境变量，纳入编译/链接/CMake 增量指纹）、
`VMAKE_TRUST_ALL=1`（仅限 CI/测试；仅当存在绝对、已存在且不同于
`$HOME/.vmake` 的隔离 `VMAKE_HOME` 时生效，否则信任检查 fail-closed 报错）。
存储细节见 [目录结构](docs/VMAKE_HOME.md)。

## 故障排查

### 嵌套的 `.vmake` 标记

包目录中的 `.vmake/` 会遮蔽上层项目。未指定 `-C`/`--project` 时，vmake 会把
调用目录本身当作项目根，因而找不到同级包和上层配置。需要项目根的命令（`build`、
`inspect`、`deps` 等）现在会在执行任何工作之前拒绝这种情况：以退出码 2 结束并打印

```
current directory <包目录> has a .vmake marker shadowing the enclosing project <上层项目根>; run vmake -C <上层项目根> ... or remove <包目录>/.vmake
```

请在该包目录中运行 `vmake -C <上层项目根> ...`，或在确认该目录属于上层项目后删除
`<包>/.vmake`。若上层工作区内确实存在一个拥有独立 `.vmake/` 和 `build.go` 的嵌套
项目，必须用 `-C <嵌套项目根>` 显式选择它；只要设置了 `-C` 就不会触发遮蔽检查。
从该包目录运行 `vmake doctor` 会报告 `nestedProjectMarker` 警告。该检查只针对当前选中的项目根。
`vmake doctor` 不会自动删除该标记，也不会自动切换根目录。

## 开发文档

详细的设计文档请参考 [docs](docs/) 目录：

- [构建脚本 API](docs/BUILD_SCRIPT_API.md) - 构建脚本和第三方包 API
- [扩展插件指南](docs/EXTENSION_PLUGIN.md) - CLI 扩展和工具链仓库编写
- [架构设计](docs/ARCHITECTURE.md) - 系统架构和执行流程
- [目录结构](docs/VMAKE_HOME.md) - ~/.vmake 目录结构
- [AI 安装指南](docs/AI_INSTALL_GUIDE.md) - AI 助手技能安装指南
- [固件构建设计](docs/FIRMWARE_BUILD_DESIGN.md) - 固件构建系统设计
- [Kconfig 语法](docs/KCONFIG_SYNTAX.md) - Kconfig 语言与 `.config` 文件语法参考

## 测试用例

项目包含以下测试场景：

| 目录 | 描述 |
|------|------|
| `test_data/01_simple_c` | 简单 C 项目 |
| `test_data/02_with_config` | 带配置选项的项目 |
| `test_data/03_multi_target` | 多目标项目 |
| `test_data/04_multi_module` | 多模块项目 |
| `test_data/05_conditional` | 条件编译项目 |
| `test_data/06_complete_api` | 完整 API 测试 |
| `test_data/07_subbuild_codegen` | 子构建 / 代码生成 |
| `test_data/08_with_package` | 使用第三方包 |
| `test_data/09_with_curl` | 使用 libcurl |
| `test_data/10_local_repo` | 本地包仓库 |
| `test_data/11_with_tinyexpr` | 使用 tinyexpr 库 |
| `test_data/12_rtos_simulate` | RTOS 模拟项目 |
| `test_data/13_with_prefix_repo` | Native 仓库依赖 |
| `test_data/14_bin_header` | 二进制头文件嵌入 |
| `test_data/15_multi_unit_build` | boot 和 app 两个构建单元共享 SDK 并跨单元引用产物 |
| `test_data/18_config_header` | 配置头文件自动生成（GenerateConfigHeader） |
| `test_data/19_config_defines` | 配置宏定义自动生成（GenerateConfigDefines） |
| `test_data/20_config_propagate` | 配置跨包传播（`GenerateConfigDefines` / `GenerateConfigHeader`） |
| `test_data/21_root_package` | 根包选择（`vmake.json` 指定 `//app`） |
| `test_data/22_version_script` | 版本脚本链接器集成 |
| `test_data/23_link_strategy` | 链接策略测试 |
| `test_data/24_symbol_prefix` | 符号前缀（objcopy --prefix-symbols） |
| `test_data/25_subpackage` | Native 远程包内的子包解析（注册/信任本地 `subtest` 仓库） |
| `test_linux/17_firmware` | 完整固件构建（Linux, U-Boot, BusyBox, App, RootFS, Firmware） |

## 许可证

本项目采用 MIT 许可证，详情请参见 [LICENSE](LICENSE) 文件。

## 联系方式

- 项目地址：https://github.com/spock2300/vmake
