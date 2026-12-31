# VMake 架构设计

本文档记录 VMake 2.0 的跨包架构边界、执行生命周期、存储布局、锁层级与安全契约。领域术语见 [GLOSSARY.md](../GLOSSARY.md)，架构决策见 [adr/](adr/)，构建脚本 API 与 CLI 参考见内置技能 `cmd/vmake/skills/vmake/`。

## 1. 五阶段生命周期与 1..N 统一主干

`cmd/vmake` 的 `NewApp` 为每次调用构造独立的命令树、输出流与锁会话（内置 `ext`、`cache` 命令跳过插件执行，保证损坏扩展可更新或移除）。工程加载与构建在单单元（隐式 `default`）与多单元（`units`）之间完全共用同一条 1..N 流水线：

1. **Phase 1 — 模块解析与包发现（`Main`）**：`pipeline.LoadWorkspace` 解析根 `vmake.json`，按入口（配置 `roots` > `vmake.json` `roots` / `dev_roots` > 存在根 `build.go` 时的 `["//"]`）懒加载 `build.go`。`Resolver` 递归访问 `AddRequires*` 与 `AddSourceRequires*` 的全部分支，生成不可变双层发现图（`Containers` + `Packages`）。原生容器在 Phase 1 选定版本并浅物化工作树以加载成员 `build.go`；registry 包与 `SetGit` 独立上游源码延迟到 Phase 4 物化。
2. **Phase 2 — 静态配置收集（`OnConfig`）**：对已发现包执行一次 `OnConfig`，收集 `Option`、`GlobalOption`、`KConfig`、`ChipProfile`、`SetHostPackage`、`SetCompilerIndependent` 及 `When` 规则（`AddGlobal*`、`SetDefaultVisibilityHidden`、`RejectIf`、`RequireUnit`），封存进不可变 `LoadedWorkspace`，并校验所有条件分支。
3. **Phase 3 — 单元求值与依赖派生（`OnConfigureDeps`）**：`ApplyEphemeralOverrides` 应用 `-s` 临时覆盖后，各单元经 `ConfigEngine.Eval` 单遍拓扑过滤依赖（`FilterPackageDeps` / `FilterPackageSourceDeps`）、执行 `OnConfigureDeps`（`SetDefault` 对同阶段后续未显式覆盖的读取立即生效），由 `ComputeNeeded` BFS 计算活动包集合，并解析活动 `ChipProfile`、构建轴、工具链与全局标志。`--unit` 自动保留所需跨单元上游依赖。
4. **Phase 4 — 源码物化、Kconfig 恢复与目标声明（`OnBuild`）**：包级可见性预检通过后，经 `repo.SourceStore` 物化共享工作树、就地应用补丁、校验或写入 `.vmake/vmake.lock`（`lockfileVersion: 2`），按单元计算 `PackageLayout`，合并恢复 Kconfig 文件，最后执行 `OnBuild` 纯声明目标并冻结 `BuildContext`。目标级可见性与双层 DAG 校验通过后计算各单元的 `(buildClosure, installClosure)` 对。
5. **Phase 5 — 目标串行调度与事务安装（`ActionContext` / `CleanContext`）**：
   - **调度（`Scheduler.BuildAll`）**：按 `TargetClosure` 拓扑序串行执行目标（[ADR-0015](adr/0015-serial-targets.md)）；`-j` 仅控制单目标内部源文件并行编译与 Make/CMake 辅助配额（`0`=CPU 数，`1`=串行）。默认首次失败停止，`-k` 继续独立目标并跳过失败下游。多单元共享 `build.Session`，同目标同 `BuildKey` 单次调用最多执行一次。完成后一次性写入 `build/compile_commands.json` 与 `build/vmake-build.json`（`vmake test` 写 `build/vmake-test.json`，并发运行 `SetTest(true)` 二进制，支持 `SetTestSerial`、`SetTestTimeout`、`SetSkip` 与退出码 `77` 跳过）。
   - **安装（`ArtifactInstaller`）**：复用同次调用已冻结的 `BuildContext` 与 `installClosure`（不重放 `OnBuild`），经 `ResolveInstallDestination` 校验路径不逃逸前缀，在同卷暂存目录装配产物、`AddInstalls` 与 `<prefix>/manifest.json` 后原子替换前缀；失败或中断自动回滚。
   - **清理（`RunCleanUnits`）**：运行 `OnClean` 后按单元删除当前配置的 `<keyDir>`。`clean`/`distclean`/`pkg clean` 删除 `build/vmake-{build,test}.json`（`clean` 同时删除 `compile_commands.json`；`rebuild` 在可见性预检前调用 `RunCleanUnits` 时保留编译数据库与报告直至预检通过）。`clean --all` 与 `distclean` 在解析或锁版本异常时可跳过 `OnClean`；`distclean` 另删 `install/`，仅 `--purge-sources` 删除 `.vmake_deps/` 源码树。

