# ADR-0017: VMake 2.0 五阶段闭环脚本契约与正向符号白名单

- **Status:** Accepted
- **Refines:** [ADR-0007](0007-phase-scoped-script-contexts.md), [ADR-0008](0008-orthogonal-recipe-and-source-store.md), [ADR-0009](0009-pure-target-declaration-and-infallible-audit-graph.md), [ADR-0012](0012-artifact-consistency-and-declaration-purity.md)
- **Supersedes:** DD-34（1.x 脚本 API 只增不改冻结）

## 背景

1.x 演化期间受 DD-34 只增不改约束，脚本层同时保留了历史钩子与双轨接口：`OnPackage` 与 `Main` 并存、`Option.SetOnApply` 在选项求值期执行任意命令式闭包、`OnInstall` 与 `InstallContext.SetPrefix` 分裂安装事务、`BuildContext` 混杂纯声明与命令/工具链查询、`...any` 变参阻碍标准 Go 切片展开、registry 包与本地/原生包的 `RecipeDir()` 基准不对称、`build.go` 可直接导入 `pkg/toolchain` 触碰全局管理器，且 `pkg/api` 暴露了大量仅宿主内部使用的结构体、构造器与 KConfig 脚本回调树。这些历史残留使只读巡检、跨单元缓存判定与操作者一次编写成功率持续承压。

## 决策

1. **五阶段闭环脚本生命周期**：
   - 构建脚本固定收敛为五个单向职责阶段：
     1. `Main(p *api.Package)`：声明包元数据、`SetGit`/`AddVersion`/`AddPatches`（配合 `Patches()` 对称读取）、`AddRequires*`/`AddSourceRequires*` 及生命周期回调（移除 `OnPackage`）。
     2. `OnConfig(ctx *api.ConfigContext)`：纯声明选项（`Option`/`LookupOption`/`GlobalOption`/`ToolchainOption`）、`KConfig`、`SetChipProfile`/`SetCompilerIndependent`/`SetHostPackage`，以及顶层或 `ctx.When(cond, fn)` 下的 `AddGlobal*`、`SetDefaultVisibilityHidden`、`RejectIf`、`RequireUnit`（移除 `Option.SetOnApply`、`RequireUnitIf`、`GroupGlobal`，`ConfigContext` 不暴露选项值读取方法；`When`/`RejectIf`、`Option.SetShowIf` 与 `Package.AddRequiresIf`/`AddSourceRequiresIf` 仅接受本包或已声明全局选项条件）。
     3. `OnConfigureDeps(ctx *api.DepConfigContext)`：沿依赖与跨单元 DAG 自顶向下调用 `SetDefault` 派生默认选项；未被显式覆盖时，同一阶段后续 `ctx.Bool("<dep>:<opt>")`/`String`/`Int`/`Matches` 读取立即观测到最新派生值（不暴露 `ToolchainName()`）。
     4. `OnBuild(ctx *api.BuildContext)`：纯声明目标（含 `SetTest(true)` `TargetBinary`/`TargetVoid` 的 `SetSkip(reason)`，以及覆盖 `RecipeDir()`/`SourceDir()`/`DepSourceDir(...)` 路径与 glob 的 `AddInputs`）、`DepSourceDir`/`LookupDepSourceDir`、`WriteBuildFile`/`GenerateFile`、`GenerateConfigDefines(importPkgs...)`/`GenerateConfigHeader(importPkgs...)`、`ImportExternalBuildPlan` 与 `AddInstalls`/`SetInstallFilter`，回调返回即冻结（移除 `OnInstall`/`InstallContext.SetPrefix`、`Generate`、`SetProvidedLinkerScript`/`UseDependencyLinkerScript`、`DepOutput`/`DepBuildDir`/`DepSrcDir`/`DepPackageDir`/`TargetOutput`、`ImportConfig`/`SyncConfigDefines`）。
     5. `SetBuildFunc(act *api.ActionContext)` / `OnClean(ctx *api.CleanContext)`：承载具体 `BuildDir()`、外部构建暂存前缀 `StagingDir()`/`StagingPath(...)`、解析后的工具绝对路径（`act.CC()` 等）、无返回值 fail-fast 的 `Run`/`Make`/`CMake*` 以及链式命令构造器 `Cmd`（`.Dir`/`.Env`/`.Run`/`.TryRun`/`.Output`/`.TryOutput`）。
   - 只读选项读取收敛为 `Bool`、`String`、`Int`、`Matches(Condition)` 四项方法（`DepConfigContext`/`BuildContext`/`ActionContext` 的 `Matches` 同时支持本包/全局选项与同单元跨包 `"<dep>:<opt>"`）；所有字符串列表变参统一改为 `...string`，支持标准 Go `slice...` 展开。
