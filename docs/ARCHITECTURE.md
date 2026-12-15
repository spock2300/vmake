# VMake 架构文档

## 运行时执行流程

vmake build 执行三个阶段：

```
[--manifest: ImportManifestIntoLock 将清单版本锁定写入 vmake.lock v2]
    │
Phase 1: AddRequires
    加载模块清单 vmake.json → 从根构建包（roots / "//"）按路径懒加载 build.go → 收集依赖
    │
Phase 2: 配置准备 (pipeline.CollectStaticConfig + pipeline.ApplyConfigured)
    ├── UpdateOrder — 更新拓扑排序
    └── OnConfig（每工程仅一次，写入不可变 LoadedWorkspace）→ 收集 Option/KConfig/ChipProfile 定义
        → 合并全局选项 (api.MergeGlobalOptions) → per-unit ApplyConfigured 运行 OnApply 回调
    │
Phase 3: OnBuild (pipeline.RunBuild)
    ├── prepareBuildUnit — 统一准备 prelude：resolveNeeded（通过纯 Resolver.FilterPackageDeps +
    │   DepGraph.OrderWithDeps 计算单元依赖与拓扑序，不修改共享 DepGraph → 从入口根 BFS 收集 needed）
    │   → resolveActiveChip → resolveBuildConfig → 聚合 global flags（raw/effective/hash）
    │   inspect 通过 prepareInspectUnit 复用同一 prelude
    ├── prepareConfig — 收集包选项；使用 prelude 的 needed/effective flags（deps 窄路径可为 nil）
    ├── newSourceStage — 解析各包 SourceDir
    ├── prepareAllPackages — 物化外部模块容器与 SetGit 独立上游源码（--locked 时先校验 vmake.lock v2）
    ├── applyPatchesToNeeded — 在各容器/源码唯一的工作树上就地应用（git apply --3way，已应用自动跳过）
    ├── verifyLocked / writeLockfile — 校验或写入 .vmake/vmake.lock（v2：containers + sources）
    ├── restoreKConfigs — 恢复 KConfig 配置
    ├── executeOnBuild — 执行 OnBuild 回调 → 生成 Target
    ├── NewBuildGraph — 构建依赖图 → 拓扑排序
    ├── BuildJob.Run — 单 Scheduler 按 (toolchain, platform, host, tool demand) 缓存 toolProfile
    │   └── newScheduler → scheduler.BuildAll()
    │       └── runClosure（BuildGraph.ActiveClosure DAG，workers = -j；独立目标并行）:
    │           ├── resolveTarget（解析 include/define/flag/dep/genrule）
    │           ├── runGenRules（二进制头文件生成等）
    │           ├── generateConfigHeader（可选配置头文件）
    │           ├── compile（compileAll 并行编译源文件）
    │           ├── link（finalizeTarget：prebuilt symlink/复制、链接、void BuildFunc）
    │           ├── postLink（objcopy/size/strip 等后处理）
    │           └── publishTarget（发布产物到 InstallDir）
    ├── 一次性写入 compile_commands.json
    │
    [构建完成后：vmake test 以 IncludeTests=true 构建，再执行测试二进制]
    │
(Optional) Install
    事务化备份并重建 `--prefix` 或默认安装前缀（失败或中断自动回滚上一版交付）
    → 复用构建期 OnBuild 声明并执行 OnInstall 回调收集安装项
    → ArtifactInstaller.InstallAll → 安装目标产物 → 生成 manifest.json 并提交事务
```

`RunBuild` 与 `InspectWithOptions` 共享 `buildPrelude`：needed/chip/config/global flags 只由 `prepareBuild` 推导一次；`deps status/fetch` 走窄版 `resolveNeeded`，不解析 toolchain。`RunBuild` 内部按阶段拆分状态：`runContext`（请求与共享会话）、`configStage`（needed/options）、
`sourceStage`（源码树、lock、补丁、KConfig）、`declareStage`（OnBuild 绑定与 target）、
`planStage`（BuildGraph/BuildJob）。各阶段只通过显式字段传递状态；`pkg/api`、`pkg/plugin`、`pkg/toolchain` 导出 API 不变。
`Scheduler` 内部按 resolve/compile/link/postlink/publish 分文件，执行语义与产物路径不变。
### 单一职责模块（架构收敛）

