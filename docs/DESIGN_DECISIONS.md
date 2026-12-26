# VMake 设计决策记录

本文件记录 VMake 中"有意为之"的设计决策（Design Decisions）：这些行为容易被误读为缺陷或缺失，
但实际是明确选择的结果。每条决策包含背景、决策内容、理由与涉及代码。修改这些决策前请先更新本文件。

条目格式：

```
## DD-<序号>: <决策标题>
- 状态: accepted / superseded by DD-xx
- 背景: ...
- 决策: ...
- 理由: ...
- 涉及代码: ...
```

---

## DD-1: Registry 包装包不支持子包

- 状态: superseded by [ADR-0001](adr/0001-separate-module-containers-from-packages.md)（VMake 2.0 取消“子包”概念，统一为模块容器 + 按路径懒加载的构建包）
- 背景: 远程包有两类来源——native 仓库（vmake 原生组织，build.go 位于仓库根）和 registry
  包装仓库（封装第三方 C/C++ 库，build.go 是 wrapper，源码由 wrapper 下载）。
- 决策: 子包扫描（checkout 内嵌套 build.go 被识别为 `父包/相对路径` 独立包）**仅对 native
  远程包生效**。registry 包装包 checkout 后不调用 `scanSubPackages`，其中嵌套的 build.go
  （如果存在）不会被识别为子包。
- 理由: registry 仓库的内容是第三方源码树的 wrapper，目录结构由上游第三方决定，不是 vmake
  组织的源码树；在其中发现嵌套 build.go 不代表存在 vmake 子包语义。native 仓库则完全由
  vmake 侧组织，嵌套 build.go 是包作者有意的子包声明。
- 涉及代码: `pkg/resolver/resolver.go` `findNativeSource` 末尾调用 `scanSubPackages`
  （registry 路径 `findSource` → `FindPackageGo` 不经过该调用）。

## DD-2: 子包版本完全跟随父包

- 状态: superseded by [ADR-0001](adr/0001-separate-module-containers-from-packages.md)（VMake 2.0 按模块容器锁定版本于 `vmake.lock` `containers`，独立上游 `SetGit` 锁定于 `sources`）
- 背景: 子包共享父包（native 仓库）的版本 checkout，没有独立的版本解析。
- 决策: 子包**不单独出现在 `.vmake/vmake.lock` 和 `manifest.json` 中**，也不接受版本约束；
  锁定/检出父包版本即锁定了其全部子包。对子包施加约束没有意义，也不被解析。
- 理由: 子包与父包同处一个 git checkout，物理上不存在独立版本；拆分会制造"同一 checkout
  内多个版本"的假象，并使 lockfile 与 manifest 语义复杂化。
- 涉及代码: `pkg/resolver/resolver.go` `scanSubPackages`（仅注册 source 与 subParents，
  不创建带版本信息的节点）；`pkg/lockfile`（按父包 ID 记录）。

## DD-3: 子包懒加载

- 状态: superseded by [ADR-0001](adr/0001-separate-module-containers-from-packages.md)（VMake 2.0 本地与外部容器的全部构建包均按规范路径 O(1) 懒加载，不再全目录扫描）
- 背景: 父包 checkout 完成后即能发现其中全部子包，但不是每个子包都会被依赖。
- 决策: 发现阶段（`scanSubPackages`）只把子包注册进 `r.sources` 与 `subParents`，
  **不解释其 build.go**；只有当某个包的依赖（OnRequire 或 `AddDeps`）解析到该子包时，
  才走 `findSource` → `resolveOne` 正常加载进图。
- 理由: 一个大型 native 仓库可能包含大量子包（不同功能模块），全量解释会拖慢每次构建的
  Require 阶段；懒加载保证未使用的子包零成本。
- 涉及代码: `pkg/resolver/resolver.go` `scanSubPackages` / `findSource`。

---

## DD-4: target 串行，外部回调交由原生工具增量

- 状态: [ADR-0015](adr/0015-serial-targets.md) 恢复本决策，取代 ADR-0013。
- 决策: 所有 target 按依赖拓扑串行执行。`-j` 控制当前 target 内部的源文件编译和 Make/CMake helper。多 unit 构建共享 `build.Session`，已完成的同名 target 仅在 BuildKey 相同时复用。
- 决策: Void 构建回调每次构建调用一次，不使用安装目录或包级 stamp 判断是否跳过。Make/CMake 继续负责自身增量，任意自定义生成和打包可能重复执行。
- 理由: 保持脚本 API 简洁，不新增通用动作、输入输出声明和跨运行回调缓存协议。安装复用已有声明，不重跑 OnBuild。

## DD-5: 单工作树与按需浅克隆

> 工作树路径已由 [ADR-0008](adr/0008-orthogonal-recipe-and-source-store.md) 取代：统一为 `.vmake_deps/src/<canonical-key>/src`，不再创建 `<pkgDir>/src` 链接。

- 状态: accepted（v4；"每包一棵工作树"保留，跨工程共享镜像部分由 DD-6 取代）
- 决策: 不再维护共享 bare 镜像。每个包在项目内只物化一棵工作树：统一位于 `<project>/.vmake_deps/src/<canonical-key>/src`（ADR-0008），`ctx.SourceDir()` 直接指向它，不再有 `<pkgDir>/src` 链接。未复用锁定工作树时，native 包版本发现用一次 `git ls-remote`（只传 ref 列表，不传对象），物化时按 depth=1 检出所选 ref（v5 起对象优先来自 DD-6 的共享缓存；ref 解析与未命中仍访问上游）：tag 用 `refs/tags/<tag>` 命名空间（annotated tag 取 peeled commit），branch 存到 `refs/remotes/origin/<name>`，只有 commit 时按 SHA 抓取（服务端不支持时回退全量 clone）。子模块同样 `--depth 1`。本地 SetGit 包也走同一条 fetch 路径；普通本地包直接使用其源码目录。
- 决策: 目标 commit 已检出且上游 URL 未变时就地恢复（`checkout --force --detach` + `clean -fdx`），已锁定 commit 的补丁集变化不重新抓取对象；不同 commit 或上游 URL 变化时整树重建。树身份包含共享同一棵树的 native 子包（无独立仓库且本次 needed）的补丁集，其中任一补丁变化都会重置该树，避免在已打补丁的 checkout 上叠加。补丁、Kconfig `.config` 与脚本内源码改动都作用在这一棵树上。会解析工程或写工程状态的命令持有独占工程锁（解析阶段可能物化源码树/链接），同一工程的命令串行执行；每棵树另有 `tree_<hash>.lock` 串行物化。
- 理由: 完整镜像的首次构建要下载整库历史（FreeRTOS-Kernel 等仓库在大陆网络下极慢甚至超时）；`ls-remote` + depth=1 只下载所选版本的快照。当时放弃了跨工程共享镜像：跨工程共享由 DD-6（v5）以内容寻址对象缓存恢复，工作树仍按 depth=1 从该缓存本地 checkout；离线能力不再仅限已有工作树。旧 `cache/mirrors`、`cache/v2`、`vmake_deps` 在布局升级时整体删除，不提供兼容迁移。

---

## DD-6: 共享内容寻址 git 对象缓存

- 状态: accepted（v5，取代 DD-5 中"放弃跨工程共享镜像"的结论；"每包一棵 depth=1 浅工作树"保留）
- 背景: DD-5 为省流量放弃了共享镜像，代价是同一个 commit 在每个工程/CI job 都要重新向上游 depth=1 抓取，离线能力仅限已有工作树。
- 决策: 恢复跨工程共享，但**不是全量 bare 镜像**：在 `<cacheDir>/git/<urlhash>.git`（`urlhash = storage.OwnerKey(归一化 URL)`，`VMAKE_GIT_CACHE=off` 可关闭）为每个上游 URL 维护一个 bare 仓库，只累积 vmake 实际 fetch 过的对象。native 包在需要重新解析版本时仍用一次 `git ls-remote`；物化时先把所选 ref/commit 的对象按 depth=1 抓进缓存并锚定到 `refs/vmake/<commit>`，再用 `git fetch --depth 1 file://<cache>` 在项目内建出工作树。已锁定 commit 命中缓存且 checkout 成功时不访问上游；ref 解析（`ls-remote`）、HEAD 物化、缓存未命中，以及服务端拒绝按 SHA 抓取时的回退仍会访问上游。上游不可达但元数据 `refCommits` 记录了该 ref 时也能离线重建；缓存缺失/损坏/URL 变化在 `cache_<urlhash 前16位>.lock` 独占下重建，绝不阻塞构建。
- 决策: 服务端拒绝按 SHA 抓取（`uploadpack.allowAnySHA1InWant` 关闭）时，缓存兜底只做**限深的 ref tip 抓取**（`--depth 1` 的 `refs/heads/*`、`refs/tags/*`），绝不拉全历史；`cloneHeadTree` 的 commit 记录是 best-effort，只尝试按 SHA 抓取、失败即放弃，不会把一次浅 clone 变成大下载。锚点之外的 commit 仍回退到原网络 clone 路径。
- 理由: 内容寻址缓存（git 原生 SHA 命名）让同一 commit 跨工程只下载一次，同时保持 depth=1、单 commit、自包含的工作树；布局为纯增量，升级不删除既有工作树或对象缓存。

---

## DD-7: 子包 required 时 native owner 必须 needed

- 状态: superseded by [ADR-0001](adr/0001-separate-module-containers-from-packages.md)（VMake 2.0 模块容器可无根 `build.go`，容器由 `vmake.json` `modules` 声明并物化，无需伪根包 needed）
- 背景: 子包与父包共享同一 checkout，但依赖图里子包并没有指向父包的隐式边。若子包因某个非 root 本地包解析父包而进入 needed、父包本身却不在 needed 集合，父包补丁不会应用、父包版本也可能没有 lock 条目。
- 决策: 配置阶段校验：任何 needed 子包的所有者（`Resolver.SubParents()` 的值）也必须 needed；否则报错并提示把父包加入 `AddRequires`。
- 理由: 相比把父包隐式标记为 needed（会额外构建/安装父包 target），显式报错让依赖声明保持真实，并避免静默使用未打补丁或未锁定的源码树。
- 涉及代码: `pkg/pipeline/stage_config.go` `validateNeededSubPackageOwners`。

## DD-8: 本地源码 link 是完全本地覆盖

> 路径已由 [ADR-0008](adr/0008-orthogonal-recipe-and-source-store.md) 取代：link 目标直接成为 `InPlace` 源，输出在 `.vmake_deps/out/<canonical-key>/`，不再有 `third_party/` 布局或 `src` 链接。

- 状态: accepted
- 背景: native/registry 包通常从 lock 物化到 `.vmake_deps`，开发 SDK 时无法直接编译本地工作树。
- 决策: `vmake pkg link <repo/name> <path>` 把包源码指向本地 git 工作树，记录在机器本地的 `.vmake/local.json`。link 时删除该包已有的 `.vmake_deps/src/<canonical-key>/{src,state.json}`，保留 `.vmake_deps/out/` 与同级其他源码树；link 期间该包不参与版本解析：不读 pin/lock 版本、不查 tag、不校验 `AddRequires` 约束；版本标识为 `0.0.0-local`，commit 为 link 树 HEAD。native link 的 build.go 与子包来自 link 树；registry link 仍使用 registry wrapper build.go，只替换上游源码。构建/安装输出仍写在 `.vmake_deps/out/<canonical-key>/<keyDir>/...`。lock 旧条目保留但不读取/不重写，`deps` 写操作跳过 link 包；unlink 后下一次构建重新物化。
- 限制: link 包声明的 patch 被拒绝（native own-Git 子包的第三方 patch 除外）；link 包声明的 KConfig 被拒绝；link 树的 build hooks 仍会执行并可能修改该工作树；`.vmake_deps` 到 tree root 的 symlink 被拒绝，避免清理/checkout 跟随到用户仓库。
- 理由: 开发期需要“改源码立即构建”，而发布期需要可复现的 tag+lock；把两者分开，避免为了调试制造临时 tag 或直接改动物化树。

## DD-9: build 与 inspect 共享单一准备 prelude

- 状态: accepted
- 背景: `RunBuild` 与 `InspectWithOptions` 都需要先执行 FilterDeps、计算 needed、选择 chip、解析 buildConfig、聚合全局 flags；历史上两套路径各自实现，严格性和 tools 解析靠手工对齐。
- 决策: `pkg/pipeline/prelude.go:prepareBuild` 是 build/inspect 的唯一准备入口，差异只由 `preludeOptions` 的显式策略位（freeze、严格 toolchain、tools 解析）表达；`deps status/fetch` 使用窄版 `resolveNeeded`，不解析 toolchain。
- 理由: 准备阶段是构建键、inspect 输出与实际 build 的共同输入；两套实现会随时间漂移，而差异应当是可审阅的策略而不是复制代码。
- 涉及代码: `pkg/pipeline/prelude.go`, `pkg/pipeline/build_phase.go`, `pkg/pipeline/inspect.go`, `pkg/pipeline/stage_config.go`。

## DD-10: CLI 项目生命周期由 openProject 拥有

- 状态: accepted
- 背景: `build`/`test`/`rebuild`/`inspect`/`deps`/`clean` 各自重复加载输入、设置 lock policy、应用 `--set`、调用 Require/Configure 并手写 `Resolver.Close()`。
- 决策: `cmd/vmake/project.go:openProject` 是唯一生命周期入口；命令只通过 `projectOptions` 表达意图（execution、lock policy、pins、overrides、softGitignore），需要 best-effort 时走 `openProjectBestEffort`，`closeProject` 统一释放 Resolver。`loadResolveParams` 直接返回 `pipeline.ResolveParams`。
- 理由: 阶段顺序和资源释放是跨命令的不变量，散落后容易漏关 Resolver 或跳过 Configure；收口后新增命令不需要重新推导生命周期。
- 涉及代码: `cmd/vmake/project.go`, `cmd/vmake/root.go`, `cmd/vmake/build_cmd.go`, `cmd/vmake/inspect_cmd.go`, `cmd/vmake/deps_cmd.go`。

## DD-11: CMake 引擎位于 internal/cmake

- 状态: accepted
- 背景: `pkg/api` 是 buildscript/yaegi 的契约包，但曾经包含 CMake 语法解析、configure 参数构建和指纹引擎。
- 决策: 纯 CMake 逻辑（参数、语言解析、configure stamp/fingerprint/env/executable）放在 `internal/cmake`；`pkg/api` 的 `Package` 方法只做 Settings 适配，命令执行和输出渲染仍留在 `pkg/api`。
- 理由: 脚本契约包不应承载第三方构建系统的解析器；引擎独立后可单独测试，且 `internal/cmake` 不 import `pkg/api`，避免循环。
- 涉及代码: `internal/cmake/`, `pkg/api/package_cmake.go`, `pkg/api/package_cmake_incremental.go`。

## DD-12: 配置 TUI 只有单一构造入口

- 状态: accepted
- 背景: `Run`、`NewModel` 和 `newModel(modelInput)` 三套入口并存，生产走最完整的一套，测试却走缺字段的 `NewModel`。
- 决策: `pkg/tui.Input` + `NewModel(Input)` 是唯一构造路径，`Run(Input)` 内部调用它；派生 toolchain/chip/mode 的初始状态由纯函数 `resolveInitialState` 计算，测试与生产共用。构造时复制 `Values`/`GlobalValues`，不修改调用方传入的 map。
- 理由: 测试必须覆盖真实构造路径；隐式派生规则集中在纯函数，便于独立断言。
- 涉及代码: `pkg/tui/model.go`, `pkg/tui/state.go`, `pkg/tui/app.go`, `cmd/vmake/config.go`。

## DD-13: 增量动作由单一 plannedAction 描述

- 状态: accepted
- 背景: compile/link/incremental-void 各自内联匿名签名结构，并手工重复 check→explain→invalidate→run→save；compile 的签名命令与 `compile_commands.json`、实际执行命令由三处分别推导。clang 汇编路径执行两条命令，但签名只哈希一条普通编译命令，修改预处理参数不会轮换记录。
- 决策: `pkg/build/action_plan.go` 的 `plannedAction` 是增量动作的唯一描述：签名包含 Kind/Target/WorkDir/TargetOS/Tools/Environment/Commands/声明输入/输出；`runPlannedAction` 统一执行检查、失效、运行与记录。compile/link/void 只负责生产该值；compile 的命令由 `Compiler.planCompile` 一次推导，`compile_commands.json` 使用同一计划的 Display 命令；link 的 post-link 命令在计划中只解析一次。compile 的 `RecordInputs` 只含源文件，run 后发现的头文件依赖再写入记录；check 仍使用上一次 depfile 的依赖，因此删除头文件不会把旧路径带入新记录。`actionRecordVersion` 提升为 3。
- 理由: 让"被哈希的输入"与"实际执行的命令"由同一个值产生，消除签名漂移；匿名 schema 有三份时，新增输入必然漏一处。
- 涉及代码: `pkg/build/action_plan.go`, `pkg/build/compile_action.go`, `pkg/build/link_action.go`, `pkg/build/scheduler_compile.go`, `pkg/build/scheduler_link.go`, `pkg/build/scheduler_postlink.go`, `pkg/build/signature.go`。

## DD-14: 版本/commit/lock 优先级由单一 LockQuery 决定