### 只读巡检边界

`inspect`（含 `--batch`）、`deps graph|check` 与 `check-symbols` 共享无状态只读巡检管线与 `pipeline.InspectProject`，绝不物化源码树、不改写 `.gitignore`、不创建或改写锁文件/信任记录。所有巡检命令启用只读解释器（`LockPolicy.ReadOnlyScripts`）：

- 拒绝文件写入/删除/重命名/建目录/符号链接、进程执行、网络客户端、`Chdir`、`os.Exit`、`syscall`、`reflect`、有副作用的宿主 API、零值上下文以及 `OnBuild` 返回后异步使用上下文的后台 goroutine，违规直接以 `read-only inspection` 非 0 失败（[ADR-0009](adr/0009-pure-declarative-onbuild.md)、[ADR-0017](adr/0017-v2-closed-loop-script-contract-and-positive-allowlist.md)）。这属于解释器能力边界而非 OS 沙箱。
- 未物化的 `SetGit` 或远程包在 `inspect`（`schemaVersion: 2`）中仍输出确定性的 `recipeDir` 与 `sourceDir`（`.vmake_deps/src/<canonical-key>/src`），并以 `sourcePresent: false` 标记；缺源码包的 `BuildDir()` 在声明期为空字符串，通过 `WriteBuildFile`/`GenerateFile`/`BuildPath` 延迟到调度期绑定。
- 宿主工具包（`SetHostPackage(true)`）先按无编译器布局声明，仅当声明了非 `TargetVoid` 目标且编译器绑定改变目录时重跑该包 `OnBuild` 一次；声明 `SetCompilerIndependent(true)` 的包在任何目标声明前即采用最终无编译器布局。`inspect --no-targets` 完全跳过 `OnBuild` 与插件执行，仅对已存在的锁文件加共享锁。

## 2. 双层依赖图、可见性与头文件边界

1. **包依赖与目标依赖严格分层**：
   - `AddRequires` / `AddRequiresIf` / `AddRequiresBy` 仅声明包级解析与配置闭包，**不会**自动生成目标构建边；`AddSourceRequires` / `AddSourceRequiresIf` 仅物化源码树供 `DepSourceDir` / `LookupDepSourceDir` 读取，不激活目标包的配置、传递依赖或构建目标。版本约束只写在 `vmake.json` 的 `modules` / `sources` 中。
   - 目标级构建边由 `AddDeps`（公开编译面 + 直接链接输入）、`AddPrivateDeps`（当前目标可见编译面与链接输入，对上游消费者截断编译面与头文件权限）、`AddObjectInputs`（仅限同平台 `TargetObject`/`TargetStatic` 吸收具体 `TargetObject`，`cc -r -nostdlib` 或 `ar rcs`，不传播任何编译期属性）、`UseRequires` 与 `UseTargetOutput` / `UseOptionalTargetOutput`（单元内自动记为私有边，跨单元 `@<unit>:<pkg>:<target>` 仅传递产物路径并触发跨单元闭包）显式声明（[ADR-0011](adr/0011-target-encapsulation-and-object-composition.md)、[ADR-0012](adr/0012-artifact-consistency-and-declaration-purity.md)）。