- 解析决策：`pkg/resolver.LockQuery`（`PinFor`/`IgnoredFor`/`LockEntry`/`Decide`）是 target/float/pin/lock/native 优先级的唯一实现；`pkg/pipeline.lockDecisions`/`projectLock` 是锁文件投影与 `--locked` 比较的唯一入口。
- 增量动作：`pkg/build.plannedAction` + `runPlannedAction` 统一 compile/link/void 的签名、执行与记录（`actionRecordVersion = 5`）；输入按内容哈希，构建链产物（link 的 object、依赖产物、prebuilt 源，`plannedAction.StatInputs`）与输出按 size/mtime/mode 校验；增量 `TargetVoid` 独立记录去注释规范化 `ScriptDigest` 与 `AddActionInput` 摘要，使 `--explain` 明确区分脚本/辅助包变更与动作输入变更；`Compiler.planCompile` 是编译命令的唯一推导，`compile_commands.json` 使用同一计划的 display 命令。
- 包激活：`pkg/pipeline.ActivatePackage` 是唯一激活路径，没有激活模式；每个调用方提供一个 `Configure` 回调（`DeclareTargets`/`declareUnitDryRun` 装 stub 依赖回调，`executeOnePackage` 装真实回调）。
- 脚本方法面与阶段求值：`pkg/api/script_methods.go` 的 allowlist/pending 清单 + `TestScriptMethodManifestMatchesVisibleSurface` 反射注册类型（含提升方法），新增/删除导出方法必须显式分类；宿主阶段执行统一经 `pkg/api/bind.go` 的类型化 `api.BindEval*` 求值器（`BindEvalRequire`/`BindEvalConfig`/`BindEvalApply`/`BindEvalBuild`/`BindEvalInstall`/`BindEvalClean`/`BindEvalConfigureDeps`），`*api.Package` 仅持有不可变包定义。
- 根/needed：`pkg/pipeline.ComputeNeeded` 是构建 needed 的唯一计算；`RootsFromEdges` 是 deps/inspect 报告图的唯一根计算。
- 全局 flags：`toolchain.Manager.ToolchainGlobalFlags` 只保存 toolchain/extension globals；项目 flags 由 `pipeline.aggregateGlobalFlags` 显式合并，`build.HashGlobalFlags` 哈希显式值。
- 配置求值与编辑：`pkg/config.ConfigEngine` 是唯一求值引擎（单遍拓扑求值 `[]ConfigTier`、9 值 `Provenance`、活动 `ChipProfile`、toolchain/platform/build axes 与非致命 `Diagnostics`/`BlockingError()`）；1..N 单元编辑与持久化统一走 `pkg/config.ConfigSession`（`Set`/`Revert`/`Clear`/`Reset`/`Commit`）与扁平 `config.Workbench` + `[]WorkbenchScope`，`pkg/tui` 不维护影子 provenance。构建从 `RuntimeContext.Values()`/`PackageValues()` 读结算后的值；inspect/query 用 `EffectiveConfig.Export` 导出声明的选项，而不是平台回退值。交互工作台用单元计划显示消费关系；配置失败的单元保留真实名称与只读诊断，无可编辑单元时禁止保存。无头编辑按单元合批、按输入顺序校验，不运行展示预览。`ConfigSession.Changes()` 由原叶与草稿的持久化差异产生；`Commit` 先基于打开时读到的继承文件解析新基准，再发布并更新会话。`config.PublishFile` 检查选择器、叶与有效继承链，在同目录临时文件替换前再次核对，失败不推进基准。交互保存由命令注入 `tui.Input.Save`，成功才退出；冲突不自动合并，确认重载后通过 `openProject` 和原工程锁重新建立工作台，成功才替换草稿。`Ctrl+D` 从 `Changes()` 定位修改，`F1` 查看帮助，`u` 列出单元。临时覆盖只在内存发布，保留磁盘摘要。不遵守工程锁的外部写入仍可能发生在最后核对与替换之间。
- 源物化：`repo.SourceStore` 是唯一边界——`WouldMaterialize(SourceSpec)` 与 `Materialize(SourceSpec)` 共用同一复用判定，`SourceHandle{Dir, Commit}` 是唯一返回；版本/ref/commit/补丁策略由 `pipeline.sourceSpecFor` 一次投影（横幅与 fetch 消费同一 `SourceSpec`）。resolver 探测与 manifest restore 保留显式简化请求（`ResolveOnly`、仅 ref）。
- 包位置与制品：`repo.SourceStore` 与正交模型 `RecipeDir ⊥ SourceSpec`（`InPlace` / `Git`）统一管理 `.vmake_deps/src/<canonical-key>/` 源码物化与 `.vmake_deps/out/<canonical-key>/<keyDir>/` 远程输出（详见 `ADR-0008`）；`build.PlacementFor`（`Scheduler.placementFor` 委托）统一产物、PE import library、暂存与安装路径，`TargetFacts` 同时携带解析后的 `VersionScriptPath`，`inspect`/`check-symbols`/`test` 复用同一构造器；ELF/`nm` 符号审计收归 `pkg/symcheck`（`Audit` + `ReadExportsFunc`），`vmake.json` `script.exports` 校验收归 `pkg/buildscript.Manifest.ValidateScriptExports`。
- 依赖字符串：`build.ParseDependencyRef`（`parseDependencyRef` 的导出形式）是 `target`/`pkg:target`/`pkg/sub:target`/`pkg:*` 的唯一解析，graph/`pkg/pipeline` 边投影/命令层共用；`build.BuildTargetGraph`（单一入口：`Strict: true` 严格构建图、`Strict: false` 无错审计图，供 `pipeline.BuildUnifiedGraph` 与 `(*ProjectInspection).CheckDeps` 共用，见 ADR-0009）共享 `pkg/build/graph.go` 的单遍展开引擎 `resolveDepSpec`，统一目标存在性校验、`Unmaterialized` 容忍、`internal/` 可见性与环诊断（DD-22、DD-36）。
- 阶段写模型与不可变工作区：`LoadedWorkspace`（`pkg/pipeline/loaded_workspace.go`）持有不可变 `Resolver`/`DepGraph` 与全工程单次 `OnConfig` 结果（不修改共享 `*api.KConfigEntry` 或 `DepGraph.Packages[*].Deps`）；各 unit 独立保存过滤后的 `activeDeps`/`activeOrder`/`kconfigPresets`/`applyGlobalFlags`，不再有 `Configuration` 回滚镜像、`CloneForUnit` 或 `snapshotEagerDeps`/`restoreEagerDeps`。
- 检查命令会话与统一 1..N 声明：`cmd/vmake/inspect_session.go:openInspection` 统一根解析、`quiet.ProbeScope`、`openProject` 与 1..N `pipeline.InspectProject`（缓存每个构建单元的最终声明；宿主工具包先按无编译器布局声明，仅当发现非 Void 目标且编译器绑定改变目录时重声明该包一次）。inspect/query/query targets/check-symbols/deps graph|why|check 均不区分单/多 unit 分支，只保留输出 schema、诊断文案与错误映射。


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
    └── 删除当前配置的构建产物（本地包 build/<keyDir>/，外部模块容器 <tree>/out/<memberDir>/<keyDir>/；member 为容器内构建包相对路径，根包为空）

仅当 `pipeline.Require`（依赖解析）失败时，`openProjectBestEffort` 返回 ok=false，`clean --all` 降级为扫描目录并清理全部构建产物；
配置加载或 `pipeline.Configure` 失败仍直接报错；普通 `clean` 在 Require 失败时报错并提示改用 `--all`/`distclean`（降级路径不执行 OnClean 回调）

`clean`、`distclean` 和 `pkg clean` 同时删除 `build/vmake-build.json` 与 `build/vmake-test.json` 报告（见 `docs/BUILD_RESULT.md`）。

`distclean` 按同一套规则清理全部配置的构建产物后，再删除 `install/` 与 `build/compile_commands.json`，
但保留 `.vmake_deps/` 中已下载的工作树（`src/`、`state.json`），下次构建直接复用；传 `--purge-sources` 才连同工作树一起删除。
```

### Build Flags

| Flag | Short | Description |
|------|-------|-------------|
| `--toolchain` | | 覆盖工具链 |
| `--install` | `-i` | 构建后安装 |
| `--prefix` | `-p` | 安装前缀（默认: `./install/`） |
| `--install-type` | | 安装类型: `runtime`（默认）或 `sdk` |
| `--manifest` | | 从 manifest 文件锁定版本 |
| `--tests` | | 包含测试目标 |
| `--jobs` | `-j` | target、target 内部编译及 Make/CMake helper 的共享并行上限；独立 target 按依赖 DAG 并行（0 = NumCPU，1 = 串行，负数报错，ADR-0013） |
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
      "name": "myapp",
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

- 本地包: `source: "local"`，版本来自 `git describe`，`ref` 来自 `git rev-parse HEAD`（完整哈希），`path` 相对于 cwd
- 本地包即使未进入本次 needed/构建集合也会写入清单；远程包在进入本次构建或作为被活跃构建包导入的纯脚本辅助包外部容器时写入清单
- Native 包: `source: "native"`，`url` 来自 `node.Native.GitURL`，`ref` 来自 `node.Native.Versions[version]`
- Registry 包: `source: "registry"`，`url` 来自首个 `GitURLs()`，`ref` 来自 `node.Pkg.Versions()[version]`
- 安装前只清理 `--prefix` 或默认前缀；包内 `InstallContext.SetPrefix` 指向的其他目录不会被清理

CLI: `vmake manifest show <path>` / `vmake manifest checkout <path> [name]`

### Phase 1: 构建脚本加载与依赖解析

```
vmake.json (roots/modules/sources)  LoadBuildScript          Resolve
按入口根与依赖路径懒加载 build.go      yaegi 解释执行构建脚本    解析容器与构建包图
     │                                    │                       │
     ▼                                    ▼                       ▼
[]Source                             *api.Package            Graph
                                     ├─ Options              ├─ Containers map (模块容器)
                                     ├─ requires             ├─ Order []
                                     └─ buildFuncs           └─ Packages map (*PackageNode)