- 状态: accepted
- 背景: "target > float > config pin > lock > native selected" 的顺序、`IgnoreAll`/`Float`/`Targets` 的抑制规则和错误文案曾在 `Resolver`、`pipeline` 的 `packagePin`/`lockedEntry`/`remoteVersionKey`/`resolvePackageSourceVersion`、`inspect` 与 `downloadRemoteSources` 中各写一遍；锁文件"应该是什么"也只在 `sourceStage.buildLockfile` 内联。
- 决策: `pkg/resolver/decision.go` 的 `LockQuery`（`PinFor`/`IgnoredFor`/`LockEntry`/`Decide`）是优先级的唯一实现；`Resolver` 与 `pipeline` 的辅助函数只做委托。`pkg/pipeline/lock_projection.go` 的 `lockDecision`/`projectLock`/`validateLockedProjection` 是锁文件的唯一投影与 `--locked` 比较入口，`buildLockfile`/`verifyLocked` 只收集决策。native/registry 的下载版本选择也消费 `Decide`（lock 优先于 native selected），native 版本表的选择仍由 resolver 完成。`--ignore-lock`/deps update 的 `IgnoreAll` 同时抑制 config pin 复用 lock commit，保持“完全忽略锁”的语义（resolver 测试固定）。
- 理由: 优先级与锁投影是构建、inspect、query、deps、`--locked` 的共同输入；两份实现会让命令之间静默不一致。native 的版本表选择仍由调用方完成（`repo.SelectNativeVersion` / `Pkg.SelectVersionMulti`），策略模块不接管版本表 I/O。
- 涉及代码: `pkg/resolver/decision.go`, `pkg/resolver/resolver.go`, `pkg/pipeline/pipeline.go`, `pkg/pipeline/keys.go`, `pkg/pipeline/workspace.go`, `pkg/pipeline/lock_projection.go`, `pkg/pipeline/stage_source.go`。

## DD-15: 全局 flags/links 显式传入，build key 不再读进程单例

- 状态: accepted
- 背景: `pipeline.aggregateGlobalFlags` 曾把项目 flags 写入 `toolchain.Manager` 的 project 字段，再立刻读回由 manager 合并后的 global+project 值；`build.GlobalFlagsHash()` 也读同一进程单例。构建键依赖隐式时序（插件注册、`SetProjectFlags`、哈希调用）且测试之间会泄漏状态。
- 决策: `toolchain.Manager` 只保留 extension/toolchain 注册的全局 flags，新增 `ToolchainGlobalFlags()`；项目 flags 由 `pipeline.aggregateGlobalFlags` 显式合并为 `effective`，`build.HashGlobalFlags([4][]string)` 只哈希显式值，摘要算法与旧 `GlobalFlagsHash()` 逐字节一致（测试常量锁定）。`SetProjectFlags` 与读单例的旧函数删除。
- 理由: 构建键的输入必须出现在调用链上，而不是藏在进程状态里；保持摘要兼容可避免已有 build 目录整体轮换。
- 涉及代码: `pkg/toolchain/manager.go`, `pkg/build/key.go`, `pkg/pipeline/prelude.go`。

## DD-16: 源物化结果由 SourceManager 回答

- 状态: accepted
- 背景: `sourceStage` 用 `sourceRequestReady` 重新实现 `EnsureSource` 的复用规则，仅为了决定 "Downloading package sources..." 横幅；规则漂移会让横幅说谎。
- 决策: `SourceManager.reusableState` 是唯一复用判定；`EnsureSource` 与新增 `WouldMaterialize` 共用它。`SourceResult.Materialized` 报告本次是否真正物化/重建；`sourceRequestReady` 只调用 `WouldMaterialize`。
- 理由: 预测与真实行为共享同一实现，新增 SourceRequest 字段不会漏掉第二份谓词。
- 涉及代码: `pkg/repo/source.go`, `pkg/pipeline/stage_source.go`。

## DD-17: 根与 needed 由单一 ComputeNeeded 计算

- 状态: accepted
- 背景: `computeReachable`/`computeRootSeeds`、`computeUnifiedRoots`、`inspectRootsFromEdges`、`test_cmd.validateTestProject` 各自实现根选择；多 `SetRoot`、`OnRequire` 启发式、config root local-only 与 `dependedOn` 范围在不同命令中不一致。
- 决策: `pkg/pipeline/needed.go` 的 `computeNeededGraph`/`ComputeNeeded` 是构建 needed 的唯一实现；`prelude`、`convergeFilterAndDerivedOptions`、`config check`、`test` preflight 共享。报告用的 deps/inspect 根（包含 target 级 `AddDeps`/`UseRequires` 边）由 `RootsFromEdges` 统一；`inspectRoots` 只做视图转换。
- 理由: 构建、inspect、query、test 对 "根" 的判断必须一致；报告图与 needed 图是两种视图，但各自只能有一份算法。
- 涉及代码: `pkg/pipeline/needed.go`, `pkg/pipeline/keys.go`, `pkg/pipeline/stage_config.go`, `pkg/pipeline/depgraph.go`, `cmd/vmake/inspect_cmd.go`, `cmd/vmake/test_cmd.go`。

## DD-18: 包激活只有一条路径

- 状态: accepted
- 背景: `DeclareTargets`（声明）与 `stage_declare.executeOnePackage`（真实构建）各自重复 `newBuildContext` → config lookup → platform → stubs → default flags → SetDirs/SetOptions/SetCfgVals/SetToolchain/SetPlatform/SetPackage → ExecBuildFuncs，差异（stubs、config defines）靠隐式约定维持。
- 决策: `pkg/pipeline/activation.go` 的 `ActivatePackage` 是唯一激活入口，`Configure` 回调安装各路径的 config lookup 与依赖回调；`DeclareTargets` 传入 stub 依赖回调，`executeOnePackage` 传入真实回调并仍负责 `applyBuildContextConfig`。
- 修订（2026-12-06，ADR-0009）: `ActivationMode`/`ActivationDeclarative` 与只读 `scriptfs` 拦截一并删除；`OnBuild` 变为纯声明阶段，`inspect`/`query`/`check-symbols` 真实运行它以声明目标。
- 理由: 新增 BuildContext setter 只需加在一处；声明与真实构建的差异收在一个回调里，而不是两份复制代码加一个模式分支。
- 涉及代码: `pkg/pipeline/activation.go`, `pkg/pipeline/pipeline.go`, `pkg/pipeline/stage_declare.go`, `cmd/vmake/check_symbols_cmd.go`。

## DD-19: 包位置由单一 packageLocation 推导

> 已被 [ADR-0008](adr/0008-orthogonal-recipe-and-source-store.md) 取代：`packageLocation`/`SourceWorkspace`/`SourceDisposition` 已删除，源码放置改为 `RecipeDir ⊥ SourceSpec` + `repo.SourceStore`。

- 状态: accepted
- 背景: 同一个包存在四套路径公式：`ExpectedPackageSourceDir`（实际源码树）、`effectiveSourceDir`（build.go/头文件基址）、`layoutFor` 的 `PkgRoot/src/member`、`preparePackageWorkspace`；再加上 `remoteTreeDir`/`PackageTreeKey`/`treeRootFor` 三种 tree 约定，inspect 与 build 可能给出不同答案。
- 决策: `pkg/pipeline/location.go` 的 `packageLocation` 是唯一推导：`OwnerTreeRoot`（远程树容器）、`PackageRoot`（build.go/头文件基址）、`SourceTree`（实际源码树）、`ThirdPartyRoot`（linked native own-Git 成员）、`TreeRoot`（state/patch 树）。`ExpectedPackageSourceDir`、`effectiveSourceDir`、`treeRootFor`、`linkedThirdPartyRoot` 与 inspect 的远程分支都委托它。`SourceDir()` 与 `SrcDir()` 的差异（包根 vs 实际源码树）保持显式。
- 修订（2026-11-26）: `SourceWorkspace`/`PackageSource` 成为唯一导出接口；`packageLocation` 降为内部 resolved-model 实现，不再被 command/link/manifest 直接使用。`managedThirdPartyRoot`、`CleanLinkedMaterializedSource` 与 `CleanAllRemoteOutputs` 删除，统一由 `SourceWorkspace` 的 placement/ensure/bind/release 承担；见 DD-41。
- 理由: inspect、query、clean、build 共享一套路径语义；新增 own-Git/link 组合只改一处。
- 涉及代码: `pkg/pipeline/location.go`, `pkg/pipeline/inspect.go`, `pkg/pipeline/source_link.go`, `pkg/pipeline/stage_source.go`, `pkg/pipeline/workspace.go`。

## DD-20: 边界审计不再构造半个 Scheduler

- 状态: accepted
- 背景: `CheckExistingBuildBoundaries` 手工构造 `&Scheduler{graph,pkgs,packages,workspaceDirs,rootDir,canonCache}` 并调用 header 检查方法，依赖"这些方法只碰这几个字段"的未声明契约；新增字段会静默 nil panic，测试还要手工拼 15 个 Scheduler。
- 决策: `pkg/build/audit.go` 的 `auditEnv`/`headerAuditor` 是边界审计的显式环境；`populateHeaderBoundaries`/`checkHeaderBoundaries`/`checkStaticSourceIncludes`/`checkTargetDeclaredPaths` 等方法挂在 `*headerAuditor` 上。`Scheduler` 持有 `auditor`（`auditorFor` 惰性构造以兼容直接构造的测试），`CheckExistingBuildBoundaries` 直接构造 auditor。
- 理由: 审计需要的输入成为类型的一部分，不再随 Scheduler 字段增长而失效；cold/warm 审计路径仍由现有 boundary 测试覆盖。
- 涉及代码: `pkg/build/audit.go`, `pkg/build/header_check.go`, `pkg/build/scheduler.go`, `pkg/build/scheduler_compile.go`, `pkg/build/scheduler_resolve.go`。

## DD-21: 制品放置由单一 ArtifactPlacement 描述

- 状态: accepted
- 背景: 同一个产物路径在 `PkgInfo.OutputPath`、`ArtifactInstaller.getOutputPath`、`getTargetOutputPath` 以及 CLI 对 `PkgInstallInfo` 的重建中各算一次；安装子目录/文件名/PE import library 也分别从 `Target`、`TargetKind` 与 targetOS 推导。target 的构建结果还同时散落在 `Session.outputs`、`Scheduler.placements` 和 `BuildStats`，`BuildJob.Run` 需要重新推导输出、状态和 post-link 路径。
- 决策: `pkg/build/artifact.go` 的 `ArtifactPlacement` 是产物放置的唯一值：`OutputPath`、`ImportLib`、`StageLibDir`/`StageIncludeDir`、`InstallSubdir`/`InstallName`、`PostLinkOutputs`、`Kind`/`NoInstall`/`IsTest`。target 成功结束时由 `Scheduler.Build` 生成一个 `targetOutcome`，包含 `TargetResult`（status/outputs/duration/size）与 placement；`Session` 按 fullName 首次记录 outcome，失败 target 不记录。`BuildResult.Targets`/`TargetPlacements` 直接读 session（按完整 target 名、仅成功 target；placement 只暴露非 void target），`BuildJob.Run` 不再自行拼 target result 或合并 additional scheduler 的 placement；同步 subgraph 与主构建共享 session，因此 subgraph placement 不再丢失。`publishTarget` 和 `ArtifactInstaller`（经 `PkgInstallInfo.Placements`）消费 placement；直接构造 `PkgInstallInfo` 的旧测试仍走 fallback。
- 理由: 发布（per-package staging）与安装（prefix/filter）必须对"源产物、暂存位置、最终位置、import library"达成一致；target result 也必须和 placement 来自同一完成点，否则 subgraph、多 toolchain 和 no-op/install 路径会各自漂移。
- 涉及代码: `pkg/build/artifact.go`, `pkg/build/session.go`, `pkg/build/scheduler.go`, `pkg/build/scheduler_link.go`, `pkg/build/job.go`, `pkg/build/scheduler_publish.go`, `pkg/build/install.go`, `pkg/pipeline/build_phase.go`, `cmd/vmake/build_install.go`。
- 修订（2026-11-15）: 安装器的 fallback 已删除。`ArtifactInstaller` 只安装带 placement 的 target（没有 placement 表示本次构建没有产出），void target 显式跳过；直接构造 `PkgInstallInfo` 的调用方必须先用 `PlacementFor` 生成 placement（测试已改为如此）。

## DD-22: 依赖字符串只有一种解析

- 状态: accepted
- 背景: target 依赖字符串（裸 target、`pkg:target`、`pkg/sub:target`、`pkg:*`）在 graph 的 `resolveDep`/`resolveDirectDep`/`resolveDeclaredPkgs`/`resolveRawCrossPkg`、`subgraph.CollectSubGraphPackages` 和 `resolveDependencyLinkerScript` 中各写一遍，`strings.Cut`/`Contains("/")` 的判断已经出现轻微差异。
- 决策: `pkg/build/depref.go:parseDependencyRef` 是唯一解析，返回 `Package`/`Target`/`HasTarget` 与 `packagePath()`；上述所有消费方改用它。遍历策略仍由各消费者保留（public attrs 闭包、linker-script 依赖、subgraph 可达性），但不再各自解释字符串。
- 理由: 依赖语法的扩展（新的 target 形式、子包限定）只需要改一个解析器；遍历差异是业务差异，不应与语法解析混在一起。
- 涉及代码: `pkg/build/depref.go`, `pkg/build/graph.go`, `pkg/build/subgraph.go`, `pkg/build/scheduler_resolve.go`。
- 修订（2026-11-16）: `resolveDep` 与 `resolveDirectDep` 合并为单遍 `resolveDepSpec`，统一校验 `pkg:target` 存在性；`build.AuditBuildGraph` 将原本在 `pkg/pipeline/graph_build.go` 与 `graph_rules.go` 中复刻的 0-target 透传展开、子包最短路径解析、`internal/` 可见性去重与环路检测统一收进 `pkg/build/graph.go`，并通过 `PkgBuildMeta.Unmaterialized` 直接供 `CheckExistingBuildBoundaries` 消费，删除 `CheckProjectDeps` 中伪造虚拟 `TargetVoid` 节点的二次构图（见 DD-36）。

## DD-23: 命令会话拥有环境意图，锁策略只有一个来源

- 状态: accepted
- 背景: `openProject` 直接读包级全局 `ephemeralSetFlags`/`lockedFlag`/`offlineFlag`/`configFlag` 与 `commandStorageLocks`；每个命令各自拼 `LockPolicy` 字面量，`BuildOptions.Locked/Offline` 与 `ctx.LockPolicy` 两套载体在 `prepareSources`/`newSourceStage`/`deps fetch` 中各有分支。
- 决策: `cmd/vmake/session.go` 的 `commandSession` 在 `PersistentPreRun` 捕获 `--set`/`--locked`/`--offline`/`--config` 与 storage 生命周期；`openProject` 只消费会话，不再直接读这些全局。`openProject` 在 `Require` 前把会话 flag 与调用方 policy 写入 `ctx.LockPolicy`，`RunBuild` 只消费 policy，不再做字段归一；`newSourceStage`/`prepareSources` 以 stage 的 `locked/offline`（由 policy 派生）为准，`prepareSources` 不再单独看 `opts.Locked`。
- 理由: 环境意图与锁策略是跨命令不变量，散落在命令与全局变量里会漏掉某个入口；会话对象让新增命令只需要一个入口。
- 涉及代码: `cmd/vmake/session.go`, `cmd/vmake/root.go`, `cmd/vmake/project.go`, `pkg/pipeline/build_phase.go`。

## DD-24: 锁策略只有 LockPolicy 一个载体

- 状态: accepted
- 背景: `RuntimeContext.IgnoreLock` 与 `LockPolicy.IgnoreAll` 表达同一件事；`BuildOptions.Locked/Offline` 与 `LockPolicy.Locked/Offline` 又是两套载体，`prepareSources` 单独看 `opts.Locked`，`newSourceStage` 做 OR，`deps fetch` 直接写 `src.locked`。
- 决策: 对外输入 `ResolveParams.IgnoreLock` 保留兼容，但只在 `NewContext` 翻译为 `LockPolicy.IgnoreAll`；`RuntimeContext` 不再有 `IgnoreLock`。`BuildOptions` 删除 `Locked/Offline`；`RunBuild` 不再做字段归一。`newSourceStage` 的 `locked/offline` 只从 `effectiveLockPolicy()` 派生，`prepareSources` 以 `src.locked` 为准。`openProject` 在覆盖调用方 policy 后重新应用 `IgnoreAll`。
- 理由: 锁策略是构建/`--locked`/`--offline`/deps 的共同输入；多一个载体就多一个优先级分支。
- 涉及代码: `pkg/pipeline/pipeline.go`, `pkg/pipeline/phases.go`, `pkg/pipeline/build_phase.go`, `cmd/vmake/project.go`, `cmd/vmake/build_cmd.go`, `cmd/vmake/rebuild.go`, `cmd/vmake/test_cmd.go`。

## DD-25: 阶段结果类型与单次提交

- 状态: accepted
- 背景: `Require`/`Configure`/`prepareBuild` 直接写 `RuntimeContext` 的解析/配置/准备字段，阶段之间共享可变 map，调用方无法区分"第几代"的 `DerivedOptions`/`AllOptions`，配置阶段中途失败还会留下半写完的状态。
- 决策: `pkg/pipeline/state_types.go` 保留 `Invocation`（alias）与 `Configuration`。`Require` 在结尾直接设置 `ctx.Resolver`/`ctx.DepGraph`（不维护镜像字段）；`Configure` 在 `RuntimeContext` 浅拷贝（`Config` 另做容器副本）上执行 `runConfigPhase`，成功后用 `applyConfiguration` 提交配置结果并写回 `Config`，失败不覆盖调用方字段；package 对象仍是共享状态，失败后由调用方丢弃上下文。`prepareBuild` 通过返回的 `buildPrelude` 传递 needed/raw/effective flags 与 hash，不再写 `ctx.preparation`。`RuntimeContext.Configuration()` 复制容器 map、slice 与 buffered flag slice，但 `*api.Option`/`*api.KConfigEntry` 定义对象仍按共享只读值处理，调用方不得修改。`prepareBuild` 的 derived-option 再计算显式视为 Configuration 的第二代，并在结束时刷新快照。
- 修订（2026-11-15）: `Resolution`/`Preparation`、`applyResolution`/`applyPreparation` 与两个 accessor 已删除——生产代码从未读取它们（仅测试引用），镜像与实际字段必然漂移；`prelude.go` 的自我 clone 一并删除。`Configuration` 保留为**读取时派生**的视图：`ctx.configuration` 快照字段、`snapshotConfiguration` 与 `applyConfiguration` 的 clone 均已删除，`Configuration()` 每次从当前字段克隆，因此芯片派生（`displayChipProfile`）不再需要“改字段后重新快照”。后续只剩字段私有化（155 处只读站点）。
- 理由: 阶段边界可审阅，读模型不可被调用方篡改；配置阶段具备事务性边界。完整替换 `RuntimeContext` 字段为嵌套值对象会破坏大量 cmd/测试复合字面量，因此保留字段作为兼容门面，由结果类型承担不变量。
- 涉及代码: `pkg/pipeline/state_types.go`, `pkg/pipeline/phases.go`, `pkg/pipeline/prelude.go`, `pkg/pipeline/pipeline.go`, `pkg/pipeline/run_build_e2e_test.go`。