2. **双层严格无环与按需激活**：
   - `build.BuildTargetGraph` 同时校验目标级 DAG 与合并了包依赖 + 目标依赖后的包级 DAG，精确拦截跨包反向目标环并输出最短闭环。
   - 包级通配（`AddDeps("//lib")`、`//lib:*`、`UseRequires()`）仅展开**默认非测试目标**（`IsDefault() && !IsTest()`），遇到无默认目标的包继续向其包依赖穿透。`SetDefault(false)` 目标默认不构建，被活动目标显式引用时按需进入闭包；非测试目标依赖 `SetTest(true)` 目标直接报错；测试专用按需依赖不进入 `--tests -i` 的安装闭包。
3. **三层封装与可见性预检顺序**：
   - **容器 `exports` 与内部选项**（[ADR-0002](adr/0002-container-encapsulation.md)）：声明了 `exports` 的外部容器仅允许外部引用/配置导出表内的包；`Option.SetInternal(true)` 选项对外部容器只读。所有包与容器路径段均经 `internal/pathseg` 跨平台校验（拒绝空段、`.`/`..`、分隔符、控制字符与 Windows 非法字符/保留设备名）。
   - **Go 风格 `internal/` 规则**：路径含 `internal` 段的包仅允许同一容器内该 `internal` 父目录子树下的包引用。
   - **工作区根 `vmake.json` `visibility` 策略**：仅根 `vmake.json` 生效，未知字段以 `VMAKE_E_VISIBILITY_CONFIG` fail-closed。按单元过滤后活跃图独立求值：包级边预检位于 `OnConfigureDeps` 之后、源码物化之前（拒绝时不拉取源码、不打补丁、不写 `vmake.lock`、不建 `build/`、不删 `compile_commands.json`、不落盘构建报告）；目标级归一化边预检紧随 `OnBuild` 之后、锁文件写入与编译安装之前。`build`/`rebuild`/`test`/`check-symbols`/`deps check`/`config check` 以 `VMAKE_E_VISIBILITY` 非 0 失败；`inspect` 与 `deps graph` 保持退出 0 并附加结构化 `error` 诊断。
4. **跨包路径自包含与 `.d` 头文件审计**：
   - 禁止目标通过 `../` 跨包引用其他包源码或私有目录。
   - 编译产生或增量命中复用的 `.d` 依赖文件（以及 `deps check` 冷树直接 `#include` 扫描）强制校验：跨包头文件必须来自编译面可达依赖的 `AddPublicIncludes` 或暂存 `StagingDir()/include`，且源文件直接 `#include` 的头文件所属包必须是当前目标的**直接编译依赖**（禁止蹭传递头文件）。
5. **跨容器纯 Go 脚本辅助包**（[ADR-0004](adr/0004-cross-container-script-helpers.md)）：通过提供方 `vmake.json` `script.{module,root,exports}` 与消费方 `script.imports` 双向显式授权；静态 AST 扫描与运行时受限模块文件系统双重拦截未授权导入、`internal/` 越权与 `vendor/` 探测，所有导入的外部脚本容器均受 `trust.json`、`vmake.lock` `containers` 与 `install/manifest.json` 跟踪。构建脚本与辅助包禁止导入 `pkg/toolchain`、`syscall`、`flag`、`testing`。

## 3. 四目录模型、BuildKey 与增量动作签名

包位置采用正交模型 `RecipeDir ⊥ SourceSpec`（`InPlace` 或 `Git`，[ADR-0008](adr/0008-orthogonal-recipe-and-source-store.md)），对 `local`、`native`、`registry` 三类来源保持对称的四目录语义：

- `RecipeDir`：`build.go` 所在目录，也是所有脚本回调的固定逻辑工作目录及裸相对声明路径（`AddFiles`、`AddIncludes`、`AddInputs`、`AddPatches`、`AddInstalls` 源路径等）的唯一基准。
- `SourceDir`：物化上游源码树根。普通原地包等于 `RecipeDir`；`pkg link` 包指向链接树；所有 `SetGit`（含本地 `SetGit` 与原生根/子包 `SetGit`）及 registry 包统一指向 `.vmake_deps/src/<canonical-key>/src`，绝不在本地包目录创建 `src` 软链。
- `BuildDir`：构建键隔离目录。根本地构建包 `//` 为 `<project>/build/<keyDir>`，非根本地构建包 `//<rel>` 统一收拢为 `<project>/build/_pkgs/<slug-12hex>/<keyDir>`（解耦包目录深度且保持源码目录零污染），远程构建包为 `.vmake_deps/out/<canonical-key>/<keyDir>/build`（`<keyDir>` 取完整 `BuildKey` 前 16 位十六进制以控制 Windows `MAX_PATH` 深度）。`AddOutputs`、`AddNamedOutput`、`WriteBuildFile`、`GenerateFile` 的相对路径统一锚定到 `BuildDir`。
- `StagingDir`：外部构建系统（CMake/Make/Configure）的包级暂存安装前缀（远程包为 `.../<keyDir>/install`，本地包默认 `<BuildDir>/staging`，可由 `SetStagingDir` 覆盖），供 `AddProvidedLibs`、`SetPrebuilt` 与头文件边界审计消费。

