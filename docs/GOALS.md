# VMake 长期目标

本文件记录 VMake 的长期定位、验收标准与架构边界。核心术语见 [GLOSSARY.md](../GLOSSARY.md)。

## 北极星定位

VMake 是面向 AI 代理可操作性的 C/C++ 构建系统：**采用者**预置宿主机环境、工具链与外部仓库信任，**操作者**仅凭随二进制安装的 `vmake` 技能即可在单次会话内完成构建、测试、安装与状态解释。

核心护城河是**确定性可操作性**——五阶段闭环 Go 脚本契约、编译前只读可查的**项目模型**（`vmake inspect` schemaVersion 2）、正交**构建轴**与四目录模型、路由式内置技能，以及机器可读的**构建报告**（`vmake-build.json` / `vmake-test.json` schemaVersion 2）。VMake 的目标不是复刻 CMake 的生态广度，也不将供应链信任决策交给 AI 代理。

## 成功判定线

- **M2（外部采用者验收线）**：一位真实 C/C++ **采用者**预置好 VMake、目标工具链与仓库信任后，由其**操作者**在一个此前无 `build.go` 的公开 CMake + 测试项目（如 `libwave`）上实现**一次成功**——零环境变量篡改（不 `export PATH/CC/CXX/AR/LD`）、零人工介入、编译测试与 SDK 安装全部通过，且对增量/无变更构建状态的解释与 `inspect`、构建报告及 `toolchain show` 严格一致。
- **M3（从零建项加固线）**：在无任何既有构建系统的纯 C 源码项目（如 `ed25519`）上复现同等**一次成功**标准。

## 接口与契约原则

1. **技能即唯一操作手册**：内置 `cmd/vmake/skills/vmake/` 是**操作者**关于脚本 API、CLI 与 JSON schema 的唯一事实归属；`vmake skill install` 写入版本与内容摘要，`vmake doctor` 对过期或未绑定摘要的安装副本报错。不做 MCP 协议面。
2. **VMake 2.0 严格单轨契约**：脚本生命周期、四目录命名（`RecipeDir` / `SourceDir` / `BuildDir` / `StagingDir`）、正向 59 符号白名单、`configs/*.json` `"roots"` 配置结构与 `inspect` / 构建报告 v2 均保持单一正交形态（见 [ADR-0017](adr/0017-v2-closed-loop-script-contract-and-positive-allowlist.md)），不保留双轨兼容别名或静默回退。
3. **生态与平台边界**：包仓库采用 BYO（自带 `registry` 包装仓库或 `native` 模块仓库）格式而非中心化托管服务；Linux 与 macOS 为自动 CI 支持平台，Windows 支持原生宿主与 ARM 交叉构建验证。

## 非目标

- **永不**：IDE 插件、图形界面、分布式远程构建（与单机确定性及可解释性冲突）。
- **暂缓**：MSVC 工具链适配（待真实 Windows + MSVC 采用者需求出现时再评估）。

## 发版与演进门禁

- 修改 CLI、脚本 API、JSON schema 或内置技能后，必须通过 `TestSkill*` 派生校验、覆盖率门禁（`sh scripts/coverage.sh`）、全量构建快照（`test_data/_snapshot`、`test_linux/17_firmware` 与 `07`–`10` 离线锁定增量构建），以及 [scripts/skill-loop/README.md](../scripts/skill-loop/README.md) 中的真实项目执行任务与 `factcheck-*` 核对。
