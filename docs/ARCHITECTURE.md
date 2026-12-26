# VMake 架构文档

## 运行时执行流程

`cmd/vmake/app.go` 的 `run` 为每次调用创建 `cliApp` 和独立的 Cobra 命令树，将命令输出、`pkg/log` 和 `internal/exec` 绑定到本次的 stdout/stderr。`cliApp.openProject` 通过 `pipeline.LoadWorkspace` 加载静态定义，应用配置后进入构建：

```
[--manifest: ImportManifestIntoLock 将清单版本锁定写入 vmake.lock v2]
    │
Phase 1: pipeline.Require
    Resolver.ResolveProject → 从入口按路径懒加载 build.go → 发现所有条件分支的包依赖
    │
Phase 2: 配置准备 (pipeline.CollectStaticConfig + pipeline.ApplyConfigured)
    ├── UpdateOrder — 更新拓扑排序
    └── OnConfig（每工程仅一次，写入不可变 LoadedWorkspace）→ 收集 Option/KConfig/ChipProfile 定义
        → 合并全局选项 (api.MergeGlobalOptions) → 校验所有条件 → ApplyConfigured
    │
Phase 3: pipeline.RunBuild → RunMultiUnitBuild（单单元与多单元共用）
    ├── BuildMultiUnitPlan → LoadedWorkspace.evaluate → 每单元 ApplyConfigured、prepareBuildUnit
    │   └── resolveNeeded → 校验配置与派生值 → 求值 OnConfig 条件规则、芯片、工具链、构建轴和全局 flags
    ├── 可选 --unit：按跨单元依赖扩展所选单元
    ├── prepareSharedSources
    │   ├── 汇总活动单元所需包 → prepareAllPackages → applyPatchesToNeeded
    │   ├── verifyLocked / writeLockfile → 每个单元分别设置 PackageLayout
    │   └── planKConfigs → 按实际文件合并要求并恢复已保存的配置
    ├── declareAllActiveUnits → executeOnBuild → 生成 Target（返回后冻结 BuildContext）
    ├── executeActiveUnits → 构建依赖图、选择构建和安装闭包、执行 BuildJob
    │   └── Scheduler.BuildAll（按所选 TargetClosure 拓扑顺序串行执行）
    │       ├── ensurePackageGenerated（含可选配置头文件、WriteBuildFile 与 GenerateFile）
    │       ├── resolveTarget → prepareTarget（含 GenRule）
    │       ├── compileAll（并行编译源文件）
    │       ├── finalizeTarget（链接与后处理、prebuilt 或 TargetVoid SetBuildFunc(*api.ActionContext)）
    │       └── publishTarget（发布产物到包暂存安装目录）
    ├── 一次性写入 compile_commands.json
    │
    [构建完成后：vmake test 以 IncludeTests=true 构建，再执行测试二进制（并对 SetSkip(reason) 的 TargetBinary / TargetVoid 测试目标记录 SKIP）]
    │
(Optional) Install
    事务化备份并重建 `--prefix` 或默认安装前缀（失败或中断自动回滚上一版交付）
    → 直接复用构建期冻结的 BuildContext 声明（不重放 OnBuild）
    → ArtifactInstaller.InstallAll → 安装目标产物 → 生成 manifest.json 并提交事务
```

`prepareBuildUnit` 和 `prepareInspectUnit` 通过 `evalUnitPrelude` 共享 needed/chip/config/global flags 的推导；`deps status/fetch` 走窄版 `resolveNeeded`，不解析编译器。`RunBuild` 内部按阶段拆分状态：`runContext`（请求与共享会话）、`configStage`（needed/options）、
`sourceStage`（源码树、lock、补丁、KConfig）、`declareStage`（OnBuild 绑定与 target）、
`planStage`（BuildGraph/BuildJob）。各阶段通过显式字段传递状态。
`Scheduler` 内部按 resolve/compile/link/postlink/publish 分文件。

### 单一职责模块

- 解析决策：`pkg/resolver.LockQuery`（`PinFor`/`IgnoredFor`/`LockEntry`/`Decide`）是 target/float/pin/lock/native 优先级的唯一实现；`pkg/pipeline.lockDecisions`/`projectLock` 是锁文件投影与 `--locked` 比较的唯一入口。
- 增量动作：`pkg/build.plannedAction` + `runPlannedAction` 统一 compile/link/void 的签名、执行与记录（`actionRecordVersion = 5`）；输入按内容哈希，构建链产物（link 的 object、依赖产物、prebuilt 源，`plannedAction.StatInputs`）与输出按 size/mtime/mode 校验；增量 `TargetVoid` 独立记录去注释规范化 `ScriptDigest` 与 `AddActionInput` 摘要，使 `--explain` 明确区分脚本/辅助包变更与动作输入变更；`Compiler.planCompile` 是编译命令的唯一推导，`compile_commands.json` 使用同一计划的 display 命令。
- 包激活：`pkg/pipeline.ActivatePackage` 是唯一激活路径，调用方通过 `ActivationOptions.Callbacks` 绑定依赖查询。`declareTargetsWithSpec` 在检查时提供占位回调，`activateAndDeclarePackage` 在构建时提供真实回调。
- 脚本符号与方法面、阶段求值：`pkg/api/yaegi_symbols.go` 锁定 59 项正向导出符号白名单（`pkg/toolchain` 仅向扩展插件开放，构建脚本与 `script.module` 辅助包不可导入）；`TestScriptMethodManifestMatchesVisibleSurface` 按 `pkg/api/script_methods.go` 的 `scriptMethodAllowlist` 检查注册类型可见方法（`scriptMethodPending` 保持为空）。宿主阶段执行统一经 `pkg/api/bind.go` 的类型化 `api.BindEval*` 求值器（`BindEvalConfig`/`BindEvalConfigureDeps`/`BindEvalBuild`/`BindEvalAction`/`BindEvalClean`）；`BindInitScriptPackage` 在 `Main` 返回后封存包定义，`BuildContext` 在 `OnBuild` 返回时冻结。
- 根/needed：`pkg/pipeline.ComputeNeeded` 是构建 needed 的唯一计算；`RootsFromEdges` 是 deps/inspect 报告图的唯一根计算。
- 全局 flags：`toolchain.BindToolchainGlobalFlags` 只保存 toolchain/extension globals；项目 flags 由 `pipeline.aggregateGlobalFlags` 显式合并，`build.HashGlobalFlags` 哈希显式值。
- 配置求值与编辑：`pkg/config.ConfigEngine` 是唯一求值引擎（单遍拓扑求值 `[]ConfigTier`、8 值 `Provenance`、活动 `ChipProfile`、toolchain/platform/build axes 与非致命 `Diagnostics`/`BlockingError()`）；1..N 单元编辑与持久化统一走 `pkg/config.ConfigSession`（绑定不可变 `*config.Catalog` 与四回调 `config.Ports`，内聚 `Set`/`Revert`/`Clear`/`Reset`/`ApplyBatch`/`RefreshDraft`/`CommitContext`、`ExplanationView`、**直接启停** `TogglePackage` 与全语法树 `ActivateUnit`），`pkg/tui` 不复制目录元数据也不维护影子 provenance。构建从 `RuntimeContext.Values()`/`PackageValues()` 读结算后的值；inspect 用 `EffectiveConfig.Export` 导出声明的选项，而不是平台回退值。交互会话用单元计划显示消费关系；配置失败的单元保留真实名称与只读诊断，无可编辑单元时禁止保存。无头编辑按单元合批、按输入顺序校验（支持 `--unset` 修复坏配置），不运行展示预览。`ConfigSession.Changes()` 由原叶与草稿的持久化差异产生；`CommitContext` 先运行发布前草稿门禁并基于打开时读到的继承文件解析新基准，再发布并更新会话。`config.PublishFile` 检查选择器、叶与有效继承链，在同目录临时文件替换前再次核对，失败不推进基准。交互保存由命令注入 `tui.Input.Save`（`tui.Input.Session` 承载会话），成功才退出；冲突不自动合并，确认重载后通过 `openProject` 和原工程锁重新建立会话，成功才替换草稿。`Ctrl+D` 从 `Changes()` 定位修改，`F1` 查看帮助，`u` 列出单元。临时覆盖经 `LoadedWorkspace.ApplyEphemeralOverrides` 在内存统一发布，保留磁盘摘要。不遵守工程锁的外部写入仍可能发生在最后核对与替换之间。
- 源码物化：构建阶段通过 `repo.SourceStore` 物化源码，`WouldMaterialize(SourceSpec)` 与 `Materialize(SourceSpec)` 共用同一复用判定，后者返回 `SourceHandle`（含 `Dir`、`Commit`）；版本/ref/commit/补丁策略由 `pipeline.sourceSpecFor` 一次投影(横幅与 fetch 消费同一 `SourceSpec`)。resolver 探测与 manifest restore 保留显式简化请求(`ResolveOnly`、仅 ref)。
- 包位置与制品：`repo.SourceStore` 与正交模型 `RecipeDir ⊥ SourceSpec`（`InPlace` / `Git`）统一管理 `.vmake_deps/src/<canonical-key>/` 源码物化与 `.vmake_deps/out/<canonical-key>/<keyDir>/` 远程输出（详见 `ADR-0008`）；`build.PlacementFor`（`Scheduler.placementFor` 委托）统一产物、PE import library、暂存与安装路径，`TargetFacts` 同时携带解析后的 `VersionScriptPath`，`inspect`/`check-symbols`/`test` 复用同一构造器；ELF/`nm` 符号审计收归 `pkg/symcheck`（`Audit` + `ReadExportsFunc`），`vmake.json` `script.exports` 校验收归 `pkg/buildscript.Manifest.ValidateScriptExports`。
- 依赖字符串：构建图、`pkg/pipeline` 边投影和命令层共用 `build.ParseDependencyRef`（`parseDependencyRef` 的导出形式）解析目标依赖。`build.BuildTargetGraph`(单一入口:`Strict: true` 严格构建图、`Strict: false` 无错审计图,供 `pipeline.BuildUnifiedGraph` 与 `(*ProjectInspection).CheckDeps` 共用,见 ADR-0009)共享 `pkg/build/graph.go` 的 `graphBuilder` 和 `depResolver`,统一目标存在性校验、`Unmaterialized` 容忍、`internal/` 可见性与环诊断(DD-22、DD-36)。
- 阶段写模型与不可变工作区：`LoadedWorkspace`（`pkg/pipeline/loaded_workspace.go`）持有不可变 `Resolver`/`DepGraph` 与全工程单次 `OnConfig` 结果（不修改共享 `*api.KConfigEntry` 或 `DepGraph.Packages[*].Deps`）；各 unit 独立保存过滤后的 `activeDeps`/`activeOrder`/`kconfigPresets`/`applyGlobalFlags`，不再有 `Configuration` 回滚镜像、`CloneForUnit` 或 `snapshotEagerDeps`/`restoreEagerDeps`。
- 检查命令会话与统一 1..N 声明：`cmd/vmake/inspect_session.go:openInspection` 作为无状态请求运行器统一根解析（`app.resolveProjectRoot`）、输出流静音、只读 `storage.Inspect` 锁生命周期（不污染 `app.session`）、`openProject` 与 1..N `pipeline.InspectProject`（缓存每个构建单元的最终声明；`declareTargetsWithSpec` 通过 `applyBuildContextConfig(..., false)` 校验 `GenerateConfigDefines`/`GenerateConfigHeader` 跨包导入可见性与 C 宏合法性且不重复注入 `-D`；宿主工具包先按无编译器布局声明，仅当发现非 Void 目标且编译器绑定改变目录时重声明该包一次）。inspect/check-symbols/deps graph|check 均不区分单/多 unit 分支，只保留输出 schema、诊断文案与错误映射。