### BuildKey 与动作签名的边界

- **`BuildKey`（决定 `BuildDir` 轮换）**：唯一来源于 `pipeline.LayoutFacts`（构建期与巡检期布局求值严格共享同一组输入），覆盖格式版本、工具链身份（含工具可执行文件指纹）、构建轴（`opt`/`dbg`/`assert`）、包有效选项、有序全局 flags、物化源码 commit，以及 `SetBuildConfigPath` 的有效 Kconfig 输入；**远程包**额外包含版本号与补丁集哈希。配置文件名、`description` 与 `build.go` 文本不进入 `BuildKey`。
- **补丁与源码恢复**：补丁仅应用于 `.vmake_deps/src/<canonical-key>/src` 托管工作树（普通本地包、`pkg link` 与本地路径容器拒绝打补丁）。同一锁定 commit 下补丁集变化执行本地 `git checkout --force --detach` + `git clean -fdx` 后重打补丁，并在 `state.json` 记录 `patchesApplied`；本地 `SetGit` 包补丁变化会重置源码树但不轮换本地 `BuildDir`。
- **编译/链接与 `TargetVoid` 签名**：记录有序命令、工具身份与有效环境（含 `VMAKE_ENV_EXTRA`）。目标解析期默认对工程根及位于工程根外的容器工作树/源码/配方/构建根注入互不为前缀的 `-ffile-prefix-map=<root>=.` 以消除机器绝对路径对 `__FILE__` 与 DWARF 的污染；Windows 工具路径统一保持 `workDir` 子树内（`IsLocal`）正斜杠相对、跨树正斜杠绝对并对工具输出、头文件搜索目录、路径标志、响应文件、链接输入输出与后处理路径执行 `< 260` UTF-16 单元 `MAX_PATH` 预检。源文件、`.d` 头文件、链接脚本、`AddPostLinkDeps` 按**内容 SHA-256** 校验；`.o`、依赖库、包内 prebuilt 源与输出按 `size/mtime/mode` 校验。`obj/<objDir>` 按 `(target, source)` 摘要前 12 位隔离；Windows GNU 长参数使用 `state/rsp/<12hex>.rsp`。链接与全部 `AddPostLink*` 作为单一原子动作提交（有后处理的 prebuilt 先复制再改写）。`TargetVoid` 默认每会话执行一次（`CMakeConfigure` 由 `.vmake_configure.json` 指纹缓存）；同时声明 `AddInputs`/`UseTargetOutput`/`AddActionInput` + `AddOutputs`/`AddNamedOutput` 时启用 VMake 增量并记录去注释 AST 摘要 `ScriptDigest`（`--explain` 区分脚本变更与输入变更）。

## 4. 存储布局、锁层级与并发隔离

### 全局存储根 `$VMAKE_HOME`（默认 `~/.vmake`）

每次调用动态解析 `VMAKE_HOME`（不跨调用缓存），`VMAKE_CACHE` 可单独覆盖 `<VMAKE_HOME>/cache`：

```
$VMAKE_HOME/
├── repos/                         # <native>/repo.json URL 模板；<registry>/packages/<first-char>/<pkg>/build.go
├── extensions/<repo>/             # <plugin>/plugin.json + src/*.go；<tc>/toolchain.json；assets/toolchains/*.tar.gz
├── toolchains/<os>/<arch>/<name>/<ver>/  # 按需或 ext provision 原子发布的工具链安装目录
├── trust.json (+ trust.json.lock) # version 2 仓库身份信任库（键为 repo:<name> 或 extension:<name>）
├── _locks/                        # repo_<hash>.lock、ext_<hash>.lock
└── cache/                         # 默认缓存根（或 $VMAKE_CACHE）
    ├── git/<urlhash>.git/         # layout 2 共享 bare 对象缓存（objects/ + refs/vmake/<sha> + vmake-cache.json）
    └── _locks/                    # lifecycle.lock、owner_<hash>.lock、tree_<hash>.lock、cache_<urlhash[:16]>.lock
```

