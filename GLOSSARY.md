# VMake

VMake 用 Go 脚本构建 C/C++ 工程：工程用声明式脚本描述目标、依赖、配置与工具链，由 VMake 解释执行。

## Language

**采用者** (adopter):
安装 VMake 的人，负责工具链、依赖信任与配置取舍。
_Avoid_: 用户, 客户, 使用者

**操作者** (operator):
执行构建的 AI agent，是技能的主要读者。
_Avoid_: 用户, 助手, bot

**一次成功** (one-shot success):
采用者预置环境后，操作者在一次会话内完成构建、测试与安装，不修改环境、不请求人工介入，并能正确解释构建状态。
_Avoid_: 零配置, 自动构建, 开箱即用

**构建轴** (build axes):
决定编译器代码生成与调试数据的三个独立全局设置——优化级别（`optimization`）、调试信息（`debug_info`）与断言存活性（`assertions`）；三者彼此正交，任一轴都不预设其余两轴。
_Avoid_: 构建模式, mode, 构建类型, profile

**构建报告** (build report):
一次构建或测试面向操作者的结构化结果记录，描述执行状态、诊断与产物摘要；脚本 panic、超时与中断均收敛为终态。
_Avoid_: 构建日志, 清单, manifest

**安装前缀** (install prefix):
构建包交付产物的根目录，目标的安装子目录与附加文件的安装目的地均相对此目录。多构建单元共用一个安装前缀。
_Avoid_: 构建目录, 单元暂存目录, 工具链前缀

**安装清单** (install manifest):
一次安装所选用的包来源与版本快照。普通本地包只记录项目根或项目内嵌套工作树的版本。无可用提交时，普通本地包的 `unknown` 和路径模块的 `local-path` 都不代表可检出的提交。
_Avoid_: 锁文件, lockfile, 构建报告

**包目录** (package catalog):
已注册仓库与工程本地缓存中可独立浏览的包元数据集合，不依赖工程依赖图解析。
_Avoid_: 包索引, 全局仓库表

**项目模型** (resolved project model):
工程解析完成、尚未构建时一次性构造的项目视图，包含包、目标、配置、依赖边与诊断；构造完成后只读。
_Avoid_: 巡检, 快照, 检查结果, 构建计划

**包来源类型** (package source kind):
一个包源码的三分法——`local`（工程内）、`native`（原生仓库包）、`registry`（registry 仓库包）。
_Avoid_: 源类型字符串, origin, source type

**模块容器** (module container):
承载版本解析、信任校验、检出与容器级源码链接的仓库单元（本地工程根、远程 `native` 仓库或 `registry` 包装仓库）；本身不作为依赖图节点。
_Avoid_: 父包, 主包, 根仓, 依赖仓

**构建包** (package):
模块容器内由一份 `build.go` 定义的构建与依赖单元，以相对容器根的路径为规范身份（本地 `//<path>`、远程 `<repo>/<module>[/<path>]`）。
_Avoid_: 子包, 成员包, 模块

**条件依赖** (conditional package dependency):
一个构建包在给定配置条件成立时对另一个构建包的依赖。条件只涉及声明方的选项和它声明使用的全局选项；同一对构建包之间有多条声明时，任一成立即可引入依赖。
_Avoid_: 启用提示, 目标依赖

**生效构建包** (active package):
在指定配置作用域内，从该构建单元的构建根沿过滤后的包依赖关系可达的构建包。构建根自身也生效。
_Avoid_: 已安装包, 已编译包

**未生效构建包** (inactive package):
已发现但在指定**配置作用域**内不可达的**构建包**。它可能在其他**构建单元**生效，也不一定有可直接切换的选项。
_Avoid_: 禁用包, 已关闭包

**启用建议** (activation suggestion):
相对于指定**配置作用域**的当前草稿，经配置预览验证能使目标**构建包**从未生效变为生效的一种配置修改。它不表示该改法唯一、已通过严格校验或能够成功构建。
_Avoid_: 必要条件, 启用保证

**停用建议** (deactivation suggestion):
相对于指定**配置作用域**的当前草稿，经配置预览验证能使目标**构建包**从生效变为未生效的一种配置修改。仅断开一条依赖而仍有其他路径可达，不构成停用建议。
_Avoid_: 删包, 强制禁用