```

1. 解析根模块清单 `vmake.json`（可选；有根 `build.go` 且无 `vmake.json` 时默认 `roots: ["//"]`），按需通过 `containerAdapter`（`local` / `native` / `registry`）按路径加载构建包 `build.go`，不再递归扫描未引用目录
2. `buildscript.LoadBuildScript(src)` 用 yaegi 解释器加载包目录内的 `.go` 文件（`MergeGoSources` 源码合并 → `Eval` → 查找 `Main` → 调用 `Main(*api.Package)`)
3. `resolver.Resolver` 递归解析 `AddRequires` 声明的纯包 ID（无内联版本约束；版本约束集中声明在各模块的 `vmake.json` `modules` / `sources`），生成双层 `Graph`（`Containers` 模块容器表 + `Packages` 构建包图与拓扑排序）
4. `Resolver.ResolveAll` 在 Phase 1 内完成全部容器与构建包解析：原生模块容器（`<repo>/<module>`）在 Phase 1 选定版本并通过 `EnsureSource`（ResolveOnly）物化浅工作树以按路径加载其 `build.go`；registry 包与 `SetGit` 独立上游源码的下载物化延迟到 Phase 3 `prepareAllPackages`（`EnsureSource`）

源码准备后、OnBuild 前自动应用补丁：补丁仅就地应用到 vmake 托管的工作树（统一位于 `.vmake_deps/src/<canonical-key>/src`：原生容器/registry 为 `<repo>/<owner>`、own-Git 成员为 `<repo>/<mod>__<memberDir>`、本地 `SetGit` 为 `local/<memberDir>`），普通本地源码（无 `SetGit`）、`vmake pkg link` 与 `0.0.0-path` 本地路径模块均视为用户自管并拒绝打补丁；同一 commit 已锁定时，补丁集变化先 `checkout --force --detach` + `clean -fdx` 恢复，不重新抓取对象，整套补丁完成后在 `state.json` 记录 `patchesApplied` 以跳过后续重复应用。补丁内容按声明顺序进入远程构建键与工作树身份；本地 `SetGit` 构建包的工作树身份也包含补丁集，但本地 `BuildDir` 不随补丁集变化轮换。

源码：`pkg/manifest/`, `pkg/buildscript/`, `pkg/resolver/resolver.go`, `pkg/resolver/container_adapter.go`

### Phase 2: 配置收集

```
OnConfig 回调 ──▶ 收集 Option 定义 ──▶ 合并全局选项
```

1. 执行所有 `OnConfig` 回调，收集 `Option` 定义
2. `api.MergeGlobalOptions` 合并全局选项定义（内置 `optimization`/`debug_info`/`assertions` 轴与 `toolchain`，加上用户定义）；同阶段收集所有已解析包（本地与远程）的 `ChipProfile`，并把 profile 中的芯片名称加入全局 `chip` choice。`ConfigAccessor.MergeGlobals` 将全局定义与值合并进脚本上下文作为回退（不覆盖已有值）
3. `OnApply` 回调按选项名排序执行；配置值在后续 TUI 或 CLI flag 中加载

源码：`cmd/vmake/project.go:openProject`, `pkg/api/accessor.go`

**ConfigContext 方法**（`pkg/api/context.go`）：
- `GlobalOption(name)` — 获取/声明全局选项定义
- `Toolchains()` — 获取可用工具链列表
- `ToolchainOption()` — 创建工具链选择选项（自动填充可用工具链）
- `SetConfigValue(name, val)` — 设置配置值
- `AddGlobalCFlags(flags...)` — 添加全局 C 编译器标志（OnConfig 与 OnApply 中均可声明，构建准备阶段仅汇总 needed 包）
- `AddGlobalCxxFlags(flags...)` — 添加全局 C++ 编译器标志（OnConfig 与 OnApply 中均可声明，构建准备阶段仅汇总 needed 包）
- `AddGlobalLdFlags(flags...)` — 添加全局链接器标志（OnConfig 与 OnApply 中均可声明，构建准备阶段仅汇总 needed 包）
- `AddGlobalLinks(links...)` — 添加全局链接库（与上述 flags 同时机生效）
- `SetProvidedLinkerScript(path)` — 声明链接脚本供消费者 target 使用（重复调用触发 Fatal）
- `KConfig(name)` — 声明 KConfig 条目（委托给 `Package.AddKConfig`）

### Phase 3: 构建执行

`RunBuild` 包含多个子步骤：

1. **prepareBuild / resolveNeeded** — 用已解析的包级配置（以及本包声明为全局选项的配置值）求值条件依赖（`Resolver.FilterPackageDeps` 返回单元依赖，不修改发现图）→ `OrderWithDeps` → 从入口根 BFS 遍历收集 `needed`：优先使用当前配置文件的 `Root`/`Roots`，否则使用 `vmake.json` 的 `roots`（若无 `vmake.json` 且存在根 `build.go`，则默认 `["//"]`）；构建包仅从可达入口懒加载，不再隐式扫描未引用目录
2. **prepareBuild / resolveActiveChip + resolveBuildConfig** — 从 needed 中的芯片包（本地或远程）选择 `ChipProfile`，得到首选工具链和平台默认值；显式 `--toolchain`/`global.toolchain` 仍优先。随后解析构建轴（optimization/debug_info/assertions）和工具链。`OnConfig` 收集的 `SetCompilerIndependent(true)` 只改变包的工具需求，不改变其平台；构建、检查与清理都在首次确定布局前采用该声明，验证定义但不解析编译器可执行文件。普通回调仍使用现有编译器绑定
3. **prepareConfig / newSourceStage** — 收集包选项，使用 prelude 的 needed/effective flags/hash，并解析各包 SourceDir（BuildDir/InstallDir 随后在 prepareAllPackages 的 `setPackageLayout` 中按构建键生成）
4. **prepareAllPackages** — 物化外部模块容器与 `SetGit` 独立上游源码工作树（`--locked` 模式下先通过 `verifyLockBeforePrepare` 校验锁文件）
5. **applyPatchesToNeeded** — 在各容器/源码唯一的工作树上就地应用补丁（已应用则跳过；同一 commit 已锁定时，补丁集变化先 `checkout --force --detach` + `clean -fdx` 恢复）
6. **verifyLocked / writeLockfile** — 补丁验证通过后，校验（`--locked`）或写入 `.vmake/vmake.lock` v2（分别锁定 `containers` 与 `sources` 的版本与 commit）
7. **restoreKConfigs** — 从 config.json 恢复 KConfig 配置（详见 KConfig 章节）
8. **executeOnBuild** — 执行所有 `OnBuild` 回调，生成 `map[string]*Target`
9. **build.BuildTargetGraph** — 统一 `graphBuilder` 构建依赖图，将包级通配（`pkg:*` / `UseRequires()`）展开为默认非测试目标闭包，并强校验双层 DAG（target 级无环 + 合并 `AddRequires`/`AddDeps`/`AddPrivateDeps`/`AddObjectInputs`/`UseRequires` 的包级无环，拦截跨包反向 target 环）、Go 风格 `internal/` 可见性、非测试→测试显式依赖及 `AddObjectInputs` 约束
10. **计划内目标选择 / build.BuildEnv / BuildJob** — `pipeline.selectUnitClosures` 一次计算 1..N 单元的 build+install 闭包对并携带到结果；`--package`/`--target` 跨单元全局校验每个条目、跳过无匹配单元并保留所需跨单元依赖，安装器消费同一 install 闭包。`BuildEnv` 持有共享的包布局、包对象、toolchain、选项、flags 与 session；`BuildJob` 是某个 graph 与活动闭包（`TargetClosure`）的瞬时快照
11. **BuildJob.Run()** → 按 toolchain + platform 分组 → `newScheduler(...)` → `BuildAll()`:
    - `runClosure`（由 `BuildGraph.ActiveClosure` 计算，多单元经 `resolveUnitClosures` 反向传播跨单元根）按依赖 DAG 执行活动目标：依赖成功后才就绪，独立目标最多并行 `-j` 个；默认首次失败停止派发、等待在途完成，`-k` 继续独立目标，错误按闭包顺序聚合（ADR-0013）
    - 每个原生 Target: resolveTarget → prepareTarget → compileAll（含基于 `.d` 依赖文件的跨包头文件边界校验：拦截未声明依赖头文件、传递包含与非 `PublicIncludes` 私有头文件，命中增量缓存时同样校验）→ finalizeTarget（执行链接/prebuilt、postLink、提交成功记录）→ publishTarget；TargetVoid 在 finalizeTarget 调用 BuildFunc
    - 并行编译源文件（`compileAll` 工作池，`--jobs` 控制编译作业数）
12. **生成 compile_commands.json**（通过 `CompileCommandsWriter`）

### 依赖图管理与 Go 风格工程约束

VMake 将 Go 工程的模块化与有向无环图（DAG）规则落地到 C/C++ 构建全链路（`pkg/pipeline/depgraph.go`、`internal/toposort`、`internal/pkgvis`、`pkg/build/header_check.go`）：

1. **双层严格 DAG（禁止环形依赖）**：`AddRequires`、`OnBuild`（`AddDeps` / `AddPrivateDeps` / `AddObjectInputs` / `UseRequires`）统一汇入包级与 Target 级依赖图。无论同包 Target 环还是跨包反向 Target 环（`pkgA:t1 -> pkgB:t2` 且 `pkgB:t3 -> pkgA:t4`）均直接报错，并剥离上游无关节点，精确输出最短闭环链路（`a -> b -> c -> a`）。
2. **`internal/` 目录包可见性**：路径段包含 `internal` 的构建包（本地 `//...` 或原生模块容器内 `<repo>/<module>/...`），仅允许同一模块容器内该 `internal` 父目录前缀树下的包引用，越权引用在 `AddRequires`、`AddDeps`/`AddPrivateDeps`/`AddObjectInputs` 均报错。
3. **包路径自包含与头文件边界（`AddPublicIncludes` + `AddPrivateDeps` + 直接依赖校验）**：禁止跨包 `../` 访问其他包源码/预编译产物/私有目录（同包 `AddFiles(UseTargetOutput(...))` 除外）；编译产生或增量复用的 `.d` 依赖文件（以及未编译冷树上的直接 `#include` 扫描）要求跨包头文件必须来自编译面可达依赖的 `AddPublicIncludes` 或 `InstallDir/include`（`AddPrivateDeps` 在二跳截断、`AddObjectInputs` 不授予头文件权限），且源文件直接 `#include` 的头文件所属包必须是本 Target 的直接编译依赖（不蹭传递依赖）。