2. **四目录对称契约（`RecipeDir` / `SourceDir` / `BuildDir` / `StagingDir`）**：
   - 对 `local`、`native`、`registry` 全部三种包来源执行同一路径契约：`RecipeDir()`/`RecipePath(...)` 始终是 `build.go` 所在目录（registry 包为仓库 wrapper 目录），作为全部解释回调的固定 CWD 及裸相对声明路径（`AddFiles`、`RemoveFiles`、`AddIncludes`、`AddInputs`、`AddPatches`、`AddInstalls` `src` 等）的唯一基准；`SourceDir()`/`SourcePath(...)` 为物化上游源码树（`SetGit` 与 registry 包指向物化或 `pkg link` 上游树，原地包等于 `RecipeDir()`）；`BuildDir()`/`BuildPath(...)` 为构建键隔离目录，`AddOutputs` 与 `AddNamedOutput`（统一 `TargetVoid` 主输出与 `{output}` 后链接产物）的相对路径统一锚定到 `BuildDir()`；`StagingDir()`/`StagingPath(...)`（`BuildContext` 上可经 `SetStagingDir(dir)` 覆盖）为外部构建系统（CMake `--install`、Make/Configure `--prefix=` 等）的包级暂存安装前缀（供 `AddProvidedLibs` 与 `SetPrebuilt` 消费，取代 CMake 偏向的 `CMakeInstallDir`/`SetCMakeInstallDir`，CMake 专用构建树保持 `CMakeBuildDir`/`SetCMakeBuildDir` 与 `SetCMakeBuildType`）。
3. **正向 Yaegi 符号白名单与工具链包卸载**：
   - `pkg/api/yaegi_symbols.go` 收敛为 59 项正向导出符号白名单，配合 `pkg/api/script_methods.go` 的 `scriptMethodAllowlist` 锁死全部可见方法；宿主专用接线与测试构造统一收归不进入 Yaegi 的 `api.Bind*`，并退役 `KConfigTree`/`SetTree`/`OnEval`/`OnLoad` 脚本回调模式、`api.SourceOrigin`（由 `Remote bool` 替代）与 `api.InstalledPackage`（由 `InstalledVersions` 替代）。
   - 构建脚本与 `script.module` 辅助包彻底卸载 `github.com/spock2300/vmake/pkg/toolchain`（导入即在静态扫描阶段拒绝）；`pkg/toolchain` 仅对扩展插件通过 `toolchain.PluginYaegiSymbols()` 开放，并在 `plugin.Context` 新增 `AddGlobalLinks`。
   - `vmake doctor` 静态扫描工程 `build.go` 与 `vmake.json` `script.exports` Go 辅助包目录，精确报告残留的 1.x 选择器与 `pkg/toolchain` 导入。

## 备选方案与后果

- **保留 1.x 兼容别名或双签名过渡层**：会让 Yaegi 反射表面与技能文档继续背负两套语义，违背 2.0 一次性消除误用入口的目标。通过正名单门禁与 `vmake doctor` AST 迁移检查直接给出确定性升级指引，脚本契约与引擎实现均降至最小复杂度。