**直接启停** (direct activation toggle):
在保持构建根可达性为唯一真源且不持久化包级启用位的前提下，当目标**构建包**在当前**配置作用域**存在唯一无歧义的最小**启用建议**或**停用建议**时，于该包节点就地翻转上游控制项的交互动作。
_Avoid_: 包启用位, 强制开关

**独立上游源码** (independent upstream source):
构建包通过 `SetGit` 声明的独立第三方上游 Git 源码，与脚本所在模块容器正交地参与锁文件、安装清单与单包源码链接。
_Avoid_: 自带 git 子包, own-Git 子包, 第三方子包

**配置会话** (`ConfigSession` / config session):
`pkg/config` 内承载单构建单元与多构建单元选项编辑、继承来源展示、差异比较、KConfig 持久化与稀疏写回的模块；它直接读取 `ConfigEngine` 求出的 `EffectiveConfig`，不再维护镜像表。
_Avoid_: 编辑器镜像表, 平行投影, 配置快照, Editor, EditorInput

**配置作用域** (configuration scope):
**配置会话**中归属于单个**构建单元**的编辑范围，包含其继承来源、编辑基准与待提交的修改。**构建单元**存在不代表其**配置作用域**当前可编辑。
_Avoid_: 单元标签页, 编辑副本, 共享配置作用域

**配置差异** (configuration change set):
配置会话中相对编辑基准、需要写回工程配置的变化。即使有效值不变，新增显式覆写或遮断继承也属于配置差异；撤销到原状的操作不属于配置差异。
_Avoid_: 操作次数, 有效值差异

**配置试改** (configuration trial):
以当前未保存草稿为起点，对一组候选修改进行的隔离求值。试改不改变配置会话的草稿或编辑基准。
_Avoid_: 试保存, 临时提交

**配置影响** (configuration impact):
相对于试改前草稿，一组修改引起的有效值、配置来源、生效构建包、芯片画像、工具链、构建轴及诊断的可观察变化。配置影响不同于待写回的配置差异。
_Avoid_: 配置差异, 构建结果

**严格配置校验** (strict configuration validation):
配置文件各层都拒绝未知字段与错误对象形状。构建与检查按选中的**构建单元**及其实际依赖的上游单元，核对**生效构建包**和全局选项的键。跨单元派生默认值与广播覆盖只对匹配的单元生效；显式指定单元的全局选项必须在该单元生效。`vmake config check --all` 另查包是否存在、是否可达。
_Avoid_: 全量构建校验, 配置静默回退

**Kconfig 意图** (Kconfig intent):
一个构建单元对某个构建包的 Kconfig 内容所提出的要求：不指定内容、指定预设或指定配置文本。预设与保存的文本并存时，以文本为准，预设标明来源；普通构建包选项和源码目录中残留的 `.config` 本身不构成内容要求。
_Avoid_: 磁盘现状, 上次生成结果

**构建键** (BuildKey):
决定同一构建包的产物目录及目标结果能否跨构建单元复用的标识。使用 `SetBuildConfigPath` 时，产物相对路径、有效 Kconfig 意图和生成参数参与构建键；构建单元名和磁盘上残留的配置文件不参与。构建键相同不代表输入文件未变，增量构建仍需检查动作记录。
_Avoid_: 构建单元名, 动作签名

**阶段运行时** (phase runtime):
`pkg/api` 内承载某个生命周期阶段（`OnConfig` / `OnConfigureDeps` / `OnBuild` / `SetBuildFunc`（`ActionContext`） / `OnClean`）所需事实的不可变值：输入为 `BindPhaseFacts`，校验后为 `BindPhaseState`，缺失必需事实在声明期返回 `*BindPhaseError`，绝不把 nil 交给脚本；同一事实只实现一次，各阶段上下文只留一语句转发。
_Avoid_: runtimeEnv, 上下文状态, 可选字段袋, BindRuntimeConfig