CLI 子命令（不触发编译、不改写 `.gitignore`）：
- `vmake deps graph [--targets] [--format text|dot|mermaid] [--all] [--json] [--locked] [--offline] [--unit ...] [-s ...]` — 输出包级或 Target 级统一依赖图；Target 边在 JSON 携带 `kinds`（`public`/`private`/`object-input`），在 text/dot/mermaid 中标注非公开边；多 unit 配置按 active unit 投影，节点/边带 `@<unit>:` 前缀，JSON 额外输出 `units[]`
- `vmake deps why <pkg|pkg:target|@<unit>:<pkg|pkg:target>> [--all] [--json] [--locked] [--offline] [--unit ...] [-s ...]` — 追踪从根包/根 Target 到目标的最短或全部依赖链路及触发边类型（区分未被引用的按需目标与跨单元激活）；多 unit 时按 unit 分段输出
- `vmake deps check [--json] [--locked] [--offline] [-s ...]` — 静态审计双层 DAG、`internal/` 可见性、悬空依赖、非法 `AddObjectInputs`、非测试→测试依赖、跨包路径越界及头文件边界违规

**BuildContext 方法**（`pkg/api/context.go`）：
- `Exec(name, args...)` — 构建阶段执行命令；失败中止脚本，由执行边界回收并返回错误
- `TargetOutput(ref, name...)` — 解析同包、直接依赖或跨 unit（`@<unit>:<pkg>:<target>`）的目标产物；产物路径未知时返回内部符号引用
- `DepOutput(depRef)` — 获取依赖目标输出文件路径
- `DepBuildDir(depRef)` — 获取依赖构建目录
- `DepSrcDir(depRef)` — 获取依赖包的上游源码根（`ctx.SourceDir()`，含 link 树）
- `GenerateConfigHeader()` — 启用配置头文件自动生成
- `GenerateConfigDefines()` — 启用配置宏定义自动生成
- `ImportConfig(names...)` — 注册可导入的包名
- `SyncConfigDefines(names...)` — 快捷方式：`GenerateConfigDefines` + `ImportConfig`
- `OnBuild` 是纯声明阶段：只登记目标、编译/链接属性、依赖、延迟动作（`WriteBuildFile`/`GenerateFile`/`Generate`/`SetBuildFunc`）、安装项与 `ctx.Warn` 告警；真实命令执行属于 `SetBuildFunc`。`inspect`/`query`/`check-symbols` 会真实运行 `OnBuild`，因此脚本不得在其中写文件或执行命令。`vmake inspect --no-targets` 不执行 `OnBuild`，仅解析配置与包集合（见 ADR-0009）。

**BuildEnv / BuildJob**（`pkg/build/job.go`）：
```
BuildEnv
├── Packages        map[string]PackageSpec (Pkg/Layout/Info/BuildCtx/SrcCodeDir/WorkspaceDir/Toolchain/Platform/Host/DefaultVisibilityHidden/LinkerScript)
├── GlobalFlags     [4][]string
├── HostGlobalFlags [4][]string
├── Session         *Session
├── RootDir         string
├── Jobs            int
└── KeepGoing       bool

BuildJob
├── Env          *BuildEnv
├── Graph        *BuildGraph
├── Toolchain    *toolchain.Toolchain
├── Platform     api.Platform
├── Axes         api.BuildAxes
└── IncludeTests bool
```

`BuildJob.Run()` 构造单个 `Scheduler`，按 `(toolchain, platform, host, tool demand)` 缓存 `toolProfile`，在所有包之间共享一份 `pkgGenerated`、`fileHashCache`、`pathCanonCache`、`headerAuditor` 与 `CompileCommandsWriter`（构建结束一次性写入 `compile_commands.json`）。`CheckExistingBuildBoundaries` 直接消费 `map[string]PackageSpec`。持有 `Session` 的 target 首次成功结束时，`Scheduler.Build` 向共享 `Session` 写入一个 `targetOutcome`（`TargetResult` + `ArtifactPlacement`）；`BuildResult.Targets`/`TargetPlacements` 按完整 target 名读取该记录，只包含成功 target，因此多 profile 与多 unit 构建不需要再单独合并 placement。