## DD-26: 有效配置值只有一个实现，按用途暴露投影

- 状态: accepted
- 背景: “包看到的有效值”曾被多处分别推导：`PackageConfigValues`（构建上下文）、`packageConfigValuesWithGlobals`（OnApply，使用 raw config、无默认值与 platform）、`collectAllPkgOptions`（构建键材料）、cmd 的 `packageConfigValues`/`inspectPackageOptions`（inspect/query）以及 `build_report.effectiveGlobalValues`（report 复制 projectGlobalValues）。规则不同导致 OnApply 读到未解析的 `mode`/`toolchain` 且 `target_os`/`target_triple` 直接 fatal；inspect 需要手工对齐 build，历史上已有 8145d19、b0d92da 两次修补。
- 决策: `pkg/pipeline` 是有效配置值的唯一实现，并按用途暴露显式投影：`PackageConfigValues`（构建值：默认值 + 派生 + entry + 可见全局 + 包级 platform）、`DisplayPackageValues`（展示值：仅已声明选项，不合成 platform 键）、`collectAllPkgOptions`（构建键材料：entry + 非默认派生 + 可见全局，输出逐字节保持旧行为）、`applyGlobalValues`（OnApply 值：解析后的 mode/toolchain 与 target 默认值）、`ProjectGlobalValues`（项目全局值）。`Inspection` 携带展示投影（现经 `Inspection.Package(name)` 的 `PackageView.Values`/`PackageView.Platform` 暴露，见修订）；cmd 的 inspect/query/report 只消费投影，不再自行推导。inspect `packages[]` 只新增附加字段 `platform {targetOs, targetTriple}`，`options` 仍只含已声明选项。
- 理由: 四个消费者的规则必须一致但投影不同；把规则收进一个模块后，配置相关改动只改一处，inspect 不再需要手工对齐 build。构建键材料保持逐字节一致，避免已有 build 目录旋转。
- 涉及代码: `pkg/pipeline/config_values.go`, `pkg/pipeline/pipeline.go`, `pkg/pipeline/inspect.go`, `pkg/pipeline/phases.go`, `pkg/pipeline/keys.go`, `cmd/vmake/inspect_cmd.go`, `cmd/vmake/query_cmd.go`, `cmd/vmake/build_report.go`。
- 修订（2026-11-15）: `Inspection` 的六个 per-package map 已私有化（DD-31），展示投影改由 `PackageView` 携带；渲染层不再直接读取 map。

## DD-27: 脚本方法面由显式清单收口，分阶段隐藏宿主接线

- 状态: accepted（阶段 1、2、3 已落地）
- 背景: yaegi 注册类型即暴露其全部导出方法（含嵌入提升的方法与字段），`pkg/api/yaegi_symbols.go` 的包级 allowlist 只能约束包级名字。`pkg/api` 当前有 488 个类型-方法对，其中大量是宿主接线或未文档化方法，脚本可以误用，且新增导出方法不会被任何测试发现。
- 决策: 阶段 1 在 `pkg/api/script_methods.go` 建立两份清单：`scriptMethodAllowlist`（文档化或验收语料在用）与 `scriptMethodPending`（可见但未文档化/仅宿主使用）。`TestScriptMethodManifestMatchesVisibleSurface` 反射所有已注册类型（含提升方法），要求可见方法集合恰好等于两份清单的并集；新增/删除导出方法必须显式分类。阶段 2 把 pending 中的宿主接线移到不注册进 yaegi 的导出 binding 函数（`api.Bind*`，由 `TestYaegiSymbolsComplete` 的前缀规则排除），保持 `*api.Package` 与回调签名不变；当前 allowlist 442 对、pending 0 对。阶段 3 重整嵌入：`ConfigAccessor` 的 `CfgVals`/`Options` 与 `PackageMeta` 的 `Repo`/`Name` 已改为非导出字段，宿主通过 `BindCfgVals`/`BindOptions`/`BindSetCfgVals`/`BindSetOptions`/`BindPackageName`/`BindPackageRepo` 访问；`TargetRegistry`/`InstallItemHolder` 的字段本就非导出，只剩 allowlist 中的方法被提升。验收语料 = vmake `test_data/**`、`official_repo/**`、docs/skill Go 块 + hl-demo / hl-mcu-sdk 的 `build.go`；语料在用或文档化的方法保留。阶段 1 不改变运行时行为。
- 理由: 方法级契约不能靠包级 allowlist 或文档自觉；先建立可失败的清单，再分阶段迁移，避免一次性重写脚本契约。pending 清单就是阶段 2/3 的工作队列。
- 涉及代码: `pkg/api/script_methods.go`, `pkg/api/script_methods_test.go`, `pkg/api/yaegi_symbols.go`, `pkg/api/accessor.go`, `pkg/api/package.go`, `pkg/api/context.go`, `pkg/api/target.go`。

## DD-28: 测试缝与巡检前导的边界

- 状态: accepted
- 背景: 架构复盘的 8 个候选方向里有两条收尾项没有可以零风险落地的形态。(1) 测试侧：`pkg/pipeline` 的 `newBuildPhaseState` 曾手工拼装 `configStage`/`declareStage` 并只跑 `collectAllPkgOptions`，复刻了 `prepareConfig` 的一半；现在它改为调用真实 `prepareConfig`，剩余部分只是"在构造后往图里加包再刷新目录"的脚手架。把 8 个测试文件全部迁到 `stageFixture` 的收益是风格统一，代价是大幅改写既有断言。(2) 巡检侧：`inspectionRequest` 的 `onError` 回调（把 `*inspectionStageError` 的映射收进前导）会把前导与退出码耦合，`config_files.go` 的 `silenceStdout/silenceStderr` 与 `inspectionScope` 的"日志级静音"语义不同，补全路径又受 tty 下 `Fscanln` 阻塞约束。
- 决策: 保留 `newBuildPhaseState` 作为测试专用适配器(它已调用真实 `prepareConfig`，不再复刻规则)；不为巡检前导增加 `onError`，`config check` 不并入 `openInspection`，补全路径不并入前导。作为交换，新增 `cmd/vmake/inspect_preamble_test.go` 钉住这块策略：`inspect` stdout 必须是纯 JSON、`query` 保留进程内打印但静音子进程、blocked write 在 `inspect` 诊断与 `check-symbols` findings 中的呈现、以及 `OnConfig` panic 在 `inspect`/`query targets`/`check-symbols`/`deps graph` 的退出码与信封。
- 理由: 把差异搬进共享前导只减少几行重复，却让前导承担退出码语义并改变 `config check` 的可观察输出；测试脚手架不是生产规则，保留它比大规模改写既有断言更稳。行为由测试而不是由结构保证。
- 涉及代码: `pkg/pipeline/state_test_helpers_test.go`, `cmd/vmake/inspect_session.go`, `cmd/vmake/config_files.go`, `cmd/vmake/inspect_preamble_test.go`。

## DD-29: 依赖图只有一个答案面

- 状态: accepted
- 背景: `inspect` 与 `deps graph` 曾各自推导包边：`inspect` 用 `inspectGraph` + `mergeInspectTargetEdges`（共约 128 行）合并 require/子图/target 边，`deps graph` 用 `BuildUnifiedGraph`；两条命令对同一个项目给出不同边集。图构造还承担了 target 声明，导致 `deps why` 对非 needed 包用 nil toolchain 再声明一次并丢弃 blocked write。
- 决策: `BuildUnifiedGraph` 是唯一构造器，`GraphOptions{IncludeAll, DeclareTargets}` 选择范围与是否执行 OnBuild(声明结果缓存在图里，`DeclaredTargets`/`BuildContext` 读取)；`GraphFacts` 是稳定答案面(包/目标/边/roots/包依赖/issues 的副本)，`inspect`/`deps graph`/`deps why`/命令补全只消费 `GraphFacts`。inspect 的诊断与 `deps graph` 的 warning 只对 `facts.Needed` 内的包报告；`deps status` 的版本投影改用 `LockQuery.Decide` 并保留"commit pin 只显示 commit"这一展示规则。
- 理由: 同一个问题只有一个实现，两个命令的边集在 hl-demo 上逐字节一致(221 条)；target 声明跟随图构造，`deps why` 不再重复声明；答案面与构造状态分离后，渲染器无法依赖内部 map。
- 涉及代码: `pkg/pipeline/graph_types.go`, `pkg/pipeline/graph_build.go`, `pkg/pipeline/graph_query.go`, `pkg/pipeline/graph_check.go`, `pkg/pipeline/deps.go`, `cmd/vmake/deps_graph_cmd.go`, `cmd/vmake/inspect_cmd.go`。
- 修订（2026-11-15）: `deps why` 对**不在活跃根集合**内的包仍会自行调用 `DeclareTargets` 探测目标（图只声明 needed 包）；此时 inspection 对过滤掉的包不解析 toolchain，探测可能带 nil toolchain。这是答案面之外的唯一探测点，注释与本节保持一致，不再声称"复用真实 toolchain"。

## DD-30: 一个包布局，事实与目录各有一个推导

- 状态: accepted
- 背景: 包布局的构建键材料曾被构建阶段(fetch 状态、远端 commit)和 inspect(lock、native 版本)各自推导；`ResolveAllPackageDirs`(包根目录)与 `workspacePackageDirs`(链接/落盘树)也是两条独立遍历；`PackageLayout`→`PkgInfo` 在 scheduler、header 审计、inspect、check-symbols 各有一份转换。
- 决策: `pipeline.LayoutFacts`(`Version`/`Commit`/`PatchHash`/`SourceLink`/`FlagsHash`)是全部构建键材料，构建阶段与 inspect 各自适配来源但必须产出同一值；`PackageLayout.PkgInfo()` 是唯一 layout→PkgInfo 转换(not-ready 布局产出无 BuildDir/BuildKey 的条目)；`SourceTree`/`packageSourceTrees` 是包源位置的唯一推导，`packageSourceDirs`(包根)与 `workspacePackageDirs`(链接/落盘树)是它的投影。键格式未改，`layoutFormatVersion` 未 bump。
- 理由: 事实与目录各自只有一个推导，任何适配器漏字段都会被测试(`TestLayoutFactsCarryAllKeyMaterial`、`TestSourceTreeProjections`)抓住；不轮转 build key 意味着已有构建目录继续有效。
- 涉及代码: `pkg/pipeline/keys.go`, `pkg/pipeline/layout.go`, `pkg/pipeline/inspect.go`, `pkg/pipeline/build_job.go`, `pkg/build/key.go`, `pkg/build/scheduler.go`, `pkg/build/header_check.go`。
- 修订（2026-11-15）: 构建阶段的远端布局改用 `packageLocation` 取 `Owner`/`Member`/`PackageRoot`（link 覆盖），只保留"本次 fetch 实际创建的树根"（`remote.trees`）作为 `PkgRoot` 的覆盖，回退到 `loc.OwnerTreeRoot`；这样两个适配器共享同一套成员/链接推导，同时不改变已物化树的输出目录。`compile_commands.AddCommand`（第二套编译命令推导）已删除，写入口只剩 `AddSpec`。

## DD-31: 配置状态全面收口

- 状态: accepted
- 背景: `RuntimeContext` 上的 8 个配置字段（`AllOptions`/`AllKConfigs`/`ChipProfiles`/`ChipProfile`/`GlobalOptions`/`DerivedOptions`/`BufferedGlobalFlags`/`GlobalMacroDefines`）曾可被任意包读写，"已提交、只读"只是约定。阶段写模型要求把它们收进访问器，使不可写成为类型事实。
- 决策: 全部 8 个字段私有化（`allOptions`/`allKConfigs`/`chipProfiles`/`chipProfile`/`globalOptions`/`derivedOptions`/`bufferedGlobalFlags`/`globalMacroDefines`），跨包读取走返回副本的访问器（`AllOptions()`/`PackageOptions(pkg)`/`KConfigs()`/`ChipProfiles()`/`GlobalOptions()`/`DerivedOptions()`/`GlobalDefines()`）；`applyConfiguration` 仍是唯一写入口。反射守卫 `TestRuntimeContextHidesConfigurationState` 覆盖全部 8 个字段。
- 修订（2026-11-16）: 随着命令级选项解析与变更收进 `pkg/pipeline/config_mutate.go`（`ResolveSetPackageName`/`ResolveSetPackageOption`/`MutateConfig`），`AllOptions` 的历史例外被正式消除并私有化为 `allOptions`。
- 涉及代码: `pkg/pipeline/pipeline.go`, `pkg/pipeline/state_types.go`, `pkg/pipeline/state_guard_test.go`, `pkg/pipeline/config_mutate.go`, `pkg/pipeline/chip.go`, `cmd/vmake/config.go`, `cmd/vmake/query_cmd.go`, `cmd/vmake/build_install.go`, `cmd/vmake/clean.go`, `cmd/vmake/inspect_cmd.go`。

## DD-32: `--locked` 读原始 lock 条目，float 参与 sync

- 状态: accepted
- 背景: `--locked` 的校验与 `deps sync/update` 的"要触碰哪些包"曾被当作版本解析问题，试图直接复用 `LockQuery.LockEntry`（它按 `IgnoredFor` 隐藏被 float/target 覆盖的条目）。但两者问的是不同问题：解析问"该用哪个版本"，校验问"锁是否仍反映这次构建"。
- 决策: `PinLockMismatch`/`LockEntryProblem` 读 `rawLockEntry`（绕过 `IgnoredFor`），因此 target pin、float、`--ignore-lock` 的包仍会与 lock 比较；`--locked` 下 target pin 与锁不一致会报错。`NeedsSync` 对 float 包返回 true：float 的版本故意不可复现，lock 必须跟随它更新；target pin 同样始终触碰。版本解析仍走 `LockEntry`（`IgnoredFor` 优先），两条路径共享同一个 `LockQuery` 与 `LockProblem` 文案。
- 理由: 若校验也走 `IgnoredFor`，`--locked` 会静默接受"锁定值与将要构建的值不同"的包；若 sync 跳过 float，锁会长期滞后于实际解析结果。两条语义都写在 `decision.go` 的注释里，并由 `TestLockQueryPinLockMismatch`/`TestLockQueryNeedsSync`/`TestVerifyLockBeforePreparePinMismatch` 钉住。
- 涉及代码: `pkg/resolver/decision.go`, `pkg/resolver/decision_test.go`, `pkg/pipeline/stage_source.go`, `pkg/resolver/resolver.go`, `pkg/pipeline/deps.go`。

## DD-33: 本地包重名是硬错误

- 状态: superseded by [ADR-0001](adr/0001-separate-module-containers-from-packages.md)（VMake 2.0 本地包路径即身份 `//<rel/path>`，彻底消除裸名重名与目录扫描）
- 背景: 本地项目没有子包语义，`Scan` 把任意深度的嵌套 `build.go` 收为顶层包，包名取目录 basename。两个不同目录名相同时（例如 `app/net/build.go` 与 `lib/net/build.go`），旧实现保留先遇到的、静默丢弃另一个。
- 决策: 重名返回错误，错误信息给出两个冲突的 `build.go` 路径；`ScanSubPackages` 的远程子包全名不受影响。
- 理由: 静默丢弃会产生无声的错误构建：操作者会报告成功，而某个包从未被编译，这违反 agent-first 的验收前提（见 `docs/GOALS.md`）。真正的本地子包语义仍是破坏性变更，未实施。
- 涉及代码: `pkg/buildscript/scanner.go` `Scan`, `pkg/buildscript/scanner_test.go`。

## DD-34: 1.x 内脚本 API 与 CLI 只增不改