**动作上下文** (`ActionContext` / action context):
`TargetVoid` 自定义构建回调 `SetBuildFunc(func(act *api.ActionContext) error)` 的执行期上下文，承载具体构建目录 `BuildDir()`、已解析的工具链可执行文件绝对路径以及外部命令、Make、CMake 与 `EnsureConfig` 执行能力，与纯声明且返回即冻结的 `BuildContext` 严格分离。
_Avoid_: 在 `OnBuild` 直接执行命令, 保存冻结后的 `BuildContext` 执行副作用

**源码存储** (`SourceStore` / source store):
`pkg/repo` 内唯一负责外部与独立 Git 源码物化、共享对象缓存、树级锁、`state.json` 身份校验、清理与 `.vmake_deps/{src,out}/<canonical-key>/` 布局的深模块；对外仅暴露 `Materialize(SourceSpec)`、`WouldMaterialize(SourceSpec)` 与 `Release(key, mode)`，将本地包、本地路径模块与 `pkg link` 统一建模为 `InPlace` 来源（详见 ADR-0008）。
_Avoid_: SourceWorkspace, SourceDisposition, packageLocation, third_party 子目录, 本地 src 软链

**容器导出表** (container exports):
模块容器声明的对外公开逻辑身份与内部构建包路径的映射白名单；存在时未导出的构建包跨容器默认私有。
_Avoid_: 别名表, 快捷路径, 路由表

**开发根** (dev root):
模块容器仅在作为本地主工程构建或自测时生效的构建根；作为外部模块容器被消费时自动忽略。
_Avoid_: 测试包, 临时根, 伪入口

**内部选项** (internal option):
仅允许同模块容器内上层构建包驱动的配置项，不对外部采用者的配置空间与交互界面暴露。
_Avoid_: 隐藏开关, 私有宏, 底层参数

**脚本辅助包** (script helper):
模块容器内由 yaegi 解释执行的纯 Go 包，供本容器或经显式导出后供下游容器的 `build.go` 导入复用。
_Avoid_: 构建插件, 规则库, Go 模块, 外部库

**脚本 watchdog** (script watchdog):
围绕一次命令调用与生命周期回调记录活动状态的进程级取消机制；它为单次回调提供可选墙钟上限，并在非协作回调阻塞时先完成报告终态再受控硬取消。
_Avoid_: OS 沙箱, goroutine 杀死

**受控解释器** (controlled interpreter):
供构建脚本和插件使用的受限标准库绑定；脚本保留声明、读取与受控命令能力，同时把进程退出、原始 syscall、`flag`/`testing` 入口、真实 `log` Fatal 日志器和进程目录切换转为脚本错误。
_Avoid_: unrestricted 解释器, OS 沙箱

**只读检查（受限解释器）** (read-only inspection / restricted interpreter):
查询命令对 `Main`/`OnConfig`/`OnBuild` 等脚本阶段使用的受限标准库与 API 绑定；拒绝写盘、进程执行、网络客户端、切目录、退出及其它有副作用的 API/宿主方法，并以 `read-only inspection` 错误失败。它是解释器能力限制而不是 OS 沙箱或文件系统隔离，仍只应检查可信项目。
_Avoid_: OS 沙箱, dry-run 模式, 只读文件系统, 查询时执行副作用

**脚本超时与硬取消** (script timeout and watchdog hard cancel):
`--script-timeout` 限制单个解释回调（包括其子进程）的墙钟时间；到期时当前 build/test 报告先原子收尾为 `failed`（诊断 `VMAKE_E_SCRIPT_TIMEOUT`），再由进程级 watchdog 受控退出。SIGINT/SIGTERM 先取消外部命令并在宽限期后把未协作回调的报告收尾为 `cancelled`。硬取消只发生在报告收尾之后，不是 OS 沙箱或 goroutine 杀死。
_Avoid_: goroutine 取消, 信号强杀, 无终态退出

**信任绑定（URL 绑定）** (trust binding / URL binding):
包仓库与扩展仓库信任记录按非空且完全匹配的仓库 URL（registry origin、native URL 模板或扩展 origin）绑定；缺失、不可读或空 URL 以及旧无 URL 记录一律 fail-closed，迁移需显式重新 `trust --url`。更新保持信任，remove/untrust 撤销；`VMAKE_TRUST_ALL=1` 只在隔离 `VMAKE_HOME` 下生效并打印警告。
_Avoid_: 按名称信任, name-only trust, commit 绑定, 信任工作树状态