源码：`pkg/build/scheduler.go`（及 `scheduler_*.go`）, `pkg/build/graph.go`, `pkg/build/job.go`, `pkg/build/layout.go`, `pkg/build/signature.go`, `pkg/build/session.go`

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
2. `Resolver` 通过容器适配器（`registryContainerAdapter` / `nativeContainerAdapter`）解析依赖容器与构建包；未复用已锁定工作树时，原生模块容器的 tag 列表来自一次 `git ls-remote`（不下载对象）
3. `SourceManager.EnsureSource` 优先从共享内容寻址缓存 `<cacheDir>/git/<urlhash>.git` 取出所选 commit 的对象（锚定 `refs/vmake/<commit>`）；已锁定 commit 命中缓存且 checkout 成功时不访问上游。ref 解析（`ls-remote`）、HEAD 物化、缓存未命中，以及服务端拒绝按 SHA 抓取时的回退仍会访问上游。对象就绪后从缓存 `git fetch --depth 1 file://...` 物化出工作树（统一位于 `.vmake_deps/src/<canonical-key>/src`，同级 `state.json` 记录身份）；commit 变化时整树重建，同一 commit 的补丁变化就地恢复，产物写在该容器的 `out/<memberDir>/<keyDir>/{build,install}`
4. 构建、测试、查询、清理、更新等解析工程的命令持有独占工程锁（`.vmake/_locks/project.lock`），同工程构建串行；每棵树用独立的 `tree_<hash>.lock` 串行物化，每个缓存 bare 仓库用 `cache_<urlhash 前16位>.lock` 串行写入与 checkout
5. `Scheduler` 按依赖 DAG 执行所有目标，包括 `TargetVoid` 目标；依赖成功后才就绪，独立目标共享 `-j` 并行上限（ADR-0013）

对于 `TargetVoid` 类型的目标（第三方包），Scheduler 调用 `Target.BuildFunc()` 并传入 `*api.Package`，执行 CMake/Autotools 等构建命令。

源码：`pkg/resolver/resolver.go`, `pkg/repo/source.go`, `pkg/repo/objectcache.go`, `pkg/build/scheduler.go`

## 原生模块仓库（Native）流程

Native 仓库是 VMake 原生的模块容器生态系统，用于跨项目共享构建包集合。每个模块容器（`<repo>/<module>`）是一个独立的 Git 仓库，根目录下可包含可选的 `vmake.json` 与任意路径下的 `build.go`（根 `build.go` 可选，不再要求所有容器必有根构建包）。

```
AddRequires            nativeContainerAdapter           Phase 1               Scheduler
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

### 原生模块容器解析流程 (`nativeContainerAdapter`)

1. 按规范 ID 拆分容器 ID（`<repo>/<module>`）与包相对路径（`relPath`），先判断仓库属于 registry 还是 native
2. 解析 URL 模板（`{name}` → `<module>`，`repo.ResolveNativeURL`）
3. 有锁定 commit 且工作树已检出该 commit 时直接 `EnsureSource`（ResolveOnly）复用，并用 `DescribeTagContext` 重建版本映射；否则 `repo.ListRemoteTagsContext` 用一次 `git ls-remote` 列出上游 tag（不下载对象）
4. `repo.FilterValidVersions` 过滤有效 semver
5. `selectNativeContainerVersion`（`vmake deps pin` / 根 `vmake.json` 精确覆盖 `=ver` 或 40 位 SHA → `vmake.lock` → `repo.SelectNativeVersionMulti` 求全部约束交集并选最高匹配版本；交集为空且无覆盖则报冲突）
6. `SourceStore.Materialize`（`ResolveOnly`）把选中 ref/commit 的浅工作树物化到 `.vmake_deps/src/<canonical-key>/src`：对象优先来自共享内容寻址缓存，缓存未命中或 ref 解析仍访问上游；Phase 3 在同一棵树上恢复并应用补丁
7. 加载容器根 `vmake.json`（可选）收集传递 `modules`/`sources`/`repos`/`exports`，并在 `<tree>/src/<relPath>` 按路径加载目标构建包的 `build.go`
8. 若容器声明了 `exports` 白名单（1 对 1 映射到容器内路径），对外仅允许引用/配置已导出的包，容器内 `"//<rel>"` 经 `Graph.CanonicalPackageRef` 归一化到同一 `PackageNode.ID` 防止双重加载；未声明 `exports` 时保持全量可导入的向后兼容行为
9. 注册 `ContainerNode` 到 `graph.Containers` 并注册 `PackageNode` 到 `graph.Packages`；支持在 `modules` 中声明本地路径容器 `{"path": "./..."}` 以及在 `vmake.json` 中自描述 `"repos"`（全局 `~/.vmake/repos` 优先覆盖）
10. 仍在 Phase 1：`PreparePackage` 用 yaegi 加载 `build.go`，随后 `recurseDeps` 继续按路径懒加载依赖

容器导出表、`dev_roots`、内部选项（`SetInternal`）、自描述 `repos`/本地路径容器与多 SKU 渐进式锁保留（`vmake deps prune`）的设计决议见 `docs/adr/0002-container-encapsulation.md`。

### 本地源码 link (`vmake pkg link`)

`.vmake/local.json` 保存机器本地的 `{"config":"configs/sku-a.json","links":{"repo/module":"/abs/path"}}`。link 在解析阶段生效，不写入 `vmake.lock` 或共享配置。link 命令保存记录后删除目标已有的物化工作树与 `state.json`，保留 `.vmake_deps/out/` 与同级其他源码树；unlink 后下一次构建重新物化：

1. `Require` 先校验 link：路径必须是 git 工作树、不能在 `.vmake_deps`/项目根/仓库目录内；支持 link 原生模块容器（`<repo>/<module>`）、registry 包（`<repo>/<pkg>`）或任何带 `SetGit` 独立上游源码的构建包（`<repo>/<module>/<subpkg>`、`//<pkg>`）。
2. 原生容器 link：`nativeContainerAdapter` 直接使用 link 树按路径加载容器内构建包，不调用 `EnsureSource`；`Source.Link.Native=true`，容器内所有普通构建包共享该 link 树与 commit。
3. registry / `SetGit` 源码 link：wrapper 或构建包的 `build.go` 仍从原目录读取，`Source.Link.Path` 指向本地上游源码树，`Source.Link.Native=false`，版本元数据不参与选择或校验。
4. 被 link 的目标忽略 lock/config 版本、tag 和 `vmake.json` 约束；版本标识为 `0.0.0-local`，commit 为 link 树的 HEAD。被 link 原生容器内未 link 的 `SetGit` 独立上游源码仍按正常流程解析与物化。
5. 源码阶段跳过被 link 目标的物化：目标成为 `InPlace` `SourceSpec`，`layoutFor` 的 `SourceDir` 直接指向 link 树，输出仍写在 `.vmake_deps/out/<canonical-key>/<keyDir>/`。
6. 被 link 的目标声明 patch 时拒绝（被 link 容器内未 link 的独立上游源码补丁除外）。`writeLockfile` 保留旧条目但不更新；`clean --all`/`distclean` 通过 link 记录清理 `.vmake_deps` 输出，保留 link 记录。
7. `.vmake_deps` 到 tree root 的每一级都拒绝 symlink，避免 `checkout`/`clean` 跟随到用户工作树。