### 工程本地目录

```
<project>/
├── vmake.json                     # 模块清单（roots / dev_roots / exports / repos / modules / sources / script / visibility）
├── configs/**/*.json              # 受版本控制的稀疏配置（严格使用 "roots": ["//..."]，支持 extends 与 units）
├── .vmake/
│   ├── project.json               # 可提交：default_config 与工程级共享依赖 pins
│   ├── vmake.lock                 # 可提交：lockfileVersion 2（containers 与 sources，多 SKU 渐进保留，deps prune 裁剪）
│   ├── local.json                 # 本地 gitignore：当前激活配置游标 config 与 pkg link 映射 links
│   ├── _install/                  # 工程内安装前缀事务恢复暂存目录
│   ├── _kconfig/edit.json         # 外部 menuconfig 中断保护记录（含原文件 Base64 与 SHA-256）
│   └── _locks/                    # project.lock 与 install-*.lock
├── .vmake_deps/                   # 自动 gitignore：src/<canonical-key>/{src,state.json} 与 out/<canonical-key>/<keyDir>/
├── build/                         # compile_commands.json、vmake-{build,test}.json、根包 <keyDir>/ 与非根本地构建包 _pkgs/<slug-12hex>/<keyDir>/
└── install/                       # 默认安装前缀（含 manifest.json；工程外 --prefix 在父目录旁使用隐藏 .<base>.vmake-* 锁与暂存）
```

`<canonical-key>` 由 `repo.CanonicalSourceKey` 唯一映射（原生容器 `<repo>/<module>`、registry 包 `<repo>/<pkg>`、原生根/子包 `SetGit` `<repo>/<module>__<memberDir>`、本地 `SetGit` `local/<memberDir>`；`//` 与 `//root` 使用不同摘要互不冲突）。`.vmake_deps` 到工作树根的每一级均拒绝符号链接，防止 `checkout`/`clean` 穿透到用户目录。

### 锁层级（`flock` 非重入）

- **工程锁（`.vmake/_locks/project.lock`）**：构建、测试、配置写操作、清理、`deps` 等打开工程时取独占锁；只读巡检使用 `storage.Inspect`（仅对已存在锁加共享锁，不新建锁文件）；`doctor` 工具链探测使用无存储锁离线只读策略。
- **全局缓存生命周期锁（`cache/_locks/lifecycle.lock`）**：普通构建与读取取共享锁；`clean`/`distclean`/`pkg clean`/`rebuild` 与 `deps sync|update|prune|pin|unpin|fetch` 取独占锁。
- **细粒度资源锁**：外部容器持有 `owner_<sha256(name)>.lock`（在 `ApplyConfigured` 后按实际所需容器获取）；工作树物化串行于 `tree_<hash>.lock`；共享 bare 对象库（`.<urlhash>.git.tmp-*` 初始化后原子重命名）串行于 `cache_<urlhash[:16]>.lock`；包/扩展仓库信任校验与加载串行于 `repo_<hash>.lock` / `ext_<hash>.lock`（执行插件时扩展共享锁保留至进程退出）；工具链安装串行于 `toolchains/_locks/<os>/<arch>/<name>/<ver>.lock`。

## 5. 信任门禁、Git 边界与非交互契约

1. **仓库身份信任（`trust.json` version 2）**：
   - 仅支持 `version: 2`，记录键为 `repo:<name>` 或 `extension:<name>`，绑定非空规范仓库 URL（registry `remote.origin.url`、native URL 模板或 `vmake.json` `"repos"` 模板、extension `origin` URL）。不支持的版本、损坏 JSON、空 URL、缺失/不可读 `origin` 或 URL 不一致一律 **fail-closed** 拒绝执行脚本与插件。
   - `VMAKE_TRUST_ALL=1` 仅用于隔离测试/CI：必须在 `VMAKE_HOME` 为已存在的绝对路径且不同于默认 `$HOME/.vmake` 时才生效（向 stderr 打印一次警告），否则直接报错拒绝。