**隔离存储根** (`VMAKE_HOME` / isolated storage root):
覆盖默认 `$HOME/.vmake` 的全局存储根环境变量，每次调用（包括 `NewApp`）重新读取。测试与 CI 必须把 `VMAKE_HOME`、`VMAKE_CACHE`、`HOME`、临时目录及 Git 发现上限放在仓库外的一次性根内，绝不读写 live `~/.vmake`。
_Avoid_: 测试 HOME, 共享 trust.json, 进程启动时固定存储根

**脚本导出表** (script exports):
模块容器在 `vmake.json` 中声明的对外可导入脚本辅助包白名单；未声明或未列入的脚本辅助包跨容器默认私有。
_Avoid_: 公共 helper, Go 导出, 模块导出

**宿主工具包** (host package):
声明在构建宿主机上编译和运行的构建包，固定绑定宿主工具链与宿主平台，与项目的目标工具链、目标构建轴及全局交叉编译标志隔离。
_Avoid_: 宿主目标, host tool target, 辅助构建包, 本地工具

**构建单元** (build unit):
共享工程物化源码工作区与锁文件的前提下，拥有独立构建根、全局设置、**构建轴**与包选项空间的隔离构建图实例；一次构建由一个或多个有向无环的**构建单元**组成。各**构建单元**共享同一份不可变**包定义**。
_Avoid_: 子构建, subbuild, 子图, subgraph, 镜像实例, 构建域, 构建分区

**交付单元** (delivery unit):
负责向**安装前缀**交付成品、作为多单元默认构建闭包起点的**构建单元**。
_Avoid_: 主单元, 顶层单元, 根单元

**按需构建单元** (on-demand build unit):
自身不直接交付安装产物、仅在被**交付单元**沿跨单元产物引用闭包依赖或被显式指定时才参与本次构建的**构建单元**。
_Avoid_: 禁用单元, 子构建单元, 隐藏单元

**生效构建单元** (active build unit):
从**交付单元**（或本次显式指定的**构建单元**集合）沿跨单元产物引用闭包可达、实际参与本次**严格配置校验**与目标构建的**构建单元**。
_Avoid_: 已安装单元, 默认单元

**未生效构建单元** (inactive build unit):
已在多单元配置中声明但未被当前**生效构建单元**引用的**按需构建单元**；它在**配置会话**中可见并允许预配置，但不参与本次构建。
_Avoid_: 已删除单元, 废弃单元

**包定义** (`PackageDef` / package definition):
`build.go` 的 `Main(p *api.Package)` 加载完成后产出的严格不可变静态配方，仅保存包元数据、依赖声明、补丁与生命周期回调；芯片画像与宿主工具包均在 `OnConfig` 通过 `ConfigContext` 声明，不回写包定义，可在多个构建单元间直接共享。
_Avoid_: 可变包对象, 克隆包, 运行时包实例

**配方目录** (`RecipeDir` / recipe directory):
构建包 `build.go` 所在的目录（对 `local`、`native` 为包目录，对 `registry` 为仓库下的包装目录），用于定位包装脚本、补丁文件、链接脚本与同目录静态资源；它是全部脚本回调的固定当前工作目录及裸相对声明路径（`AddFiles`、`RemoveFiles`、`AddIncludes`、`AddInputs`、`AddPatches`、`AddInstalls` `src` 等）的唯一基准，在 `Main` 通过 `p.RecipeDir()` / `p.RecipePath(...)`、在各阶段上下文通过 `ctx.RecipeDir()` / `ctx.RecipePath(...)` / `act.RecipeDir()` / `act.RecipePath(...)` 访问。
_Avoid_: ScriptDir, 旧语义的 SourceDir, package build source root, 构建源根

**源码目录** (`SourceDir` / source directory):
构建包实际参与编译或构建的物化上游源码根目录——原地包等同于**配方目录**，`SetGit` 独立上游源码包与 `registry` 包指向物化（或 `pkg link` 链接）后的上游源码树；在依赖配置、构建声明、动作执行与清理上下文通过 `ctx.SourceDir()` / `ctx.SourcePath(...)` / `act.SourceDir()` / `act.SourcePath(...)` 访问。
_Avoid_: SrcDir, 源码工作区根