### Clean Pipeline

```
vmake clean
│
├── Phase 1-2: 同 build（AddRequires → OnConfig）
│
├── Phase 3: OnClean
│   └── 对声明了 OnClean 的包执行回调（自定义清理逻辑，如 make clean）
│
└── Directory Cleanup
    └── 删除当前配置的构建产物和 build/compile_commands.json
```

本地包的构建目录为 `build/<keyDir>/`，远程包的输出目录为 `.vmake_deps/out/<canonical-key>/<keyDir>/`。`--unit` 仅清理指定单元，不扩展上游依赖，不能与 `--all` 同用。

依赖解析失败时，`cliApp.openCleanProject` 返回 `ok=false`，`clean --all` 降级为扫描目录并清理全部构建产物，不执行 `OnClean`。锁文件版本不兼容时 `clean --all` 和 `distclean` 也能跳过回调。普通 `clean` 不降级。

`clean`、`distclean` 和 `pkg clean` 同时删除 `build/vmake-build.json` 与 `build/vmake-test.json` 报告（见 `docs/BUILD_RESULT.md`）。

`distclean` 按同一套规则清理全部配置的构建产物后，再删除 `install/` 与 `build/compile_commands.json`，
但保留 `.vmake_deps/` 中已下载的工作树(`src/`、`state.json`),下次构建直接复用;传 `--purge-sources` 才连同工作树一起删除。

### Build Flags

| Flag | Short | Description |
|------|-------|-------------|
| `--config` | `-c` | 选择配置文件 |
| `--set` | `-s` | 临时覆盖 `[@unit:][pkg:]option=value` |
| `--unit` | | 选择构建单元，保留上游依赖 |
| `--package` / `--target` | | 选择活动目标并保留依赖（适用于 `build`、`rebuild` 与 `test`；安装复用同一过滤闭包） |
| `--toolchain` | | 覆盖工具链 |
| `--install` | `-i` | 构建后安装 |
| `--prefix` | `-p` | 安装前缀（默认: `./install/`） |
| `--install-type` | | 安装类型: `runtime`（默认）或 `sdk` |
| `--manifest` | | 从 manifest 文件锁定版本 |
| `--tests` | | 包含测试目标 |
| `--jobs` | `-j` | 当前 target 内编译与 Make/CMake helper 的并行上限；target 之间串行（0 = NumCPU，1 = 串行，负数报错，ADR-0015） |
| `--keep-going` | `-k` | 某个 target 失败后继续构建其余独立 target |
| `--explain` | | 输出每个编译/链接动作被重建的原因 |
| `--locked` | | 强制所有版本化或 SetGit 包命中 `vmake.lock` 且满足约束/pin，且禁止改写 `vmake.lock` |
| `--offline` | | 禁止任何网络访问，仅从本地工作树或共享 git 对象缓存物化 |

### Install Type 过滤

`--install-type` 控制安装内容：

| 文件类型 | runtime | sdk |
|---------|---------|-----|
| binary → `bin/` | ✓ | ✓ |
| shared (.so/.dylib/.dll) → `lib/` | ✓ | ✓ |
| static (.a) → `lib/` | ✗ | ✓ |
| public includes → `include/` | ✗ | ✓ |
| object (.o) → 不安装 | ✗ | ✗ |
| AddInstalls 自定义文件 | ✓ | ✓ |

### Install Manifest

`--install` 在安装前缀生成 `<prefix>/manifest.json`，记录构建元数据和每个包的信息。多 unit 构建额外输出顶层 `units[]`，每个包条目的 `units[]` 列出安装过该包文件的 unit（排序；条目仍按包去重）：

```json
{
  "vmake": "0.x.x",
  "toolchain": "gcc",
  "optimization": "0",
  "debugInfo": true,
  "assertions": true,
  "generated": "2026-03-29T01:55:53Z",
  "packages": [
    {
      "name": "//",
      "version": "v1.0.0-2-g3a4b5c6",
      "source": "local",
      "ref": "3a4b5c6789abcdef...",
      "path": "."
    },
    {
      "name": "test_build/mathlib",
      "version": "2.1.0",
      "source": "native",
      "url": "https://gitee.com/.../test_build_mathlib.git",
      "ref": "v2.1.0"
    }
  ]
}
```

- 本地包: 仅记录有 `result.PkgDirs` 的包，`source: "local"`，`path` 为配方目录相对项目根的路径。本地 `SetGit` 使用物化工作树自身的提交，不借用配方仓库的 HEAD。
- 普通本地包与项目内的 `vmake.json` 路径模块使用项目根或项目内最近的嵌套工作树。位于项目根之外的显式路径模块目录只有在目录本身就是 Git 工作树根且 `HEAD^{commit}` 有效时才记录真实提交：解析器以该目录为 Git 工作目录并把发现上限设在父目录，要求顶层等于该目录，从不向父目录查找仓库。符号链接先解析到规范路径（指向独立根时记录其提交，指向外层仓库普通子目录时仍为 `local-path`）；带有效反向引用的 linked worktree 可记录提交，外置 Git 元数据或反向引用无法确认所属工作树时显式拒绝。非 Git、子目录、unborn HEAD（或 Git 退出码 1 的无可用提交）时，普通本地包的 `version` 和 `ref` 都是 `unknown`，路径模块的 `ref` 是 `local-path`；`.git` 存在但 `rev-parse` 因仓库损坏、对象损坏、权限不可读或其它非 1 退出码失败时必须传播错误（带目标路径、退出码与有界 stderr 摘要），不再降级为无提交。调用方无需自行验证 HEAD，解析结果已给出用于定位模块的 `root`/`path`/容器字段。外层仓库的 HEAD、标签和修改状态不参与记录。
- Native 容器: 记录一次 `source: "native"`，`url` 来自 `ContainerNode.URL`，`ref` 优先取版本映射，否则取 commit。成员的独立 `SetGit` 源码另记为 `source: "git"`。
- 活跃包导入的外部脚本辅助容器也写入清单。
- Registry 包: `source: "registry"`，`url` 来自首个 Git URL，`ref` 来自对应版本的 ref 映射
- 安装前在一个原子事务内清理并重建 `--prefix` 或默认 `<project>/install` 前缀

CLI: `vmake manifest show <path>` / `vmake manifest checkout <path> [name]`

`build --manifest` 和 `manifest checkout` 从同一个规范化项目根解析本地包路径，包括从子目录调用或通过 `-C` 选择项目时。`internal/gitboundary` 清除继承的 Git 定位变量，把搜索上限设在项目根的父目录，并核对工作树顶层。受管源码和 `pkg link` 指定的路径必须本身就是工作树根，普通子目录不合格。Git 工作树和子模块的外置元数据须能反向确认所属工作树。

恢复跳过空或 `unknown` 的本地 ref、链接条目和路径模块（路径模块始终使用现有目录，不按 ref 检出）；`SetGit` 由源码存储处理。普通本地包的具体 ref 必须在项目内对应工作树中解析为提交，才会强制检出该工作树，可能丢弃其中未提交的修改。若旧清单误记外层提交，恢复会在构建和安装前报错。可用 `vmake build -i` 重新生成清单；如需恢复真实版本，请选择拥有该提交的项目根。安装清单与锁文件为恢复功能仍保留原始仓库 URL（可能包含凭据）；日志、错误、缓存元数据和展示输出才会脱敏，不要把这两个文件直接粘贴到不可信位置。

### Phase 1: 构建脚本加载与依赖解析

```
Resolver.ResolveProject → 解析入口和模块约束 → 按路径加载 build.go
    └── PreparePackage → yaegi 执行 Main → *api.Package
        └── recurseDeps → Graph（Containers、Packages、Order）
```

1. 解析根模块清单 `vmake.json`（入口依次取配置覆盖、清单 `roots`、本地 `dev_roots`、存在根 `build.go` 时的 `["//"]`）。`Resolver.loadContainerPackageSource` 按包来源（`local` / `native` / `registry`）和路径加载 `build.go`，不递归扫描未引用目录。
2. `buildscript.LoadBuildScriptWithTrustMeta` 在信任检查后加载脚本；查询命令经 `InspectBuildScript` 使用只读绑定。`gosrc.ListGoFiles` 按宿主平台和禁用 CGO 的条件筛选 Go 文件，`gosrc.CheckScriptFile` 拒绝 `syscall`/`flag`/`testing`、`os.File.Chdir` 与 `github.com/spock2300/vmake/pkg/toolchain` 导入，`gosrc.MergeGoSources` 合并源码，yaegi 通过受控 stdlib、ScriptFS（含 panic 版 `log` logger）与 `os/exec` 绑定解释执行。只读绑定（`internal/yaegibase.NewReadOnly`）拒绝写/删/建目录/符号链接/重命名、进程执行、网络客户端、`Chdir`、`os.Exit`/`syscall`、`os.Process` 信号/等待/释放/句柄方法（含 JSON 注入的 `exec.Cmd.Process`）、`log.Logger` 致命方法、有副作用的 `api` 函数与 `reflect`，并用显式安全结构包装 `exec.Cmd`、`os.Process`、`net/http` 数据/客户端与模板类型，禁止 `ParseMultipartForm`/`Write`/`WriteProxy`/`Execute`/`Parse*` 等宿主写盘或写入 writer 路径；HTTP 纯数据方法（Header 规范化/Clone、BasicAuth/SetBasicAuth、Cookie 解析/String/Valid、Response.Cookies/Location、内存 ParseForm/FormValue/PostFormValue、Method*/Status* 常量、Clone(ctx)/WithContext(ctx)）保持与标准库一致；纯模板 helper（含写入受限 writer 的 HTMLEscape/JSEscape）、安全字符串/错误类型与元数据方法保留，Execute/ExecuteTemplate/Parse*/AddParseTree 仍拒绝；纯 stdlib 常量（含 go/constant 包装）与安全包纯数据函数保留；其余暴露的 59 项 `api` 正名单类型与受控 stdlib 均为数据/声明或只读路径；同时保留相对 ScriptFS 读取和环境变量查询；它不是 OS 沙箱。`ReadOnlyScripts` 传入 `api` 相位状态，只读阶段拒绝宿主机命令、零值/未初始化上下文以及 `OnBuild` 返回后使用保存上下文的后台 goroutine；查询时远程信任检查只读且不创建锁文件。查询命令的 `LockPolicy.ReadOnlyScripts` 与只复用本地树的 `LockPolicy.ReadOnly` 源码策略相互独立；只读脚本回调通过 ScriptFS 目录作用域提供 `RecipeDir()` 而不切换进程工作目录。每次脚本回调由 `internal/scriptwatch` 记录；`--script-timeout` 到期或中断宽限期结束时，当前报告先原子收尾再受控退出。
3. `resolver.Resolver` 递归发现 `AddRequires`、`AddRequiresIf` 和 `AddRequiresBy` 各分支声明的纯包 ID(无内联版本约束;版本约束集中声明在各模块的 `vmake.json` `modules` / `sources`),生成双层 `Graph`(`Containers` 模块容器表 + `Packages` 构建包图与拓扑排序)
4. `Resolver.ResolveProject` 在 Phase 1 内完成全部容器与构建包解析:原生模块容器(`<repo>/<module>`)在 Phase 1 选定版本并通过 `EnsureSource`(ResolveOnly)物化浅工作树以按路径加载其 `build.go`;registry 包与 `SetGit` 独立上游源码的下载物化延迟到 Phase 3 `prepareAllPackages`（`SourceStore.Materialize`）