### ContainerNode 与 PackageNode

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
├── doctor         # 检测平台前置条件与 build.go 文本级问题（如仅有 AddRequires 而无 AddDeps）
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
│   └── fetch      # 按 vmake.lock 物化依赖源码并填充共享 git 对象缓存（支持 --all、--offline）
├── ext            # 扩展仓库管理
│   ├── add        # 添加扩展仓库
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
├── query          # 依赖树查询
│   ├── targets    # 列出 needed 包（含远程）的构建 target（不构建）
│   └── config     # 显示某包生效的选项值与生成的宏定义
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

全局选项：`-v` (verbose), `-V` (very verbose), `-q` (quiet), `-y` (assume yes for interactive prompts)

源码：`cmd/vmake/`（`distclean.go`, `completion.go`）

## 统一依赖系统

[条件依赖决策](adr/0010-conditional-package-reachability.md)与[配置引导及 JSON](CONFIG_EXPLAIN.md)：`LoadedWorkspace.Workbench` 提供可见声明的惰性索引和隔离严格检查。`ScopeSession.Explain` 读取当前预览，`Analyze` 只在显式请求时逆向推导并试改。CLI 和 TUI 不自行解释脚本，`ApplySuggestion` 只发布到草稿，保存仍由配置会话提交。

VMake 使用 `AddDeps` 统一管理所有依赖类型：

| 类型 | 示例 | 识别规则 |
|------|------|---------|
| 同包 target | `AddDeps("utils")` | 不含 `:` 和 `/` |
| 跨包 target | `AddDeps("//lib:utils")` 或 `AddDeps("myorg/sdk/hal:hal")` | 含 `:`，指定具体 target |
| 通配依赖 | `AddDeps("//lib:*")` 或 `AddDeps("official/zlib:*")` | `:*` 结尾，展开为该包所有 target + 传递依赖 |
| 整个构建包 | `AddDeps("//lib")` 或 `AddDeps("official/zlib")` | 含 `/`，展开为该包所有 target + 传递依赖 |

VMake 2.0 统一使用规范包路径引用（`//`、`//<path>`、`<repo>/<module>[/<path>]`、`<repo>/<pkg>`），不再支持无前缀短名模糊匹配；在外部原生模块容器 `<repo>/<module>` 内，以 `//` 开头的引用自动锚定到当前容器根（`//sub` → `<repo>/<module>/sub`）。`DepOutput`/`DepBuildDir`/`DepSrcDir`、`TargetOutput`、`ImportConfig` 使用同一规范解析规则。`AddDeps` 会静默跳过空字符串；其余声明时即 fatal（`ParseDepRef`）的引用包括：含空白、多个 `:`、`:` 前后段为空、非规范包路径形态；target/包不存在或循环依赖在构建图时报错。

### 解析流程

`BuildGraph` 构建时，包引用（`repo/pkg`、`pkg:*`、`repo/pkg:*`）被自动展开：

1. 查找该包的所有 target 节点，添加为直接依赖
2. 递归展开该包的传递依赖（来自 `resolver.Graph` 中的 `PackageNode.Deps`）
3. 结果：每个 target 的 `Deps` 是扁平的传递闭包，包含所有直接和间接依赖的 target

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
| Phase 1 (AddRequires) | `Package.AddRequires()` | 声明包级别需求，触发依赖解析（native 包在 Phase 1 物化浅工作树；registry 包源码在 Phase 3 下载），构建 `resolver.Graph` |
| Phase 3 (OnBuild) | `Target.AddDeps()` | 将包引用关联到具体 target，`BuildGraph` 展开为 target 级依赖 |

`resolver.Graph` 仍负责包级别的源码获取和版本管理，`BuildGraph` 负责统一的构建排序和依赖注入。

## 核心数据结构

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
├── Path   string          // build.go 文件路径
├── Name   string          // 包名（如 "official/zlib"）
├── Dir    string          // 包目录
├── Origin api.SourceOrigin // SourceLocal 或 SourceRemote
├── Repo   string          // 脚本来源的远程仓库名（如 "official"），本地脚本为空
└── Link   *SourceLink     // 本地源码 link：Path/Commit/Native/LocalSource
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
- `ActiveClosure(opts ClosureOptions) TargetClosure` — 计算活动目标闭包（默认目标 + `IncludeTests` 测试根 + `ExtraRoots` 跨单元根及其传递引用，并收集活动目标的 `CrossUnitDeps`）；构建、安装、`check-symbols` 与 `deps why` 共用此单一真源

### PkgBuildMeta (`pkg/build/graph.go`)

`BuildGraph` 在展开包级依赖时使用 `PkgBuildMeta` 记录每个包的信息：

```
PkgBuildMeta
├── Origin         api.SourceOrigin // 包来源（本地/远程）
├── Deps           []string         // 包级依赖列表
└── Unmaterialized bool             // 源码未物化标记（审计模式保留包级边并跳过目标缺失报错）
```

### ConfigFile (`pkg/config/store.go`)

CLI 通过 `pkg/config.LoadProjectSnapshotWithOverride` 按 `-c / --config`（无状态覆盖）→ `.vmake/local.json` `config` → `.vmake/project.json` `default_config` → `configs/default.json` 解析配置；显式选择文件缺失或无效时报错而不回退。解析后的路径保存在 `RuntimeContext.ConfigPath`，TUI（仅保存显式覆盖项）、`--set`/`--unset` 和 `config describe` 都保存回该路径。`config list|use|copy|describe` 文件管理子命令不进入 Require/Configure，`config check [--all]` 执行严格选项与 dry-run 目标校验；所有配置继续共享 `.vmake/vmake.lock` 与 `.vmake/project.json` `pins`，配置文件名和 `description` 说明都不参与 BuildKey。

```
ConfigFile
├── Version     string
├── Description string   // 说明（可选，可含换行，最长 200 字符），仅用于展示
├── Root        string   // 可选单个本地入口包 ID（覆盖 vmake.json roots）
├── Roots       []string // 可选多个本地入口包 ID（覆盖 vmake.json roots）
├── Global      *GlobalConfig
└── Entries     map[string]*EntryConfig

GlobalConfig
├── Toolchain string         // 默认工具链
└── Options   map[string]any // 全局选项回退值（含 optimization/debug_info/assertions）

EntryConfig
├── Options        map[string]any          // 配置选项
├── KConfig        string                  // KConfig 配置内容
└── SelectedPreset string                  // 选中的 KConfig preset 名称
```

### Package 附加方法与导出函数

`Package` 提供的额外方法（用于构建脚本）：

