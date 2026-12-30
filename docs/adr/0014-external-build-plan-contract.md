# ADR-0014: 外部构建计划契约与动作签名归属

- **Status:** Superseded by VMake 2.0 `script.exports` helpers and unified incremental `TargetVoid` ([ADR-0004](0004-cross-container-script-helpers.md), [ADR-0017](0017-v2-closed-loop-script-contract-and-positive-allowlist.md))
- **Date:** 2026-12-14 (Superseded 2026-12-30)
- **Related:** [ADR-0004](0004-cross-container-script-helpers.md)、[ADR-0009](0009-pure-declarative-onbuild.md)、[ADR-0012](0012-artifact-consistency-and-declaration-purity.md)、[ADR-0017](0017-v2-closed-loop-script-contract-and-positive-allowlist.md)

## 演进说明（2026-12-30）

在 VMake 2.0 闭环脚本契约与跨容器**脚本辅助包**（`script.exports`）成熟后，异构语言编译器（如 Rust `rustc`）、硬件描述（如 Go-DTS）及外部元构建求值产物（如 GN 导出的 JSON 计划）均可在领域容器的纯 Go **脚本辅助包**中于 `OnBuild` 期直接解析，并统一降级为原生 `Target` 与单一增量 `TargetVoid`（`AddInputs` / `AddActionInput` + `AddOutputs` / `AddNamedOutput` + `SetBuildFunc(act.Cmd)`）。核心引擎移除 `pkg/externalplan`、`BuildContext.ImportExternalBuildPlan` 与独立的 `external_action.go` 执行分叉，消除平行 JSON 目标 DSL 与双轨 `TargetVoid` 状态机。

## 背景

外部构建计划允许上游生成器（例如 GN 等声明式构建系统）用版本化 JSON 描述目标与不透明动作，并由 `ImportExternalBuildPlan` 导入为 VMake 目标。早期实现由 `pkg/externalplan` 只负责结构与字段校验，而路径占位符展开、目标映射和动作执行分散在 `pkg/api` 与 `SetBuildFunc` 回调中：计划动作的 `command`、`environment` 和 `workDir` 从未进入 `build.plannedAction` 的增量签名，错误字段中的 `{...}` 也可能以字面量进入目标声明。

## 决策

1. **计划模块拥有字段级令牌语法与降级。** `pkg/externalplan` 负责解析、校验与 `Resolve(Paths)` 降级。路径类字段（`sources`、`includes`、`publicIncludes`、目标与动作的 `inputs`/`outputs`）接受 `{source}`、`{build}`、`{plan}`；动作的命令、环境与路径字段另外接受 `{output}`、`{output:N}`、`{input:N}`。`defines`/flags/links 等编译器字面量不做令牌展开。未知令牌、错误字段的令牌、越界索引在解析或降级阶段报错；动作输入/输出互相引用形成环时在降级阶段报错。相对 `sources`/`includes`/输入以计划文件目录为基准，相对输出以构建目录为基准。
2. **声明期降级保持纯只读。** `ImportExternalBuildPlan` 只读取计划文件、展开令牌并向现有目标图声明目标与主机侧动作规格，不执行命令、不写文件；动作执行仍由调度器在真实构建中完成，遵守 ADR-0012 第 4 条。计划动作附着在既有 `Target` 上，`inspect`/安装/依赖仍看到同一目标图；每个动作拥有自己的输入与输出，目标输出暴露并集供放置、校验与安装使用。不新增脚本公开的动作 DSL，`ImportExternalBuildPlan` 是唯一脚本入口。
3. **动作签名由构建侧拥有。** 调度器为每个外部计划动作构造独立的 `plannedAction` 记录，其签名覆盖解析后的可执行程序、参数、显式动作环境、有效工具链环境、工作目录、动作输入/输出以及目标 `ActionInputs` 与构建脚本文本；`Cacheable:false` 通过强制重建每次执行，`Cacheable` 省略或为 `true` 时复用增量记录。`producer.version`/`digest`、`provenance`、`metadata` 以及计划文件时间戳/字节不进入签名；仅当它们改变实际目标声明或动作语义时才触发重建。注入的 `VMAKE_EXTERNAL_PRODUCER`/`VMAKE_EXTERNAL_ACTION` 仅用于执行期诊断，不参与签名。

## 后果

- 计划令牌规则、错误模式和路径基准集中在一个模块；`pkg/api` 只保留目标字段映射。
- 计划动作的命令、环境、工作目录和输入输出可被增量签名与 `--explain` 观察，修改计划语义会正确重建；只改元数据不会丢弃缓存。
- 计划动作与普通目标共享调度、会话去重、失败传播与安装放置；测试可以在 `pkg/externalplan` 直接验证令牌与降级，并在 `pkg/build`/CLI 验证签名与安装。
