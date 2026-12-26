# VMake：agent-first 的 C/C++ 构建系统

## 引言

C/C++ 构建工具的选择长期由项目历史决定：CMake 覆盖面广但 DSL 复杂，Makefile 直接但依赖管理靠手工，Conan/vcpkg 又把依赖解析和构建系统拆成两层。对人和 AI agent 来说，共同的问题是同一个——构建意图分散在多个工具和隐式约定里。

**VMake** 是一个 agent-first 的 C/C++ 构建系统：用声明式 Go 脚本描述构建，用 `inspect` 暴露解析后的状态，并附带一份让 AI agent 直接驱动构建、测试与安装的技能。它不试图替代 CMake 或包管理器——Registry 包装现有的 CMake/Autotools 工程，Native 包让自有代码按 Git Tag 分享。

护城河是 agent 可操作性（agent operability），不是领域宽度或包生态：采用者预置环境与依赖信任，操作者只凭安装好的技能完成构建、测试与安装，并能正确解释构建状态。长期目标与验收定义见 [GOALS.md](GOALS.md)。

---

## 核心设计：三个概念，统一一切

VMake 的整个架构建立在三个核心概念之上：

### 仓库（Repo）—— 代码分享的双引擎

仓库是包的来源。VMake 设计了两种互补的仓库类型，覆盖了从"消费第三方库"到"分享自有代码"的完整场景：

#### Registry：零侵入式包装第三方库

Registry 用于包装已有的 C/C++ 第三方库（如 zlib、curl、mbedtls）。它的核心设计哲学是**不需要修改原始代码**：

- build.go 作为 wrapper 存在于 Registry 仓库内部，而非第三方库的源码中
- build.go 负责调用 CMake、Autotools 等外部构建系统完成编译
- 版本通过 `AddVersion()` 手动映射，灵活适配第三方库各自的版本命名规则
- 你只需要写一个 build.go，就能把任何第三方库纳入 VMake 的依赖管理体系

```go
// Registry 中的 build.go wrapper 示例
func Main(p *api.Package) {
    p.SetGit("https://github.com/madler/zlib.git").AddVersion("1.3.1", "v1.3.1")
    p.OnBuild(func(ctx *api.BuildContext) {
        // 调用第三方库自带的 CMakeLists.txt 并暂存到 StagingDir()
        ctx.Target("zlib").SetKind(api.TargetVoid).AddProvidedLibs("z").SetBuildFunc(func(act *api.ActionContext) error {
            act.CMakeConfigure("-DBUILD_SHARED_LIBS=OFF")
            act.CMakeBuild()
            act.CMakeInstall()
            return nil
        })
    })
}
```

这意味着：**任何现成的 C/C++ 库，无需任何改造，只需一个 build.go 包装器，就能成为 VMake 生态中的标准包。**

#### Native：原生包，让代码分享像 Git 一样简单

Native 是 VMake 的原生包类型，专为**跨项目代码分享**而设计：

- 每个包是一个独立的 Git 仓库，build.go 位于仓库根目录
- 版本自动从 Git Tag 提取——不需要手动维护版本号，打 tag 即发布
- 语义化版本约束（`>=`、`~`、`=`）让依赖版本管理精确而灵活
- 包与包之间完全解耦，不需要 monorepo，不需要 submodule

```bash
# 添加一个 Native 仓库，所有带 build.go 的 Git 仓库自动成为可分享的包
vmake repo add --native my-libs "https://gitee.com/my-org/{name}.git"

# 在 build.go 中直接引用，VMake 自动 clone、解析版本、编译
p.AddRequires("my-libs/utils")
```

#### 双引擎协同：完整的代码分享链路

Registry 和 Native 不是孤立的，它们共同构成了一个完整的代码分享体系：

| 场景 | 使用类型 | 工作方式 |
|------|---------|---------|
| 使用 zlib/curl 等开源库 | Registry | 编写 wrapper，零侵入原始代码 |
| 团队内部工具库跨项目复用 | Native | 独立 Git 仓库，tag 即版本 |
| 开源自己的库给社区 | Native | 任何人 `vmake repo add` 即可使用 |
| 混合使用第三方库和自有库 | 两者并存 | 统一的 `p.AddRequires()` API |

这种设计的精妙之处在于：**Registry 解决了"如何优雅地消费生态"的问题，Native 解决了"如何高效地分享代码"的问题。** 两者通过同一个依赖解析引擎工作，开发者不需要在两套工具之间切换。

### 包（Package）

包是编译的基本单元，由 `build.go` 描述。每个包通过一组回调注册自己的行为：

```go
func Main(p *api.Package) {
    p.AddRequires("//lib")
    p.OnConfig(func(ctx *api.ConfigContext) {
        // 配置选项
    })
    p.OnBuild(func(ctx *api.BuildContext) {
        // 定义编译目标
    })
    p.OnClean(func(ctx *api.CleanContext) {
        // 自定义清理
    })
}
```