- `AddPatches(paths...)` — 添加 git patch 文件（相对于构建脚本目录 ScriptDir），构建前自动应用
- `SetPatches(paths...)` — 设置 git patch 文件（覆盖）
- `SetGenConfigHeader(v bool)` — 启用或禁用配置头文件自动生成
- `GenConfigHeader()` — 获取配置头文件生成开关状态
- `SetScriptDir(dir)` — 设置构建脚本目录
- `SetCfgVals(vals)` — 设置配置值
- `SelectVersionMulti(constraints)` — 多约束版本选择
- `SelectedPreset()` — 返回已选中的 KConfig preset 名称

导出函数 `ApplyKConfigPatches(configPath, patches)` — 对 `.config` 文件应用按行替换的补丁。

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
| 配置 | `pkg/config/` | 配置文件读写、无头配置编辑器（`*config.Editor`）与稀疏变更提交 |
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
| Yaegi 基类 | `internal/yaegibase/` | yaegi 解释器初始化 helper（stdlib + unrestricted） |

## KConfig 系统

VMake 内置 KConfig 配置管理，用于 Linux 内核、U-Boot 等 Kconfig-based 项目的配置流程。Kconfig 源文件与 `.config` 的语法见 [KCONFIG_SYNTAX.md](KCONFIG_SYNTAX.md)，语言实现与决策见 [adr/0003-kconfig-pipeline.md](adr/0003-kconfig-pipeline.md)。

一个 `KConfigEntry` 有三种模式，按优先级选择：

1. **脚本接管**：`SetTree`、`OnEval`、`OnLoad` 任一存在 → 脚本负责树、求值和渲染；`SetRoot` 被忽略并记录日志。
2. **内置解析**：`SetRoot` 存在且没有上述回调 → vmake 用 `pkg/kconfig` 解析，安装树和 load/eval/render。
3. **外部 preset/menuconfig**：没有 `SetRoot` 也没有回调 → 沿用 `EnsureConfig` / `SetMenuconfigCmd`。

### KConfigEntry

```go
type KConfigEntry struct {
    name, description, configPath, srcDir, menuconfigCmd string
    menuconfigArgs []string
    presets        []string
    defaultPreset  string
    selectedPreset string
    patchValues    map[string]string
    tree           *KConfigTree
    evalFn         func(map[string]string) EvalResult
    renderFn       func(map[string]string) RenderResult
    loadFn         func(string) LoadResult
    rootDir        string
    prefix         string
    seedFn         func() string
    seedText       string
    env            map[string]string
    hidden         []string
    forced         map[string]string
    renderTextFn   func(map[string]string, string) RenderResult
}
```

流式 API：

- `SetDescription(desc)` — 设置描述
- `SetConfigPath(path)` — 设置 .config 路径
- `SetSrcDir(dir)` — 设置源码目录
- `SetMenuconfigCmd(program, args...)` — 分开设置 menuconfig 程序和参数，在 SrcDir 执行；preset 使用所选工具链的 make
- `AddPreset(name)` — 添加 preset（defconfig 文件名）
- `SetDefaultPreset(presetName)` — 设置默认 preset
- `SelectPreset(name)` — 设置选中 preset
- `SetKConfigPatches(patches)` — 设置 post-defconfig 补丁（`map[string]string`）
- `SetRoot(dir)` — 内置解析的入口目录（该目录下的 `Kconfig`）
- `SetPrefix(prefix)` — `.config` 前缀，默认 `CONFIG_`
- `SetSeed(fn)` — 没有 profile 文本时使用的 `.config`
- `SetEnv(env)` — `$(VAR)`/`$(shell,...)` 的环境，覆盖进程环境
- `SetHiddenSymbols(names...)` — 从编辑器树中移除，但仍参与解析
- `SetForcedValues(values)` — 求值后钉住值，绕过硬性可见性
- `SetTree(tree)` / `OnEval` / `OnRender` / `OnLoad` — 脚本接管的旧接口
- `OnRenderText(fn)` — 组合默认渲染的文本钩子

### 内置解析

`SetRoot` 后，TUI 按作用域和包缓存 `kconfig.BindEditor` 的树与回调；载入 profile 用 `Reset`+`Apply`，改值走增量 `Apply`。构建侧在 `ActivatePackage` 中、`OnBuild` 之前调用 `kconfig.AttachBuiltin`，按共享意图或 profile 文本 → `<SrcDir>/<ConfigPath>` → seed 的优先级取文本，填充 `api.KConfigResult{Values, Types, Config, Autoconf, Warnings}`，脚本通过 `ctx.KConfigResult(name)` 读取。

`OnRenderText` 在保存和构建两条路径上都组合默认文本：保存时收到编辑后的 values 与默认渲染；构建时收到文本中解析出的 values 与该文本。`SetForcedValues` 在解析后应用，构建策略符号因此不会因为上游 `if` 隐藏而失效。

构建期预设生成由 `EnsureConfig` 负责。交互外部编辑由 `tea.Exec` 在工程锁内调用 `kconfig.Edit`，在 `.vmake/_kconfig/edit.json` 保存原件后准备输入，运行一次，采集结果并恢复声明文件，最后交给启动作用域。中断恢复见 [VMAKE_HOME](VMAKE_HOME.md)。

### 声明与配置

在 `OnConfig` 中通过 `Package.AddKConfig(name)` 声明 KConfig 条目，TUI 会列出可用 preset 供用户选择。每个包只允许一个条目；重复调用 `AddKConfig` 会触发 Fatal。

### EnsureConfig 抽象

`Package.EnsureConfig(srcDir) bool` 是 KConfig 构建的核心抽象：

1. 先看同一配置文件的合并意图：已有保存文本时使用恢复结果；仅指定预设时本次构建第一次 `EnsureConfig` 调用生成它，不因残留文件跳过。无显式要求时才复用已有非空配置。
2. 配置缺失或为空时，以 `KCONFIG_CONFIG` 指向该文件执行 `make <selectedPreset>`（默认路径不设置该变量）
3. 应用 `SetKConfigPatches` 中定义的 post-defconfig 补丁（按行前缀匹配替换）
4. 返回 `true`（已重新生成配置）

需要生成但未选择 preset、make 失败或补丁失败时，通过 `fatalScript` 中止脚本执行，不返回 error；未生成时返回 `false`。

### ApplyKConfigPatches

`api.ApplyKConfigPatches(configPath, patches)` 是包级导出函数，对 `.config` 文件应用按行替换的补丁：

- 读取 `.config` 文件
- 对每一行，按 `patchValues` 中各 key 做行前缀匹配（key 含 `=` 时直接前缀匹配，否则按 `key=` 匹配），命中则整行替换为对应的 value
- 写回 `.config` 文件

`EnsureConfig` 生成预设后调用该函数；恢复保存文本及内置解析共用相同的 `api.BindPatchedKConfig` 文本转换，按共享要求的补丁表处理。

### restoreKConfigFiles 跳转规则

`restoreKConfigFiles` 从 `config.json` 恢复 KConfig 配置，遵循以下规则：

- `config.json` 中没有该包的 entry → 跳过（不删除 `.config`）
- 仅普通选项不要求文件内容，不删除 `.config`；显式预设交给 `EnsureConfig`。按解析后的路径比较各单元要求，恢复前复核，冲突时不写。
- `config.json` 中有 kconfig 内容 → 仅在内容变化时写回（保留未变化配置的 mtime，避免外部构建系统误判失效）
- KConfig 内容为空 → 不写入