2. **Git 工作树边界与清单溯源（`internal/gitboundary`）**：
   - 所有受管 Git 调用均清除继承的 Git 定位环境变量，强制 `core.autocrlf=false` 与 `core.eol=lf`（Windows 启动时由 `internal/gitusr` 将完整版 Git for Windows 的 MSYS userland 前置到内部 `PATH`）。
   - `install/manifest.json` 溯源与 `manifest checkout` / `build --manifest` 将 Git 搜索上限设在规范化项目根（或显式路径模块根）的父目录，绝不向上借用外层父仓库的提交。`pkg link` 目标与项目外路径模块必须本身是有效 Git 工作树根（校验反向引用）；非 Git 目录或 unborn HEAD 记录为 `unknown` / `local-path`，而 `.git` 损坏、权限错误或非 1 异常退出码直接报错不降级。
   - **URL 脱敏边界**：共享对象缓存键使用去凭据归一化 URL（`layout: 2`，拒绝未脱敏元数据），`vmake-cache.json`、`cache list`、进度行、日志与错误统一经 `repo.RedactURL` 脱敏；但 `.vmake/vmake.lock` 与 `install/manifest.json` 为支持离线/跨机恢复保留原始 URL，不可直接粘贴到公开不可信环境。
3. **Git 非交互契约（`VMAKE_GIT_NONINTERACTIVE=1`）**：
   - 显式设为 `1` 时，VMake 启动的所有 Git 子进程均前置注入 `-c credential.helper= -c core.askPass= -c credential.interactive=false`，强制 `GIT_TERMINAL_PROMPT=0`、`SSH_ASKPASS_REQUIRE=never`，清除 `GIT_ASKPASS`/`SSH_ASKPASS`，并剥离 `GIT_CONFIG`、`GIT_CONFIG_COUNT`、`GIT_CONFIG_PARAMETERS` 及 `GIT_CONFIG_KEY_*`/`GIT_CONFIG_VALUE_*` 配置注入（完全静默 SSH 另配 `GIT_SSH_COMMAND='ssh -o BatchMode=yes'`）。

## 6. 配置求值引擎与 Kconfig 管线

- **配置求值与会话（`pkg/config`）**：配置解析优先级固定为 `-c / --config`（无状态覆盖）> `.vmake/local.json` `config` > `.vmake/project.json` `default_config` > `configs/default.json`；显式文件缺失或含未知 JSON 字段（仅接受 `"roots": ["//..."]`）直接报错不回退。`ConfigEngine` 单遍拓扑求值 `[]ConfigTier` 并追踪 8 值 `Provenance`；交互式 TUI 与无头 `config --set/--unset` 共用绑定在不可变 `*config.Catalog` 上的 `*config.ConfigSession`（[ADR-0016](adr/0016-on-demand-units-and-direct-config-workbench.md)）。`PublishFile` 仅持久化稀疏显式意图，原子替换前复核选择器与 `extends` 继承链，冲突或失败保留内存草稿不推进基准。
- **双模 Kconfig 管线（`pkg/kconfig`，[ADR-0003](adr/0003-kconfig-pipeline.md)）**：
  - **内置解析（`SetRoot(dir)`）**：`pkg/kconfig` 直接解析求值 Linux 家族 Kconfig 树（`source`/`rsource`/`osource`/`orsource` 严格限制在 Repo 根内并拦截符号链接逃逸与环；`$(shell,...)` 默认禁用，需 `SetAllowShell(true)` 且子进程仅获最小宿主环境与显式 `SetEnv`）。构建期在 `OnBuild` 前按恢复文件 → profile `kconfig` → `SetSeed` 求值，应用 `SetForcedValues` 与 `OnRenderText` 后注入纯数据 `KConfigResult`。
  - **外部预设/menuconfig（未设 `SetRoot`）**：`SetConfigPath` 必须留在规范化 Kconfig 源码目录内。构建前合并各活动单元对同一文件的要求，仅在内容变化时写回以保留 mtime；`ActionContext.EnsureConfig` 负责首次调用 `make <preset>` 并应用 `SetKConfigPatches`。交互外部编辑前先在 `.vmake/_kconfig/edit.json` 记录原文件摘要与字节，正常退出后恢复声明文件并将结果交回会话草稿；若进程被强杀留下 `edit.json`，后续命令拒绝自动覆盖，需人工核对摘要恢复后再移除记录。