### 目标（Target）

目标是最终的编译产物，支持五种类型：

- `TargetBinary` — 可执行文件
- `TargetStatic` — 静态库（.a）
- `TargetShared` — 共享库（按 `target_os`：`.so` / `.dylib` / `.dll`）
- `TargetObject` — 对象文件（.o）
- `TargetVoid` — 第三方包包装器（调用 CMake/Autotools 等外部构建系统）

---

## 架构之美：为什么 VMake 的设计更优雅

### 1. Go 解释器化的 build.go 系统

每个 `build.go` 文件在运行时由 [yaegi](https://github.com/traefik/yaegi) Go 解释器直接解释执行，无需编译为插件。这意味着：

- 构建脚本就是标准 Go 代码，在编写时可借助 Go 工具链/编辑器做类型检查，在运行时由解释器执行（无编译期强制，脚本错误在加载时暴露）
- 可以直接使用 Go 标准库——字符串处理、文件操作、网络请求，一切触手可及
- 支持多文件：一个包的 build.go 可以拆分成多个 `.go` 文件
- 不再需要学习 CMake 那种自成一派的 DSL

### 2. 流式 API（Fluent API）

VMake 的所有公共 API 都支持方法链式调用，构建定义清晰而优雅：

```go
t := ctx.Target("app").
    SetKind(api.TargetBinary).
    AddFiles("src/*.c").
    AddIncludes("include").
    AddDeps("//lib:utils")
if ctx.Bool("debug") {
    t.AddDefines("DEBUG")
}
```

条件配置与条件编译同样清晰——声明期使用 `api.Condition`（`AddRequiresIf`、`ConfigContext.When` / `RejectIf`、`Option.SetShowIf`），构建期使用强类型的 `ctx.Bool`、`ctx.String`、`ctx.Int` 与 `ctx.Matches`。

### 3. 五阶段闭环执行模型

VMake 2.0 的运行时执行流程分为职责严格隔离的五个阶段：

```
Phase 1: Main(p)          →  按路径懒加载 build.go → 发现所有条件分支的包依赖
    ↓
Phase 2: OnConfig         →  纯声明收集 Options / KConfig / ChipProfile / When 规则 → 合并全局选项
    ↓
Phase 3: OnConfigureDeps  →  FilterDeps 过滤条件依赖 → 沿 DAG 自顶向下派生默认选项 → BFS 收集 needed 包
    ↓
Phase 4: OnBuild          →  纯声明生成 Targets、延迟文件生成与 AddInstalls（返回即冻结 BuildContext）
    ↓
Phase 5: Scheduler        →  按拓扑序串行构建 Targets（并行编译/链接或执行 TargetVoid SetBuildFunc(act)）
    ↓
(Optional) Install        →  复用冻结的 BuildContext 原子安装产物 → 生成 manifest.json
```

此外，VMake 还支持 KConfig 预设管理，可自动处理 U-Boot、Linux Kernel、BusyBox 等固件组件的 `.config` 生成与维护，实现完整的固件构建流程。

依赖声明、配置收集、编译执行——关注点完全分离，逻辑清晰，易于理解和调试。

### 4. 内置依赖管理与版本解析

VMake 不依赖外部包管理器。它内置了完整的依赖图解析器，支持：

- 语义化版本（Semver）约束匹配：`>=`、`<=`、`~`、`=`
- 拓扑排序的依赖构建顺序
- 锁文件固定版本——`.vmake/vmake.lock` 记录远程包与声明版本映射的本地 SetGit 包的版本与提交，保证可重现构建
- 增量编译——比较动作签名与源文件、depfile 依赖和产物的内容指纹；目标按依赖 DAG 拓扑顺序串行执行，`-j` 控制目标内编译与 Make/CMake helper 的并行度

### 5. 跨平台与交叉编译

Toolchain 抽象层统一管理所有编译工具链：

- 内置 `host` 工具链：Linux/Windows 默认使用 PATH 中的 `gcc`/`g++`；macOS 使用系统 `cc`/`c++`，且不声明 `objcopy`/`objdump`
- 扩展仓库通过 `toolchain.json` 声明交叉编译工具链（如 ARM 嵌入式工具链），vmake 自动扫描、按宿主平台下载并注册
- 目标系统与三元组由项目 `build.go` 声明（芯片画像与工具链也可提供默认值），自动生成 `CMAKE_SYSTEM_NAME`、`CMAKE_*_COMPILER_TARGET` 等交叉编译参数
- 支持 RTOS/嵌入式后处理步骤（objcopy、size、strip）

---

## 为什么 AI 时代更适合使用 VMake

这是 VMake 与传统构建系统拉开本质差距的地方。

### 1. AI 技能系统（Skill System）

VMake 内置了 `vmake skill install` 命令，可以将结构化的知识直接安装到 AI 编程助手（Claude Code、OpenCode 等）中：

- `SKILL.md`：构建阶段文档、决策树、API 速查表、RTOS 支持指南
- `references/api.md`：完整的 API 方法签名
- `references/cli.md`：CLI 命令参考
- `examples/`：场景化的 build.go 示例

这意味着 AI 助手在帮你写构建脚本时，拥有**系统性的领域知识**，而不是靠猜测和搜索拼凑答案。

### 2. Go 语言 = AI 最擅长的语言

Go 是 AI 编程助手训练数据中最丰富的语言之一。当 build.go 就是标准 Go 代码时：

- AI 可以直接复用已有的 Go 知识，无需学习新的 DSL
- Go 的类型系统天然防止了配置错误（拼写错误、类型不匹配会在解释加载时立即报错，编辑器也能提前检查）
- AI 可以调用 Go 标准库完成复杂的构建逻辑——字符串处理、JSON 解析、HTTP 请求，全部原生支持

对比 CMake 那种语法怪异、类型系统薄弱的 DSL，AI 生成 Go 代码的准确率高出数个量级。

### 3. 声明式流式 API = 高度可预测的生成模式

方法链式调用具有极强的模式一致性：

```
创建目标 → 设置类型 → 添加文件 → 添加头文件路径 → 添加宏定义 → 添加依赖
```

这种线性、可预测的 API 结构让 AI 能够以极高的准确率生成正确的构建脚本，几乎不需要反复试错。

### 4. 结构化配置 = AI 可理解的语义

VMake 的 Option 系统提供强类型的配置项：

```go
ctx.Option("use_ssl").
    SetType(api.OptionBool).
    SetDefault(true).
    SetDescription("Enable SSL support")
```

类型（Bool/String/Int/Choice）、默认值、描述——所有元数据都是结构化的。AI 不仅能生成配置，还能**理解**配置的含义，在用户提问时给出准确的解释。

### 5. 双源包管理 = AI 可自主管理依赖

Registry 和 Native 的双源设计对 AI 有着独特的价值：

- **模式清晰**：Registry 用于包装第三方，Native 用于分享自有代码——AI 能根据上下文自动选择正确的包类型
- **版本可推理**：Native 包的版本来自 Git Tag，AI 可以通过 `git tag` 命令直接获取可用版本列表，无需查阅外部文档
- **依赖图可理解**：`p.AddRequires()` 的声明式语法让 AI 能完整理解项目的依赖拓扑，从而给出准确的依赖升级建议和冲突解决方案

### 6. 插件扩展 = AI 可参与的工作流定制

VMake 的插件系统允许扩展 CLI 命令、全局编译选项和编译器分发。AI 可以帮你：

- 编写项目特定的插件，自动化重复的构建流程
- 集成 CI/CD 流水线
- 创建自定义的代码生成步骤

插件不参与编译过程：编译哪些目标、使用哪些编译选项，全部由 `build.go` 定义。

### 7. 从"辅助编码"到"自主工程管理"

传统的 AI 辅助开发停留在"帮我写一段代码"的层面。VMake 的设计让 AI 能够：

- **理解整个项目的依赖拓扑**——通过 AddRequires 阶段的声明式依赖
- **自主配置编译选项**——通过结构化的 Option 系统
- **生成完整的构建脚本**——通过流式 API 和 Go 标准库
- **处理交叉编译和嵌入式场景**——通过 Toolchain 抽象层

AI 不再只是一个代码补全工具，而是成为了一个**能够理解和操作整个工程管理体系的智能体**。

---

## 与传统构建系统的对比

| 维度 | CMake/Make | VMake |
|------|-----------|-------|
| 构建语言 | 自定义 DSL | Go（yaegi 解释执行） |
| 依赖管理 | 外部工具（Conan/vcpkg）或手动 | 内置，Registry + Native 双源 |
| 第三方库集成 | 需要修改源码或外部脚本 | Registry wrapper，零侵入 |
| 自有代码分享 | Submodule / Monorepo / 手动拷贝 | Native 包，Git Tag 自动版本化 |
| 配置系统 | 缓存变量，弱类型 | 强类型 Option + TUI 交互 |
| 交叉编译 | Toolchain 文件，配置复杂 | 声明式 toolchain.json + 项目 build.go 定义目标 |
| 可扩展性 | CMake 模块，有限 | Go 插件，无限可能 |
| AI 友好度 | 低（DSL 训练数据少） | 高（Go + 结构化 API + Skill 系统） |

---

## 结语

VMake 的长期目标很具体：一个外部采用者在真实 C/C++ 项目上，由他的 AI agent 在单次会话内完成构建、测试与安装，并正确解释一处构建状态。Registry 包装存量生态，Native 分享自有代码，五阶段闭环执行模型让每一步都可检查。

如果你在评估一个构建系统是否适合 agent 驱动的开发，先看它能否被稳定操作、状态能否被验证——这也是 VMake 全部设计的起点。里程碑、平台支持与非目标见 [GOALS.md](GOALS.md)。