- 状态: superseded at VMake 2.0 by [DD-56](#dd-56-vmake-20-五阶段脚本契约收口正名单符号门禁与-1x-冻结退役) and [ADR-0017](adr/0017-v2-closed-loop-script-contract-and-positive-allowlist.md)（1.x 周期内的只增不改冻结已完成历史使命并在 2.0 架构收口时正式退役）
- 背景: 一次 API 重塑（`fd7aa64`）删除了 `SetConfigFiles`，并把 `AddGlobalCFlags`/`AddGlobalCxxFlags` 从 `...string` 改为 `...any`。真实固件工程 hk-mcu-sdk（`4e7862a`）没有改动任何脚本，升级后依次在 py32f539 报 `undefined selector: SetConfigFiles`、在 lvgl 报 `reflect: CallSlice using []string as type []interface {}`，lwip 还有同类的旧展开。三次失败信息都指向库内部，而不是"这个 API 已删除/已改签名"。
- 决策: 1.x 内脚本 API 与 CLI 只增不改：不删除、不改现有语义；需要变更时先新增，旧的保留并标注弃用；移除只发生在 2.0。这是内部规则，公开兼容承诺等第一个外部采用者出现后再升格（见 `docs/GOALS.md`）。
- 理由: 采用者的构建脚本会比二进制活得久；没有弃用期的修改会把"一次成功"的失败归因变成噪声——操作者会先去修错误的层。内部约束的成本接近零：脚本面已是显式 allowlist，并由测试锁死。
- 涉及代码: `pkg/api/yaegi_symbols.go`, `pkg/api/script_methods.go`, `AGENTS.md`, `docs/GOALS.md`。

## DD-35: 技能安装记录版本与内容摘要

- 状态: accepted
- 背景: 技能文档是嵌入二进制的副本，`vmake skill install` 把它写到 `~/.agents/skills/vmake/`。升级二进制后若没重装，agent 会继续按旧文档工作；M0 排查时本机就同时存在旧二进制和旧技能副本，而两者都不会主动报错。
- 决策: `vmake skill install` 在安装目录写 `.vmake-skill.json`（`schemaVersion` 1，含 `version`/`commit`/`buildDate`/`skillDigest`/`installedAt`）；`skillDigest` 是嵌入技能 `.md` 内容的 sha256，排除安装时生成的 `references/cli.md`。`vmake doctor` 仅在 `SKILL.md` 存在时检查：记录缺失/无效或摘要不符报 error 并提示重跑 `vmake skill install`；摘要一致时输出一条 ok；技能未安装不报告。
- 理由: agent 的行为由已安装文档定义，陈旧副本会静默改变结果，因此必须能被命令发现（见 `docs/GOALS.md` 的接口约束）。比较内容摘要而不只是版本，能覆盖同一版本/commit 下重建出的不同技能文本（dirty worktree），这正是技能循环的日常场景；未安装技能是合法状态，不能报 error。
- 涉及代码: `cmd/vmake/skill_cmd.go`, `cmd/vmake/doctor_cmd.go`, `cmd/vmake/skill_cmd_test.go`, `cmd/vmake/skills/vmake/SKILL.md`, `cmd/vmake/skills/vmake/references/platforms.md`, `docs/AI_INSTALL_GUIDE.md`。

## DD-36: 深化模块边界——统一图展开、无头配置编辑器、构建后生命周期与独立报告/包目录

- 状态: accepted
- 背景: `cmd/vmake/` 曾聚集了大量领域编排与状态转换逻辑：(1) `pkg/build.NewBuildGraph` 与 `pkg/pipeline.BuildUnifiedGraph` 各自实现了一套目标/包边展开，且 `CheckProjectDeps` 为绕过未物化包在内存中伪造 `TargetVoid` 再二次构图；(2) `pkg/tui.Model`、`cmd/vmake/config.go`、`cmd/vmake/project.go` 与 `pkg/pipeline` 各自维护选项默认值/芯片联动/稀疏持久化与 `-s` 覆盖校验（且临时 `-s` 漏检了 `@local` 的 `internal/` 可见性）；(3) `OnInstall`/`OnClean`/安装清单（`install/manifest.json`）/测试执行（`vmake test`）散落在 `cmd/vmake/`，其中 `OnInstall`/`OnClean` 未经过 `visibleGlobalOptionsFor` 过滤，`vmake manifest checkout` 对本地 `SetGit` 包直接对宿主工程仓库执行 `git checkout`；(4) 构建报告（`vmake-build.json`/`vmake-test.json`）与包目录（`pkg search`/`pkg show`）绑在 `package main` 内，`loadPkgShow` 对未链接缓存的 native 包误传了 `mgr.Path(repoName)`。
- 决策:
  1. **统一图展开引擎（`pkg/build/graph.go`）**：保留严格模式的 `NewBuildGraph` 并新增审计模式的 `AuditBuildGraph(targets, pkgMeta, opts ...GraphAuditOptions)`，通过 `PkgBuildMeta.Unmaterialized` 容忍未物化包并填充 `DeclaredDepPkgs`，`CheckProjectDeps` 直接将 `g.buildGraph` 传给 `CheckExistingBuildBoundaries`；修复 `CollectSubGraphPackages` 中 `meta.Deps` 的子包短名解析。
  2. **无头配置编辑器与统一变更入口（`pkg/config` + `pkg/pipeline` + `pkg/api`）**：`pkg/config` 提供无 BubbleTea 依赖的 `*config.Editor`、`CommitSnapshot`、`SetOption`/`UnsetOption`/`ParseSetFlag`/`ParseUnsetFlag`/`CoerceOptionValue`；`pkg/tui.Model` 委托给 `*config.Editor`；`pkg/api` 提供宿主专用的 `BindEnsureKConfigPreset` 与 `BindChipTargetsApply`；`pkg/pipeline.MutateConfig` 统一持久与临时 `-s`/`-u` 变更并一致执行 `@local` `internal/` 可见性检查。
  3. **构建后生命周期下沉（`pkg/pipeline`）**：`RunInstall`/`ValidateInstallPrefix`、`LoadInstallManifest`/`WriteManifest`/`PinManifestRemotes`/`ImportManifestIntoLock`/`CheckoutManifest`/`CheckoutManifestLocals`/`CheckoutManifestLocalEntry`/`CheckoutManifestRemoteEntry`（只读加载本地 `build.go` 识别 `SetGit` 并物化托管源树）、`RunClean`/`CleanPackagesInspection`/`ExecuteCleanHooks`（统一使用 `visibleGlobalOptionsFor`）与 `ValidateTestProject`/`RunAllTests` 全部收归 `pkg/pipeline`。
  4. **独立构建报告（`pkg/buildreport`）与包目录（`pkg/catalog`）**：`pkg/buildreport` 承接 schemaVersion 2 的 `vmake-build.json`/`vmake-test.json` 与 GNU/脚本诊断提取（显式传入 `configSelector`）；`pkg/catalog` 承接只读包目录检索与展示，通过 `BuildPackageSource` 统一 registry/native 脚本源构造并修复缓存 native 包的根目录；`doctor` 的首选工具链探测改走 `openProject` + `inspectionScope`。
  5. **Git 传输内缝（`pkg/repo`）**：在 `SourceManager` 内部引入未导出的 `gitTransport` 函数回调结构体（默认 CLI 回调 + 故障注入测试回调），将版本/缓存解析（`resolveTargetRevision`）与工作树检出（`materialize`）解耦，保持 `SourceManager` 导出 API 不变。
- 修订（2026-11-24）: 两个构造器的**节点数据**已实测等价（同一 targets 下 `Nodes`、`Deps`/`DirectDeps`/`DeclaredDepPkgs`、`Order` 全部相同），由 `pkg/build/graph_equivalence_test.go:TestStrictAndAuditAgreeOnNodes` 钉住。但两者的**错误契约不可互相投影**，因此不合并遍历：严格模式返回首个解析错误（`dependency not found: <dep>`、`resolvePackageRef` 的 `circular dependency detected`，`pkg:target` 缺失时带 `subPackageHint`），审计模式输出 issue 文案（`(from <target>)`/`(resolved: <target>)`，target 缺失时还会多报一个包环，包环的 reason 文案也不同）。共享部分已收敛为 `declaredTargetDeps`（`UseRequires` 展开）、`visibilityPathFor`/`checkInternalVisibility` 与 `packageCycleError`；严格模式继续校验声明边（raw target deps、`OnRequire` meta deps、subgraphs），审计模式继续报告展开边。
- 涉及代码: `pkg/build/graph.go`, `pkg/build/subgraph.go`, `pkg/config/editor.go`, `pkg/config/store.go`, `pkg/tui/model.go`, `pkg/tui/app.go`, `pkg/api/bind.go`, `pkg/pipeline/config_mutate.go`, `pkg/pipeline/install.go`, `pkg/pipeline/manifest.go`, `pkg/pipeline/clean.go`, `pkg/pipeline/test_runner.go`, `pkg/buildreport/`, `pkg/catalog/`, `pkg/repo/source.go`, `cmd/vmake/`。

## DD-37: 构建目录名是身份摘要的短投影

- 状态: accepted
- 背景: 远程包输出目录曾为 `out/<sha256(member)>/<buildKey>`，两级各 64 位十六进制、共 129 字符。CMake 在构建目录内还会生成 60–90 字符的 try_compile/install 子路径，Windows 的 250/260 字符上限会被突破，而且失败发生在最深的叶子文件上，离决定目录的地方很远。
- 决策: 目录名与身份分离。完整 `BuildKey` 仍是身份（`PackageLayout.BuildKey`、`vmake inspect`），目录名只取前 16 位十六进制（`build.KeyDir`，64 bit）；member 目录改为可移植短名（`build.MemberDir`：空 member 为 `root`，其余清洗路径分隔符与 Windows 非法字符、截断 24 字符并追加 `sha256(member)[:16]` 保证唯一）。`pkg/pipeline.layoutFor` 对本地包用 `build.BuildPath`、对远程包用 `build.MemberDir`/`build.KeyDir` 生成目录，`build.PkgInfo.EffectiveBuildDir`/`OutputPath` 复用同一组投影，`PackageLayout` 仍是目录的唯一来源。构建目录内部同样是投影：`build/object/<objDir>`（`sha256(target, 源码相对路径)`）、`state/<name>.link.json` 和 `state/rsp/rsp-<sha256[:16]>.rsp`（Windows GNU 参数缓存）的文件名取摘要前 16 位（`build.digestDir`），对象文件名仍保留源码 basename。不 bump `layoutFormatVersion`（身份未变），旧目录由 `vmake clean --all` 回收；Windows 路径预算由 `TestRemoteLayoutFitsWindowsPathBudget` 钉住。
- 理由: 构建目录名只需要在同一个 `out/` 下唯一，不需要可校验；把 129 字符的身份编码从路径里拿掉，CMake、链接器和 install 步骤都重新拿到足够余量，而所有调用方无需改动。保留完整键作为身份，避免轮换目录的同时破坏 inspect/lock 的推导。
- 涉及代码: `pkg/build/paths.go`, `pkg/build/key.go`, `pkg/build/scheduler_resolve.go`, `pkg/build/signature.go`, `pkg/build/response.go`, `pkg/build/args.go`, `pkg/build/command_paths.go`, `pkg/pipeline/layout.go`, `pkg/build/paths_test.go`, `pkg/build/scheduler_test.go`, `pkg/pipeline/layout_test.go`, `docs/VMAKE_HOME.md`。

## DD-38: 增量动作的产物与构建链输入按 stat 身份校验

- 状态: accepted
- 背景: 每个 up-to-date 检查都会把动作记录里的所有输入和产物整份重读做 SHA-256：100 TU、每 TU 1MB object 的原生 target，no-op 构建 90.6ms 中有约 70ms 花在重读 object 与归档；100MB 产物在 Linux 上约 133ms（Go SHA-NI 约 1.5GB/s），Windows 叠加 Defender 扫描后按倍数放大。链接动作还会把该 target 的全部 object 当输入再哈希一次；CMake wrapper 的 prebuilt 库同理。这是“Windows 增量构建慢，CMake 第三方包尤其明显”的主要 vmake 侧来源。
- 决策: `fileState` 增加 `Size`/`ModTime`；`plannedAction` 增加 `StatInputs`（链接动作的 object、`DepArtifacts`，以及位于本包 build/install 目录内的 prebuilt 源）。动作记录中用户输入（源文件、头文件、脚本、`AddPostLinkDeps`、仓库内 vendored prebuilt）继续按内容哈希；`plannedAction.StatInputs` 与动作输出（object、`.d`、归档/ELF、post-link 产物）只比较 size/mtime/mode，不再读取内容。`publishTarget` 在目标动作 up-to-date 且暂存副本已存在时跳过内容对比；动作记录保存后的 output 缓存失效保留。`actionRecordVersion` 提升为 4，旧记录一次性失效重建。同一构建内重复出现的路径只解析一次：`pathCanonCache.realPath` 缓存 header 的真实路径，`internal/cmake` 的 cmake 可执行文件摘要按 stat 身份缓存，`CMakeBuild`/`CMakeInstall` 只解析路径，configure 写 stamp 复用同一路径不再读取二进制。
- 理由: 产物由 vmake 自己产生，外部改写必然改变 size 或 mtime；用 stat 身份判断缺失/改写足以保持正确性，校验成本从“与产物总大小成正比”降为每文件一次 stat。用户文件保留内容哈希，仍能发现同尺寸同 mtime 的内容替换。
- 取舍: 产物与构建链输入若被同尺寸且同 mtime 地替换不会被发现（与现有 `fileHashCache` 在单次构建内的跳过同级别）；`touch` 产物会保守触发重建；v4 升级后的第一次构建是全量重建。实测 no-op（Linux）：50×1MB object 90.6ms → 22.9ms，100 TU 原生 target 35.1ms → 27.0ms，缓存 CMake configure 44.3ms → 30.7ms。
- 涉及代码: `pkg/build/signature.go`, `pkg/build/action_plan.go`, `pkg/build/link_action.go`, `pkg/build/header_check.go`, `internal/cmake/incremental.go`, `internal/cmake/engine.go`, `AGENTS.md`, `docs/ARCHITECTURE.md`, `docs/WINDOWS_VALIDATION.md`, `test_windows/bench_build.py`。

## DD-39: 项目模型只有一个载体，`inspect`/`query` 只做编码

- 状态: accepted
- 背景: `cmd/vmake` 把 `inspect` 的 JSON 文档当内部模型用：`buildInspectData` 用 124 行造出 75 个字段，而 `query`/`query targets` 只读其中 4 个；源码目录回退、包类型、远端版本/commit、选项类型投影、目标事实（output/installPath/deps/installs）、诊断文案在 `cmd` 与 `pkg/pipeline` 之间各写一遍，`inspectSourceReference` 还重编码了 `resolver.LockQuery` 的优先级；DD-26/DD-31 留下的 `PackageView` 投影只有一个消费者。结果是理解"项目模型里有什么"必须同时在两个包里读。
- 决策:
  1. `pkg/pipeline.Inspection` 是项目模型的唯一载体，事实在构造时一次算好：信封事实（`Root`/`ConfigFile`/`ConfigSHA256`/`CompileDatabase`/`BuildReport`/`TestReport`/`InstallPrefix`/`InstallManifest` 及三个 `*Present`、`Overrides`）、每包 `PackageFacts`、`Diagnostics`、`PackageTargets`、`PackageInstalls`。新增 `Packages()`（按名排序，`docs/INSPECT.md` 的契约）、`Order()`（resolver 顺序，树渲染用）、`Facts`/`Diagnostics`/`Targets`/`Installs`/`GraphRoots`/`GraphEdges`/`PackageDeps`/`GraphError`/`GlobalOptionDefs`，以及 `PackageView.OptionValues(profile)`/`OptionDefs()`/`SourceDir()`。每包事实与诊断只在 `InspectOptions.Facts` 置位时计算：`inspect`/`query`/`query targets` 与 `check-symbols` 通过巡检前导打开该位（`check-symbols` 需要用 `TargetFacts.OutputPath`，而声明目标本来就是它的原有开销），`clean`、`deps *` 保持不计算。
  2. 统一图仍由命令层构图，`AttachGraph(ctx, graph, err)` 用 `graph.Facts()` 快照答案面（DD-29）并据 `BuildContext` 算出目标事实后，模型只保留 `GraphFacts`，不保留 `*UnifiedGraph`。`BuildUnifiedGraph` 没有自带 `scriptcall.Recover`，把它挪进 `InspectWithOptions` 的 recover 作用域会把 panic 从"命令层诊断"变成 `inspectionStageError`，改变 `status` 与退出码；构图失败仍按原位映射为 `VMAKE_E_INSPECT` 诊断。
  3. `cmd/vmake` 只保留图挂载与编码：`attachInspectionGraph` = 构图 + `AttachGraph`，`buildInspectData` = 它 + `encodeInspect`，`encodeInspect` 只读模型、不再接触 `RuntimeContext`；`query`/`query targets` 直接读模型访问器渲染（不再构造 inspect JSON 后回读）。`PackageFacts.Deps` 保留 resolver 声明顺序（`query` 树按它渲染），JSON 的 `deps` 由编码器排序；`Inspection.PackageDeps` 是图派生边表。字段名与 `omitempty` 仍归 `cmd`（`docs/INSPECT.md` 是它要满足的契约）。
  4. 选项值投影只有一处实现：`pkg/pipeline.OptionProjection.Project(profile)`，两档 `OptionProfileInspect`/`OptionProfileQuery` 逐条固化既有差异（缺值跳过、全局项过滤、`MergeGlobals`、默认值填充、排序、保留类型 vs 拍平文本）。Query 档先克隆值/定义两张 map，因为 `api.ConfigAccessor.MergeGlobals` 会就地改写它们。
- 理由: 同一概念只有一个载体，渲染器不再重算事实；新增一个模型字段只改编码器；`inspect` 输出逐字节不变——`01_simple_c`、`02_with_config`、`03_multi_target`、`05_conditional`、`15_subgraph_siblings`、`18_config_header`、`19_config_defines`、`20_config_propagate`、`21_root_package` 共 9 个 fixture 实测 stdout、stderr、退出码一致。
  5. 版本/commit 的**优先级**改由 `resolver.LockQuery`（`Decide`/`LockEntry`）承担，展示映射（`0.0.0-local`、pin 只显示版本）留在 `pkg/pipeline`；实测输出逐字节不变。
- 非目标: `packages[].version`/`commit` 的取值与缺失源码告警里的版本预测保持原样到 2.0。`docs/INSPECT.md:288` 把它定义为 "project pin, lockfile, or native selection"，`inspectRemoteMetadata` 正是这个规则；改用 `LockQuery.Decide` 会改变已文档化字段的取值，DD-34 在 1.x 内禁止改语义。缺失源码告警里的版本预测（`sourceReference`）同理不动，其文案被三处测试钉住。
- 涉及代码: `pkg/pipeline/inspect.go`, `pkg/pipeline/inspect_model.go`, `pkg/pipeline/option_values.go`, `cmd/vmake/inspect_cmd.go`, `cmd/vmake/inspect_session.go`, `cmd/vmake/query_cmd.go`, `cmd/vmake/inspect_cmd_test.go`, `docs/INSPECT.md`, `GLOSSARY.md`。

## DD-40: 第二轮架构深化——命令层缝合面、单一投影、静音与前导、转发层收口

- 状态: accepted
- 背景: DD-36/DD-39 之后，`cmd/vmake` 仍是唯一没有进程内缝合面的包：279 个 Test 里有 211 处子进程调用（21 个文件、5 个助手 + 8 处直接 `os.Executable()`），52 处测试直接写包级 flag 全局，包级可变全局 111 个（49 个 `*cobra.Command` 单例 + 38 个 pflag 目标 + 24 个其他），20 个 `func init()` 在调用前就把树和 `vmakeDir` 烤死。同时 `Execute()` 的两个清理不是 defer，12 个 `os.Exit` 位置全部跳过它们与 45 处生产 defer 中的任意一个；而 `flock.acquire` 每 25ms 重试且无超时，所以同一进程内泄漏一次锁就会永久阻塞。除命令层外，还有三处"同一事实两个投影"（放置、错误 kind、来源词表）、一处"同一件事五个机制"（静音）、一处"同一问题三个答案"（巡检前导），以及 DD-36 推进 pipeline 后留在 cmd 的 27 个单调用转发层（12 个零生产调用点，其中 2 个是死代码）。
- 决策:
  1. **命令层拥有可测试的缝合面（`cmd/vmake` 内，不新建包）**：`resetCommandTree`（递归 `ResetFlags` + `ResetCommands`）加 `installCommands()` 每次调用重建整棵树，`run(argv []string, stdout, stderr io.Writer, env runEnv) int` 返回退出码，`Execute()` 缩成把 `os.Args`/`os.Stdout`/`os.Stderr` 接上去的唯一适配器。重建树同时重置 38 个 pflag 全局（pflag 在注册时把默认值写回指针）与 argv/`Changed` 位/`commandCalledAs`/`ctx` 五项 cobra 树状态。致命路径改 panic `*exitError`，在 `run()` 边界 recover：108 个调用点一行不改，且 Go 的展开让 45 处 defer 真正执行。`internal/scriptcall.Recover` 对标记接口 `VmakeExitCode() int` 重新 panic（方法名刻意不用 `ExitCode()`，否则 `*exec.ExitError` 会被误判）；`withReport` 一类"展开时写状态"的 defer 必须先记失败再重新 panic，否则 panic 展开时命名返回值 `err` 仍是 nil，构建报告会写成 `succeeded`。过程级状态在 `run()` 入口复位（`cachedProjectDir`/`activeCommandSession`/`extensionRepoLocks`），`vmakeDir` 改由 `runEnv` 传入。注册幂等（全局 flag 去重、重复注册 toolchain 不报错、插件命令去重）是这一步的组成部分，因为它本身是 `ext update` 后重载插件的潜伏 bug。生产侧（1a）与测试翻面（1b）分两次合并，后者只动测试。`run()` 返回前关闭并置空 `activeCommandSession`；参数校验包装由 `wrapCommandArgs`/`unwrapCommandArgs` 成对完成——原始 `Args` 存进 map，`prepareRoot` 每轮先还原再重包，map 不随调用次数增长（cobra 的 `commandCalledAs` 是未导出字段，包外无法重置，它只由本次 `Execute` 的 `Find` 写入，跨轮观察不到残留）。
  2. **一个放置值**：`build.PlacementFor` 唯一定义制品位置；解析阶段不再自行推导 `OutputPath`，PE 导入库规则（`<dll>.a`）也不再在 `scheduler_resolve.go` 内联——内联副本多出的 `Prebuilt() == ""` guard 归位到 `PlacementFor`，顺带修掉"预编译 shared 目标被报出不存在的 `ImportLib`"。不走 `targetOutcome`（另一张卡）。解析阶段取依赖制品时直接用 `placement.StageLibDir`，不再自行拼 `InstallDir/lib`。
  3. **一个静音模块（`internal/quiet`）**：`Probe`/`ProbeSilent`/`Script` 三个意图，加单杠杆原语 `ProbeScope(quietLog, quietExec)`（按 flag 动态静音）与 `LogQuiet()`（deps 系列的 `--json` 静音）；每个都返回幂等 restore，并记住进入前的值，嵌套作用域不会连带关掉外层。杠杆不合并成一个 sink：子进程继承 fd 1，交换 Go 的 `os.Stdout` 拦不住，`internal/exec.SetQuiet` 必须独立存在。修订（2026-12-06，ADR-0009）: 脚本只读杠杆 `quiet.ReadOnly`/`ReadOnly()` 随 `OnBuild` 纯声明化删除。
  4. **巡检前导一个答案**：`openDepsInspection`/`runDepsInspection` 收薄成 `openInspection` 的调用者；`deps graph|why` 走 `attachInspectionGraphOptions`；`deps graph` 的 render 只读 `inspection.GraphFacts()`，不再持有 `*UnifiedGraph`。**`deps why` 仍收图**——`WhyTarget` 需要 `declaredTargets`、`TargetDeps` 和 `inspection.Package()` 视图，这三样都不在 DD-39 保留的答案面里，硬塞进去等于把图重新塞回模型。补全复用 `openDepsInspection` 与同一挂载，不新增 output intent 参数。
  5. **错误 kind 类型化**：`pkg/build` 定义 kind 常量与 `ResolveError{Kind}`（`GraphIssue` 本就是 `build` 的类型，审计路径已在同一包产出 kind 字符串），`pkg/buildscript` 增加 `ErrNoEntryPoint`，`pkg/pipeline` 只做一次 `issueFor` 映射；删掉 `cmd/vmake` 对错误文案的 `strings.Contains` 分类与对 `"yaegi lookup Main"` 的嗅探。`GraphIssue.Kind` 仍是 `string`。内部可见性错误由 `pkgvis` 产出 `*pkgvis.InternalUseError`（报文不变），`IssueFor` 用 `errors.As` 认它，因此 Require 路径上未经 `build` 包装的裸错误仍得到 `internal-visibility`。
  6. **包来源类型一个所有者**：三值 kind 移入 `pkg/resolver`（拥有 `PackageNode` 及其判定，且不依赖 pipeline），`String()` 给 `local|native|registry`，`GitCompatName()` 给 `git|native|registry`。`local` 已是文档化取值，`git` 未文档化但不改（DD-34 精神：机器可读输出不静默改值），改值留给 2.0。`GLOSSARY.md` 增"包来源类型"。
  7. **收掉转发层**：删除 27 个单调用转发（其中 12 个零生产调用点，1 个是死代码）；纯改名在调用点展开，注入全局的组合型在决策 1 之后随全局消失；只被 `package main` 测试使用的 10 个，其测试搬进对应包（`pkg/catalog`/`pkg/pipeline`）。`newPkgRef` 的形态也是单条 `return`，但它组合 `api.NewPackage().SetRepo().SetName()`、被当成函数值使用，不属转发，保留；按"单条 `return <项目包>.X(...)`"口径实测 27 → 0。
  8. **包目录接口不在调用方**：`catalog.Env` 携带调用方已读好的锁/安装清单与注入的 `LoadScript`，**catalog 不再导入 `pkg/pipeline`**（今天为 `LoadInstallManifest` 一个符号拖入整条依赖链），`quietScope` 参数全部删除（静音包在注入的 loader 里）。接口收敛为 `Open(env)` + `Search`/`Show`/`Script`，仓库访问由 `Env.Repo` 以 6 方法接口 `RepoAccess`（`Exists`/`IsNative`/`ListPackages`/`FindPackageGo`/`Path`/`Lock`）注入，生产侧由 `*repo.RepoManager` 直接满足、无需适配器，测试侧用假实现。
     - **对"回调优先于接口"的显式例外**：AGENTS.md 要求用函数类型回调而非接口。这里破例，因为 6 个协作方法写成 6 个 `Env` 函数字段比接口更难读、更容易漏配；接口只出现在 `Env` 的一个字段上，生产实现已存在。`Env.Commit` 仍用函数字段（`nil` 回落 git CLI），先例是 `Env.LoadScript`——接口方法会强迫 `cmd` 写适配器。
     - **实测修正**：catalog 实际需要的是 6 个方法，`GetNativeURL` 未被使用；`NewStatusReaderAt` **仍留在 catalog**（只读锁文件，不碰 pipeline）；`Env.Installed` 是死字段，保留不动。
- 顺序与验收: 顺序 `命令层(1a,1b) → 静音 → 放置 → 错误 kind → 前导 → 包目录 → 转发层 → 来源词表`；依赖只有三条：1b 依赖 1a，前导依赖 1a，转发层依赖 1a 与包目录。每步都必须过 `go build` + scoped `go vet` + scoped `go test` + `test_data/_snapshot` 全量零漂移；触及推导或输出的（放置、错误 kind、来源词表）额外要求 9 个夹具的 `inspect` 与 `deps check --json` 逐字节相同。新测试只落在新缝合面上。计划与逐卡验收见 `.scratch/architecture-deepening/`（后续卡片才触及的文件列在该目录的 issue 里）。
- 约束: `pkg/toolchain.defaultManager` 在 `sync.Once` 后面，**是进程级、不可重置**——重置它要改 1113 行包的构造方式，而按测试策略没有任何测试需要干净的管理器（插件/信任/扩展类测试保留子进程路径）。不把流交换改成给 `pkg/log` 注入 sink（子进程 fd 拦不住，sink 换不来等价能力）。不合并 `api.SourceOrigin`（两值、经 `yaegi_symbols.go` 注册给脚本、DD-34 冻结，与三值显示词表不是同一概念）。收尾只跑 `scripts/skill-loop/` 的 `factcheck-*`，不跑 solver/judge 全流程。
- 涉及代码: `cmd/vmake/`（全部命令文件、`root.go`、`main.go`、`helpers.go`、`session.go`、`paths.go`、`build_report.go`）、`internal/scriptcall/`、`pkg/build/{artifact,scheduler_resolve,linker,graph,errors}.go`、`pkg/buildscript/`、`pkg/pipeline/{install,manifest,graph_check,inspect_model,deps,config_preview}.go`、`pkg/resolver/resolver.go`、`pkg/catalog/`、`pkg/toolchain/manager.go`、`pkg/plugin/`、`docs/INSPECT.md`、`cmd/vmake/skills/vmake/references/inspect.md`、`GLOSSARY.md`、`.scratch/architecture-deepening/`（后续卡片才触及的文件列在该目录的 issue 里）。

## DD-41: 物化源码工作区统一放置、绑定与回收

> 已被 [ADR-0008](adr/0008-orthogonal-recipe-and-source-store.md) 取代（同上）。

- 状态: accepted
- 背景: `packageLocation` 名义上是唯一推导，但清理、link、manifest checkout 各自重新拼 `.vmake_deps` 路径：`managedThirdPartyRoot` 用 `SourceManager.TreeDir` + export manifest 重推 third_party，`CleanLinkedMaterializedSource` 重推 link 清理目标，`sourceRequestFor` 重推 local key，`manifest checkout` 对 linked 容器的导出别名传空 projectDir，实际会物化到 `third_party/kernel-<hash>` 而不是 `third_party/system-freertos-kernel-<hash>`。同时 `layout.go` 与 `inspect.go` 逐字复制 `SourceOverride` 条件，`PackageSource` 只是三字段数据包。
- 决策:
  1. `pkg/pipeline/source_workspace.go` 的 `SourceWorkspace` 是唯一的 source placement/lifecycle module；`NewSourceWorkspace(ctx)` 服务 resolved model，`NewSourceWorkspaceFromProject(projectDir, depsDir)` 服务 link cleanup / manifest checkout 这类无图调用。`Package(name)` 给出一个 `PackageSource` handle。
  2. `SourceDisposition` 命名四个链接状态：`Unlinked`、`SourceLinked`、`ContainerLinked`、`ContainerLinkedOwnGit`。最后者是 linked native container 内的 own-Git member，也是消费方 `third_party` 物化的触发条件；调用方不再分支 `SourceLink{Path,Commit,Native,LocalSource}` 四元组。
  3. handle 保留 `OwnerTreeRoot`/`PackageRoot`/`BuildRoot`/`SourceTree`/`ThirdPartyRoot`/`TreeRoot`/`OutputDir`（内部 `outputRoot`）；`BuildRoot` 是 `packageSourceDirs` 的 `build.go` 基址，`PackageRoot`/`SourceTree` 是 inspect/`SrcDir()` 的语义，二者不合并。`SourceOverride` 只在 handle 中计算一次。`layoutFor` 的 member 输出根与 `PackageSource.OutputDir`（member 非空）共用 `memberOutputDir` 投影 `<base>/out/<memberDir>`；容器级 `OutputDir`（member 为空）是 `<owner>/out`，用于释放全部成员输出；`layoutFor` 只追加 `<keyDir>`。
  4. `PackageSource.Ensure(req)` 只填 placement 派生的 `Key`/`Root`，由调用方的 `*repo.SourceManager` 执行；版本/ref/commit/patch/submodule/refresh 仍由 `sourceRequestFor` 决定。`Bind(pkg, dirs, seed, dryRun)` 拥有 `<pkgDir>/src` symlink、`SetSrcDir`、raw `SrcDir` rebase 与 dry-run 映射。`ReleaseSource`（保留 outputs/兄弟 third_party）、`ReleaseOutputs`、`ReleaseAll` 是三个清理意图；`SourceWorkspace.ReleaseOutputsAll` 用原始 `Trees()` 扫描 inactive/旧树输出。
  5. `packageLocation` 保留为 resolved-model 内部实现；`managedThirdPartyRoot`、`CleanLinkedMaterializedSource`、`CleanAllRemoteOutputs` 以及低层 `CleanOutputs`/`CleanSource`/`CleanMaterializedSource` 包装删除。`manifest.CheckoutManifestRemoteEntry` 改用 disk workspace，`pkg link`/`pkg clean` 改用 `ReleaseSource`/`ReleaseOutputs`/`ReleaseAll`，`layoutFor`/`inspect` 改用 handle 的 `SourceOverride`/`Member`/`SourceTree`/`TreeRoot`。`internal/fs.ValidateManagedPath` 是共享的跨包路径守卫；`CheckoutManifest` 显式接收 depsDir，不再导出 `SourceManager.DepDir`。
- 理由: 一处布局语法、一个测试面；manifest checkout 的别名 bug 与 link cleanup 的 build-vs-clean 分歧由同一 handle 消除。`SourceDir()`/`SrcDir()` 的既有语义与 DD-19 的路径值不变。
- 不改: ADR-0001/DD-5/DD-6/DD-8 的 per-project 工作树与 link 语义；inactive tree 的 inventory/GC、`pkg link` 事务回滚、跨工程 CoW/共享 checkout 留作后续。
- 验证: `pkg/pipeline` placement matrix（含 `ContainerLinkedOwnGit`）、disk export alias、三个 release 意图与 `pkg clean`/`distclean`；`cmd/vmake` 全量；`test_data/_snapshot` 零漂移；`hl-demo-clean/tests/run-vmake-source-paths.py` 在真实 linked SDK + 清空 `.vmake_deps` 后走红/绿。
- 涉及代码: `pkg/pipeline/source_workspace.go`, `source_request.go`, `workspace.go`, `layout.go`, `inspect.go`, `manifest.go`, `build_job.go`, `clean.go`, `pkg/repo/source.go`, `cmd/vmake/pkg_cmd.go`, `cmd/vmake/clean_test.go`, `cmd/vmake/skills/vmake/references/*`, `AGENTS.md`, `GLOSSARY.md`, `docs/VMAKE_HOME.md`, `docs/ARCHITECTURE.md`.

## DD-42: 删除 mode 预设，构建模式只由 optimization/debug_info/assertions 三个轴表达

- 状态: accepted（破坏性变更，直接落地，不保留 1.x 兼容壳）
- 背景: `mode` 一个 choice 同时决定三件互不相干的事：`GetModeFlags` 把 `debug` 展开成 `-O0 -g`、把 `release` 展开成 `-O2` + `NDEBUG`、把 `size` 展开成 `-Os` + `NDEBUG`，`cmakeBuildType()` 又把 mode 映射成唯一的 `CMAKE_BUILD_TYPE`。结果是 `-O2 -g`（RelWithDebInfo）只能靠 `AddGlobalCFlags("-g")` 绕过，`-O2` 但保留 `assert` 根本无法表达，CMake 包装包被绑死在四种预设之一。优化级别、DWARF 生成、`assert` 存活性是正交的三个轴，`-DDEBUG` 从来不是编译器概念而是项目自定义宏。
- 决策:
  1. 删除 `mode` 选项、`--mode` 标志、`GlobalConfig.Mode`、`api.ModeOptionName`/`ModeDebug`/`ModeRelease`/`ModeSize`/`GetModeFlags` 以及 `ctx.GlobalMode()`。构建模式只由三个内置全局选项表达：`optimization`（`0`/`1`/`2`/`3`/`s` → `-O<level>`，默认 `0`）、`debug_info`（`on`/`off` → `-g`，默认 `on`）、`assertions`（`on`/`off`；`off` → `-DNDEBUG`，默认 `on`）。默认组合恰好等于旧的隐式默认（`-O0 -g`、无 `NDEBUG`），因此默认构建的命令行不变。
  2. `pkg/api.ResolveBuildAxes(values)` 是唯一解析点；`BuildAxesFlags` 是唯一标志/宏发射点（只在 `pkg/build/scheduler_resolve.go` 追加一次，槽位仍是私有 target → 轴 → 全局 → public）；`BuildAxesCMakeBuildType` 是唯一 `CMAKE_BUILD_TYPE` 映射；`BuildAxesKeySignature` 是唯一构建键材料（`opt=…;dbg=…;assert=…`）。
  3. 破坏性迁移是显式的：`config.GlobalConfig` 的 `UnmarshalJSON` 遇到 `global.mode` 直接报错并提示三个轴，不静默忽略旧配置。
  4. `build.BuildKeyE` 的键字段由 `build_mode` 改名为 `build_axes`（值由预设名改为轴签名），因此升级后第一次构建是一次全量重建；`test_data/_snapshot` 基线按此重新生成。
  5. 构建报告、安装清单与 `inspect` 文档删除 `mode` 字段，只保留 `optimization`/`debugInfo`/`assertions`；`Inspection`、`BuildJob`、`BuildResult`、`Scheduler` 只携带 `api.BuildAxes`。
  6. 预设组合不再是产品概念，需要可重复使用的组合时放进受版本控制的配置（`configs/release.json` + `vmake build -c release`）。CMake 的四预设无法表达的组合（`-Os -g`、优化 + 断言开）按缺口写入文档，用 `SetCMakeBuildType` 显式指定。
- 理由: 一个事实一处解析、一条追加路径；`RelWithDebInfo` 与"优化但保留 assert"从需要 hack 变成一次 `--set`；CMake 包装包不再被迫丢掉调试信息；删除预设后不存在"预设与轴不一致"的第三态。
- 不改: `--set` 与全局选项机制、toolchain、键的其他材料、`SetCMakeBuildType` 的优先级。
- 验证: `pkg/api/build_axes_test.go`（默认值、轴覆盖、CMake 矩阵、键签名）、`pkg/pipeline/build_axes_test.go`（`makeBuildConfig` 解析与 `axesKey`）、`TestCmakeBuildTypeFollowsBuildAxes`、`pkg/config` 的 `global.mode` 迁移报错测试；`pkg/pipeline/pkgkey_test.go`/`layout_test.go` 金值按新键材料更新；手验 `--set optimization=2` 得 `-O2 -g`、`--set assertions=off` 后命令含 `-DNDEBUG`；`test_data/_snapshot` 重新生成基线后通过。
- 涉及代码: `pkg/api/global.go`, `pkg/api/context.go`, `pkg/api/script_methods.go`, `pkg/api/yaegi_symbols.go`, `pkg/api/package_cmake.go`, `pkg/build/{scheduler,scheduler_resolve,job,subgraph,header_check,key,install}.go`, `pkg/pipeline/{keys,layout,inspect,stage_config,stage_declare,build_phase,phases,platform,config_values,config_validate,manifest,install,graph_check,pipeline}.go`, `pkg/config/{store,editor}.go`, `pkg/buildreport/report.go`, `cmd/vmake/{flags,build_flags,check_symbols_cmd,completion,root,inspect_cmd,manifest_cmd}.go`, `test_windows/*.py`, `scripts/skill-loop/prompts/*`, `test_data/06_complete_api/build.go`, `test_data/_snapshot/baseline`, `AGENTS.md`, `cmd/vmake/skills/vmake/*`, `docs/*.md`.

## DD-43: 每次调用一个无状态 `cliApp`，命令树按调用构造

- 状态: accepted（部分取代 DD-40 决策 1）
- 背景: DD-40 把命令层收成了一个进程内缝合面，但缝合面的实现本身是"先毁掉再重建"：`RootCmd` 是包级单例，`run()` 每轮递归 `ResetFlags`/`ResetCommands` 后重新 `installCommands()`，参数校验靠 `wrappedArgs` map 成对包装/还原，`stdout`/`stderr` 靠 `os.Pipe()` 改写进程级文件描述符再由 goroutine 转储，致命路径以 `panic(*exitError)` 穿越 `Execute()` 才被 recover，`activeCommandSession`/`extensionRepoLocks` 是包级可变全局。这些机制彼此耦合：树是单例所以必须重置，重置所以校验包装要成对，管道所以输出顺序依赖 goroutine 收尾，任何一环漏掉都会在"同一进程跑两次"时暴露。
- 决策:
  1. `cmd/vmake/app.go` 新增 `cliApp`：一次调用拥有自己的 `*cobra.Command` 树、`stdout`/`stderr` 写者、`commandSession`、扩展仓库锁、根持久标志与补全表。`NewApp(stdout, stderr, runEnv)` 构造树并绑定流（`SetOut`/`SetErr`、`pkg/log.SetOutput`/`SetErrorOutput`、`internal/exec.SetOutput`/`SetErrorOutput`），`run(argv, stdout, stderr, env)` 仍是唯一缝合面，`Execute()` 仍是它对接 `os.Args`/`os.Stdout`/`os.Stderr` 的唯一适配器。
  2. 所有命令改为 `app.newXxxCmd()` 构造器（含 `pkg`/`ext`/`git`/`repo`/`config`/`cache`/`completion`/`skill`/`toolchain`/`manifest`/`doctor` 等原包级单例），标志在该构造器内绑定；重复调用 `NewApp` 因此天然重置标志默认值（pflag 注册时把默认值写回指针），不需要递归 `ResetFlags`/`ResetCommands`。插件命令每进程只解释一次（toolchain 注册是进程级的），`loadedPluginCommands` 在每个新树里重新挂载。
  3. 致命路径改名 `*exitCodeError{code, err}`（`Unwrap` 保留原因，`VmakeExitCode()` 仍是 `internal/scriptcall.Recover` 的标记），由 `cliApp.execute` 在调用边界 recover 成返回值，`run` 只做 `error → exit code` 映射：`Execute()` 之下不再有以 panic 表达的正常退出，退出码与 `--help` 文本不变。
  4. `activeCommandSession` 与 `extensionRepoLocks` 从包级变量搬进 `cliApp`；`openProject`/`mustOpenProject`/`openProjectBestEffort`/`currentBuildOverrides`/`withReport`/`openInspection`/`openDepsInspection` 等消费它们的前导函数改为 app 方法，`app.close()` 只关闭存储会话；扩展仓库锁保持到进程退出（构建期工具链安装需读取同一份已信任工作树，而扩展每进程只加载一次）。`wrappedArgs`/`unwrapCommandArgs` 删除：新树只包装一次，不存在累积。
  5. 输出统一走 `app.printf`/`println`/`print`/`errorf` 与 `cmd.OutOrStdout()`；`os.Pipe()` 劫持删除。解释执行的 build.go/插件代码绑定标准库 `fmt`，其打印仍落在进程流上（quiet 作用域照旧用 `internal/quiet.Streams()` 静音），这是本决策明确保留的边界。
  6. 仍留在包级的可变状态只有 `vmakeDir`/`defaultVmakeDir`、`projectOverride`/`cachedProjectDir`、插件加载标志与命令级标志值（`configFlag`/`toolchainFlag`/`setFlags`/`cleanAllFlag` 等）；`NewApp` 复位其中跨调用会泄漏的部分（`cachedProjectDir`、存储根、日志/执行静音）。它们由后续步骤迁移到 `cliApp`，本步不为它们引入新的全局。
- 理由: 状态跟着调用走，"重置"变成"新建"，漏掉复位的可能性从"每加一个全局就多一个坑"降为"构造器漏绑一个标志"；`os.Pipe` 劫持和 goroutine 转储消失后，输出顺序与流归属由 `io.Writer` 决定；致命路径的类型化返回值让 `run` 只做映射，`Execute()` 不再参与错误分类。
- 不改: 退出码（0/1/2/130/143）、`--help`/补全文本、命令与标志的既有语义、`pkg/log` 与 `internal/exec` 的默认目标（未绑定时仍跟随 `os.Stdout`/`os.Stderr`，因此重定向 `os.Stdout` 的既有测试照旧有效）。
- 验证: `CGO_ENABLED=0 go build/vet/test ./cmd/vmake/... ./pkg/... ./internal/...` 全绿（含 `TestSkill*`、中断与多单元测试）；`TestRunIsRepeatableInOneProcess`、`TestEachInvocationBuildsItsOwnTree`、`TestCommandReferenceStableAcrossInvocations`、`TestUsageValidatorNotStacked`、`TestExecuteReturnsFatalExitCodeAsError` 钉住新契约；`test_data/_snapshot` 的 `01_simple_c` 在本机因 gcc 产物内嵌路径而记录漂移，未改动的 `8ae9521` 检出在同一路径下给出同一哈希，确认与本次重构无关。
- 涉及代码: `cmd/vmake/app.go`（新增）, `cmd/vmake/{root,tree_test,cli_test}.go`, `cmd/vmake` 下全部命令文件, `internal/exec/exec.go`, `pkg/log/log.go`, `AGENTS.md`, `docs/ARCHITECTURE.md`。

## DD-44: 上下文 API 重置（ADR-0007/ADR-0009 的 1.x 破坏性例外）

- 状态: accepted（采用者显式授权的破坏性变更，直接落地，不保留 `*Package` 运行期兼容壳）
- 背景: [ADR-0007](adr/0007-immutable-package-def-and-context-methods.md) 把 `*api.Package` 收敛为不可变 recipe，运行期方法（目录、工具链、CMake/Make/Run、生成器、KConfig、linker script）迁到 `BuildContext`/`InstallContext`/`CleanContext`/`ConfigContext`/`DepConfigContext`；[ADR-0009](adr/0009-pure-declarative-onbuild.md) 同时移除 `DryRun`/`SetDryRun`、`BuildDirToken`/`TargetOutputTokenPrefix` 导出与 `MergeImportedOptions`。这删除了 57 个 `*Package` 方法与 3 个包级脚本符号，违反 DD-34 的 1.x 只增不改规则。
- 决策: 把本次重置记为 DD-34 的第二个显式例外。授权来自仓库自有的真实采用者（`hl-demo`、`hl-mcu-sdk-clean`）与本次变更同步迁移；外部采用者仍停留在 1.1.x。旧方法与包级符号不保留弃用壳，因为运行期状态已不在 `Package` 上，兼容壳只能靠把状态重新挂回 recipe，等于撤销 ADR-0007。
- 授权证据: `hl-demo`（`7baf493` 已迁移到 context API，SDK 以 link 方式接入）在本机用 `vmake inspect`、`vmake config check`、`vmake deps check` 验证通过；`hl-mcu-sdk-clean` 由 merge commit 记录同步迁移。
- 限制: 这不是公开兼容承诺；2.0 之前若出现新的外部采用者，需要先提供迁移说明或重新评估。
- 验证: `TestYaegiSymbolsComplete`、`TestScriptMethodManifestMatchesVisibleSurface`、`TestScriptTypesDoNotPromoteExportedFields` 钉住新的脚本面；`TestSkill*`/`factcheck-*` 与 ADR-0007 迁移文档同步。
- 涉及代码: `pkg/api/{package,context,runtime_env,bind,script_methods,yaegi_symbols}.go`, `docs/adr/0007-...`, `docs/adr/0009-...`, `AGENTS.md`, `docs/GOALS.md`, `cmd/vmake/skills/vmake/references/api.md`, `docs/BUILD_SCRIPT_API.md`。

## DD-45: 多 unit 的 `deps graph` / `deps why` 投影

- 状态: accepted
- 背景: `deps graph` 与 `deps why` 只消费 leaf 配置；在多 unit 工程（hl-demo 的 OTA 配置）上会用空 unit 的选项声明目标，产生 `target-app requires ... ota_test=true` 之类误导 warning，`deps why` 也只给出根节点。
- 决策: 多 unit 配置下两条命令改走 `pipeline.InspectMultiUnit`，按 active unit 闭包（可用 `--unit` 选择）聚合；包/目标/边统一加 `@<unit>:` 前缀，JSON envelope 增加 `units[]`，`deps why` 支持 `@<unit>:<pkg|pkg:target>` 查询并按单元分段输出。single-unit 输出保持原样。
- 理由: 与 `inspect`/`query`/`check-symbols` 已有的 `@unit:` 词法一致；leaf 配置不能代表任何 unit 的拓扑，继续使用等于输出错误答案。
- 验证: `TestDepsGraphMultiUnit`、`TestDepsWhyMultiUnit`、`TestDepsGraphRejectsUnitOnSingleUnitConfig`；hl-demo `configs/test/ota-test.json` 上 `deps graph` 无 leaf warning、`deps why` 显示 `@app:`/`@bootloader:` 分段。
- 涉及代码: `cmd/vmake/deps_graph_cmd.go`, `cmd/vmake/deps_graph_units.go`, `pkg/pipeline/inspect_multi_unit.go`.

## DD-46: 第三轮架构深化——阶段运行时、项目模型、求值脊柱、放置值、失败分类、报告事实

- 状态: accepted
- 背景: DD-39/DD-40 之后仍有七处"同一事实两个出处"：脚本阶段的运行期事实是 11 字段的可选袋（`OnInstall` 的 `ctx.Toolchain()` 实测返回 nil）；项目模型同时持活图与冻结快照，why 探针的结论写进没人读的那一份；配置求值有 21 个调用点、两套投影优先级、每次单包取值重跑整个引擎（实测 42.8 µs，其中 34.9 µs 是固定开销）；放置值被同一目标算两次，空构建目录会静默回退到相对路径；五个依赖走查器各自内联边规则；一次巡检失败的分类由六条命令各自再判一遍，同一个用户错误因命令不同而退出 1 或 2；构建报告持有编排器的指针（覆盖率 29.5%）。
- 决策:
  1. **阶段运行时是事实值**：`BindPhaseFacts` → `BindNewPhaseState`（校验后不可变）或 `*BindPhaseError{Phase,Package,Fact}`；`runtimeEnv` 按值嵌入状态。绑定入口校验阶段匹配。所有阶段要 Package/Name；build、install、clean 还要 SourceDir/Platform，install 和 clean 要 BuildDir，非编译器无关的 install 要 Toolchain；`OnBuild` 在布局前声明目标（nil 工具链、空 BuildDir 是 DD-39 保留的合法状态），`OnClean` 必须能在没有编译器时工作，`InstallDir` 对本地包本来就是空。install 的工具链取自跑过 `OnBuild` 的 `BuildContext`；configure-deps 传项目平台而不是宿主 GOOS。
  2. **项目模型拥有声明结论**：`Inspection.declarations` 持声明事实与目标，只在 `deps check` 请求时扫描源文件/depfile 并保存边界审计；why 探针与单/多单元图读取同一组 issue（`deps why --json` 的 `issues[]` 因此能看到 `target-declare`）；`CheckProjectDeps` 改为 `(*ProjectInspection).CheckDeps`，删 `UnitInspection.Graph` 与 `ProjectInspectOptions.IncludeGraph`。
  3. **求值脊柱**：`EffectiveConfig.Value(Ref)` 是一个键型答案，声明选项值先于运行时平台回退投影，`DisplayPackageValuesWithBase` 不把回退值当成已配置值。`Values()` 只在 prelude 结算后缓存，配置与活动依赖变化即失效，上下文副本必须直接求值。`BuildKeyOptions` 读取显式输入（包括空字符串），不以回退值替换构建 key 材料。
  4. **放置值构造期绝对化**：`PlacementFor` 返回错误并拒绝相对目录；空构建目录仍报布局占位符（巡检对未构建的远端包就这么描述），但 `resolveTarget` 拒绝非绝对输出路径。每目标只算一次；`publishTarget` 用 `InstallName`。
  5. **依赖走查按意图划分、规则只有一份**：`cxxLinkSourceRule`/`linkArtifactRule` 命名并测试；三条走查共用 `depWalk` 闭包原语（访问键、host 边判断、grouping 分类），规则以 `depWalkPolicy` 数据表达（artifact / cxx-link / include 三条），各自只保留自己的展开与副作用。遍历不强行合并成一个泛型访问器——各自的错误契约不同，正是被否的方案。
  6. **失败分类一处**：`FailureKind`/`InspectionFailure`/`Classify`；巡检命令把分类映射到各自的退出契约；通用退出路径不把 pipeline 错误自动变成用法错误。**具名例外 1**（DD-34）：`inspect --unit` 与 `check-symbols --unit` 从 1 改为 2（用法错误统一为 2）；`--set` 的退出码不在授权范围内，保持各命令原值。
  7. **报告取事实**：`buildreport.Facts`/`UnitFacts`/`TestFacts` 只用 `build`/`api`/`config` 类型，`pkg/buildreport` 不再导入 `pkg/pipeline`；投影在 `cmd/vmake/build_report.go`；多单元失败报告保留以单元名限定的顶层 `packages`。
  8. **配置会话一条构造路径**：`(*Workbench).SessionInput` 是 workbench→构造输入的投影，`NewSession` 是唯一构造器；`buildConfigWorkbench`（唯一，未导出）增加无解析图时的 `minimalWorkbench`；删除 `newConfigSessionForContext`、`NewSingleSession`/`SingleSessionInput` 与导出的 `NewConfigWorkbench`。`--set`/`--unset` 与 TUI 使用同一 workbench 的 `SessionInput()`。只有交互 workbench 请求单元计划，以显示消费关系，计划失败时逐单元保留可编辑性与只读诊断（第四轮修正：不再隐藏坏单元或虚构 `default`）；无头编辑按单元复用会话、按输入顺序校验，不为展示运行预览或重跑 `OnApply`/`OnBuild`，并能用 `--unset` 移除坏配置。`SessionInput.Eval`（`EvalFunc`）是叶→值的唯一钩子：`ScopeInput` 携带 `Name`/`Leaf`/`Inherited`/`Derived`/`DerivedOwners`/`ActiveChip`/`Options`/`GlobalOptions`/`ChipProfiles`/`DisplayDefaults`/`CurrentToolchain`，生产路径从 workbench 注入携带包 schema（含 host 事实）与工具链查询的草稿求值器，未绑定工作区的独立会话使用默认求值器；两者都按作用域的继承层、草稿叶、派生值与芯片状态求值。作用域类型是 `ScopeSession`（原 `UnitSession`），新增 `Value(Ref)` 作为唯一的键型答案，`Resolved` 走它；`ClearPolicy`（`ClearMasksInherited`/`ClearDeletes`）成为 `SessionInput` 的显式输入。
- 具名例外 2（采用者已授权）: 清除/撤销共用一条规则——`ScopeSession.unsetKey` 是唯一实现，`Clear`（`--unset`）与 TUI `Revert` 都走它：继承层或全局层会提供该值就写显式 `null` 遮断，否则删键；`ClearPolicy`（`ClearMasksInherited`/`ClearDeletes`）是会话的显式输入。**这是行为变更**：`--set`/`--unset` 与 TUI 的 R 键现在写出相同的 `configs/*.json`；原先“Revert 恢复继承值 / 对继承项 no-op”的语义被例外 2 取代（`Reset` 仍是“回到编辑前状态”的动作）。夹具：`pkg/config/clear_semantics_test.go` 三条 + `TestRevertUsesTheSameRuleAsClear`；`pkg/tui/multi_unit_test.go` 的三处旧断言已按新契约更新。
- 理由: 七处都是"同一事实两个出处"；每一处都有一个廉价的正解和一个看起来更整洁但会造出假接口的方案（单一 policy 走查器、`Export()` 别名、`UnitBuildResult.Toolchains` 通道、把 `phaseRuntime` 嵌进 context），本轮一律选前者。
- 验证: 每张卡一份验收（scoped build/vet/test + `test_data/_snapshot` + `TestSkill*`）；快照全程只有 `11_with_tinyexpr`/`13_with_prefix_repo`/`25_subpackage` 三个既有环境漂移，改动前后同集；`deps why --json` 的 `target-declare`、`inspect`/`check-symbols --unit` 的退出码、清除语义三条夹具；求值基准 `Values()` 34.9 µs → 4.2 ns、`PackageValues` 42.8 µs → 5.0 µs；`buildreport` 覆盖率 29.5% → 66.0%。删除面逐项核验为零（`pkg`/`cmd` 生产代码，`_test.go` 除外）：`evalEffectiveConfig`、`NewConfigWorkbench`、`newConfigSessionForContext`、`NewSingleSession`、`BindRuntimeConfig`、`CheckProjectDeps`、`UnitInspection.Graph`。
- 未达成（明确记录）: 无功能性欠账。值得记下的边界：07 覆盖率 66.0%（超过卡里 60% 目标）；`pkg/config` 4 个全仓零引用的导出方法已删除，其余只被 `pkg/tui`/`cmd` 调用的方法由那些套件覆盖；TUI 记忆化按草稿叶/派生/芯片摘要实现（`ScopeSession.evalDigest`），只对"输入未变"的重复求值生效（`TestReevalSkipsUnchangedInputs`、`BenchmarkSessionSetSameValue`）。预览另以合并后的草稿为输入，只复用成功的结果；`TestRepeatedRevertKeyDoesNotRepeatPreview` 覆盖实际 R 键路径。
- 涉及代码: `pkg/api/{phase_state,runtime_env,bind,context}.go`, `pkg/pipeline/{inspect_model,inspect_multi_unit,graph_declarations,graph_query,graph_check,failure,config_engine,config_workbench,config_mutate,loaded_workspace,pipeline,prelude}.go`, `pkg/config/{engine,session}.go`, `pkg/build/{artifact,scheduler_resolve,scheduler_publish,link_inputs,dep_rules}.go`, `pkg/buildreport/{report,facts_test}.go`, `cmd/vmake/{app,inspect_cmd,deps_graph_cmd,build_report,exit_code_test}.go`, `GLOSSARY.md`。

## DD-47: 第四轮架构深化——配置作用域、配置差异和 Kconfig 意图

配置会话以打开时的解析结果为基准，按作用域维护草稿。缺席、显式值和 `null` 含义不同。计数、差异视图和稀疏提交来自 `ConfigSession.Changes()`；说明计一次，同一作用域同包的预设与文本合计一次，失败的外部编辑不是修改。提交先解析候选，持久化再核对选择依据与继承链，发布成功后才推进基准。无头批次不运行展示预览；只有需要判定共享要求时才计算相关单元的可达包。

TUI 拥有导航而非第二份配置。每个单元记住目标和焦点；搜索取消恢复原位。纯 `layout()` 决定可见行与命中区，放不下时先收起图与次要信息，再切换为焦点单栏或暂停输入。错误单元保留名称和只读诊断。保存和重载能力由命令提供；失败留在界面，不在退出后补写。

共享 Kconfig 以实际文件为界。无要求不读盘推断、不删除；显式预设在生成入口处理，文本在恢复前应用补丁并比较最终内容。外部编辑只保护声明文件，不假设工具遵循环境变量；中断后不根据磁盘记录自动覆盖。参见 [恢复步骤](VMAKE_HOME.md)。

跨单元可选引用只忽略已验证的具名产物缺失。未指定名称的零输出 `TargetVoid` 与其他选择错误一样报错（本次明确的具名限定，纠正旧技能说明）。声明和实际路径共用 `build.SelectTargetOutput`；筛选闭包只在本计划内保留缺名事实。共享意图变化时重新声明，不能稳定确定闭包时拒绝继续。不为探测被排除单元而执行构建。

## DD-48: 条件依赖与配置引导

[ADR-0010](adr/0010-conditional-package-reachability.md) 记录第五轮的 DD-34 特例：包依赖直接从命令式 `OnRequire` 迁移到声明式 `AddRequires`、`AddRequiresIf`、`AddRequiresBy`，不保留双轨执行；其他生命周期不受影响。生效只由当前单元入口和过滤后的依赖决定。建议是有界、隔离且可复验的配置试改，不是单独的启用位。参见[操作与结果契约](CONFIG_EXPLAIN.md)。

## DD-49: 目标封装、按需目标激活与声明式对象合成

[ADR-0011](adr/0011-target-encapsulation-and-object-composition.md) 记录三项采用者显式授权的 DD-34 行为调整，并深化 `pkg/build` 图核心：

1. **按需目标与 `pkg:*` 边界**：`SetDefault(false)` 从“完全禁用”升级为按需目标——不进入默认根且不参与 `pkg:*` / `UseRequires()` 展开（与 `SetTest(true)` 一同排除），但被活动目标显式引用（同单元 `AddDeps`/`AddPrivateDeps`/`AddObjectInputs`/`UseTargetOutput` 或跨单元 `UseTargetOutput("@unit:pkg:target")`）时自动进入活动闭包。非测试目标显式依赖 `SetTest(true)` 目标在图构建和 `deps check` 均报错（`test-dependency`）。构建闭包（`IncludeTests`）与安装闭包（固定 `IncludeTests: false`）分离，确保 `vmake build --tests -i` 绝不安装仅被测试拉起的按需辅助目标。
2. **声明式对象合成（`AddObjectInputs`）**：`TargetObject`/`TargetStatic` 可通过 `AddObjectInputs` 显式吸收具体 `TargetObject`（允许 `SetLinkable(false)`、`SetDefault(false)`、`SetPrebuilt`，允许零自有源文件；跨包须直接 `AddRequires`、受 `internal/` 可见性约束且要求 `from.Host == to.Host`），仅传递排序、`.o` 合并/归档、`needsCXXLink` 与链接期 `PublicLdFlags`/`PublicLinks`，阻断编译期 `Public*` 与头文件权限。`Linker.objectCommand` 使用 `cc -r -nostdlib` 并仅转发白名单驱动/目标/链接器/ABI 标志（`relocatableLinkFlags`）。
3. **私有目标依赖（`AddPrivateDeps`）与 `UseTargetOutput` 私有化**：`AddPrivateDeps` 对声明者一跳可见，对上游消费方二跳截断编译期 `PublicIncludes`/`PublicDefines`/`PublicCFlags`/`PublicCxxFlags` 与 `headerAuditor` 权限（菱形并集公开优先，跨私有边 `#include` 报 `undeclared header dependency`），保留链接期 `PublicLdFlags`/`PublicLinks` 与 `needsCXXLink`；具体 `.a`/`.o` 仍保持非传递链接。`UseTargetOutput`/`UseOptionalTargetOutput` 的同单元依赖边改为 `AddPrivateDeps`；`checkTargetDeclaredPaths` 放行同包冷树 `$target_output(...)` 源码并继续拦截跨包 `AddFiles`。
4. **深模块收口**：`pkg/build` 内 `graphBuilder` 统一严格与审计图构建（共享有向边类型掩码与校验规则），`BuildGraph.ActiveClosure` 为构建、安装、`check-symbols` 与 `deps why` 提供唯一活动闭包（跨单元传播留在 `pkg/pipeline/multi_unit.go:resolveUnitClosures`，不把多单元状态泄漏进 `pkg/build`），`compileSurface`/`linkSurface` 取代旧 `dep_walk.go`/`dep_rules.go` 为调度器与 `headerAuditor` 提供共享纯计算核心。`inspect` 增量输出 `targets[].privateDeps`/`objectInputs`，`deps graph` 输出 `targetEdges[].kinds`。

## DD-50: 产物引用一致性与 OnBuild 纯声明约束

[ADR-0012](adr/0012-artifact-consistency-and-declaration-purity.md) 记录采用者授权的 DD-34 限定例外。保留现有脚本公开方法，统一产物放置，撤销普通产物时释放关联名称，并在声明结束时拒绝已失效或改指其他路径的消费绑定。单纯查询不建立绑定。

阶段运行时拒绝在 `OnBuild` 声明期间直接执行 VMake 命令。只有外部 CMake 构建的脚本也必须声明 `TargetVoid`，在 `SetBuildFunc` 内执行；构建报告按真实目标、回调与外部阶段计数。正常执行的延迟生成回调仍可运行命令。

验收以脚本实际用法为准：保留方法清单与技能检查，完整示例通过 Go 类型检查和 Yaegi 加载，能独立声明的示例还核对选项、目标、依赖和产物。局部片段补齐测试上下文，伪代码明确标识；实际产出及增量行为由集成工程验证。

## DD-51: 质量与安全加固

本决策记录为 DD-34 的显式例外：以 fail-closed 安全边界收紧旧语义，同时保留 1.x 脚本/CLI 符号面和不削弱边界的迁移兼容层（legacy 分隔符、旧配置格式与 JSON 保存格式、Kconfig 回调逃生口、旧信任/安装标记只读兼容、锁/报告/BuildKey 格式等）。

**项目 Git 边界与测试隔离。** Git 默认向上寻找仓库。若把外层 HEAD 误记为本地包版本，强制恢复清单就可能丢弃外层仓库的未提交修改。因此读取和恢复共用[项目内工作树校验](ARCHITECTURE.md#install-manifest)，受管和链接源码另要求路径本身就是工作树根。无项目提交时记录不可恢复的占位值，不推断父仓库所有权。测试进程使用仓库外临时根，并清除 Git 定位变量；专门的回归仅在一次性外层仓库内放宽搜索上限，对比前后分支、HEAD、索引及文件内容。

**Kconfig 默认安全。** 内置解析默认不执行 `$(shell,...)`，必须由条目显式 `SetAllowShell(true)`；单次超时默认 30s（`SetShellTimeout`，`<=0` 用默认值），子进程只拿到 `SetEnv` 显式键与最小宿主运行键（`PATH`/`HOME`/`TMPDIR`/`TEMP`/`TMP`，Windows 另含 `SYSTEMROOT`/`COMSPEC`），不继承其余进程环境；非零退出、启动失败、缺少 POSIX `sh` 或超时返回带位置错误且不缓存失败。`$(VAR)` 仍先读显式 env 再只读回退宿主环境。`source`/`osource`/`rsource`/`orsource` 只在 Repo 根内解析，拒绝绝对路径、反斜杠、控制字符、越界 glob 与 symlink 逃逸，检测循环（含 symlink 别名）并限制嵌套深度 64、文件总数 10000；`osource`/`orsource` 缺失仍忽略。`SetConfigPath` 在声明期以及 claim/恢复/preset/TUI menuconfig 复核，只接受 `SrcDir()` 内相对本地路径，拒绝绝对路径、Windows volume、反斜杠、控制字符与 `..` 段，并解析文件/父目录 symlink 与链后校验真实目标仍在规范化 `SrcDir()` 内（逃逸含缺失目标及环均拒绝；`SrcDir` 内缺失目标/父目录按规范化路径处理；`SetSrcDir` 仍允许 `..` 共享目录）。初始 `<Repo>/Kconfig` 与全部 `source` 入口同样校验规范化目标位于 Repo 根内。

**C 宏与 `autoconf.h` 注入边界。** 宏名/模板/选项名校验与 C 字符串字面量转义收敛到 `pkg/api/config_header.go` 的单一实现：`validMacroName`、`validateOptionMacroName`、`formatCStringLiteral`。所有出口（`collectConfigEntries`、`ConfigToDefines`、`ConfigToHeader`、`Option.MacroDefines`、全局选项导出、`query config`、`GenerateConfigHeader`/`GenerateConfigDefines`）共用同一校验与转义规则：选项名必须是可生成合法 `CONFIG_<NAME>` 的标识符字符（空白/引号/`#`/换行等拒绝），`SetMacroName` 固定名或安全模板及默认/choice/运行时渲染结果必须是合法 C 标识符，字符串值统一转义 `\\`、`"`、换行/回车/tab 及所有控制字节（三位八进制，含 NUL→`\000`）并打断 trigraph；`-D` 与 `#define` 引号内容一致，不产生裸换行、额外 `#define` 或坏 `-D`。脚本接口保持签名，遇到非法宏/值抛出可恢复的 `*BuildScriptError`；宿主调用点改用 `BindConfigHeader`/`BindConfigDefines` 在写 `autoconf.h` 或添加 `-D` 前返回错误，失败不落盘。既有合法输出格式（`CONFIG_NAME="hello"`、`CONFIG_INT=42`、`CONFIG_ARCH_ARM_CORTEX=1`、bool false `/* #undef */`）保持不变。为兼容 hl-demo 规范 board ID（如 `puya/py32f539/hl/hlt53-k137`），默认 choice 派生后缀与既有 `-`/`+` 一样把 `/` 归一为 `_`（生成 `CONFIG_BOARD_PUYA_PY32F539_HL_HLT53_K137=1`，同时保留原始字符串宏 `CONFIG_BOARD="puya/py32f539/hl/hlt53-k137"`）；只允许这三个 legacy 分隔符，空格、引号、`#`、换行、NUL/控制字符、`.`、模板渲染及 option 名中的 `/` 仍严格拒绝。

**插件 ScriptFS cwd 与工具链绝对 `InstallPath`。** 插件解释器的 ScriptFS 基准改为执行时进程 cwd（`SetBaseFunc` 读取 `os.Getwd()`），`Main` 初始化与 Cobra 命令回调一致；`os.Getwd`、相对 IO、`filepath.Walk` 和未显式 `Dir` 的 `exec.Command` 均以调用 `vmake` 的 cwd 为准，插件自有资源必须通过始终为绝对路径的 `ctx.PluginDir`/`ctx.RepoDir` 访问（旧插件用相对路径读自身文件需迁移）。工具链 `InstallPath` 只允许空或 clean 绝对路径，拒绝相对、`..`、Windows volume-relative 与 NUL/控制字符；`validToolchainReg`、`Manager.RegisterToolchain`、`Registration.RegisterToolchain`/`Commit`、`ValidateToolchainDefinition`、`InspectToolPaths`、`ResolveToolPath` 与 `Toolchain.CommandEnv` 全路径防御，失败不部分提交，解析器不会按 cwd 拼接相对目录或回退 PATH，绝对安装目录仍保持 `<InstallPath>/bin/<tool>` 严格解析与 PATH 隔离。

**受限只读查询解释器（非 OS 沙箱）。** 查询命令（`inspect`、`query`、`query targets`、`query config` 配置阶段、`deps graph|why|check`、`check-symbols`）不再保留旧 dry-run 兼容路径，而由 `cmd/vmake/inspect_session.go:openInspection` 统一启用 `LockPolicy.ReadOnlyScripts`，用受限解释器运行 `Main`/`OnConfig`/`OnBuild` 等脚本阶段。写删/建目录/符号链接/重命名、进程执行、网络客户端、`Chdir`、`os.Exit`/`syscall`、`os.Process` 信号/等待/释放、`log.Logger` 致命方法、有副作用的 `api`/`toolchain.Manager` 方法与 `reflect` 调用以 `read-only inspection` 非 0 失败（`inspect` 为 `VMAKE_E_INSPECT`），不再退化为目标声明警告；零值上下文和 `OnBuild` 返回后的后台 goroutine 同样被拒绝。查询时远程信任检查只读，`--yes` 不写 `trust.json` 或锁文件。这是解释器能力限制而不是 OS 沙箱或文件系统隔离，仍只检查可信项目；查询不提供副作用开关，`OnBuild` 继续遵循纯声明约束（ADR-0009）。

**脚本 watchdog 与硬取消。** 每个解释执行的生命周期、KConfig、生成器、安装过滤与插件 Main/Cobra 命令回调都由进程级 `internal/scriptwatch` 记录，`--script-timeout` 限定单次回调和其子进程的墙钟时间（默认 0 关闭）。超时先把当前 build/test 报告原子收尾为 `failed` 并带 `VMAKE_E_SCRIPT_TIMEOUT`，SIGINT/SIGTERM 先取消外部命令组并在约两秒宽限期后把不协作回调的报告收尾为 `cancelled`，随后才由唯一受控路径 `internal/scriptwatch.HardExit` 退出（`Execute()` 之外唯一允许的生产硬退出）；外部 SIGKILL、宿主崩溃或首次报告写入失败仍可能留下 `running` 记录，因此 `running` 不是存活证明。静态符号表拒绝 `os.Exit`/`syscall`/`flag`/`testing`/真实 `log` Fatal/`os.File.Chdir`，反射、低层动态绕过和 `runtime.Goexit` 不在静态保证内；`RegisterFlagCompletionFunc` 的 Cobra 包级回调不在 watchdog 覆盖内。旧脚本若依赖退出或直接切目录，必须改为返回错误并使用 `ctx.Run*`/`RunIn`。

**信任 fail-closed、`VMAKE_HOME` 与凭据脱敏。** 信任记录按 `kind:name` 保存，但必须同时具备非空查询 URL 且与记录 URL 完全一致（registry origin、native URL 模板或扩展 origin），不绑定 commit 或工作树状态；缺失/空/不可读 origin 与旧无 URL 记录一律视为未信任并按 fail-closed 报错，旧记录保持只读，迁移需显式 `repo/ext trust --url`，更新保持信任、remove/untrust 撤销。`VMAKE_HOME` 作为存储根每次调用重新解析（默认 `$HOME/.vmake`），`VMAKE_TRUST_ALL=1` 仅在存在绝对且不同于 `$HOME/.vmake` 的隔离 `VMAKE_HOME` 时生效并打印一次警告，否则信任检查失败。对象缓存按去凭据归一化 URL 共享命名空间，`vmake-cache.json`、错误、日志、`cache list` 与展示输出经 `repo.RedactURL` 脱敏，git 命令仍接收原始 URL；安装清单与锁文件为恢复功能仍可能包含原始 URL，不应直接粘贴到不可信日志/工单。所有测试、快照与 CI 必须使用仓库外一次性 `HOME`/`VMAKE_HOME`/`VMAKE_CACHE`/`TMPDIR`，绝不读写 live `~/.vmake`。

**安装前缀、路径与多 unit 事务。** `SetInstallDir`、`AddInstalls` 与 post-link 目的地只接受安装前缀内的相对斜杠路径；声明期与写入前统一经 `internal/fs.ResolveInstallDestination` 解析，拒绝越界、symlink/别名逃逸、FIFO/非普通文件、保留元数据路径与所有权标记伪造。安装先在同前缀临时区暂存并核对源/目标 SHA-256，再替换前缀；失败或中断保留上一版交付和 `manifest.json`，绝不部分提交。多 unit 只允许一个前缀和一次事务：CLI `--prefix` 覆盖全部包前缀，否则包的 `SetPrefix` 必须解析到同一默认前缀；只有单 unit 可把包重定向到另一个已验证的绝对外部前缀，且该前缀不随默认前缀清理/回滚。无 `--install` 的构建不发布 artifacts。

**配置严格性与声明式目标校验。** 配置各层拒绝未知 JSON 字段、错误对象形状和无键条目；缺失或无效的 `-c/--config`、`.vmake/local.json` 游标或 `.vmake/project.json` 默认配置直接报错，不静默回退。`config check [--all]` 严格校验选项名/类型/枚举、包可达性和声明式目标声明（不再使用旧 dry-run 路径）；多 unit 按选中单元及上游依赖核对全局选项与键，显式 `@unit:` 全局选项必须在该单元生效，广播 `-s` 只对匹配单元生效。显式空值遮断与继承差异由 `ConfigSession` 统一计算，保存失败或重载冲突保留草稿。

**测试隔离与 CI 门禁。** 测试 helper 与 `test_data/_snapshot` 为每次运行创建仓库外临时根与 `HOME`/`VMAKE_HOME`/`VMAKE_CACHE`/`TMPDIR`，清除 Git 定位变量并设置发现上限；`test_data/25_subpackage/setup.sh` 尊重传入的 `VMAKE_HOME`，只在该临时根注册/信任 `subtest` 仓库。Git 相关 fixture 必须初始化自己的仓库并核对 toplevel；外层仓库回归只在一次性外层仓库内放宽上限，逐项核对 branch/HEAD/index/哨兵内容，发现意外变化只保全证据并失败，不自动恢复。`.github/workflows/{ci,windows}.yml` 在首个编译/测试前调用 `scripts/ci_preflight.py` 设置外置临时根和 Go 缓存，捕获并校验源码 checkout 状态（兼容 detached），用 `scripts/ci_required_tests.py` 输出 skip 清单并强制 Issue 09 Git 边界回归、`TestURLReadsOrigin` 与 `TestManifestPathModuleRoundTrip` 必跑且不得跳过/缺失；Linux 另跑关键 fixture、snapshot 子集、race 核心包和 `scripts/coverage.sh` 原子覆盖门禁（记录总加权基线与 `pkg/kconfig`、`internal/scriptfs`、`pkg/pipeline` 关键文件、`cmd/vmake` cache/completion/update 文件阈值）。Windows workflow 触发为 PR/schedule/manual，保留 `TestDeclarePackageTargetsDeclarativeWiring` 的显式 skip 并记录阻塞原因，因缺少 `baseline-windows/` 暂不启用 snapshot 基线对比。相关实现见 Issues 01–09 及各自验证记录。

## DD-52: 声明式配置收敛与只读 CLI 裁剪

- 状态: accepted（采用者显式授权的 DD-34 例外）
- 背景: `Option.SetShowIf(func(*ConfigContext) bool)` 为零调用黑盒闭包，无法静态导出至 `inspect`；包内整数范围与组合互斥约束散落在 `OnBuild` `panic` 中，依赖物化源码与交叉工具链才能暴露错误；`vmake query` 子命令树与 `vmake deps why` 和 `inspect` / `config explain` / `deps graph` 高度重叠。
- 决策:
  1. 将 `Option.SetShowIf` 签名收敛为 `SetShowIf(api.Condition)`（`ShowIf() (Condition, bool)`），删除运行时闭包求值；新增 `Option.SetRange(min, max int)`（`Range() (int, int, bool)`）与 `ConfigContext.RejectIf(c api.Condition, reason string)`，在配置求值与校验阶段直接拦截。
  2. 移除 `vmake query`（含 `query targets`、`query config`）与 `vmake deps why`（修订 DD-39、DD-45 中的相关命令面）。
  3. `vmake inspect` 直接消费 `EffectiveConfig` 的单一真源溯源，按需输出 `optionDefs.<opt>.{min, max, showIf}` 与 `packages[].{derivedFrom, explicitScope, rejectRules}`（`explicitScope` 投影为 `"unit" | "cli"`）。
- 涉及代码: `pkg/api/{option,condition,context}.go`、`pkg/config/engine.go`、`pkg/pipeline/{inspect,loaded_workspace}.go`、`cmd/vmake/{root,deps_cmd,inspect_cmd}.go`

## DD-53: 根单元声明式跨单元依赖、自顶向下默认派生与未激活单元白盒启用

- 状态: accepted
- 背景: 多构建单元配置中，`install: true` 的交付单元是整包构建闭包的根，但配置期缺少根单元对按需子单元的声明式依赖边与默认选项派生能力，导致工程不得不把产品级拓扑开关下沉到子单元并在 `OnBuild` 经 `TargetMeta` 反向控制根单元；同时未激活子单元在 TUI 与 `inspect` 中缺少白盒激活条件，TUI 也曾按字母序将交付根单元排在末尾。
- 决策:
  1. 在 `ConfigContext`（`OnConfig`）新增声明式 `ctx.RequireUnit(units ...string)` 与 `ctx.RequireUnitIf(c api.Condition, units ...string)`（静态校验条件并导出至 `vmake inspect` `packages[].unitRequires`，目标单元名仅在条件命中时惰性校验）；在 `DepConfigContext`（`OnConfigureDeps`）保留 `ctx.RequireUnit(units ...string)` 供动态引用解析，并扩展 `SetDefault`、`HasOption`、`IsExplicit` 支持已声明子单元的 `"@<unit>:<pkg>"` 单向默认派生（溯源记录为 `"@<callerUnit>:<callerPkg>"`，禁止跨单元值读取，环依赖与跨单元派生冲突 fail-closed）。
  2. 多单元配置期从 `install: true` 交付根单元自顶向下求值（`--unit` 构建/巡检同样先注入来自根单元的跨单元派生项，`config check` 严格校验未激活单元的预配置选项，`inspect --no-targets` 无需 `OnBuild` 即可报告 `inactiveUnits`、`dependsOn`、`unitRequires` 与跨单元 `derivedFrom`）。
  3. 配置工作台与 TUI 将 `install: true` 交付根单元置顶并标注交付根属性；修改根单元选项时实时刷新子单元激活态与派生预览；切换到未激活子单元 `[unit ○]` 时白盒展示上游 `RequireUnitIf` 控制条件，支持 `E` 键或点击横幅在唯一无歧义条件下一步启用（复杂或多候选条件则跳转到上游控制选项并支持 `Esc` 返回）。
- 涉及代码: `pkg/api/{condition,context,bind,script_methods}.go`、`pkg/config/{engine,impact,session,unit_activation,workbench}.go`、`pkg/pipeline/{static_facts,phases,config_engine,config_validate_multi_unit,stage_config,loaded_workspace,multi_unit,declarator,inspect,inspect_multi_unit,config_preview,config_workbench}.go`、`pkg/tui/{i18n,translations,layout,multi_unit,graph,app}.go`、`cmd/vmake/inspect_cmd.go`

## DD-54: 退役顶层 `shared` / `@shared:`，收敛为唯一跨单元 DAG 配置机制

- 状态: accepted（修订 ADR-0006 §3 与 ADR-0016 §2）
- 背景: DD-53 引入根单元声明式 `RequireUnit` / `RequireUnitIf` 与自顶向下 `OnConfigureDeps` 跨单元 `SetDefault("@unit:pkg", ...)` 后，配置层同时保留了顶层 `"shared"` JSON 块、`@shared:` CLI 前缀、`ProvenanceShared`、工作台 `sharedPolicyPackages` 启发式写回以及 TUI `w` 写入域切换，形成双轨共享机制、双重溯源与领域泄漏。
- 决策:
  1. 彻底退役顶层 `"shared"` JSON 字段、`@shared:` CLI 前缀、`ProvenanceShared`、`SharedScope`、`sharedPolicyPackages` 与 TUI `w` 写入域切换，遇到遗留 `"shared"` 字段或 `@shared:` 参数直接 fail-closed 并提示迁移至根单元 `OnConfigureDeps` 或 `extends`。
  2. 跨单元选项收敛为单一有向无环配置模型：`Default < Derived（含根单元 OnConfigureDeps 跨单元 SetDefault，同样注入 OnConfig RequireUnitIf 声明的未激活或 --unit 请求子单元） < Chip < Toolchain < Extends < Unit < Override`，`inspect` 的 `explicitScope` 收敛为 `"unit" | "cli"`。
- 涉及代码: `pkg/config/{engine,units,store,workbench,session,session_changes,guidance,unit_activation}.go`、`pkg/pipeline/{config_engine,config_mutate,config_validate,config_workbench,loaded_workspace}.go`、`pkg/tui/*`、`cmd/vmake/{config,config_explain}.go`

## DD-55: 第五轮架构深化——八处模块下沉与接口收敛

- 状态: accepted（含采用者授权的 `config explain -s` 多单元广播对齐）
- 背景: DD-52/DD-53/DD-54 完成声明式配置与多单元 DAG 收敛后，代码库仍残留八处跨包重复编排与浅层传递结构：单/多单元在 `deps`、`clean`、`config check`、`InspectProject` 与 `-s` 临时覆盖上各自保留分叉；`config.Workbench` / `WorkbenchScope` / `SessionInput` 与 `ConfigSession` 双层镜像，TUI 额外复制 10 项目录字段并自行维护 `ExplanationView`、**直接启停**启发式与仅识别单子句的未激活单元启用逻辑；`PackageLayout`/`BuildKey` 与 `OnBuild` 声明回调在构建、巡检与严格校验间多处拼装；工具链静态就绪性校验与进程级全局 `toolchain.Manager` 分散在多个包；只读脚本符号裁剪让底层 `internal/yaegibase` 反向感知上层方法名；Kconfig 多单元物理 `.config` 认领冲突规划、补丁恢复与 `menuconfig` 暂存散落在 `pkg/pipeline` 与 `pkg/tui`；`cmd/vmake` 仍遗留 DD-43 第 6 条列出的包级标志与 `cachedProjectDir`。
- 决策:
  1. **1..N 工作区单一求值主干**：`deps`、`RunCleanUnits`、`ValidateConfigStrict`（统一使用无安装副作用的 `installedTools`）、`InspectProject` 与 `(*LoadedWorkspace).ApplyEphemeralOverrides` 统一走 `prepareUnitContexts` 1..N 求值主干（单单元作为 `N=1` 特例）；`vmake config explain -s` 与 `build -s` / `inspect -s` 对齐，支持多单元无前缀广播 `-s` 并保留 `ProvenanceOverride`（`"override"`）。
  2. **配置会话单一模型与引导内聚**：删除 `config.Workbench`、`WorkbenchScope` 与 `SessionInput`；`ConfigSession` 直接绑定不可变 `*config.Catalog` 与四回调 `config.Ports`（`EvaluateDraft`、`CheckDraft`、`LookupToolchain`、`SanitizeDiagnostic`），内聚无头批次 `ApplyBatch`（保留 `--unset` 修复坏配置能力）、单遍 1..N `RefreshDraft(includeActivity)`、会话级 `ExplanationView`、`CommitContext` 发布前草稿门禁、`PackageActivity`、**直接启停** `TogglePackage` 以及支持 `All`/`Any`/`Not`/`In` 全条件语法树试改与 `UndoSuggestion` 的 `ActivateUnit`；`tui.Input` 直接接收 `*config.ConfigSession`。
  3. **单一布局真源与声明器契约**：`pkg/pipeline/layout.go:resolvePackageLayout` 统一实时构建与锁文件巡检的 `LayoutFacts` → `PackageLayout` 推导；`buildPackageCallbacks` 统一声明与构建的依赖查询回调；`applyBuildContextConfig(..., emitDefines)` 在只读声明与 `config check`（`emitDefines: false`）中执行与真实构建一致的 `ImportConfig` 可见性及 `GenerateConfigDefines` C 宏合法性校验，且不重复注入 `-D` 宏。
  4. **工具链需求门禁与调用级管理器**：`pkg/toolchain/gate.go` 收口四级静态**工具链需求门禁**（`BindGateLoadable`、`BindGateDefinition`、`BindGateToolchain`、`BindGateCompilerTools`），供构建绑定与 `--toolchain-readiness` 共用；新增 `toolchain.BindNewManager()` 并通过 `ResolveParams.Toolchains`、`runEnv.Toolchains` 与 `cliApp.toolchainManager()` 按调用传递实例（默认共享进程级插件工具链注册，静态巡检及并发测试可注入独立实例）。
  5. **自包含只读脚本表与 Kconfig 规划下沉**：`pkg/api` 与 `pkg/toolchain` 各自维护 fail-closed 只读脚本符号表（宿主辅助函数统一使用 `Bind*` 前缀并由 allowlist 测试门禁），`internal/yaegibase` 回归纯标准库沙箱底座；`pkg/kconfig` 新增 `*kconfig.Plan`（`BuildPlan`/`Restore`）与外部编辑器暂存辅助（`NewExternalEditor`/`GenerateProtectedPreset`），使 `pkg/tui` 与 `pkg/toolchain` 彻底解耦。
  6. **完成 DD-43 零包级命令标志与无状态检视入口**：删除 `cmd/vmake/build_flags.go`、`cachedProjectDir` 与包级命令标志变量，合并三套工程根解析为 `cliApp.resolveRoot`（`findProjectDir`/`findProjectDirSoft`/`resolveProjectRoot`），并将 `app.openInspection` 收敛为不修改 `app.session` 的无状态请求运行器（统一托管根解析、输出静音与只读 `storage.Inspect` 锁生命周期）。
- 涉及代码: `internal/yaegibase/*`、`internal/scriptcall/call.go`、`pkg/api/*`、`pkg/toolchain/*`、`pkg/kconfig/*`、`pkg/config/*`、`pkg/pipeline/*`、`pkg/tui/*`、`cmd/vmake/*`、`GLOSSARY.md`。

## DD-56: VMake 2.0 五阶段脚本契约收口、正名单符号门禁与 1.x 冻结退役

- 状态: accepted（正式退役 DD-34 的 1.x 只增不改冻结，完成 DD-39 与 DD-40 留待 2.0 的清理项；详见 [ADR-0017](adr/0017-v2-closed-loop-script-contract-and-positive-allowlist.md)）
- 背景: DD-34 在 1.x 期间冻结了脚本符号面与遗留兼容结构（包括 DD-40 明确留待 2.0 删除的 `api.SourceOrigin`、以及 `OnPackage`/`SetOnApply`/`OnInstall`/`BuildContext` 执行方法/`...any` 变参/不对称 registry `RecipeDir`/`KConfigTree` 回调模式与 `build.go` 中的 `pkg/toolchain` 挂载）。随着 VMake 2.0 容器与多单元架构就绪，需要在 2.0 边界一次性闭合脚本生命周期与符号白名单。
- 决策:
  1. **退役 DD-34 并落地五阶段脚本契约（ADR-0017）**：收敛为 `Main` → `OnConfig` → `OnConfigureDeps`（`SetDefault` 对同阶段后续未显式覆盖的跨包读取含 `Matches("<dep>:<opt>")` 立即生效）→ `OnBuild`（纯声明，返回即冻结；提供 `DepSourceDir`/`LookupDepSourceDir` 与 `Package.Patches()` 对称查询，`Target.SetSkip` 支持 `TargetBinary` 与 `TargetVoid` 测试目标）→ `SetBuildFunc(*api.ActionContext)` / `OnClean`；统一 `local`/`native`/`registry` 四目录契约（`RecipeDir`/`RecipePath`、`SourceDir`/`SourcePath`、`BuildDir`/`BuildPath`、`StagingDir`/`StagingPath` + `SetStagingDir`，取代 CMake 偏向的 `CMakeInstallDir`/`SetCMakeInstallDir`；`AddOutputs`/`AddNamedOutput` 相对路径锚定 `BuildDir()`），全部字符串列表变参改为 `...string`，只读选项访问器收敛为 `Bool`/`String`/`Int`/`Matches`。
  2. **完成 DD-39 与 DD-40 遗留模型收口**：删除 `api.SourceOrigin`（`SourceLocal`/`SourceRemote`），`buildscript.Source` 与 `build.PkgBuildMeta` 统一使用 `Remote bool`；删除 `api.InstalledPackage`，安装清单版本映射收敛为 `InstalledVersions map[string]string`（配合 DD-52 已移除的 `vmake query`/`deps why`，项目模型与命令面再无 1.x 双轨残留）。
  3. **59 项正向 Yaegi 白名单与工具链包卸载**：`pkg/api/yaegi_symbols.go` 改为 59 项显式正向白名单，结合 `pkg/api/script_methods.go` 锁死全部可见方法，宿主内部绑定全部迁入 `api.Bind*`，退役 `KConfigTree`/`SetTree`/`OnEval`/`OnLoad`；从构建脚本与 `script.module` 辅助包卸载 `pkg/toolchain`（仅扩展插件通过 `toolchain.PluginYaegiSymbols()` 挂载，并在 `plugin.Context` 新增 `AddGlobalLinks`）。
  4. **`vmake doctor` V2 迁移静态检查**：新增 AST 级 `checkSourceV2Migration` 与 `checkScriptExportsV2Migration`，同时扫描 `build.go`（含同目录合并 `.go` 文件）与 `vmake.json` `script.exports` 导出的 Go 辅助包目录（忽略 `*_test.go`、注释与字符串字面量），精确拦截已移除的 1.x API 选择器与 `pkg/toolchain` 导入。
- 涉及代码: `pkg/api/{yaegi_symbols,script_methods,bind,package,context,action_context,target,option,kconfig}.go`、`pkg/buildscript/*`、`pkg/toolchain/*`、`pkg/plugin/*`、`pkg/build/*`、`pkg/pipeline/*`、`cmd/vmake/doctor_cmd.go`、`cmd/vmake/skills/vmake/**`、`docs/**`。

## 已知限制 / 待议

> 历史限制 1（本地无子包/裸名扫描）、4（子包路径歧义）、5（父包无法引用子包）、6（`skipDirs` 子包扫描误跳过）已由 [ADR-0001](adr/0001-separate-module-containers-from-packages.md)（VMake 2.0 模块容器与构建包解耦 + O(1) 路径懒加载）彻底消除。