## 7. 扩展插件与工具链边界

- **扩展与工具链（`pkg/plugin`、`pkg/toolchain`）**：信任校验后自动扫描子目录 `toolchain.json` 注册工具链，并以调用者 CWD 为 `ScriptFS` 基准加载启用插件执行一次 `Main(ctx *plugin.Context)`（插件自身资源用 `ctx.PluginDir`/`ctx.RepoDir`）。插件仅通过事务化 `ctx.RegisterToolchain`/`AddSubCommand`/`SetOnMissing`/`AddGlobal*` 交互（不暴露 `toolchain.Manager`），失败整体回滚。工具链仅描述工具路径与可选 `target_os`/`target_triple` 默认值（项目配置与 `ChipProfile` 优先；禁止 `default_flags`）。含当前宿主 `installations` 的工具链在首次构建或 `vmake ext provision <repo>` 时加锁下载（`"http"` 强制 HTTPS+SHA256，`"lfs"` 单文件拉取）并原子发布至 `$VMAKE_HOME/toolchains/<os>/<arch>/<name>/<version>/`。`CommandEnv()` 仅在子进程环境中前置合法绝对 `InstallPath/bin`，绝不污染进程 `PATH` 或回退相对目录。

## 8. 代码包职责索引

| 路径 | 单一职责边界 |
|------|--------------|
| `cmd/vmake/` | CLI 命令入口（`NewApp` / `Execute`）、无状态只读巡检会话与内置 `skills/vmake/` |
| `pkg/api/` | 构建脚本唯一可导入契约（Yaegi 正向白名单符号与宿主阶段绑定器 `Bind*`） |
| `pkg/plugin/` | 扩展插件 `plugin.json` 元数据、Yaegi 加载器与事务化 `plugin.Context` |
| `pkg/toolchain/` | `toolchain.json` 解析、按需下载安装、工具路径解析与插件侧值类型符号 |
| `pkg/buildscript/` | `vmake.json` 清单、`visibility` 语法、脚本模块 AST/文件系统边界与受控 Yaegi 执行器 |
| `pkg/resolver/` | 模块容器与构建包懒加载解析、版本约束求交与 `LockQuery` 优先级决策 |
| `pkg/repo/` | 包仓库管理、共享 bare Git 对象缓存（`layout: 2`）、`SourceStore` 工作树物化与补丁 |
| `pkg/config/` | `configs/*.json` 稀疏读写、`ConfigEngine` 单遍求值与 1..N `ConfigSession` 编辑工作台 |
| `pkg/kconfig/` | 纯标准库 Kconfig 语法解析、求值、`.config` 渲染与外部编辑保护 |
| `pkg/pipeline/` | `LoadedWorkspace`、1..N 构建/巡检/清理/安装/测试编排、可见性预检、`PackageLayout` 与清单恢复 |
| `pkg/build/` | 双层目标图（`BuildTargetGraph`）、`BuildKey`、串行 `Scheduler`、动作签名、`.d` 头文件审计与事务安装 |
| `pkg/buildreport/` | `vmake-build.json` / `vmake-test.json`（`schemaVersion: 2`）生成与编译器/脚本诊断提取 |
| `pkg/catalog/` | `pkg search` / `pkg show` 只读包目录检索（支持无根 `build.go` 的原生容器） |
| `pkg/symcheck/` | `vmake check-symbols` ELF 动态符号与版本脚本审计 |
| `pkg/tui/` | 基于 `ConfigSession` 与 `kconfig` 投影的终端交互配置界面 |
| `internal/` | `gitboundary`、`truststore`、`storage`/`flock`、`scriptfs`/`scriptwatch`、`yaegibase`、`gosrc`、`cmake`、`pathseg`、`fs`、`exec` |