**构建目录** (`BuildDir` / `BuildPath` / build directory):
构建包按**构建键**隔离的编译与中间产物目录；声明期（`BuildContext`）仅暴露可延迟解析的 `BuildPath(elem...)`，执行期（`ActionContext` / `CleanContext`）暴露具体的 `BuildDir()` 与 `BuildPath(elem...)`，也是 `AddOutputs` / `AddNamedOutput` 相对输出路径的锚定基准。
_Avoid_: 在 `OnBuild` 读取具体 `BuildDir()`, 与**安装前缀**或**暂存目录**混用

**暂存目录** (`StagingDir` / `StagingPath` / staging directory):
构建包面向外部构建系统（CMake `--install`、Make/Configure `--prefix=` 等）的包级暂存安装前缀（承载 `include/` 与 `lib/`，供 `AddProvidedLibs` 与 `SetPrebuilt` 消费）；远程包默认为其包级 `install/` 目录，本地包默认为 `BuildDir()/staging`，可在 `OnBuild` 中通过 `ctx.SetStagingDir(dir)` 覆盖并在 `BuildContext` / `ActionContext` 上经 `StagingDir()` / `StagingPath(elem...)` 读取（CMake 专用的 `-B` 构建树保持为 `CMakeBuildDir()` / `SetCMakeBuildDir(dir)`）。
_Avoid_: CMakeInstallDir, SetCMakeInstallDir, 全局**安装前缀**

**聚合目标** (grouping target / umbrella target):
不执行自定义构建动作且不自产构建产物的 `TargetVoid` 目标，仅用于组合和转发依赖的公共属性与链接产物；未声明自身公共头文件时，同时向直接消费方透出成员的直接头文件边界。
_Avoid_: 抽象包, 虚拟包, 包装目标

**产物放置** (artifact placement):
目标在给定**构建单元**中各项产物与其实际输出路径的对应关系。生产方写入产物与消费方引用该产物时使用同一路径。
_Avoid_: 安装位置, 构建目录

**后链接产物** (post-link output):
目标在链接或自定义构建完成后，经后处理生成的文件，如从固件主产物转换出的二进制文件。
_Avoid_: 附带文件, 临时文件

**具名产物** (named output):
消费方可通过目标内唯一的名称引用的普通产物或**后链接产物**。名称依附于对应的产物声明，随该声明的撤销而失效。
_Avoid_: 路径别名, 文件名

**按需目标** (on-demand target):
不作为默认构建入口且不参与构建包通配展开的目标，仅在被生效目标显式引用时才进入本次构建闭包。
_Avoid_: 禁用目标, 隐藏目标, 内部目标

**对象输入** (object input):
由可重定位对象目标或静态库目标显式吸收的既有对象目标产物；它参与构建排序、产物合并与链接期属性传递，但不传播编译期公开属性与头文件边界。
_Avoid_: 外部 `.o` 源码, 预编译对象源码, 链接源码

**私有目标依赖** (private target dependency):
仅向声明方自身提供构建顺序、编译期公开属性与直接链接输入的目标依赖；它向上游消费方截断编译期公开属性与头文件边界传播，仅保留链接期依赖闭包。
_Avoid_: 内部依赖, 隐藏依赖, 编译期私有边

**芯片画像** (`ChipProfile` / chip profile):
芯片构建包声明的目标芯片元信息，描述芯片名称、首选工具链与默认目标平台；在单次构建或单个构建单元中，由过滤后的生效包集合唯一确定，作为未显式配置时的工具链与平台默认来源。
_Avoid_: 芯片平台 profile, 芯片配置, MCU 模板

**工具链需求门禁** (toolchain demand gate):
在给定**构建单元**或**构建包**的编译需求下，静态判定所选工具链是否满足就绪要求的完备等级（仅可加载、定义合法或所需可执行文件齐备），不触发工具链自动安装或编译器子进程执行。
_Avoid_: 编译器版本探测, 运行期工具绑定, 动态工具链探针