### 动作成功记录与 TargetVoid

原生编译和链接使用带格式版本的动作成功记录。编译签名覆盖有序参数、工具身份、有效环境和目标；记录校验源文件与 depfile 依赖的内容、对象文件的 stat 身份（size/mtime/mode）。链接记录覆盖对象列表、依赖产物、链接脚本、post-link 输入、主产物和显式 post-link 输出。任一步骤失败都不会提交成功记录，下次构建重新执行未完成动作。

对象路径包含 target 名称和源路径各自的完整哈希，避免多个 target 编译同一源文件或不同源路径被压平后互相覆盖。编译失败会取消并回收同 target 的其他编译进程，之后才允许继续执行无关 target。

所有 target 按依赖图执行，独立目标可并行（ADR-0013）。多 unit 构建共享一个 `Session`，同一 target 本会话只执行一次；配置、工具链和已发布路径不能在之后的声明中发生冲突。安装复用本会话声明的目标。

默认情况下，`TargetVoid` 的 `BuildFunc` 每个构建会话执行一次，由 Make/CMake 自己决定增量工作（`CMakeConfigure` 通过 `<CMakeBuildDir>/.vmake_configure.json` 指纹跳过无变更配置）；若同时显式声明了 `AddInputs` 与 `AddOutputs`，VMake 会在全部输出存在且输入与动作签名均未变化时跳过 `BuildFunc`。

### autoWireRequireDeps（v2 已移除）

历史上 vmake 提供 `autoWireRequireDeps()` 自动补全依赖边：当 target 没有显式 `AddDeps()` 但包通过 `AddRequires` 声明了依赖时，会自动将依赖包的所有 target 作为当前 target 的依赖。

v2 中已移除该 fallback（违反 No-Fallbacks 原则）。每个 target 必须显式声明 `AddDeps`。`vmake doctor` 只做文本级检查：包内出现 `AddRequires` 且所有脚本文件中都没有 `AddDeps` 时给出 `autoWire` 警告，并不校验 target 级依赖是否完整。

## GenRule 系统

Target 支持 `AddBinHeader(inputs ...any)` 方法，创建 `GenRuleBinHeader` 类型的 GenRule。GenRule 在构建阶段由 scheduler 处理，将输入文件作为二进制头文件嵌入到目标中。

```go
ctx.Target("app").AddBinHeader("assets/logo.bin")
```

源码：`pkg/api/genrule.go`, `pkg/api/target.go`

## 后链接步骤系统

Target 支持在链接后执行自定义后处理步骤，用于嵌入式/RTOS 场景的二进制格式转换和分析。

### PostLinkStep

```go
type PostLinkStep struct {
    Tool string   // 工具名（如 "objcopy"、"size"）
    Args []string // 参数模板（{output} 占位符 → 链接输出路径）
}
```

### API 方法

- `AddPostLink(tool, args...)` — 添加自定义后链接步骤
- `AddPostLinkOutputs(paths...)` — 显式声明额外产物，支持 `{output}`；缺失时重新链接并运行全部步骤，安装阶段使用同一声明列表
- `AddPostLinkDeps(files...)` — 声明 post-link 步骤依赖的输入文件（SourceDir 相对路径）；内容变化或缺失会使动作成功记录失效，触发 relink + 重跑全部 post-link
- `AddPostLinkHex()` — 添加 `objcopy -O ihex` 生成 .hex 文件
- `AddPostLinkBin()` — 添加 `objcopy -O binary` 生成 .bin 文件
- `AddPostLinkSize()` — 添加 `size {output}` 显示段大小
- `AddPostLinkStrip()` — 添加 `strip -o {output}.stripped {output}`，生成去除符号的 `.stripped` 副本

### 执行流程

在 `Scheduler.finalizeTarget` 中，原生/prebuilt 目标先校验完整的链接动作记录；失效时链接或实现 prebuilt，再执行全部 `PostLinkStep`。没有后处理的 prebuilt 保持符号链接；有后处理时先复制源产物，保护外部构建系统的文件：

1. 将参数中的 `{output}` 替换为链接输出路径
2. 执行每个步骤的工具命令
3. `Target.PostLinkOutputs()` 声明的输出产物由 `installTarget`（`ArtifactInstaller`，`vmake build --install`）随主产物一起安装；不从 `PostLinkStep.Args` 推断输出。安装前会先检查主产物路径：主产物不存在时该 target 整体跳过，因此 `TargetVoid` 等没有主产物文件的 target 声明的 post-link 输出不会被安装。

原生 target 的 post-link 与链接作为一个完整动作提交成功记录。输入、命令或工具变化，产物缺失或 size/mtime 变化，都会重新链接并运行全部步骤；后处理失败后不复用半完成产物。产物按 stat 身份校验；链接的 object、依赖产物与本包 build/install 目录内的 prebuilt 源同样按 stat 身份，`AddPostLinkDeps` 等用户文件仍按内容校验、不依赖 mtime。`publishTarget` 在目标动作 up-to-date 且暂存副本存在时不再对比内容。

```go
ctx.Target("firmware").SetKind(api.TargetBinary).AddFiles("src/*.c")
    .AddPostLinkHex()
    .AddPostLinkSize()
```

源码：`pkg/api/target.go`, `pkg/build/scheduler_{resolve,compile,link,postlink,publish}.go`, `pkg/build/install.go`

## 扩展系统

VMake 支持通过 Go 插件扩展 CLI 命令。扩展仓库是包含一个或多个插件的 Git 仓库。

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
plugin.Manager.DiscoverPlugins()  ──▶ 扫描 extensions/*/
    │
    ▼
plugin.Load()                     ──▶ 合并解释插件入口目录的全部 .go 文件，查找 Main func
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
- `DownloadFile(url, dest)`: 下载文件
- `ExtractToDir(archive, dest, format)`: 解压归档（支持 tar.gz/tar.xz/tar.bz2/zip）
- `RunGitLFS(repoDir, args...)`: 执行 Git LFS 命令

插件不参与编译过程：没有编译回调，也不向 `build.go` 暴露 API。插件收集的全局标志在 `Main` 返回后统一发布到 `toolchain.Manager`，单个插件失败不影响其它插件。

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

`default_flags` 写进 `toolchain.json` 会被拒绝，它属于项目配置。`target_os` / `target_triple` 可以由工具链声明为默认值，仅在项目未显式设置时生效：`api.Platform` 按包解析 `target_os` / `target_triple`（`pkg/pipeline/platform.go`）：包级显式配置 → 包内非全局选项默认值 → 全局配置/项目全局默认值 → 工具链默认值；默认编译选项由 `api.DefaultBuildFlags`（`pkg/api/default_flags.go`）在内置 `host` 工具链下提供。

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

`buildscript.LoadBuildScript`（`pkg/buildscript/yaegi_loader.go`）和 `plugin.Load`（`pkg/plugin/loader.go`）共用此函数合并多文件 Go 源码，供 yaegi 解释执行。

### yaegibase.New (`internal/yaegibase/base.go`)

创建预配置的 yaegi 解释器（注册 stdlib + unrestricted 符号），buildscript 和 plugin loader 各自追加专用符号后使用。
