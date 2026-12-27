# ADR-0015: 目标串行执行，目标内并行编译

- **Status:** Accepted
- **Supersedes:** [ADR-0013](0013-target-parallelism.md)

## 背景

`build.go` 的生成器和 `SetBuildFunc` 是 Yaegi 解释的闭包，可能共享变量、构建上下文和源码树。Go 的工作目录是进程级状态。只包装部分标准库会使同一回调里的 `os.ReadFile`、`filepath.Abs` 和 `api.CopyFile` 读到不同目录的同名文件。每目标一个进程则需要重建解释器和闭包状态，仍不能隔离共享文件。

## 决策

按已选择的依赖闭包拓扑顺序逐个执行目标，包括 `TargetVoid` 和外部计划目标。`-j` 控制当前目标的源文件编译及 Make/CMake 辅助命令，不控制目标数。默认首次失败即停止；`-k` 继续独立目标，跳过失败目标的下游。不同构建单元按完整目标名和 BuildKey 复用结果。

在串行的脚本回调边界切换真实工作目录，退出时恢复上一层目录。各阶段的路径基准见 [ARCHITECTURE.md](../ARCHITECTURE.md) 与 [ADR-0017](0017-v2-closed-loop-script-contract-and-positive-allowlist.md)。这不改变 `AddFiles` 等声明式路径的解析规则。

## 后果

无需跨进程传输脚本状态，也无需在目标间分配并行配额。独立小目标较多的工程可能降低 CPU 利用率。脚本不得自行切换工作目录，必须在回调结束前等待依赖该目录的后台工作结束。依赖生产方的目标仍须声明依赖，不应依靠无关目标的碰巧执行次序。