源码准备后、OnBuild 前自动应用补丁：补丁仅就地应用到 vmake 托管的工作树（统一位于 `.vmake_deps/src/<canonical-key>/src`：原生容器/registry 为 `<repo>/<owner>`、声明 `SetGit` 的原生包（含根包）为 `<repo>/<mod>__<memberDir>`、本地 `SetGit` 为 `local/<memberDir>`，根包和名为 `root` 的成员使用不同摘要，见 [工作树布局](VMAKE_HOME.md#项目本地目录vmake_deps)），普通本地源码（无 `SetGit`）、`vmake pkg link` 与 `0.0.0-path` 本地路径模块均视为用户自管并拒绝打补丁；同一 commit 已锁定时，补丁集变化先 `checkout --force --detach` + `clean -fdx` 恢复，不重新抓取对象，整套补丁完成后在 `state.json` 记录 `patchesApplied` 以跳过后续重复应用。补丁内容按声明顺序进入远程构建键与工作树身份；本地 `SetGit` 构建包的工作树身份也包含补丁集，但本地 `BuildDir` 不随补丁集变化轮换。

源码：`pkg/buildscript/manifest.go`, `pkg/buildscript/yaegi_loader.go`, `pkg/resolver/resolver.go`, `pkg/resolver/container_adapter.go`

### Phase 2: 配置收集

```
OnConfig 回调 ──▶ 收集 Option 定义 ──▶ 合并全局选项
```

1. 执行所有 `OnConfig` 回调，收集 `Option`、`KConfig`、`ChipProfile`、`SetHostPackage`/`SetCompilerIndependent` 及 `When` 规则定义
2. 合并全局选项定义（内置 `optimization`/`debug_info`/`assertions` 轴与 `toolchain`，加上用户定义）；同阶段收集所有已解析包（本地与远程）的 `ChipProfile`，并把 profile 中的芯片名称加入全局 `chip` choice
3. `api.BindValidateRequires` 校验所有条件，包括未选中或没有依赖的分支。各构建单元在过滤依赖并运行 `OnConfigureDeps`（`SetDefault` 对同阶段后续未显式覆盖的读取立即生效）后，求值 needed 包的 `OnConfig` 声明式全局 flags、`SetDefaultVisibilityHidden`、`RejectIf` 与 `RequireUnit` 规则
4. `BindEvalConfig` 保存选项与 Kconfig 声明的独立副本；只有顶层 `OnConfig` 能声明选项。`Eval` 保存独立的选项定义，`RuntimeContext.Values()` 在单元配置稳定后复用结果，`Globals()`、`Packages()` 等公开读取接口返回副本

源码：`cmd/vmake/project.go:openProject`, `pkg/pipeline/phases.go`, `pkg/api/bind.go`, `pkg/config/engine.go`

**ConfigContext 方法**（`pkg/api/context.go`）：
- `Option(name)` / `LookupOption(name)` / `GlobalOption(name)` — 声明或查找包级/全局选项定义（顶层 `OnConfig`）
- `Toolchains()` / `ToolchainOption()` — 获取可用工具链列表或创建全局工具链选择选项
- `When(cond, fn)` — 在声明式条件 `cond` 下嵌套 `AddGlobal*`、`SetDefaultVisibilityHidden`、`RejectIf` 与 `RequireUnit`
- `AddGlobalCFlags(flags...)` / `AddGlobalCxxFlags(flags...)` / `AddGlobalDefines(defines...)` / `AddGlobalLdFlags(flags...)` / `AddGlobalLinks(links...)` — 添加全局编译/链接标志与链接库（构建准备阶段仅汇总 needed 包）
- `SetDefaultVisibilityHidden()` — 启用本包 `-fvisibility=hidden`
- `RejectIf(cond, reason)` / `RequireUnit(units...)` — 声明包内选项约束与跨单元配置依赖
- `SetChipProfile(profile)` / `SetCompilerIndependent(v)` / `SetHostPackage(v)` — 声明芯片画像、无编译器包或宿主工具包
- `KConfig(name)` — 声明本包唯一的 KConfig 条目

### Phase 3: 构建执行

`RunBuild` 包含多个子步骤：

1. **prepareBuildUnit / resolveNeeded** — `ConfigEngine.Eval` 按拓扑顺序调用 `Resolver.FilterPackageDeps` 与 `OnConfigureDeps`，再由 `OrderWithDeps` 排序，从入口根 BFS 收集 `needed`。每个单元保留独立的活动边、顺序和派生值；更新活动集合后使配置缓存失效，不修改共享发现图。
2. **evalUnitPrelude / resolveActiveChip + resolveBuildConfigForNeeded** - 从 needed 中的芯片包(本地或远程)选择 `ChipProfile`,得到首选工具链和平台默认值;显式 `--toolchain`/`global.toolchain` 仍优先。随后解析构建轴(optimization/debug_info/assertions)和工具链。`OnConfig` 收集的 `SetCompilerIndependent(true)` 只改变包的工具需求,不改变其平台;构建、检查与清理都在首次确定布局前采用该声明,验证定义但不解析编译器可执行文件。普通回调仍使用现有编译器绑定
3. **prepareConfig / prepareSharedSources** — 先按单元收集包选项与 flags，再检查各单元的源码要求是否一致，按 needed 并集准备共享工作树。
4. **prepareAllPackages** — 物化外部模块容器与 `SetGit` 独立上游源码工作树（`--locked` 模式下先通过 `verifyLockBeforePrepare` 校验锁文件）
5. **applyPatchesToNeeded** — 在各容器/源码唯一的工作树上就地应用补丁（已应用则跳过；同一 commit 已锁定时，补丁集变化先 `checkout --force --detach` + `clean -fdx` 恢复）
6. **verifyLocked / writeLockfile** — 补丁验证通过后，校验（`--locked`）或写入 `.vmake/vmake.lock` v2（分别锁定 `containers` 与 `sources` 的版本与 commit）
7. **setPackageLayout / planKConfigs** — 按单元计算构建键和目录，合并 Kconfig 文件要求并恢复已有配置（详见 KConfig 章节）。
8. **declareAllActiveUnits / executeOnBuild** — 依次声明活动单元所需的包与目标，记录跨单元产物引用。
9. **build.BuildTargetGraph** — 统一 `graphBuilder` 构建依赖图，将包级通配（`pkg:*` / `UseRequires()`）展开为默认非测试目标闭包，并强校验双层 DAG（target 级无环 + 合并 `AddRequires`/`AddDeps`/`AddPrivateDeps`/`AddObjectInputs`/`UseRequires` 的包级无环，拦截跨包反向 target 环）、Go 风格 `internal/` 可见性、非测试→测试显式依赖及 `AddObjectInputs` 约束
10. **计划内目标选择 / build.BuildEnv / BuildJob** — `pipeline.selectUnitClosures` 一次计算 1..N 单元的 build+install 闭包对并携带到结果；`--package`/`--target` 跨单元全局校验每个条目、跳过无匹配单元并保留所需跨单元依赖，安装器消费同一 install 闭包。`BuildEnv` 持有共享的包布局、包对象、toolchain、选项、flags 与 session；`BuildJob` 是某个 graph 与活动闭包（`TargetClosure`）的瞬时快照
11. **BuildJob.Run()** → 构造一个 `Scheduler`，按工具链、平台、宿主标记和工具需求缓存 profile → `BuildAll()`:
    - `BuildAll` 通过 `TargetClosure.ForEach` 按拓扑顺序串行执行活动目标；默认首次失败停止，`-k` 继续独立目标并跳过失败目标的下游，错误按闭包顺序聚合（ADR-0015）
    - 每个原生 Target: resolveTarget → prepareTarget → compileAll（含基于 `.d` 依赖文件的跨包头文件边界校验：拦截未声明依赖头文件、传递包含与非 `PublicIncludes` 私有头文件，命中增量缓存时同样校验）→ finalizeTarget（执行链接/prebuilt、postLink、提交成功记录）→ publishTarget；TargetVoid 在 finalizeTarget 调用 BuildFunc
    - 并行编译源文件（`compileAll` 工作池，`--jobs` 控制编译作业数）
12. **生成 compile_commands.json**（通过 `CompileCommandsWriter`）

### 依赖图管理与 Go 风格工程约束

VMake 将 Go 工程的模块化与有向无环图(DAG)规则落地到 C/C++ 构建全链路(`pkg/build/graph.go`、`internal/toposort`、`internal/pkgvis`、`pkg/build/header_check.go`):

1. **双层严格 DAG（禁止环形依赖）**：`AddRequires`、`OnBuild`（`AddDeps` / `AddPrivateDeps` / `AddObjectInputs` / `UseRequires`）统一汇入包级与 Target 级依赖图。无论同包 Target 环还是跨包反向 Target 环（`pkgA:t1 -> pkgB:t2` 且 `pkgB:t3 -> pkgA:t4`）均直接报错，并剥离上游无关节点，精确输出最短闭环链路（`a -> b -> c -> a`）。
2. **`internal/` 目录包可见性**：路径段包含 `internal` 的构建包（本地 `//...` 或原生模块容器内 `<repo>/<module>/...`），仅允许同一模块容器内该 `internal` 父目录前缀树下的包引用，越权引用在 `AddRequires`、`AddDeps`/`AddPrivateDeps`/`AddObjectInputs` 均报错。
3. **包路径自包含与头文件边界（`AddPublicIncludes` + `AddPrivateDeps` + 直接依赖校验）**：禁止跨包 `../` 访问其他包源码/预编译产物/私有目录（同包 `AddFiles(UseTargetOutput(...))` 除外）；编译产生或增量复用的 `.d` 依赖文件（以及未编译冷树上的直接 `#include` 扫描）要求跨包头文件必须来自编译面可达依赖的 `AddPublicIncludes` 或 `InstallDir/include`（`AddPrivateDeps` 在二跳截断、`AddObjectInputs` 不授予头文件权限），且源文件直接 `#include` 的头文件所属包必须是本 Target 的直接编译依赖（不蹭传递依赖）。
4. **工作区根 `vmake.json` 原生包级 `visibility` 策略**（`pkg/buildscript/visibility.go`、`pkg/pipeline/visibility.go`）：仅在工作区根 `vmake.json` 生效（远程模块/容器内同名 `visibility` 字段解析但忽略），未知字段与非法配置以 `VMAKE_E_VISIBILITY_CONFIG` 严格 fail-closed。支持 `default`（必填 `"allow"`/`"deny"`）、非嵌套 `groups` 与 `rules[{name, from, allow?, deny?}]`；模式仅支持包级精确路径、子树 `<prefix>/...`、本地全集 `//...`（含根包 `//`）、工作区全集 `...` 与规则内 `group:<name>`。在 `FilterDeps` 后按各 unit 活跃图独立求值（不检查未激活条件分支与传递闭包；同包及跨 unit 同包默认豁免；目标级边含 `AddDeps`/`AddPrivateDeps`/`AddObjectInputs`/`UseRequires`/`UseTargetOutput`/跨 unit target output 与 `SetTest(true)` 均归一化为包对 `from -> to`）：命中规则集合 R 为空时本地源走 `default`、远程源默认豁免；R 非空时对全部命中规则取 AND（`deny` 优先于 `allow`，省略 `allow` 与空数组 `[]` 语义不同，不再回退 `default`）。`build`/`rebuild`/`test`/`check-symbols`/`deps check`（含 `--json` 结构化 `kind:"visibility"` issue）/`config check` 在任何编译或安装前以 `VMAKE_E_VISIBILITY` 非 0 失败；巡检命令 `inspect`（含 `--batch`）与 `deps graph` 保留完整模型数据，仅将违规作为按 `(unit, from, to, rule)` 排序的 `severity:"error"` 诊断附加并保持退出 0。
5. **可见性预检顺序与残余边界**（`pkg/pipeline/multi_unit.go:PrepareBuild`）：`build`/`rebuild`/`test` 在活跃 unit 配置求值（允许执行 `OnConfig`/`OnConfigureDeps`）之后、`prepareSharedSources` 之前检查包级 `FilterDeps` 后边；包级拒绝不物化或拉取源码、不应用 patches、不写 `.vmake/vmake.lock`、不创建 `build/`、不删除已有 `build/compile_commands.json`、不编译/安装，也不写报告。目标级归一化边检查紧随 `declareAllActiveUnits`（允许执行 `OnBuild` 与所需 layout 计算）之后、`writeLockfile`/`MkdirAll(build)`/删除 `compile_commands.json`/编译安装之前；目标级拒绝可能已完成本地/已可算 layout、远程或 SetGit 源码准备与 patches、Kconfig 恢复及 `OnBuild`，但仍不得写 lock、创建 `build/`、删除 `compile_commands.json`、编译/安装或写报告。报告持久化延后到 visibility 预检通过后（`buildreport.Begin` 只建立内存报告；配置解析后、`PrepareBuild` 回调前将配置身份 `Stage` 到内存报告而不落盘，`Bind`/`Finish` 才落盘，因此预检回调内 timeout/SIGINT 的终态报告仍保留完整 `configFile`/`configSha256`/`toolchain`/`global`/axes）。`--install` 的非法 prefix（路径/所有权）在 `PrepareBuild` 前只读校验，先于源码物化/`OnBuild` 失败；完整 `PrepareInstallPrefix`（加锁/恢复中断安装）在 visibility 通过后执行，非 visibility 预检失败仍执行以保留中断安装恢复，visibility 拒绝跳过该准备与恢复（待下次非 visibility 失败或完整安装恢复）为已记录残余。命令级初始化仍会在预检前创建 `.vmake/_locks/project.lock`、`$VMAKE_CACHE/_locks/lifecycle.lock` 并在缺失时初始化 `.gitignore`；`rebuild` 仍在预检前执行 `executeCleanLocal`（可能运行 `OnClean` 并清理活动 `BuildDir`），因此“阻断 rebuild 仍可能先 clean 旧产物”是已记录残余风险（lock 写入、`build/` 创建/报告落盘与 `compile_commands.json` 删除仍延后到预检通过）。

CLI 子命令（不触发编译、不改写 `.gitignore`）：
- `vmake deps graph [--targets] [--format text|dot|mermaid] [--all] [--json] [--locked] [--offline] [--unit ...] [-s ...]` — 输出包级或 Target 级统一依赖图；Target 边在 JSON 携带 `kinds`（`public`/`private`/`object-input`），在 text/dot/mermaid 中标注非公开边；多 unit 配置按 active unit 投影，节点/边带 `@<unit>:` 前缀，JSON 额外输出 `units[]`
- `vmake deps check [--json] [--locked] [--offline] [-s ...]` — 静态审计双层 DAG、`internal/` 可见性、根 `vmake.json` `visibility` 策略、悬空依赖、非法 `AddObjectInputs`、非测试→测试依赖、跨包路径越界及头文件边界违规

**BuildContext 与 ActionContext 职责边界**（`pkg/api/context.go`、`pkg/api/action_context.go`）：
- `BuildContext`（`OnBuild` 纯声明，返回即冻结）：
  - `Target(name)`、`SetDefaultFlags(cflags, cxxflags, ldflags)`、`ImportExternalBuildPlan(path)`
  - `DepSourceDir(depRef)` / `LookupDepSourceDir(depRef)` — 获取或非致命查询直接依赖包（`AddRequires` 或 `AddSourceRequires`）的上游源码根（`SourceDir()`）
  - `TargetMeta(ref, key)` — 读取同包、直接依赖或跨单元目标上通过 `Target.SetMeta` 声明的结构化元数据
  - `GenerateConfigHeader(importPkgs...)` / `GenerateConfigDefines(importPkgs...)` — 生成 `generated/autoconf.h` 或注入 `-DCONFIG_*` 宏（可选合并 `importPkgs`）
  - `RecipeDir()`/`RecipePath(...)`、`SourceDir()`/`SourcePath(...)`、`BuildPath(elem...)`、`StagingDir()`/`StagingPath(elem...)`/`SetStagingDir(dir)`、`CMakeBuildDir()`/`SetCMakeBuildDir(dir)`/`SetCMakeBuildType(cfg)`
  - `WriteBuildFile(rel, content)`、`GenerateFile(rel, fn)`、`AddInstalls(src, dest)`、`SetInstallFilter(fn)`
  - 目标产物消费统一在 `*Target` 上通过 `t.UseTargetOutput(ref, name...)` / `t.UseOptionalTargetOutput(ref, name...)` 声明
- `ActionContext`（`TargetVoid` `SetBuildFunc(func(act *api.ActionContext) error)` 执行期）：
  - `BuildDir()`/`BuildPath(...)`、`StagingDir()`/`StagingPath(...)`、`RecipeDir()`/`RecipePath(...)`、`SourceDir()`/`SourcePath(...)`、`CMakeBuildDir()`
  - `CC()`/`CXX()`/`AR()`/`ObjCopy()`/`ObjDump()`/`NM()`/`Size()`/`ToolPrefix()`/`Env()`
  - `Run(name, args...)`、`Cmd(name, args...)`、`Make(args...)`、`EnsureConfig(srcDir)`、`CMakeConfigure`/`CMakeBuild`/`CMakeInstall`
- 所有巡检命令（`inspect`、`deps graph|check`、`check-symbols`）通过 `openInspection` 统一启用 `ReadOnlyScripts`，以受限只读解释器运行 `Main`/`OnConfig`/`OnConfigureDeps`/`OnBuild` 等阶段；宿主 API 执行/写入（含零值上下文与 `OnBuild` 后的延迟 goroutine）、读写/执行/联网/切目录/退出违规均以 `read-only inspection` 错误非 0 退出（`inspect` 为 `VMAKE_E_INSPECT`），不再退化为目标声明警告；查询时 `--yes` 不写入远程信任存储。`vmake inspect --no-targets` 不执行 `OnBuild`，仅解析配置与包集合（见 ADR-0009、ADR-0017）。

**BuildEnv / BuildJob**（`pkg/build/job.go`）：
```
BuildEnv
├── Packages        map[string]PackageSpec (Pkg/Layout/Info/BuildCtx/SrcCodeDir/WorkspaceDir/Toolchain/Platform/Host/CompilerIndependent/DefaultVisibilityHidden/LinkerScript)
├── GlobalFlags     [4][]string
├── HostGlobalFlags [4][]string
├── Session         *Session
├── RootDir         string
├── Jobs            int
└── KeepGoing       bool

BuildJob
├── Env              *BuildEnv
├── Graph            *BuildGraph
├── Closure          *TargetClosure
├── BlockedTargets   map[string]bool
├── Toolchain        *toolchain.Toolchain
├── DefaultToolLimit ToolDemand
├── Platform         api.Platform
├── Axes             api.BuildAxes
├── IncludeTests     bool
└── Explain          bool
```

`BuildJob.Run()` 构造单个 `Scheduler`，按 `(toolchain, platform, host, tool demand)` 缓存 `toolProfile`，在所有包之间共享一份 `pkgGenerated`、`fileHashCache`、`pathCanonCache`、`headerAuditor` 与 `CompileCommandsWriter`（构建结束一次性写入 `compile_commands.json`）。`CheckExistingBuildBoundaries` 直接消费 `map[string]PackageSpec`。持有 `Session` 的 target 首次成功结束时，`Scheduler.Build` 向共享 `Session` 写入一个 `targetOutcome`（`TargetResult` + `ArtifactPlacement`）；`BuildResult.Targets`/`TargetPlacements` 按完整 target 名读取该记录，只包含成功 target，因此多 profile 与多 unit 构建不需要再单独合并 placement。

源码:`pkg/build/scheduler.go`(及 `scheduler_*.go`), `pkg/build/graph.go`, `pkg/build/job.go`, `pkg/build/key.go`, `pkg/pipeline/layout.go`, `pkg/build/signature.go`, `pkg/build/session.go`

## 第三方包流程

```
AddRequires          Resolver            SourceManager       Scheduler
声明依赖           解析依赖树           物化工作树          构建安装
    │                 │                    │                  │
    ▼                 ▼                    ▼                  ▼
AddRequires      Graph                git ls-remote        TargetVoid.BuildFunc()
"official/zlib"  ├─ Order []          + depth=1 fetch      → CMakeConfigure
                   └─ Packages map    object cache         → CMakeBuild
                    └─ *PackageNode   .vmake_deps worktree → CMakeInstall
                                      .vmake_deps/src/<canonical-key>/src
```

1. 在 `Main` 中调用 `AddRequires("official/zlib")`（纯包 ID；版本约束声明在模块清单 `vmake.json` 的 `sources` / `modules` 中）
2. `Resolver.resolveExternalContainer` 解析 registry 仓库或原生模块容器，`loadContainerPackageSource` 按路径加载构建包。原生模块需要枚举版本时用 `git ls-remote` 列出 tag，不下载对象。
3. `SourceManager.EnsureSource` 优先从共享内容寻址缓存 `<cacheDir>/git/<urlhash>.git` 取出所选 commit 的对象(锚定 `refs/vmake/<commit>`);已锁定 commit 命中缓存且 checkout 成功时不访问上游。缓存 identity 使用去凭据归一化 URL（`repo.normalizeCacheURL` 去掉 userinfo、主机小写、忽略尾斜杠/`.git`）；不同 token 共享同一命名空间，`vmake-cache.json`/`cache list`/错误/日志/状态行一律经 `repo.RedactURL` 脱敏，实际 git 参数仍使用原始 URL。`repo.RedactURL` 保留本地路径与无凭据 URL 原样。ref 解析(`ls-remote`)、HEAD 物化、缓存未命中,以及服务端拒绝按 SHA 抓取时的回退仍会访问上游。对象就绪后从缓存 `git fetch --depth 1 file://...` 物化出工作树(统一位于 `.vmake_deps/src/<canonical-key>/src`,同级 `state.json` 记录身份);commit 变化时整树重建,同一 commit 的补丁变化就地恢复,远程包产物写在 `.vmake_deps/out/<canonical-key>/<keyDir>/{build,install}`
4. 构建、测试、查询、清理、更新等解析工程的命令持有独占工程锁（`.vmake/_locks/project.lock`），同工程构建串行；每棵树用独立的 `tree_<hash>.lock` 串行物化，每个缓存 bare 仓库用 `cache_<urlhash 前16位>.lock` 串行写入与 checkout
5. `Scheduler` 按依赖 DAG 拓扑顺序串行执行所选目标，包括 `TargetVoid`；目标内部并行编译（ADR-0015）

对于 `TargetVoid` 类型的目标（第三方包），Scheduler 调用 `SetBuildFunc` 注册的 `ActionFunc` 并传入 `*api.ActionContext`，执行 CMake/Autotools/Make 等构建命令。

源码：`pkg/resolver/resolver.go`, `pkg/repo/source_store.go`, `pkg/repo/source.go`, `pkg/repo/objectcache.go`, `pkg/build/scheduler.go`

## 原生模块仓库（Native）流程

Native 仓库是 VMake 原生的模块容器生态系统，用于跨项目共享构建包集合。每个模块容器（`<repo>/<module>`）是一个独立的 Git 仓库，根目录下可包含可选的 `vmake.json` 与任意路径下的 `build.go`（根 `build.go` 可选，不再要求所有容器必有根构建包）。

```
AddRequires            Resolver                         Phase 1               Scheduler
声明纯包 ID          解析原生模块容器                  按路径加载 build.go   构建
    │                      │                                  │                  │
    ▼                      ▼                                  ▼                  ▼
AddRequires          1. 解析模块容器 ID (<repo>/<module>)   LoadBuildScript      同本地包
"myorg/sdk/hal"      2. 合并 vmake.json modules 约束         解释执行
                       3. 解析 URL 模板 → ls-remote          发现依赖
                       4. git tag → filter semver
                       5. 选择版本 → depth=1 物化容器树
                       6. 注册 ContainerNode + PackageNode
```

### 两种仓库类型对比

| | Registry 仓库 | Native 仓库 |
|--|--|--|
| **用途** | 包装第三方 C/C++ 库（zlib、curl） | VMake 原生模块容器，跨项目共享构建包 |
| **build.go** | 包装器（调用 CMake 等） | 真正的构建描述（与本地项目相同，按路径懒加载） |
| **源码位置** | build.go 在 registry 仓库中，上游源码由 `SetGit` 声明 | build.go 在模块容器的 git 仓库内（可含 `SetGit` 独立上游源码） |
| **版本来源** | `AddVersion()` 手动映射 | git tag（自动过滤有效 semver） |
| **版本约束位置** | `vmake.json` `sources` | `vmake.json` `modules` |
| **版本选择时机** | Phase 3（源码下载时按 `sources` 约束选择；Phase 1 校验约束） | Phase 1（按路径加载 `build.go` 前 — 需先物化容器浅工作树） |
| **添加命令** | `vmake repo add name url` | `vmake repo add --native name "https://..../{name}.git"` |
| **更新** | `vmake repo update name` + `vmake deps update` | `vmake deps update repo/module` |
| **搜索** | 列出仓库中所有包 | 仅显示已缓存的包 |

### 原生模块容器解析流程（`Resolver.resolveNativeContainerWithURL`）

1. 按规范 ID 拆分容器 ID（`<repo>/<module>`）与包相对路径（`relPath`），先判断仓库属于 registry 还是 native
2. 解析 URL 模板（`{name}` → `<module>`，`repo.ResolveNativeURL`）
3. 锁定 commit 命中工作树或对象缓存时，`EnsureSource`（`ResolveOnly`）直接复用或恢复；有锁定版本时用 `DescribeTagContext` 重建版本映射。指定 commit 可跳过版本枚举。否则，在线模式通过 `repo.ListRemoteTagsContext` 用 `git ls-remote` 列出上游 tag（不下载对象）。
4. `repo.FilterValidVersions` 过滤有效 semver
5. `selectNativeContainerVersion`（`vmake deps pin` / 根 `vmake.json` 精确覆盖 `=ver` 或 40 位 SHA → `vmake.lock` → `repo.SelectNativeVersionMulti` 求全部约束交集并选最高匹配版本；交集为空且无覆盖则报冲突）
6. 解析器通过 `SourceManager.EnsureSource`（`ResolveOnly`）把选中 ref/commit 的浅工作树物化到 `.vmake_deps/src/<canonical-key>/src`:对象优先来自共享内容寻址缓存,缓存未命中或 ref 解析仍访问上游;Phase 3 在同一棵树上恢复并应用补丁
7. 加载容器根 `vmake.json`（可选）收集传递 `modules`/`sources`/`repos`/`exports`，并在 `<tree>/src/<relPath>` 按路径加载目标构建包的 `build.go`
8. 若容器声明了 `exports` 白名单（1 对 1 映射到容器内路径），对外仅允许引用/配置已导出的包，容器内 `"//<rel>"` 经 `Graph.CanonicalPackageRef` 归一化到同一 `PackageNode.ID` 防止双重加载；未声明 `exports` 时保持全量可导入的向后兼容行为
9. 注册 `ContainerNode` 到 `graph.Containers` 并注册 `PackageNode` 到 `graph.Packages`；支持在 `modules` 中声明本地路径容器 `{"path": "./..."}` 以及在 `vmake.json` 中自描述 `"repos"`（全局 `~/.vmake/repos` 优先覆盖）
10. 仍在 Phase 1：`PreparePackage` 用 yaegi 加载 `build.go`，随后 `recurseDeps` 继续按路径懒加载依赖

容器导出表、`dev_roots`、内部选项（`SetInternal`）、自描述 `repos`/本地路径容器与多 SKU 渐进式锁保留（`vmake deps prune`）的设计决议见 `docs/adr/0002-container-encapsulation.md`。

### 本地源码 link (`vmake pkg link`)

`.vmake/local.json` 保存机器本地的 `{"config":"configs/sku-a.json","links":{"repo/module":"/abs/path"}}`。link 在解析阶段生效，不写入 `vmake.lock` 或共享配置。link 命令保存记录后删除目标已有的物化工作树与 `state.json`，保留 `.vmake_deps/out/` 与同级其他源码树；unlink 后下一次构建重新物化：

1. `Require` 先校验 link：路径必须是 git 工作树、不能在 `.vmake_deps`/项目根/仓库目录内；支持 link 原生模块容器（`<repo>/<module>`）、registry 包（`<repo>/<pkg>`）或任何带 `SetGit` 独立上游源码的构建包（`<repo>/<module>/<subpkg>`、`//<pkg>`）。
2. 原生容器 link：`Resolver` 直接使用 link 树按路径加载容器内构建包，不调用 `EnsureSource`；`Source.Link.Native=true`，容器内所有普通构建包共享该 link 树与 commit。
3. registry / `SetGit` 源码 link：wrapper 或构建包的 `build.go` 仍从原目录读取，`Source.Link.Path` 指向本地上游源码树，`Source.Link.LocalSource=true`，版本元数据不参与选择或校验。
4. 被 link 的目标忽略 lock/config 版本、tag 和 `vmake.json` 约束；版本标识为 `0.0.0-local`，commit 为 link 树的 HEAD。被 link 原生容器内未 link 的 `SetGit` 独立上游源码仍按正常流程解析与物化。
5. 被 link 的目标使用 `InPlace`，`ctx.SourceDir()` 指向 link 树。远程包输出仍写在 `.vmake_deps/out/<canonical-key>/<keyDir>/`，本地包仍使用配方目录的 `build/<keyDir>/`。
6. 被 link 的目标声明 patch 时拒绝（被 link 容器内未 link 的独立上游源码补丁除外）。`writeLockfile` 保留旧条目但不更新；`clean --all`/`distclean` 通过 link 记录清理 `.vmake_deps` 输出，保留 link 记录。
7. `.vmake_deps` 到 tree root 的每一级都拒绝 symlink，避免 `checkout`/`clean` 跟随到用户工作树。

### ContainerNode 与 PackageNode（主要字段）

```go
type ContainerNode struct {
    ID          string                // "//" | "<repo>/<module>" | "<repo>"
    Repo        string
    Kind        SourceKind            // SourceKindLocal | SourceKindNative | SourceKindRegistry
    Dir         string
    URL         string
    Version     string
    Commit      string
    Versions    map[string]string     // version_string → git_tag
    Link        *buildscript.SourceLink
    Manifest    *buildscript.Manifest // 容器根 vmake.json（可选）
    Constraints []string
}

type PackageNode struct {
    ID          string                // 规范包 ID："//" | "//<path>" | "<repo>/<module>[/<path>]" | "<repo>/<pkg>"
    Container   string                // 所属容器 ID
    RelPath     string                // 容器内相对路径（根包为空）
    Kind        SourceKind
    Source      *buildscript.Source
    Pkg         *api.Package
    Deps        []string              // 规范化后的依赖包 ID
    Constraints []string
}
```

源码：`pkg/resolver/resolver.go`, `pkg/resolver/container_adapter.go`, `pkg/repo/native.go`, `pkg/repo/manager.go`

## CLI 命令树

```
vmake (cliApp.root)
├── build          # 构建项目
├── clean          # 执行 OnClean 钩子后清理构建产物
├── rebuild        # 完全重新构建
├── distclean      # 深度清理（删除构建产物、install/；保留 .vmake_deps/ 工作树，--purge-sources 才删除）
├── doctor         # 检测平台前置条件与 build.go 文本级问题
├── inspect        # 输出 JSON 项目模型（--no-targets 跳过目标声明）
├── config         # TUI 配置界面（--set/--unset 编辑配置；list/use/copy/describe/check 管理 configs/）
│   └── explain    # 只读解释包可达性，按需试改和校验
├── update [ver]   # 自我更新（go install）
├── version        # 版本信息
├── toolchain      # 工具链管理
│   ├── list       # 列出工具链
│   └── show       # 显示详情
├── repo           # 包仓库管理
│   ├── add --native  # 添加 native 仓库（URL 模板，含 {name} 占位符）
│   ├── add            # 添加 registry 仓库
│   ├── remove     # 删除仓库
│   ├── list       # 列出仓库（显示 registry/native 类型）
│   ├── update     # 更新仓库（native 仓库提示使用 deps update）
│   ├── trust      # 信任仓库及其后续更新
│   └── untrust    # 撤销仓库信任
├── pkg            # 包查询、清理与本地源码替换
│   ├── list       # 列出项目内的包源码
│   ├── search     # 搜索仓库包（默认匹配名称；--details 读取 build.go 并匹配描述/许可证）
│   ├── show       # 显示包元数据、版本、依赖和 AddRequires 片段
│   ├── clean      # 清理包构建产物（`-a` 一并删除工作树）
│   ├── link       # 将包源码指向本地 git 工作树
│   └── unlink     # 取消本地源码 link
├── deps           # 依赖版本、锁文件（.vmake/vmake.lock）、项目级 pin 与源码同步管理
│   ├── status     # 检查全工程依赖锁、pin、约束及本地工作树对齐状态（支持 --json）
│   ├── sync       # 补齐缺失 lock 条目并使本地工作树对齐 vmake.lock（支持 --prune）
│   ├── update     # 在约束内升级全部或指定依赖（支持 pkg@ver|commit、--dry-run、--refresh-repos、--prune）并重写 vmake.lock
│   ├── prune      # 移除当前配置不再需要的 vmake.lock 历史条目（支持 --dry-run、--json）
│   ├── pin        # 在 .vmake/project.json 中锁定包版本或 40 位 commit SHA
│   ├── unpin      # 取消项目级版本 pin
│   ├── fetch      # 按 vmake.lock 物化依赖源码并填充共享 git 对象缓存（支持 --all、--offline）
│   ├── graph      # 输出包或目标依赖图
│   └── check      # 审计依赖图和头文件边界
├── ext            # 扩展仓库管理
│   ├── add        # 添加扩展仓库
│   ├── provision  # 安装扩展为当前宿主声明的工具链
│   ├── remove     # 删除扩展仓库
│   ├── list       # 列出扩展和插件
│   ├── trust      # 信任扩展仓库及其后续更新
│   ├── untrust    # 撤销扩展仓库信任
│   └── update     # 更新扩展仓库
├── git
│   └── tag        # Git 标签操作（支持版本号自动递增）
├── cache          # 共享 git 对象缓存
│   ├── list       # 列出缓存的 upstream 仓库
│   └── remove     # 删除单个缓存命名空间
├── manifest       # 安装清单管理
│   ├── show       # 显示清单内容
│   └── checkout   # 按记录版本 checkout
├── skill          # AI skill 管理
│   ├── install    # 安装 AI skill
│   ├── uninstall  # 卸载 AI skill
│   └── path       # 显示安装路径
├── init-editor    # 生成 build.go 编辑器支持文件（gopls 用的 go.mod）
├── completion [shell] # 生成 shell 补全脚本（bash/zsh/fish/powershell 作为参数）
│   └── install    # 自动安装补全到你的 shell 配置
├── test           # 构建并运行测试目标
├── check-symbols  # 扫描本地包已构建的 ELF 产物，检测符号泄漏和版本脚本违规
└── <plugin>       # 扩展插件提供的命令
    └── ...        # 插件自定义子命令
```

全局选项包括 `-C` (project)、`-v` (verbose)、`-V` (very verbose)、`-q` (quiet)、`-y` (assume yes for interactive prompts)。根命令与支持配置选择的子命令还接受 `-c` (config)。

源码：`cmd/vmake/`（`distclean.go`, `completion.go`）

## 统一依赖系统

[条件依赖决策](adr/0010-conditional-package-reachability.md)与[配置引导及 JSON](CONFIG_EXPLAIN.md)：`(*LoadedWorkspace).InteractiveSession` 与 `*config.ConfigSession` 基于不可变 `*config.Catalog` 提供可见声明的惰性索引和隔离严格检查。`ScopeSession.Explain` 读取当前预览，`Analyze` 只在显式请求时逆向推导并试改。CLI 和 TUI 不自行解释脚本，`ApplySuggestion` 只发布到草稿，保存仍由配置会话提交。

包依赖用于解析，目标依赖用于构建。`AddDeps` 支持以下引用：

| 类型 | 示例 | 识别规则 |
|------|------|---------|
| 同包 target | `AddDeps("utils")` 或 `AddDeps(":utils")` | 目标名或省略包名的限定引用 |
| 跨包 target | `AddDeps("//lib:utils")` 或 `AddDeps("myorg/sdk/hal:hal")` | 含 `:`，指定具体 target |
| 通配依赖 | `AddDeps("//lib:*")` 或 `AddDeps("official/zlib:*")` | 默认非测试目标及其传递包依赖 |
| 整个构建包 | `AddDeps("//lib")` 或 `AddDeps("official/zlib")` | 与 `pkg:*` 相同 |

VMake 使用规范包路径引用(`//`、`//<path>`、`<repo>/<module>[/<path>]`、`<repo>/<pkg>`),不再支持无前缀短名模糊匹配;所有包/容器 ID 路径段（以及 `.vmake_deps` 源键、工作树 key 与 `SourceStore.scopedDir`）通过统一的跨平台 segment 校验（`internal/pathseg`）：拒绝空段、`.`、`..`、`/`/`\` 段内分隔、控制字符、Windows 非法字符 `<>:"|?*`、尾随点/空格及 Windows 保留设备名（CON/PRN/AUX/NUL/COM1-9/LPT1-9，大小写不敏感含扩展名）；`CanonicalSourceKey`/`treePath`/`TreeDir` 对非法 key 返回空/错误，不再直接拼接未校验段或为 `//` 绕过本地路径校验;在外部原生模块容器 `<repo>/<module>` 内,以 `//` 开头的引用自动锚定到当前容器根(`//sub` → `<repo>/<module>/sub`)。`DepSourceDir`、`LookupDepSourceDir`、`UseTargetOutput`、`GenerateConfigDefines(importPkgs...)`/`GenerateConfigHeader(importPkgs...)` 使用同一规范解析规则。`AddDeps` 会静默跳过空字符串;其余声明时即 fatal(`ParseDepRef`)的引用包括:含空白、多个 `:`、`:` 后缺目标名、`:*` 或非法包路径。跨单元引用 `@<unit>:<pkg>:<target>` 通过 `UseTargetOutput` 声明，不能传给 `AddDeps`。目标/包不存在或循环依赖在构建图时报错。

### 解析流程

`BuildGraph` 构建时，包引用（`repo/pkg`、`pkg:*`、`repo/pkg:*`）被自动展开：

1. `newDepResolver` 索引默认非测试目标（`IsDefault() && !IsTest()`）。`UseRequires()` 也只展开这类目标。
2. 按当前单元的 `PkgBuildMeta.Deps` 递归展开包引用。直接依赖遇到有默认非测试目标的包即停止；没有这类目标时继续穿透。
3. `BuildNode.Deps` 记录展开后的目标依赖，`DirectDeps` 区分直接依赖。`ActiveClosure` 再沿目标边计算活动闭包，显式引用能带入 `SetDefault(false)` 目标。

```
Target.AddDeps("official/zlib")        Target.AddDeps("official/curl:*")
         │                                       │
         ▼                                       ▼
    展开 zlib targets                     展开 curl targets
    + zlib 传递依赖                        + curl 传递依赖 (zlib, ssl)
         │                                       │
         ▼                                       ▼
    BuildGraph (统一拓扑排序)              同一个 BuildGraph
         │                                       │
         ▼                                       ▼
    统一 resolveTarget 循环               PublicIncludes / artifact path / install dir
```

### 两阶段生命周期

依赖声明仍在两个不同阶段完成：

| 阶段 | API | 职责 |
|------|-----|------|
| Phase 1 (AddRequires) | `AddRequires` / `AddRequiresIf` / `AddRequiresBy` / `AddSourceRequires` / `AddSourceRequiresIf` | 声明包级别需求,触发依赖解析(native 包在 Phase 1 物化浅工作树;registry 包源码在 Phase 3 下载;`AddSourceRequires*` 仅物化源码树而不激活目标包配置与构建目标),构建 `resolver.Graph` |
| Phase 3 (OnBuild) | `AddDeps` / `AddPrivateDeps` / `AddObjectInputs` / `UseRequires` | 将包引用关联到具体 target,`BuildGraph` 展开为 target 级依赖 |

`resolver.Graph` 仍负责包级别的源码获取和版本管理，`BuildGraph` 负责统一的构建排序和依赖注入。

## 核心数据结构（主要字段）

### resolver.Graph (`pkg/resolver/resolver.go`)

```
Graph
├── Containers map[string]*ContainerNode       // 模块容器表（"//" / "<repo>/<module>" / "<repo>"）
├── Order      []string                        // 拓扑排序后的规范包 ID 列表
└── Packages   map[string]*PackageNode

ContainerNode
├── ID          string
├── Repo        string
├── Kind        SourceKind                     // local / native / registry
├── Dir         string
├── URL         string
├── Version     string
├── Commit      string
├── Versions    map[string]string
├── Link        *buildscript.SourceLink
├── Manifest    *buildscript.Manifest
└── Constraints []string

PackageNode
├── ID          string                         // 规范构建包 ID
├── Container   string                         // 所属容器 ID
├── RelPath     string                         // 容器内相对路径
├── Kind        SourceKind
├── Source      *buildscript.Source
├── Pkg         *api.Package
├── Deps        []string
└── Constraints []string
```

### buildscript.Source (`pkg/buildscript/source.go`)

```
Source
├── Path   string      // build.go 文件路径
├── Name   string      // 包名（如 "official/zlib"）
├── Dir    string      // 配方目录（build.go 所在目录）
├── Remote bool        // 是否为远程来源（native / registry）
├── Repo   string      // 脚本来源的远程仓库名（如 "official"），本地脚本为空
└── Link   *SourceLink // 本地源码 link：Path/Commit/Native/LocalSource
```

### BuildGraph (`pkg/build/graph.go`)

```
BuildGraph
├── Nodes   map[string]*BuildNode              // "pkg:target" → Node
├── Order   []string                           // 拓扑排序结果
└── PkgMeta map[string]PkgBuildMeta            // 包级元数据（展开包引用用）

BuildNode
├── FullName string                          // "pkg:target"
├── PkgName  string
├── Target   *api.Target
└── Deps     []string                        // 统一依赖列表（含展开的第三方包 target）
```

`BuildGraph` 提供辅助方法：
- `GetNode(name) (*BuildNode, error)` — 按 `pkg:target` 全名查找节点
- `ActiveClosure(opts ClosureOptions) TargetClosure` — 计算活动目标闭包（默认目标 + `IncludeTests` 测试根 + `ExtraRoots` 跨单元根及其传递引用，并收集活动目标的 `CrossUnitDeps`）；构建、安装与 `check-symbols` 共用此单一真源

### PkgBuildMeta (`pkg/build/graph.go`)

`BuildGraph` 在展开包级依赖时使用 `PkgBuildMeta` 记录每个包的信息：

```
PkgBuildMeta
├── Remote         bool     // 是否为远程包
├── Deps           []string // 包级依赖列表
└── Unmaterialized bool     // 源码未物化标记（审计模式保留包级边并跳过目标缺失报错）
```

### ConfigFile (`pkg/config/store.go`)

CLI 通过 `config.LoadResolvedProjectWithOverride` 按 `-c / --config`(无状态覆盖)→ `.vmake/local.json` `config` → `.vmake/project.json` `default_config` → `configs/default.json` 解析配置;显式选择文件缺失或无效时报错而不回退。解析后的路径保存在 `RuntimeContext.ConfigPath`。TUI、`config --set`/`--unset` 和 `config describe` 可持久化修改；构建、查询等命令的 `--set` 只对本次调用生效。`config list|use|copy|describe` 文件管理子命令不进入 Require/Configure,`config check [--all]` 执行严格选项、可达性与声明式目标校验;所有配置继续共享 `.vmake/vmake.lock` 与 `.vmake/project.json` `pins`,配置文件名和 `description` 说明都不参与 BuildKey。

```
ConfigFile
├── Version     string
├── Description string   // 说明（可选，可含换行，最长 200 字符），仅用于展示
├── Extends     string   // 继承的配置
├── Root        string   // 可选单个本地入口包 ID（覆盖 vmake.json roots）
├── Roots       []string // 可选多个本地入口包 ID（覆盖 vmake.json roots）
├── Global      *GlobalConfig
├── Entries     map[string]*EntryConfig
└── Units       map[string]*UnitConfig

GlobalConfig
├── Toolchain string         // 默认工具链
└── Options   map[string]any // 全局选项回退值（含 optimization/debug_info/assertions）

EntryConfig
├── Options        map[string]any          // 配置选项
├── KConfig        string                  // KConfig 配置内容
└── SelectedPreset string                  // 选中的 KConfig preset 名称
```

### Package 附加方法

`Package` 提供的配方与补丁方法（用于构建脚本）：

- `AddPatches(paths...)` / `Patches()` — 添加或读取 git patch 文件（相对于 `RecipeDir()`），构建前自动应用
- `RecipeDir()` / `RecipePath(elem...)` — 配方目录（`build.go` 所在目录）与路径拼接
- `ScriptModuleDir(modulePath)` / `ScriptModulePackage(modulePath, relPkg)` — 已挂载脚本模块目录与规范包 ID

配置头文件与宏定义由 `BuildContext.GenerateConfigHeader(importPkgs...)` / `GenerateConfigDefines(importPkgs...)` 启用。

源码：`pkg/api/package.go`

## 关键文件位置

| 组件 | 文件路径 | 职责 |
|------|----------|------|
| API 定义 | `pkg/api/` | 公共 API，构建脚本可导入 |
| 插件系统 | `pkg/plugin/` | 扩展插件管理、解释、加载 |
| 构建脚本系统 | `pkg/buildscript/` | 扫描、解释、加载构建脚本 |
| 外部构建计划 | `pkg/externalplan/` | 计划 JSON 结构校验、字段级令牌解析/降级与动作规格 |
| 依赖解析 | `pkg/resolver/` | 依赖图解析、拓扑排序 |
| 构建系统 | `pkg/build/` | 编译、链接、调度、安装、统一图展开（`BuildTargetGraph`） |
| 构建报告 | `pkg/buildreport/` | `vmake-build.json`/`vmake-test.json`（schemaVersion 2）与 GNU/脚本诊断提取 |
| 包目录发现 | `pkg/catalog/` | 只读包目录检索与详情展示（`pkg search`/`pkg show`） |
| 构建准备 prelude | `pkg/pipeline/prelude.go` | build/inspect 共享的 needed/chip/config/global flags 推导；deps 窄路径 `resolveNeeded` |
| 包管理 | `pkg/repo/` | 仓库管理、源码物化、native 仓库 |
| 工具链 | `pkg/toolchain/` | GCC/Clang 抽象 |
| 配置 | `pkg/config/` | 配置文件读写、交互及无头编辑会话（`*config.ConfigSession`）与稀疏变更提交 |
| Kconfig 解析 | `pkg/kconfig/` | Kconfig 语言解析/求值、`.config`/autoconf 渲染、编辑器 Item 投影 |
| 日志 | `pkg/log/` | 日志输出 |
| TUI | `pkg/tui/` | 终端界面 |
| 版本 | `pkg/version/` | 版本信息 |
| CLI | `cmd/vmake/` | 命令行入口 |
| CMake 引擎 | `internal/cmake/` | CMake 参数、语言解析、configure stamp/fingerprint/env（`pkg/api` 只做适配） |
| JSON I/O | `internal/jsonio/` | JSON 序列化工具 |
| 命令执行 | `internal/exec/` | OS 命令执行 |
| 文件匹配 | `internal/glob/` | Glob 模式匹配 |
| 文件系统 | `internal/fs/` | 文件/目录操作工具 |
| Git 仓库 | `internal/gitstore/` | 通用 Git 仓库管理（Add/Remove/List） |
| Go 源码合并 | `internal/gosrc/` | 多文件 Go 源码合并（buildscript + plugin 共用） |
| Yaegi 符号 | `internal/yaegisym/` | cobra/pflag 的 yaegi 符号表（`go generate` 生成） |
| Yaegi 基类 | `internal/yaegibase/` | yaegi 解释器初始化 helper（受控 stdlib 与 ScriptFS 绑定） |

## KConfig 系统

VMake 内置 KConfig 配置管理，用于 Linux 内核、U-Boot 等 Kconfig-based 项目的配置流程。Kconfig 源文件与 `.config` 的语法见 [KCONFIG_SYNTAX.md](KCONFIG_SYNTAX.md)，语言实现与决策见 [adr/0003-kconfig-pipeline.md](adr/0003-kconfig-pipeline.md)。

一个 `KConfigEntry` 有两种模式：

1. **内置解析**：声明 `SetRoot(dir)` → vmake 用 `pkg/kconfig` 直接解析求值 `Kconfig` 树，在 `vmake config` 中渲染并在构建期填充 `KConfigResult`。
2. **外部 preset/menuconfig**：不设置 `SetRoot` → 由 `ActionContext.EnsureConfig`（调用 `make <preset>`）与 `SetMenuconfigCmd` 驱动。

### KConfigEntry

```go
type KConfigEntry struct {
    name, description, configPath, buildConfigPath, srcDir, menuconfigCmd string
    menuconfigArgs []string
    presets        []string
    defaultPreset  string
    patchValues    map[string]string
    rootDir        string
    prefix         string
    seedFn         func() string
    env            map[string]string
    allowShell     bool
    shellTimeout   time.Duration
    hidden         []string
    forced         map[string]string
    renderTextFn   func(map[string]string, string) RenderResult
}
```

流式 API（17 项公开方法）：

- `SetDescription(desc)` — 设置描述
- `SetConfigPath(path)` — 设置 KConfig 源码目录（`SourceDir()` 或 `SetSrcDir`）内相对 .config 路径（拒绝绝对路径/`..`/反斜杠/volume/控制字符，以及规范化后的 symlink 逃逸/环）
- `SetSrcDir(dir)` — 设置源码目录（允许 `..` 共享目录）
- `SetMenuconfigCmd(program, args...)` — 分开设置 menuconfig 程序和参数，在 KConfig 源码目录下执行；preset 使用所选工具链的 make
- `SetBuildConfigPath(path)` — 把配置文件放到 `BuildDir()` 下，路径和有效输入进入构建键
- `AddPreset(name)` — 添加 preset（make 目标名）
- `SetDefaultPreset(presetName)` — 设置默认 preset
- `SetKConfigPatches(patches)` — 设置 post-defconfig 补丁（`map[string]string`）
- `SetRoot(dir)` — 内置解析的入口目录（该目录下的 `Kconfig`）
- `SetPrefix(prefix)` — `.config` 前缀，默认 `CONFIG_`
- `SetSeed(fn)` — 没有 profile 文本时使用的 `.config`（在 `RecipeDir()` 执行并恢复 cwd）
- `SetEnv(env)` — `$(VAR)`/`$(shell,...)` 的显式环境；shell 子进程另只带最小宿主运行键，`$(VAR)` 可只读回退宿主环境
- `SetAllowShell(allow)` / `SetShellTimeout(timeout)` — 显式开启 `$(shell,...)` 与超时（默认禁用/30s）；失败不缓存
- `source`/`rsource`/`osource`/`orsource` — 限制在 Repo 根内，拒绝环、越界 symlink/路径，深度上限 64、文件数上限 10000
- `SetHiddenSymbols(names...)` — 从编辑器树中移除，但仍参与解析
- `SetForcedValues(values)` — 求值后钉住值，绕过硬性可见性
- `OnRenderText(fn)` — 组合默认渲染的文本钩子（在 `RecipeDir()` 执行并恢复 cwd）

### 内置解析

`SetRoot` 后，TUI 按作用域和包缓存 `kconfig.BindEditor` 的树与回调；载入 profile 用 `Reset`+`Apply`，改值走增量 `Apply`。构建侧在 `ActivatePackage` 中、`OnBuild` 之前调用 `kconfig.AttachBuiltin`，按共享意图或 profile 文本 → `<KConfigSourceDir>/<ConfigPath>` → seed 的优先级取文本，填充 `api.KConfigResult{Values, Types, Config, Autoconf, Warnings}`，脚本通过 `ctx.KConfigResult(name)` 读取。

`OnRenderText` 在保存和构建两条路径上都组合默认文本：保存时收到编辑后的 values 与默认渲染；构建时收到文本中解析出的 values 与该文本。`SetForcedValues` 在解析后应用，构建策略符号因此不会因为上游 `if` 隐藏而失效。

构建期预设生成由 `EnsureConfig` 负责。交互外部编辑由 `tea.Exec` 在工程锁内调用 `kconfig.Edit`，在 `.vmake/_kconfig/edit.json` 保存原件后准备输入，运行一次，采集结果并恢复声明文件，最后交给启动作用域。中断恢复见 [VMAKE_HOME](VMAKE_HOME.md)。

### 声明与配置

在 `OnConfig` 中通过 `ConfigContext.KConfig(name)` 声明 KConfig 条目，TUI 会列出可用 preset 供用户选择。每个包只允许一个条目；重复调用会触发 `BuildScriptError`。

### EnsureConfig 抽象

`ActionContext.EnsureConfig(srcDir) bool` 是 KConfig 外部预设构建的核心抽象:

1. 先看同一配置文件的合并意图：已有保存文本时使用恢复结果；仅指定预设时本次构建第一次 `EnsureConfig` 调用生成它，不因残留文件跳过。无显式要求时才复用已有非空配置。
2. 配置缺失或为空时，以 `KCONFIG_CONFIG` 指向该文件执行 `make <selectedPreset>`（默认路径不设置该变量）
3. 应用 `SetKConfigPatches` 中定义的 post-defconfig 补丁（按行前缀匹配替换，经宿主 `api.BindPatchedKConfig` 与恢复保存文本、内置解析共享同一文本转换）
4. 返回 `true`（已重新生成配置）

需要生成但未选择 preset、make 失败或补丁失败时，通过 `fatalScript` 中止脚本执行，不返回 error；未生成时返回 `false`。

### Kconfig 文件恢复规则

`kconfigPlan` 按实际文件合并各活动单元的配置要求，使用解析后的配置而非固定的 `config.json`：

- 未配置该包时跳过，不删除 `.config`。
- 仅普通选项不要求文件内容，不删除 `.config`；显式预设交给 `EnsureConfig`。按解析后的路径比较各单元要求，恢复前复核，冲突时不写。
- 有已保存的 Kconfig 文本 → 仅在内容变化时写回(保留未变化配置的 mtime,避免外部构建系统误判失效)
- KConfig 内容为空 → 不写入

### 动作成功记录与 TargetVoid

原生编译和链接使用带格式版本的动作成功记录。编译签名覆盖有序参数、工具身份、有效环境和目标；记录校验源文件与 depfile 依赖的内容、对象文件的 stat 身份（size/mtime/mode）。链接记录覆盖对象列表、依赖产物、链接脚本、post-link 输入、主产物和显式 post-link 输出。任一步骤失败都不会提交成功记录，下次构建重新执行未完成动作。

对象目录使用包含目标名称和源路径的摘要前 16 位十六进制,避免多个 target 编译同一源文件或不同源路径被压平后互相覆盖。编译失败会取消并回收同 target 的其他编译进程,之后才允许继续执行无关 target。

所有 target 按依赖图串行执行（ADR-0015）。多 unit 构建共享一个 `Session`，同一 target 在相同 BuildKey 下本会话只执行一次；配置、工具链和已发布路径不能在之后的声明中发生冲突。安装复用本会话声明的目标。

默认情况下，`TargetVoid` 的 `BuildFunc` 每个构建会话执行一次，由 Make/CMake 自己决定增量工作（`CMakeConfigure` 通过 `<CMakeBuildDir>/.vmake_configure.json` 指纹跳过无变更配置）；若同时显式声明了 `AddInputs` 与 `AddOutputs`，VMake 会在全部输出存在且输入与动作签名均未变化时跳过 `BuildFunc`。

### 包依赖不自动生成目标边

`AddRequires`（及 `AddRequiresIf`、`AddRequiresBy`）仅声明包级配置与源码闭包（`OnConfig` 选项、`SetChipProfile`、`AddGlobal*`、`OnConfigureDeps`、`DepSourceDir`），不会自动创建目标构建边。目标级编译面传播、链接输入与产物消费必须通过 `AddDeps`、`AddPrivateDeps`、`AddObjectInputs`、`UseRequires` 或 `UseTargetOutput` 显式声明；未声明目标依赖的跨包头文件与路径访问由构建期及 `vmake deps check` 的 `headerAuditor` 精确拦截。

## GenRule 系统

Target 支持 `AddBinHeader(inputs ...string)` 方法，在构建阶段由 scheduler 处理，将输入文件作为二进制头文件嵌入到目标中。

```go
ctx.Target("app").AddBinHeader("assets/logo.bin")
```

源码：`pkg/api/genrule.go`, `pkg/api/target.go`

## 后链接步骤系统

Target 支持在链接后执行自定义后处理步骤，用于嵌入式/RTOS 场景的二进制格式转换和分析。

### API 方法

- `AddPostLink(tool, args...)` — 添加自定义后链接步骤
- `AddOutputs(paths...)` / `AddNamedOutput(name, path)` — 统一声明额外产物（含 `{output}` 后链接产物，相对路径锚定到 `BuildDir()`）；缺失时重新链接并运行全部步骤，安装阶段使用同一声明列表
- `AddPostLinkDeps(files...)` — 声明 post-link 步骤依赖的输入文件（`RecipeDir()` 相对路径或绝对路径）；内容变化或缺失会使动作成功记录失效，触发 relink + 重跑全部 post-link
- `AddPostLinkHex()` — 添加 `objcopy -O ihex` 生成 .hex 文件（自动注册具名输出 `"hex"`）
- `AddPostLinkBin()` — 添加 `objcopy -O binary` 生成 .bin 文件（自动注册具名输出 `"bin"`）
- `AddPostLinkSize()` — 添加 `size {output}` 显示段大小
- `AddPostLinkStrip()` — 添加 `strip -o {output}.stripped {output}`，生成去除符号的 `.stripped` 副本

### 执行流程

在 `Scheduler.finalizeTarget` 中，原生/prebuilt 目标先校验完整的链接动作记录；失效时链接或实现 prebuilt，再执行全部后链接步骤。没有后处理的 prebuilt 保持符号链接；有后处理时先复制源产物，保护外部构建系统的文件：

1. 将参数中的 `{output}` 替换为链接输出路径
2. 执行每个步骤的工具命令
3. 目标声明的后链接产物由 `installTarget`（`ArtifactInstaller`，`vmake build --install`）随主产物一起安装；不从 `AddPostLink` 参数推断输出。安装前会先检查主产物路径：主产物不存在时该 target 整体跳过。

原生 target 的 post-link 与链接作为一个完整动作提交成功记录。输入、命令或工具变化，产物缺失或 size/mtime 变化，都会重新链接并运行全部步骤；后处理失败后不复用半完成产物。产物按 stat 身份校验；链接的 object、依赖产物与本包 build/install 目录内的 prebuilt 源同样按 stat 身份，`AddPostLinkDeps` 等用户文件仍按内容校验、不依赖 mtime。`publishTarget` 在目标动作 up-to-date 且暂存副本存在时不再对比内容。

```go
ctx.Target("firmware").SetKind(api.TargetBinary).AddFiles("src/*.c").
    AddPostLinkHex().
    AddPostLinkSize()
```

源码：`pkg/api/target.go`, `pkg/build/scheduler_{resolve,compile,link,postlink,publish}.go`, `pkg/build/install.go`

## 扩展系统

扩展仓库是提供插件或工具链定义的 Git 仓库。VMake 在共享锁内校验仓库身份和信任记录后才读取定义或加载插件。信任记录要求非空且精确匹配的仓库 URL（registry origin、native URL 模板或扩展 origin）；旧无 URL 记录只读、不自动迁移，但视为未信任；缺少/不可读 origin URL 时 `ext trust`、加载和 `ext provision` fail-closed。`VMAKE_TRUST_ALL=1` 仅在隔离的 `VMAKE_HOME` 下生效并打印一次 stderr warning，否则信任检查返回错误。存储根为 `VMAKE_HOME` → 默认 `$HOME/.vmake`，每次调用动态解析（见 [VMAKE_HOME.md](VMAKE_HOME.md)）。内置 `ext`、`cache` 命令跳过插件；`inspect --no-targets` 仅读取工具链定义。

### 扩展仓库结构

```
~/.vmake/extensions/
└── <repo-name/>                  # 扩展仓库名
    ├── <plugin-name/>            # 插件目录（成为 vmake 子命令）
    │   ├── plugin.json           # 插件元信息
    │   └── src/main.go           # 插件入口
    ├── <toolchain-name/>         # 工具链声明
    │   └── toolchain.json        # 工具链定义
    └── assets/toolchains/        # 工具链压缩包（可选，Git LFS）
        └── *.tar.gz              # 工具链二进制包
```

### 插件加载流程（扩展系统，yaegi 解释执行）

> buildscript 和扩展插件系统均使用 yaegi 解释器动态加载 Go 源码，不再编译 `.so`。

```
vmake 启动
    │
    ▼
loadPlugins → ExtensionRepo.DiscoverPlugins() ──▶ 发现受信任仓库中的插件
    │
    ▼
plugin.Load()                     ──▶ 合并解释宿主平台适用的 Go 源文件，查找 Main
    │
    ▼
plugin.RunMain(loaded, ctx)       ──▶ 调用插件 Main(ctx)（相对路径经 scriptfs 解析到入口目录）
    │
    ▼
ctx.AddSubCommand()               ──▶ 注册 cobra.Command
    │
    ▼
app.root.AddCommand(pluginCmd)    ──▶ 添加到本次调用的 CLI 命令树（插件每进程只解释一次）
```

### 插件 API

```go
package main

import (
    "github.com/spock2300/vmake/pkg/plugin"
    "github.com/spf13/cobra"
)

func Main(ctx *plugin.Context) {
    ctx.AddSubCommand(&cobra.Command{
        Use:   "mycommand",
        Short: "Command description",
        Run:   runMyCommand,
    })
}
```

**Context 方法**（`pkg/plugin/api.go`）：
- `AddSubCommand(cmd)`: 注册子命令
- `RegisterToolchain(name, tc) error`: 注册工具链，重名或名称非法时返回错误
- `GetToolchains()`: 获取已注册工具链
- `SetOnMissing(toolchainName, fn)`: 为指定工具链设置缺失回调（用于自定义安装）
- `AddGlobalCFlags(flags...)`: 添加全局 C 编译标志
- `AddGlobalCxxFlags(flags...)`: 添加全局 C++ 编译标志
- `AddGlobalLdFlags(flags...)`: 添加全局链接标志
- `AddGlobalLinks(links...)`: 添加全局链接库（`-l`）
- `DownloadFile(url, dest)`: 下载文件
- `ExtractToDir(archive, dest, format)`: 解压归档（支持 tar.gz/tar.xz/tar.bz2/zip）
- `RunGitLFS(repoDir, args...)`: 执行 Git LFS 命令

插件不参与编译过程：没有编译回调，也不向 `build.go` 暴露 API（`github.com/spock2300/vmake/pkg/toolchain` 经 `toolchain.PluginYaegiSymbols()` 仅挂载于扩展插件解释器，不在构建脚本中暴露）。插件收集的全局标志与链接库在 `Main` 返回后统一发布到 `toolchain.Manager`，单个插件失败不影响其它插件。

### 扩展工具函数

- `PluginInfoExists(pluginDir string) bool` — 检查插件目录是否包含有效插件信息
- `LoadPluginInfo(pluginDir string) (*Info, error)` — 从插件目录加载 `plugin.json`

### 工具链自动下载

扩展可在子目录中放置 `toolchain.json` 来声明工具链。每个工具链一个文件。工具链描述使用哪些程序，可携带 `target_os`/`target_triple` 目标默认值，但不描述目标 CPU/ABI，也不携带项目默认编译选项。

示例 `arm-gcc/toolchain.json`：

```json
{
  "name": "arm-gcc",
  "version": "12.2.0",
  "display_name": "ARM GCC 12.2.0",
  "prefix": "arm-linux-gnueabihf-",
  "tools": {
    "cc": "arm-linux-gnueabihf-gcc",
    "cxx": "arm-linux-gnueabihf-g++",
    "ar": "arm-linux-gnueabihf-ar",
    "ld": "arm-linux-gnueabihf-gcc"
  },
  "installations": {
    "linux/amd64": {
      "method": "lfs",
      "file": "arm-gcc-12.2.0.tar.gz",
      "format": "tar.gz",
      "root_dir": "arm-gcc-12.2.0"
    }
  }
}
```

`toolchain.Manager.RegisterRepo(repoDir, toolchainsDir)`（`pkg/toolchain/discovery.go`）扫描并注册所有子目录中的 `toolchain.json`，不需要插件参与。含当前宿主 `installations` 条目的工具链自动注册按需安装回调，由 `toolchain.Install`（`pkg/toolchain/install.go`）加锁、校验声明的 SHA256、暂存解压后重命名发布。支持 `method: "lfs"`（Git LFS）和 `method: "http"` 两种下载方式。`vmake ext provision <repo>` 对已信任的扩展仓库显式触发同一安装路径，按当前宿主预取所有可安装工具链；`ext add/update` 仍然不预取。

`default_flags` 写进 `toolchain.json` 会被拒绝,它属于项目配置。`target_os` / `target_triple` 可以由工具链声明为默认值,仅在项目未显式设置时生效:`ConfigEngine` 在 `pkg/config/engine.go` 按包解析 `target_os` / `target_triple`，并考虑活动芯片和所选工具链的默认值；默认编译选项由 `api.DefaultBuildFlags`(`pkg/api/default_flags.go`)在内置 `host` 工具链下提供。

源码：`pkg/plugin/`, `cmd/vmake/ext_cmd.go`, `pkg/toolchain/manifest.go`, `pkg/toolchain/discovery.go`, `pkg/toolchain/install.go`

## 共享基础设施

### gitstore.Store (`internal/gitstore/gitstore.go`)

`RepoManager`（`pkg/repo/manager.go`）和 `plugin.Manager`（`pkg/plugin/manager.go`）都嵌入 `*gitstore.Store`，复用 Git 仓库的增删查操作：

```
Store
├── baseDir  string（私有，通过 BaseDir() 访问）
├── Add(name, gitURL, clone CloneFunc) error   // git clone
├── Remove(name) error                         // 删除仓库
├── Exists(name) bool                          // 是否存在
├── Path(name) string                          // 获取路径
└── List() ([]string, error)                   // 列出所有
```

### gosrc.MergeGoSources (`internal/gosrc/merge.go`)

构建脚本加载器（`pkg/buildscript/yaegi_loader.go`）和 `plugin.Load`(`pkg/plugin/loader.go`)共用此函数合并多文件 Go 源码,供 yaegi 解释执行。

### yaegibase.New (`internal/yaegibase/base.go`)

创建预配置的 yaegi 解释器（注册基础 stdlib 符号），buildscript 和 plugin loader 各自追加受控/只读专用符号后使用。
