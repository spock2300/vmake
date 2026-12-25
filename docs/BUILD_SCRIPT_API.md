# VMake 构建脚本 API 参考

VMake 使用 [yaegi](https://github.com/traefik/yaegi) Go 解释器在运行时直接解释执行 `build.go` 文件，无需编译为插件。支持多文件：一个包目录下可以有多个 `.go` 文件，它们会被合并后一起解释执行。

> **ADR-0007 之后：`*api.Package` 只承载静态 recipe。** `Main(p *api.Package)` / `OnPackage` 中只声明元信息、版本/补丁、静态依赖与生命周期回调；运行期能力（目录、工具链、CMake/Make/Run、生成器、KConfig、linker script、安装）位于各回调的上下文对象上：`OnConfig` → `ctx *ConfigContext`，`OnConfigureDeps` → `ctx *DepConfigContext`，`OnBuild` → `ctx *BuildContext`，`OnInstall` → `ctx *InstallContext`，`OnClean` → `ctx *CleanContext`。`SetBuildFunc(func(p *api.Package) error)` 的 `p` 仍可做静态查询，但真实命令、路径与工具链请使用 `OnBuild` 捕获的 `ctx`。`RecipeDir()` 是 `build.go` 所在目录，`SourceDir()` 是要编译的源码树（`SetGit` 时为物化 checkout），没有 `SrcDir()`/`SrcDirRaw()`/`SetSrcDir()`。

## 入口函数

### 项目插件

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
    p.AddRequires("//lib")
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.Option("trace").SetDefault(false)
    })
    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").
            AddDefines(ctx.If("trace", "TRACE")).UseRequires()
    })
}
```

### 第三方包插件

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
    p.OnPackage(func(pkg *api.Package) {  // 填充元数据
        pkg.SetGit("https://github.com/...").
            AddVersion("1.0.0", "v1.0.0")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("lib").
            SetKind(api.TargetVoid).
            SetBuildFunc(func(pkg *api.Package) error {
                ctx.CMakeConfigure()
                ctx.CMakeBuild()
                ctx.CMakeInstall()
                return nil
            })
    })
}
```

## Package（主类型）

Package 是插件的主入口类型，只承载静态 recipe：生命周期回调、元信息、版本/补丁与静态查询。运行期状态属于每个调用各自的执行上下文（ADR-0007）。

```go
type Package struct {
    PackageMeta
    // ... 静态字段
}
```

### 生命周期方法（注册回调）

```go
func (p *Package) AddRequiresIf(condition Condition, deps ...any) *Package
func (p *Package) AddRequiresBy(option string, cases ...RequireCase) *Package
func (p *Package) AddSourceRequiresIf(condition Condition, deps ...any) *Package
func (p *Package) OnConfig(fn ConfigFunc) *Package              // 定义配置选项
func (p *Package) OnConfigureDeps(fn ConfigureDepsFunc) *Package // 沿 DAG 向下层依赖包或子构建单元设置默认选项（ctx.RequireUnit(units...) / ctx.HasOption(depPkg, opt) / ctx.IsExplicit(depPkg, opt) / ctx.SetDefault(depPkg, opt, val)，多单元支持 "@<unit>:<pkg>"）
func (p *Package) OnBuild(fn BuildFunc) *Package                // 定义构建目标
func (p *Package) OnInstall(fn InstallFunc) *Package      // 定义安装规则
func (p *Package) OnClean(fn CleanFunc) *Package          // 定义清理规则（vmake clean 时执行）
func (p *Package) OnPackage(fn PackageFunc) *Package      // 填充包元数据（插件提取阶段执行；单槽回调，重复注册 fatal）
```

### 元信息设置

```go
func (p *Package) SetGit(urls ...string) *Package
func (p *Package) SetHomepage(url string) *Package
func (p *Package) SetDescription(desc string) *Package
func (p *Package) SetLicense(license string) *Package
func (p *Package) AddVersion(version, ref string) *Package
func (p *Package) SetVersions(versions map[string]string) *Package
func (p *Package) SetSubmodules(v bool) *Package
func (p *Package) SetRepo(repo string) *Package          // 仓库名
func (p *Package) SetName(name string) *Package          // 包名
func (p *Package) SetScriptDir(dir string) *Package      // 构建脚本目录
func (p *Package) ScriptModuleDir(modulePath string) string     // 返回已挂载脚本模块根的绝对路径（全阶段可用，含 AddRequires 与声明阶段）
func (p *Package) ScriptModulePackage(modulePath, relPkg string) string // 返回已挂载脚本模块容器内构建包的规范 ID（本地 "//<rel>" 或外部 "<container>/<rel>"）
```

本地包也可通过 `SetGit` 选择外部源码。声明 `AddVersion` 映射时，按依赖约束选择版本并在 `.vmake/vmake.lock` 固定版本和提交；锁定版本的浅工作树已存在时可完全离线构建，工作树被删除后只要共享对象缓存仍保留该提交/引用也可从本地缓存重建，仅在缓存未命中或需要重新解析 ref 时才访问上游。`vmake deps update` 重新选择版本。没有版本映射时使用仓库 HEAD。源码物化到 `.vmake_deps/src/<canonical-key>/src`（本地 `SetGit` 为 `.vmake_deps/src/local/<key>/src`），由 `ctx.SourceDir()` 直接暴露；VMake 不再在包目录内创建受管理的 `src` 链接。浅树只包含所选版本（`git fetch --unshallow` 可补全历史）。

### Git Patch

```go
func (p *Package) AddPatches(paths ...string) *Package
func (p *Package) SetPatches(paths ...string) *Package
func (p *Package) GetPatches() []string
```

Patch 路径相对 `RecipeDir()`（`build.go` 所在目录）。`AddPatches` / `SetPatches` 仅适用于 vmake 托管的 Git 源码树（远程包，以及声明了 `SetGit` 的本地包或原生子包）；普通本地源码（未声明 `SetGit`）、`vmake pkg link` 链接目录和 `0.0.0-path` 本地路径模块均属于用户自管工作区，声明补丁会在写文件前直接拒绝（`user-managed`）。补丁按声明顺序在受管源码物化后、构建前通过 `git apply --3way` 应用，整套补丁完成后在受管树 `state.json` 记录 `patchesApplied` 并在后续构建自动跳过；若补丁集变化，vmake 会先重置受管树到锁定提交再重新应用。

### 包依赖

```go
func (p *Package) AddRequires(deps ...any) *Package       // 直接在 Main(p) 中声明固定包依赖（支持 string、[]string）
func (p *Package) AddSourceRequires(deps ...any) *Package // 仅物化依赖包源码树供直接 DepSrcDir/DepPackageDir/AddFiles/AddIncludes 使用，不激活该包的 OnConfig/OnBuild 或其构建目标与 AddRequires 传递依赖（仍受 exports、internal/ 与根 visibility 约束）
func (p *Package) GetRequires() *Requires
func (p *Package) GetSourceRequires() *Requires
```

依赖的运行期查询在 `ctx *BuildContext` 上：`DepOutput`/`DepBuildDir`/`DepSrcDir`/`DepPackageDir`（见 [BuildContext](#buildcontext)）。没有 `Package.Deps()` 映射。

### 目录信息与构建目录文件生成（`ctx *BuildContext`）

```go
func (ctx *BuildContext) RecipeDir() string   // build.go 所在目录
func (ctx *BuildContext) SourceDir() string   // 要编译的源码树（SetGit 时为物化 checkout）
func (ctx *BuildContext) BuildDir() string
func (ctx *BuildContext) BuildPath(elem ...string) string
func (ctx *BuildContext) WriteBuildFile(relPath string, content any) string
func (ctx *BuildContext) GenerateFile(relPath string, fn func() ([]byte, error)) string
func (ctx *BuildContext) Generate(fn func() error) *BuildContext
func (ctx *BuildContext) InstallDir() string
func (ctx *BuildContext) CMakeBuildDir() string
func (ctx *BuildContext) CMakeInstallDir() string
func (ctx *BuildContext) ImportExternalBuildPlan(path string) *BuildContext
func (ctx *BuildContext) ActiveProfile() string
func (ctx *BuildContext) ProjectRoot() string
func (ctx *BuildContext) OptionSource(name string) string
```

`BuildPath(elem ...string)` 拼接包构建目录下的路径：当 `BuildDir()` 已解析时返回绝对路径；当源码树尚未物化（`inspect`/`query` 声明阶段）且 `BuildDir()` 为空时，返回内部占位路径，待布局解析时再落到真实构建目录（占位前缀不导出给脚本）。`AddFiles`、`AddIncludes`、`AddPublicIncludes`、`SetLinkerScript`、`SetProvidedLinkerScript`、`SetVersionScript`、`SetPrebuilt`、`AddPostLinkDeps`、`AddPostLinkOutputs` 与 `AddInstalls` 的 `src` 均原生接受相对 `SourceDir()` 的路径、绝对路径及 `BuildPath(...)` 返回的路径，因此脚本中无需再写 `if ctx.BuildDir() == "" { return }` 或 `filepath.Rel(ctx.SourceDir(), ctx.BuildDir())`。

`WriteBuildFile`、`GenerateFile` 与 `Generate` 用于在 `OnBuild` 中以声明式方式注册构建目录文件生成：
- 在 `OnBuild` 执行期间调用不会立即触碰磁盘，而是注册生成步骤并立即返回 `ctx.BuildPath(relPath)`，因此 `vmake inspect` 声明目标时不会产生文件副作用。
- 在真正的 `vmake build` 调度阶段，调度器会在解析/编译该包目标（以及消费其 `PublicIncludes` 或 `ProvidedLinkerScript` 的依赖目标）之前自动执行这些生成步骤；`WriteBuildFile` 与 `GenerateFile` 仅在内容实际变化时覆写文件（保持未变文件的 mtime 并自动使哈希缓存失效）。


`ActiveProfile()` 返回当前配置文件名派生的 profile 名；`ProjectRoot()` 返回工程根目录；`OptionSource(name)` 查询 `option` 或 `pkg:option` 的配置来源标签（如 `unit`、`shared`、`default:owner`），三者在声明期作为不可变主机事实快照传入，不再回读运行期配置求值。
`ImportExternalBuildPlan(path)` 在 `OnBuild` 中读取一份外部构建计划 JSON（schemaVersion 1）并把其中的目标与主机侧动作声明到当前构建包。`pkg/externalplan` 负责字段级令牌语法：路径字段（`sources`、`includes`、`publicIncludes`、目标与动作的 `inputs`/`outputs`）支持 `{source}`、`{build}`、`{plan}`，动作的 `command`/`env` 与路径字段另支持 `{output}`、`{output:N}`、`{input:N}`；`defines`/flags/links 按字面量保留。未知令牌、放错字段的令牌与越界索引在导入时报错。相对输入以计划文件目录为基准，相对输出以 `ctx.BuildPath()` 为基准。缺少构建目录时不把相对输出写到计划目录；同一计划内不同动作不能声明相同的输出路径。动作声明保持只读，真实执行由调度器按每个动作独立的增量动作记录完成，实际解析的可执行文件路径、命令参数、显式环境、工作目录、输入输出与 `ActionInputs` 都参与签名；`cacheable:false` 的动作每次构建都会执行，而 `producer.version`/`digest`、`provenance` 与 `metadata` 不改变签名。每个动作拥有自己的输出，目标输出取其并集用于放置、校验与安装；`ImportExternalBuildPlan` 不新增脚本动作 DSL。

### 编译器信息（代理 Toolchain，`ctx *BuildContext`）

```go
func (ctx *BuildContext) CC() string
func (ctx *BuildContext) CXX() string
func (ctx *BuildContext) AR() string
func (ctx *BuildContext) TargetOS() string
func (ctx *BuildContext) TargetTriple() string
func (ctx *BuildContext) Prefix() string
func (ctx *BuildContext) CFlags() string
func (ctx *BuildContext) CXXFlags() string
func (ctx *BuildContext) LDFlags() string
func (ctx *BuildContext) Env() map[string]string
```

`TargetTriple()` 返回本包解析后的 `target_triple`（例如 `arm-none-eabi`），`TargetOS()` 返回本包的目标系统。裸机使用 `none`，`target_os` 为空（或为 `host`）时取运行 vmake 的主机系统。两者按“包级配置值 → 包内声明的非全局 `target_os`/`target_triple` 选项默认值 → 全局配置值/项目全局选项默认值 → 当前芯片 profile → 所选工具链 `toolchain.json` 默认值”的顺序解析（空值落到下一级），因此包级默认值可以覆盖项目全局值，同一个编译器可服务不同目标：

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.GlobalOption(api.TargetOSOptionName).SetType(api.OptionString).SetDefault("none")
    ctx.GlobalOption(api.TargetTripleOptionName).SetType(api.OptionString).SetDefault("arm-none-eabi")
})
```

`SetPlatform(api.Platform{OS: ..., Triple: ...})` 已随 ADR-0007 删除：平台由上述选项解析结果和芯片 profile 在 `OnBuild` 前绑定，脚本只读取 `ctx.TargetOS()`／`ctx.TargetTriple()`。

`CFlags()`／`CXXFlags()`／`LDFlags()` 返回内置 `host` 工具链的默认选项，交叉工具链下为空；同样的值可用 `DefaultBuildFlags(toolchainName, targetOS)` 取得（返回 `DefaultFlags{CFlags, CxxFlags, LdFlags}`，非 `host` 工具链返回零值）。目标 CPU/ABI 选项由 `build.go` 通过 `AddGlobalCFlags` 等或目标级 `AddCFlags` 提供。

`ctx.Prefix()` 原样返回工具链配置的前缀，例如 `arm-none-eabi-`，包含末尾的 `-`，不补充安装目录。拼接工具名时直接使用 `ctx.Prefix() + "gcc"`，不能再添加 `-`。迁移旧脚本时，应检查 `ctx.Prefix() + "-gcc"` 和传给外部工具链文件的前缀参数；要求目标三元组的参数使用 `ctx.TargetTriple()`。

`ctx.Env()` 返回已解析的工具路径，并把工具链的 `InstallPath/bin` 和绝对路径编译器 `CC`／`CXX` 所在目录前置到 `PATH`。`ctx.Run`、`ctx.RunIn`、`ctx.RunEnv`、`ctx.Exec` 及 CMake／Make 辅助方法也自动传递这个 `PATH`，外部程序启动的子进程会继承它；vmake 不修改进程级环境。`ctx.Exec` 在包的 `SourceDir()` 中执行命令。`ctx.RunEnv` 显式提供的 `PATH` 优先，可以替换自动生成的路径。工具链声明安装目录时，`CROSS_COMPILE` 包含该目录下的 `bin` 路径和完整前缀，例如 `/path/to/toolchain/bin/arm-none-eabi-`，同样不能再添加 `-`。`CFLAGS`／`CXXFLAGS`／`LDFLAGS` 来自本包的默认与全局选项。CMake 工程优先使用 `ctx.CMakeConfigure()`，它会自动传递已解析的工具。仅在 API 无法表达的特殊操作中手动调用 CMake，并使用 `ctx.Env()["CC"]`、`ctx.Env()["CXX"]`、`ctx.Env()["AR"]` 等路径，避免从前缀重建工具名并依赖 PATH。

### RTOS 工具访问器（`ctx *BuildContext`）

```go
func (ctx *BuildContext) ObjCopy() string
func (ctx *BuildContext) Size() string
func (ctx *BuildContext) ObjDump() string
func (ctx *BuildContext) NM() string
```

### 依赖 Linker Script

声明端在 `OnConfig`（或 `OnBuild`）里调用 `ctx.SetProvidedLinkerScript(path)`；消费端由 target 的 `UseDepLinkerScript`/`UseDependencyLinkerScript` 或依赖链接规则自动获取，不再有 `Package.ProvidedLinkerScript()` 读取方法。

```go
func (ctx *ConfigContext) SetProvidedLinkerScript(path string) *ConfigContext
func (ctx *BuildContext) SetProvidedLinkerScript(path string) *BuildContext
```

### 构建辅助方法（`ctx *BuildContext`；`OnClean` 的 `ctx *CleanContext` 仅含 Run/RunIn/RunEnv/Make）

```go
func (ctx *BuildContext) CMakeConfigure(extraArgs ...string)
func (ctx *BuildContext) CMakeBuild(args ...string)
func (ctx *BuildContext) CMakeInstall(args ...string)
func (ctx *BuildContext) SetCMakeBuildDir(dir string) *BuildContext
func (ctx *BuildContext) SetCMakeInstallDir(dir string) *BuildContext
func (ctx *BuildContext) SetCMakeBuildType(buildType string) *BuildContext
func (ctx *BuildContext) Configure(extraArgs ...string) error
func (ctx *BuildContext) Make(args ...string) error
func (ctx *BuildContext) Run(name string, args ...string)              // 在 BuildDir 运行命令（失败时抛出 BuildScriptError，由执行边界返回）
func (ctx *BuildContext) RunIn(dir, name string, args ...string)       // 在指定目录运行命令（失败时抛出 BuildScriptError，由执行边界返回）
func (ctx *BuildContext) RunEnv(env map[string]string, name string, args ...string) error
```

在 VMake 中构建 CMake 工程时，优先使用 `CMakeConfigure`、`CMakeBuild`、`CMakeInstall`。工具链解析、跨平台路径、构建目录、安装前缀、构建配置和并行规则由 API 管理；build.go 只声明项目选项及专用步骤。仅在 API 无法表达的特殊操作中直接调用 cmake。

三阶段共用 `CMakeBuildDir()`，默认是 `BuildDir()/cmake`。源码默认取 `SourceDir()`。`CMakeInstallDir()` 默认返回远程包的 `InstallDir()`，本地包则使用 `BuildDir()/staging`。通过目录 setter 修改时，相对路径基于 `BuildDir()`，绝对路径保持不变。这些设置不改变 `PkgDirs` 或远程包发布机制；远程包使用自定义安装目录时，需要将产物发布到原有 `InstallDir()` 或显式声明产物。同一包的 CMake 辅助调用会串行执行，但独立目标不应共享同一个 CMake 构建树并交错 configure/build；请把同一构建树的 CMake 工作放在一个目标内，或用 `AddDeps` 建立顺序。

默认构建配置按 `optimization`/`debug_info` 轴选择 Debug／RelWithDebInfo／Release／MinSizeRel，`SetCMakeBuildType("MinSizeRel")` 等设置对 configure、build、install 均生效。Build、Install 的显式 `--config` 覆盖本次调用的配置。通过 setter 管理构建目录、安装前缀和默认构建类型；原生目录覆盖参数、`--prefix`、`-DCMAKE_INSTALL_PREFIX`、`-DCMAKE_BUILD_TYPE` 会报错并提示对应 setter，其他项目参数继续透传。

多配置生成器要求所选配置已包含在工程或 preset 声明的 `CMAKE_CONFIGURATION_TYPES` 中。`SetCMakeBuildType` 只选择配置，不改写可用配置集合。例如 Ninja Multi-Config 默认不含 MinSizeRel；需要它时，可向 `CMakeConfigure` 传入 `"-DCMAKE_CONFIGURATION_TYPES=Debug;Release;MinSizeRel"`。

`CMakeConfigure` 严格解析已配置的编译器及 binutils，ASM 默认使用已解析的 CC 驱动。注入哪些编译器变量取决于 `CMakeLists.txt` 中 `project(... LANGUAGES ...)` 声明的语言：只注入 C/CXX/ASM 中实际声明的项及其 `*_COMPILER_TARGET`；AR/RANLIB/STRIP/OBJCOPY/NM 始终注入；没有可解析语言列表时保持全部注入。VMake 不将 `Tools.LD` 映射为 `CMAKE_LINKER`，底层链接器由 CMake 根据编译器识别。需要交叉时（`target_triple` 非空或 `target_os` 与宿主不同），`CMAKE_SYSTEM_NAME` 由目标系统决定；裸机使用 `Generic`、`CMAKE_TRY_COMPILE_TARGET_TYPE=STATIC_LIBRARY`，并从宿主查找程序、从目标根查找库和头文件。需要处理器信息时由项目显式传入 `CMAKE_SYSTEM_PROCESSOR`。

`CMakeConfigure` 只在指纹变化或 configure 产物缺失时重新运行 configure，空闲的重复构建不会重放 configure。指纹包含本次 configure 参数（生成器、目标系统、构建类型、解析后的工具与全局 flags）、configure 会读取的环境（`PATH`、`CMAKE_*`、`PKG_CONFIG_PATH`、`SDKROOT` 等，以及 `VMAKE_ENV_EXTRA` 指定的变量；已被 `-D` 显式覆盖的 `CC`/`CXX`/`AR` 与 `CFLAGS`/`CXXFLAGS`/`CPPFLAGS`/`LDFLAGS` 不计入）、cmake 可执行文件的内容摘要（同一进程内按 size/mtime 身份复用，避免每个阶段重复读取），以及 `SourceDir()` 下所有 `CMakeLists.txt`／`CMakePresets.json`／`CMakeUserPresets.json`／`*.cmake`／`*.cmake.in` 的内容哈希；扫描跳过 `.git`、`.vmake_deps`、本次构建根（`ctx.BuildDir()`）与 CMake 构建目录、`CMakeFiles/` 与 `cmake_install.cmake`；`SourceDir()` 为符号链接时会先解析真实路径再扫描。命中缓存时输出 `cmake configure (cached): <CMakeBuildDir>` 并跳过 configure；命中还要求 configure 产物仍在（`CMakeCache.txt`、`CMakeFiles/` 及已知生成器的 `build.ninja`／`Makefile`），避免手工删掉构建文件后跳过 configure 导致 `cmake --build` 失败。configure 成功后写入 stamp 文件 `<CMakeBuildDir>/.vmake_configure.json`；指纹计算失败视为 miss，单个不可读输入被跳过（其可读性/内容变化会自然导致 miss），绝不让构建因此失败。使用 `file(GLOB)` 的项目在新增文件时不会触发重新 configure，需要改用 `CONFIGURE_DEPENDS` 或在 `CMakeLists.txt` 中显式列出文件。

Windows 主机默认使用 Ninja，尊重显式生成器、`CMAKE_GENERATOR` 环境变量及 configure preset。通过 `CMakeConfigure("--preset", "name")` 使用配置预设；`CMakeBuild` 拒绝 `--preset`，因为 build preset 的 `binaryDir` 会覆盖 API 管理的目录。构建目标和配置分别通过 `--target`、`--config` 选择。API 使用独立 argv 和规范化路径，不提前解析默认 make。`CMakeBuild()` 与 `Make()` 使用本次 `vmake -j N` 的并发上限。参数、环境变量及透传给后端的并发设置只能降低该上限；无限并发、非正数或超过上限均报错。未指定 `-j` 或 `-j0` 时，在构建开始时解析 CPU 数。`CMakeInstall(args...)` 支持 `--component` 等原生安装选项。

`Env()` 返回不含 shell 引号的工具绝对路径，可用于直接执行程序。`Make`、`Configure` 和 `EnsureConfig` 会针对 shell 单独引用环境中的工具路径，保留路径内的空格；make 环境还会保护美元符号，避免被 make 展开。`CleanContext.Make` 使用相同处理。

### CMake 编译与链接标志传递

`CMakeConfigure` 自动传递本包的默认符号可见性及 `AddGlobalCFlags`／`AddGlobalCxxFlags`／`AddGlobalLdFlags` 设置的全局 C、CXX 及可执行文件／共享库／模块库链接标志（`CMAKE_EXE_LINKER_FLAGS`、`CMAKE_SHARED_LINKER_FLAGS`、`CMAKE_MODULE_LINKER_FLAGS`）。包级可见性默认值位于全局及显式追加标志之前。显式传入某个 flags 变量会替换该变量的自动值；如需追加项目标志，使用 `Merged*Flags` 保留包级默认值与全局值。ASM flags 由项目显式声明，不自动复制全部 C flags。`AddGlobalLinks` 不参与该自动传递，CMake 工程需自行在 `CMakeLists.txt` 中链接这些库。

```go
func (ctx *BuildContext) CMakeGlobalFlagsArgs() []string
func (ctx *BuildContext) MergedCFlags(extra ...string) string
func (ctx *BuildContext) MergedCxxFlags(extra ...string) string
func (ctx *BuildContext) MergedLdFlags(extra ...string) string
```

使用示例：

```go
ctx.SetCMakeBuildType("MinSizeRel")
cflags := ctx.MergedCFlags("-fno-builtin")
ctx.CMakeConfigure(
    "-DBUILD_SHARED_LIBS=OFF",
    "-DCMAKE_C_FLAGS="+cflags,
    "-DCMAKE_ASM_FLAGS="+cflags,
)
ctx.CMakeBuild()
ctx.CMakeInstall()
```

`MergedCFlags`／`MergedCxxFlags` 按包级可见性默认值、全局标志、额外标志的顺序返回按空格拼接的字符串，并为含空格、引号或特殊字符的单个参数自动加引号以保留参数边界；`MergedLdFlags` 合并全局链接标志与额外标志并同样保留参数边界。`CMakeGlobalFlagsArgs()` 同样包含本包可见性，保留给特殊的手动 CMake 调用；使用 `CMakeConfigure` 时无需再次传入。`Make`／`Configure` 不注入 CMake 风格的 flags 变量：相关标志经由 `ctx.Env()` 的 `CFLAGS`／`CXXFLAGS`／`LDFLAGS` 传入；已有使用 `Merged*Flags` 的脚本会获得本包的策略。

### CMake 脚本迁移

- 原先直接位于 `BuildDir()` 的 CMake cache 和产物迁至 `CMakeBuildDir()`；CMake 安装产物统一通过 `CMakeInstallDir()` 引用。
- 原生 `-B`、安装前缀及 build-type 覆盖改用 setter；删除通用工具链文件生成、编译器前缀拼接和默认并行参数计算。
- configure 之后调用 `CMakeBuild()`／`CMakeInstall()`，不再调用 `ctx.Make()` 构建 CMake 工程。
- 本地 `SetPrebuilt` 包保持产物与发布位置分离：例如 CMake 生成 `cmake/libfoo.a`、安装到 `staging/lib/libfoo.a`，VMake 的顶层 `libfoo.a` 链接指向安装产物。
- 迁移后清理旧构建目录再构建。所需 Void 构建回调每次构建执行一次，增量由 Make/CMake 自行判断；不再使用包级 stamp 或“安装目录非空”跳过回调。configure 阶段本身由 `CMakeConfigure` 的指纹缓存判断（见上文），不改变回调每次执行的行为。

### 获取方法（静态）

```go
func (p *Package) FullName() string                // 完整包名（repo/name 或 name）
func (p *Package) GetRequires() *Requires
func (p *Package) GitURLs() []string
func (p *Package) Homepage() string
func (p *Package) Description() string
func (p *Package) License() string
func (p *Package) Submodules() bool
func (p *Package) Versions() map[string]string
func (p *Package) GetPatches() []string
```

运行期查询在上下文上：`ctx.GetOptions()`（`ConfigContext`）、`ctx.GenConfigHeader()`/`ctx.ImportConfigs()`（`BuildContext`）、`ctx.TargetOS()`/`ctx.TargetTriple()`（各执行上下文）。

### 源码与输出目录

`ctx.RecipeDir()` 是 `build.go` 所在目录，`ctx.SourceDir()` 是要编译的源码树（`SetGit` 时为 `.vmake_deps/src/<canonical-key>/src` 的物化 checkout，否则与 `RecipeDir()` 相同），`ctx.BuildDir()`/`ctx.InstallDir()` 是构建与安装目录。`Package` 上的 `SrcDir()`/`SrcDirRaw()`/`SetSrcDir()` 已随 ADR-0007 删除；迁移时把 `p.SrcDir()` 改为 `ctx.SourceDir()`，把 `p.SourceDir()` 改为 `ctx.RecipeDir()`（如确实需要 build.go 目录）。

### OnBuild 是纯声明阶段

`OnBuild` 只登记目标、编译/链接属性、依赖、延迟动作（`ctx.WriteBuildFile`/`ctx.GenerateFile`/`ctx.Generate`/`t.SetBuildFunc`）、安装项与 `ctx.Warn` 告警；真实命令执行属于 `SetBuildFunc`，由调度器在真正的构建中运行。没有 dry-run 模式：所有巡检命令（`inspect`（含 `--no-targets`）、`deps graph|check` 与 `check-symbols`）都使用受限只读解释器执行全部脚本阶段；写文件/删除/建目录/符号链接/重命名、`os/exec`、`net/http` 网络客户端、`os.Chdir`/`os.File.Chdir`、`os.Exit`/`syscall`、`os.Process` 的信号/等待/释放/句柄方法（包括 `encoding/json` 填充的 `exec.Cmd.Process`）、`net/http` 的 `Request`/`Response`/`Header`/`Cookie` 包装写盘或写 writer/解析 multipart 临时文件的方法（`ParseMultipartForm`/`Write`/`WriteProxy`/`Header.Write`）、模板包装的 `Execute`/`Parse*` 方法、`toolchain.Manager` 的所有方法（`RegisterRepo`/`SelectToolchain`/`GetToolchain`/`ListToolchains`/`RegisterToolchain`/`ResolveToolPath` 等，全部报 `read-only inspection`，不会安装/解压/git-lfs/子进程/联网）、`log.Logger` 的致命退出方法、有副作用的 `api` 写函数（`CopyFile`/`CopyDir*`/`WriteConfigHeader`/`ApplyKConfigPatches`/`NewBuildContext`/`NewCleanContext`）以及 `reflect` 调用会以 `read-only inspection` 错误拒绝，查询命令退出非 0（`inspect` 输出 `VMAKE_E_INSPECT`）。只读策略会传入 `api` 的相位状态：零值/未初始化的 `BuildContext`/`CleanContext`、`OnBuild` 返回后从后台 goroutine 使用保存的上下文，以及只读阶段中 `Run*`/`Exec`/`Make`/`Configure`/`EnsureConfig`/`CMake*` 和立即执行的 `WriteBuildFile`/`GenerateFile`/`Generate` 都会被拒绝并报 `read-only inspection`；只读 `OnBuild` 中的延迟生成器申报仍允许，但查询不会执行它们。查询时的远程脚本信任检查只读：`--yes` 不能写入 `trust.json`/锁文件，须单独运行 `vmake repo trust`。只读模式是解释器能力限制，不是 OS 沙箱；只检查可信项目，且不提供查询时执行副作用的开关。真实构建仍使用受信任脚本的完整 Go 能力（仅受受控标准库/符号表限制），文件写入、代码生成与命令应放在 `SetBuildFunc`、延迟生成器、`OnInstall` 或 `OnClean` 中；正常构建中 `log.Logger.Fatal*` 仍以通用“脚本不允许”错误失败，不携带 `read-only inspection` 文案。HTTP 纯数据包装保持与标准库相同的语义：`Header` 规范化及 `Get`/`Set`/`Add`/`Values`/`Del`/`Clone`、`BasicAuth`/`SetBasicAuth`、`Cookie`/`Cookies`/`AddCookie`、`Cookie.String`/`Valid`、`Response.Cookies`/`Location`、`ParseCookie`/`ParseSetCookie`、`CanonicalHeaderKey`、`NewRequest`/`NewRequestWithContext`、`Method*`/`Status*` 常量、`Request.Clone(ctx)`/`WithContext(ctx)`（含标准 nil context panic）、`TLS`/`Cancel`/`Response` 字段、`RoundTripper`/`CookieJar` 接口（支持具体解释实现、`http.Transport`/`http.DefaultTransport` 与 `net/http/cookiejar` Jar 赋值；Transport 网络方法如 `RoundTrip` 仍报 `read-only inspection`，Jar 的 `Cookies`/`SetCookies` 为纯内存），以及内存实现的 `ParseForm`/`FormValue`/`PostFormValue`（multipart 仅解析内存值字段，不创建临时文件）；只读模式不提供写入 writer 或 `ParseMultipartForm`/`FormFile` 的路径。模板纯函数（`HTMLEscape`/`HTMLEscapeString`/`HTMLEscaper`/`JSEscape`/`JSEscapeString`/`JSEscaper`/`URLQueryEscaper`/`IsTrue`，writer 为受限内存/discard 表面）、`html/template` 安全字符串/错误类型、`text/template.ExecError` 与模板元数据方法保留标准语义；`Execute`/`ExecuteTemplate`/`Parse*`/`AddParseTree` 仍以 `read-only inspection` 拒绝。所有 stdlib 常量（含 Yaegi Ptr 包装的字符串常量如 `http.Method*`/`Status*`）保留；安全纯数据包（html、mime 除 AddExtensionType、mime/quotedprintable、net/mail、net/netip、net/textproto 除 Dial/NewConn、regexp/syntax、text/scanner（包装 Scanner，默认错误不再写宿主 stderr，自定义 Error 回调仍生效）、text/tabwriter、go/ast/constraint/constant/format/parser/scanner/token/version）及纯 HTTP helper 可用；其中 go/ast.Print 与 go/format.Node 以 read-only inspection 拒绝，go/parser 的 ParseFile/ParseExprFrom/ParseDir 拒绝 Trace 模式，go/printer 因内部错误路径写宿主 stderr/stdout 而被排除；网络/文件写/执行入口继续拒绝。只读模式是解释器能力限制，不是 OS 沙箱；后台 goroutine 中的违规可能以 Go panic 堆栈终止进程（非 0 且含 `read-only inspection`）。在 `OnBuild` 中直接调用 `Run`、`RunIn`、`RunEnv`、`Exec`、`Make`、`Configure`、`EnsureConfig`、`CMakeConfigure`、`CMakeBuild` 或 `CMakeInstall` 仍会在启动命令前报 `BuildScriptError`；纯 CMake 工程也要显式声明 `TargetVoid` 并使用 `SetBuildFunc`。`Generate` 和 `GenerateFile` 登记的回调在实际执行时可以调用工具。这类场景不会物化源码（前面的依赖解析仍可能拉取远程包）：本地 SetGit 包的工作树尚未物化时其 `BuildDir()` 为空，源码已存在时是已解析的活动构建键目录，因此 `OnBuild` 不能假定 `SourceDir()` 下的源码存在。`vmake inspect --no-targets` 不执行 `OnBuild`，只解析配置和包集合。`vmake inspect`/`check-symbols` 与非 `--all` 的 `clean` 使用 `InspectWithOptions(... FilterDeps: true)`，在声明前按当前配置过滤依赖，因此与 `RunBuild` 的包集合一致；`clean --all` 扫描所有配置与包，不经过该过滤。直接调用 `Inspect` 仍保留 eager 图。

### 版本选择

```go
func (p *Package) GetRef(version string) string              // 根据 version 名获取 git ref
func (p *Package) GetVersions() []string                     // 获取所有可用版本（未排序）
func (p *Package) SelectVersion(constraint string) (string, error)  // 根据约束选择最佳匹配版本
func (p *Package) SelectVersionMulti(constraints []string) (string, error)  // 根据多约束选择最佳匹配版本
```

## ConfigAccessor（条件表达式与值读取）

`ConfigAccessor` 被嵌入到 `ConfigContext`、`BuildContext`、`InstallContext`、`CleanContext`、`DepConfigContext` 中，提供选项值读取和条件表达式。`*Package` 不再嵌入它（ADR-0007）。

脚本上下文（Config/Build/Install/Clean）的访问器是**严格的**：读取未声明的选项名、或用与选项类型不匹配的方法读取（如对 `OptionInt` 选项用 `Bool()`），会 fatal（panic `*BuildScriptError`）。

`OnBuild` 和 `OnConfigureDeps` 中的值访问器还接受 `<pkg>:<option>` 形式的同单元跨包引用（`Bool` / `String` / `Int` / `If` / `Select` / `When*`）。冒号左侧是构建包标识，右侧是选项名，例如 `//firmware:graphics_accel` 或 `official/zlib:shared`；值取 owner 包的包级选项 entry、`OnConfigureDeps` 派生默认值、声明默认值，再回退到全局值，不读取 owner 在 `SetOnApply`/`OnBuild` 中派生的值。限定读取全局选项不表示可以用包级 entry 覆盖它。`target_os`/`target_triple` 即使没有包声明也能解析。捕获 `BuildContext` 的 `SetBuildFunc` 闭包也可读取跨包选项。`OnConfig`、`OnApply`、`OnInstall`、`OnClean` 中的跨包读取会报错。未知包/选项、类型不匹配和非法引用都会 fatal。`Option()` 只用于本包声明，名称包含 `/` 或 `:` 会被拒绝；跨包读取是只读的。

多构建单元工程中，根单元优先在 `OnConfig` 内通过声明式 `ctx.RequireUnit(units ...string)` / `ctx.RequireUnitIf(c Condition, units ...string)` 声明配置期依赖的子单元（静态校验条件并导出至 `vmake inspect` `packages[].unitRequires`，供 TUI 未激活单元白盒横幅与 `E` 键一键启用消费）；对于动态映射（如 `image_refs` 字符串解析），也可在 `OnConfigureDeps` 内调用 `ctx.RequireUnit(units ...string)`。完成子单元依赖声明后，根单元可在 `OnConfigureDeps` 内通过 `ctx.HasOption("@<unit>:<pkg>", opt)`、`ctx.IsExplicit("@<unit>:<pkg>", opt)` 与 `ctx.SetDefault("@<unit>:<pkg>", opt, val)` 单向自顶向下向已声明子单元派生默认选项（溯源 `derivedFrom` 记录为 `"@<callerUnit>:<callerPkg>"`；禁止在 `OnConfigureDeps` 中跨单元读取子单元的求值后选项值）。

```go
// 值读取（优先配置值，其次默认值）
func (a *ConfigAccessor) Bool(name string) bool
func (a *ConfigAccessor) String(name string) string
func (a *ConfigAccessor) Int(name string) int
func (a *ConfigAccessor) BoolStr(name string) string          // "ON" / "OFF"

// 条件表达式
func (a *ConfigAccessor) If(option string, then ...string) []string
func (a *ConfigAccessor) Select(option string, mapping map[string]string) []string
func (a *ConfigAccessor) When(option string, value any) bool
func (a *ConfigAccessor) WhenNot(option string, value any) bool
func (a *ConfigAccessor) WhenAny(option string, values ...any) bool

// 选项管理
func (a *ConfigAccessor) Option(name string) *Option        // 仅在 OnConfig 声明选项，晚声明会 fatal
func (a *ConfigAccessor) SetOptions(options map[string]*Option) *ConfigAccessor
func (a *ConfigAccessor) SetCfgVals(vals map[string]any) *ConfigAccessor
func (a *ConfigAccessor) MergeGlobals(globalOptions map[string]*Option, globalVals map[string]any)
```

只有 `OnConfig` 中通过 `ctx.Option`/`ctx.GlobalOption` 声明的选项会经过正常的选项收集、校验和值解析。`BuildContext`/`InstallContext`/`CleanContext` 上的 `Option()` 因声明已锁定而 fatal；`Package` 上的 `Option()` 不会立即报错，但不会经过 OnConfig 的收集与校验，不应作为声明配置项的方式。

## ConfigContext

配置阶段上下文，用于定义选项和读取配置值。

```go
type ConfigContext struct {
    ConfigAccessor
    // ...
}

// 选项定义
func (ctx *ConfigContext) Option(name string) *Option
func (ctx *ConfigContext) GlobalOption(name string) *Option  // 标记为全局选项

// 读取值（继承自 ConfigAccessor）
func (ctx *ConfigContext) Bool(name string) bool
func (ctx *ConfigContext) String(name string) string
func (ctx *ConfigContext) Int(name string) int

// 其他
func (ctx *ConfigContext) PackageName() string
func (ctx *ConfigContext) SetConfigValue(name string, val any) *ConfigContext
func (ctx *ConfigContext) GetOptions() map[string]*Option
func (ctx *ConfigContext) Toolchains() []string
func (ctx *ConfigContext) ToolchainOption() *Option      // 创建工具链选择选项（自动填充可用工具链）

// 全局编译/链接标志（在 OnConfig 和 OnApply 回调中有效）
func (ctx *ConfigContext) AddGlobalCFlags(flags ...any)
func (ctx *ConfigContext) AddGlobalCxxFlags(flags ...any)
func (ctx *ConfigContext) AddGlobalLdFlags(flags ...any)
func (ctx *ConfigContext) AddGlobalLinks(links ...any)    // 添加全局链接库（原生链接；CMakeConfigure 不自动传递）
func (ctx *ConfigContext) AddGlobalDefines(defines ...any) // 同时向全局 C 和 C++ 标志追加 -D<define>
func (ctx *ConfigContext) SetDefaultVisibilityHidden() *ConfigContext  // 仅本包加 -fvisibility=hidden（C++ 另加 -fvisibility-inlines-hidden）
func (ctx *ConfigContext) SetChipProfile(profile ChipProfile) *ConfigContext  // 声明芯片画像（通常写在芯片包 OnConfig）
func (ctx *ConfigContext) SetCompilerIndependent(v bool) *ConfigContext
func (ctx *ConfigContext) SetHostPackage(v bool) *ConfigContext               // 声明为宿主工具包（与 SetChipProfile 互斥；固定宿主平台/宿主工具链，隔离目标全局标志、CONFIG_*、目标构建轴与 GlobalOption）

// 依赖 Linker Script 与跨构建单元声明
func (ctx *ConfigContext) SetProvidedLinkerScript(path string) *ConfigContext
func (ctx *ConfigContext) RejectIf(c Condition, reason string) *ConfigContext
func (ctx *ConfigContext) RequireUnit(units ...string) *ConfigContext
func (ctx *ConfigContext) RequireUnitIf(c Condition, units ...string) *ConfigContext
```

仅在 `OnConfig` 中使用 `ctx.SetCompilerIndependent(true)` 声明**整个包**不使用 C/C++ 工具链，例如仅通过 `UseTargetOutput` 读取上游 ELF 的固件装配包。它不改变目标平台、构建轴或宿主隔离规则。工具链定义必须存在，但 `inspect`、`build` 和 `clean` 不为该包查找编译器，使用同一包目录。`inspect --no-targets` 仅在布局输入完整时报告该目录；跳过的已启用插件可能贡献全局参数，此时省略 `buildDir` 和 `buildKey`。已声明的包只能定义无编译源、无工具链后链接步骤的 `TargetVoid`；请求 `CC`、`Toolchain`、`Env`、Make/CMake 等工具链 API 是配方错误。也不能绕过上下文直接调用 `toolchain.GetManager` 选择工具链。非编译器步骤可以使用外部程序，须将实际解析到的签名器、脚本及其他文件列入 `AddInputs`。增量装配按文件内容判断，重写相同的 ELF 或改变编译器搜索路径不会使装配失效；时间戳控制变量 `SOURCE_DATE_EPOCH`、`ZERO_AR_DATE` 和 `VMAKE_ENV_EXTRA` 显式指定的环境变量仍参与判断。VMake 不分析任意子进程；若回调直接运行编译器或让 CMake 代为编译，**不要声明**。未声明的包沿用原规则。

`SetDefaultVisibilityHidden()` 在 `OnConfig` 或选项 `OnApply` 中启用本包所有目标的默认符号隐藏，重复调用幂等；无关联包时报告 `BuildScriptError`。本地、远程、Registry 和 Native 包采用相同语义，依赖包保留自身的导出规则，不会被注入 `-fvisibility=default`。多个自有包需要隐藏时，分别在各自的 `OnConfig` 中声明。显式 `AddGlobalCFlags`／`AddGlobalCxxFlags` 仍影响所有包，包括显式传入的 hidden 标志。 When 宏或标志仅面向特定库的下游目标时，优先在目标上使用 `AddPublicDefines`／`AddPublicCFlags`／`AddPublicCxxFlags`／`AddPublicLdFlags`／`AddPublicLinks`，避免修改全局标志导致全工程 `BuildDir` 旋转。

脚本可通过 `ctx.MergedCFlags()` 和 `ctx.MergedCxxFlags()` 获取包含本包可见性策略的合并标志。切换包级隐藏策略只改变该包的构建缓存标识；工程全局标志变化会影响所有非宿主包。

## Option

配置选项定义。`SetDefault` 和 `SetValues` 会自动推断选项类型（`bool` → `OptionBool`，`int` → `OptionInt`，`string` → `OptionString`，调用 `SetValues(...)` → `OptionChoice`），因此常规声明无需显式调用 `SetType`。

```go
// 设置方法（链式调用）
func (o *Option) SetType(t OptionType) *Option             // 可选；SetDefault / SetValues 会自动推断类型
func (o *Option) SetDefault(v any) *Option                 // 设置默认值（未显式 SetType 时按 v 自动推断类型）
func (o *Option) SetDescription(desc string) *Option
func (o *Option) SetValues(vals ...string) *Option         // 设置可选值列表（未显式 SetType 时自动推断为 OptionChoice）
func (o *Option) SetRange(min, max int) *Option            // 设置整数闭区间范围 [min, max]（未显式 SetType 时自动推断为 OptionInt）
func (o *Option) SetMacroName(name string) *Option         // 自定义宏名（固定名或安全模板；对包级 Option 与 GlobalOption 均生效）
func (o *Option) SetShowIf(c Condition) *Option            // 声明式条件显示（复用 api.Condition）
func (o *Option) SetOnApply(fn func(ctx *ConfigContext, val any)) *Option  // 选项值解析后的回调；按选项名排序执行，非声明顺序
func (o *Option) SetGroup(group string) *Option            // SetGroup(api.GroupGlobal)（"Global"）使选项成为全局选项
func (o *Option) SetInternal(internal bool) *Option        // 标记为容器内部选项：禁止跨容器读写/配置/TUI 暴露（GlobalOption 不可标记为 internal）
func (o *Option) SetAdvanced(advanced bool) *Option        // 标记为高级调参选项（仅 UI 分层）：TUI 默认折叠（点击顶栏/标题栏/折叠行或按 a 展开），CLI -s 与 configs/*.json 始终允许覆盖

// 获取方法
func (o *Option) Name() string
func (o *Option) Type() OptionType
func (o *Option) Default() any
func (o *Option) Description() string
func (o *Option) Values() []string
func (o *Option) Group() string
func (o *Option) ShowIf() func(ctx *ConfigContext) bool
func (o *Option) OnApply() func(ctx *ConfigContext, val any)
func (o *Option) IsGlobal() bool
func (o *Option) IsInternal() bool
func (o *Option) IsAdvanced() bool
func (o *Option) MacroName() string
func (o *Option) MacroDefines(val any) ([]string, error)  // 宏的 -D 内容，不含 "-D" 前缀

// 相关函数
func NormalizeOptionValue(opt *Option, val any) any
func ValidateOption(o *Option) error
```

只在 `OnConfig` 中用 `Option`、`GlobalOption` 或 `ToolchainOption` 声明选项。`OnConfig` 返回后，VMake 保存独立的选项和 Kconfig 定义。`OnApply` 与 `ShowIf` 可用 `ctx.GetOptions()` 查询本次回调上下文的选项。修改这些副本不会更新工作区定义或其他构建单元。

`SetOnApply` 的 `val` 只对 `OptionInt` 做归一化：配置解码产生的 `float64`/`int64` 会转成 `int`；其他类型原样传入。每个包内，所有选项的 `OnApply` 按选项名字典序执行，与声明顺序无关。

配置阶段收集选项时会自动调用 `ValidateOption(o)`，校验默认值类型、Choice 默认值是否在已声明的 `SetValues` 中（列表非空时）以及宏名；`NormalizeOptionValue(opt, val)` 与上面的 `OnApply` 归一化规则相同，仅处理 `OptionInt`。

## BuildContext

构建阶段上下文，用于定义构建目标和条件表达式。

```go
type BuildContext struct {
    ConfigAccessor
    *TargetRegistry
    *InstallItemHolder
    // ...
}

// 目标定义
func (ctx *BuildContext) Target(name string) *Target
func (ctx *BuildContext) GetTargets() map[string]*Target
func (ctx *BuildContext) SetDefaultFlags(cflags, cxxflags, ldflags []string)  // 设置此后创建的 target 的默认编译/链接标志（不回溯修改已有 target）

// 条件表达式（继承自 ConfigAccessor）
func (ctx *BuildContext) If(option string, then ...string) []string
func (ctx *BuildContext) Select(option string, mapping map[string]string) []string
func (ctx *BuildContext) When(option string, value any) bool
func (ctx *BuildContext) WhenNot(option string, value any) bool
func (ctx *BuildContext) WhenAny(option string, values ...any) bool

// 读取 Package 内选项值
func (ctx *BuildContext) Bool(name string) bool
func (ctx *BuildContext) String(name string) string
func (ctx *BuildContext) Int(name string) int

// 安装规则
func (ctx *BuildContext) AddInstalls(src, dest string) *InstallItemHolder
func (ctx *BuildContext) SetInstallFilter(filter InstallFilterFunc) *InstallItemHolder

// 依赖路径与目标元数据查询
func (ctx *BuildContext) TargetOutput(ref string, name ...string) string
func (ctx *BuildContext) TargetMeta(ref, key string) (any, bool)
func (ctx *BuildContext) TargetMetaBool(ref, key string) bool
func (ctx *BuildContext) TargetMetaString(ref, key string) string
func (ctx *BuildContext) TargetMetaInt(ref, key string) int
func (ctx *BuildContext) DepOutput(depRef string) string
func (ctx *BuildContext) DepBuildDir(depRef string) string
func (ctx *BuildContext) DepSrcDir(depRef string) string
func (ctx *BuildContext) DepPackageDir(depRef string) string

// 配置生成与导入
func (ctx *BuildContext) GenerateConfigHeader() *BuildContext
func (ctx *BuildContext) GenerateConfigDefines() *BuildContext
func (ctx *BuildContext) ImportConfig(pkgNames ...string) *BuildContext
func (ctx *BuildContext) SyncConfigDefines(pkgNames ...string) *BuildContext

// 配置生成与导入状态
func (ctx *BuildContext) GenConfigHeader() bool
func (ctx *BuildContext) GenConfigDefines() bool
func (ctx *BuildContext) ImportConfigs() []string

// 构建目录路径与声明式文件生成
func (ctx *BuildContext) BuildPath(elem ...string) string
func (ctx *BuildContext) WriteBuildFile(relPath string, content any) string
func (ctx *BuildContext) GenerateFile(relPath string, fn func() ([]byte, error)) string
func (ctx *BuildContext) Generate(fn func() error) *BuildContext

// 其他
func (ctx *BuildContext) PackageName() string
func (ctx *BuildContext) Exec(name string, args ...string)
```

`TargetOutput(ref, name...)` 是统一、严格的同包与跨包目标产物查询原语（最多接受 1 个具名输出 `name`）：支持同包目标（先声明后引用，如 `":app"`）、已在 `AddRequires` 直接声明且可见的跨包目标（如 `"acme/sdk/tools/pack:mcubootpack"`）以及跨构建单元目标（`"@<unit>:<pkg>:<target>"`）。不传 `name` 时普通 C/C++ 目标返回主产物，单输出 `TargetVoid` 返回该唯一输出，0 输出或多输出 `TargetVoid`、缺失目标/具名输出、未直接 `AddRequires` 或不可见包均触发 `BuildScriptError`；当目标产物路径尚未能解析时返回确定性的符号引用 `$target_output(<canonical_pkg>:<target>[#<name>])`，由布局/调度阶段落到真实路径（该前缀不导出给脚本）。优先在目标上使用一步绑定原语 `t.UseTargetOutput(ref, name...)`（登记输入，同单元默认增加私有目标依赖，已有公开依赖保持公开，跨单元仅传递文件）；当具名输出可能条件性缺省时使用 `t.UseOptionalTargetOutput(ref, name...)`，缺失具名输出时返回空串且不添加依赖/输入，其余错误（未知单元、包、目标、不可见、host 方向违规、循环依赖等）仍触发 `BuildScriptError`。

`RemoveOutputs` 按声明原串精确匹配，撤销全部匹配的普通产物及其所有名称，保留独立声明的后链接产物。释放的名称可以重新登记。所有 `OnBuild` 回调结束时，`UseTargetOutput` 与 `UseOptionalTargetOutput` 已成功绑定的产物必须仍可选取且路径不变，期间撤销再原样恢复是允许的。单纯查询 `TargetOutput` 不建立绑定。`TargetVoid` 的 `bin` 和 `hex` 按实际后链接位置解析，不计入匿名选择的普通输出数量。

`TargetMeta` / `TargetMetaBool` / `TargetMetaString` / `TargetMetaInt` 查询同包、直接 `AddRequires` 依赖或跨单元目标上通过 `Target.SetMeta(key, value)` 声明的结构化元数据（`string`/`bool`/`int`）；键不存在时返回 `(nil, false)` 或零值，类型不匹配或目标/可见性/host/test 校验失败时触发 `BuildScriptError`。

`DepOutput`/`DepBuildDir`/`DepSrcDir`/`DepPackageDir` 保持向后兼容：`DepOutput` 在缺失目标或不可用时返回空串，并支持同包与单输出 `TargetVoid`；`DepBuildDir`/`DepSrcDir`/`DepPackageDir` 接受规范包路径 `pkg` 或 `pkg:target`（如 `//lib`、`//lib:utils`、`myorg/sdk/hal:hal`；在外部模块容器内 `//...` 锚定到当前容器根），不支持 `pkg:*` 通配。省略 target 时，只有该包恰好一个 target 才返回产物路径，否则返回空串。`DepSrcDir` 返回该依赖包的 `ctx.SourceDir()`（SetGit 独立上游源码工作树根，统一位于 `.vmake_deps/src/<canonical-key>/src`），target 部分仅用于引用解析；`DepPackageDir` 返回直接依赖包的包目录（本地和原生包为配方目录，registry 包为上游源码目录；引用非直接依赖包会抛出 `BuildScriptError`）。声明阶段（依赖尚未构建）四者按已解析的布局返回，无法解析时返回空串（`DepPackageDir` 仍校验直接依赖声明）。

## InstallContext

安装阶段上下文。

```go
type InstallContext struct {
    ConfigAccessor
    *InstallItemHolder
    // ...
}

func (ctx *InstallContext) SetPrefix(prefix string) *InstallContext
func (ctx *InstallContext) Prefix() string
func (ctx *InstallContext) PrefixSet() bool
func (ctx *InstallContext) PackageName() string

func (ctx *InstallContext) AddInstalls(src, dest string) *InstallItemHolder
func (ctx *InstallContext) SetInstallFilter(filter InstallFilterFunc) *InstallItemHolder
func (ctx *InstallContext) GetInstallFilter() InstallFilterFunc
func (ctx *InstallContext) GetInstallItems() []InstallItem

func (ctx *InstallContext) Bool(name string) bool
func (ctx *InstallContext) String(name string) string
func (ctx *InstallContext) Int(name string) int
```

**安装目的地。** `AddInstalls(src, dest)` 在 `OnBuild` 和 `OnInstall` 中都可用。`src` 可相对 `SourceDir()`，也可为绝对路径或 `BuildPath(...)`；缺失时跳过。文件的 `dest` 是相对文件名（例如 `share/data.txt`），目录的 `dest` 是接收其内容的相对目录。`dest` 为 `""` 或 `"."` 时装到前缀根目录，文件保留原名。`SetInstallDir(".")` 也选择前缀根目录，而 `SetInstallDir("")` 恢复目标种类的默认目录。

`dest` 与 `SetInstallDir` 必须相对安装前缀，用 `/` 分隔。绝对路径、盘符、UNC、反斜杠、冒号、控制字符和任何 `..` 段（包括 `a/../b`）在声明时触发 `BuildScriptError`。例如把 `SetInstallDir("../images")` 改成 `SetInstallDir("images")`，用 `--prefix` 选择根目录。前缀本身可以是指向合法目录的符号链接；写入时拒绝前缀内部路径上的符号链接，包括目标文件本身。即使是 `<project>/install` 本身的符号链接，也按实际目标检查：不能指向工程源码目录；指向工程外空目录时会写入 `.vmake-install` 标记，非空目录必须已有该标记。

VMake 按实际安装根目录检查保留路径。全局根目录保留 `manifest.json`、`manifest.json.tmp`、`.vmake-install` 和 `.vmake-install.tmp`。单独指定的外部包前缀只保留根目录的 `.vmake-install`，允许使用另外三个名称。已有的归属标记必须是普通文件。VMake 在写入前拒绝符号链接、目录、命名管道（FIFO）及其他特殊文件。VMake 复用外部包前缀的已有标记，不改写其内容。

复制产物或创建归属标记前，VMake 检查筛选后的文件和目录（含空目录及递归复制的内容）。占用保留路径或覆盖标记的硬链接会使安装失败，保留上次全局交付，不在新的外部包前缀留下标记。可改用 `share/.vmake-install` 等子路径，前提是 `share/` 本身不是另一个安装根目录。

**前缀优先级。** `vmake build -i` 在一个事务中替换 `<project>/install` 或显式的 `--prefix` 目录，`manifest.json` 只写入该目录。指定 `--prefix` 时，它覆盖所有包的 `SetPrefix`。否则，`SetPrefix("")` 使用默认前缀，非空值必须是绝对路径：

- 单构建单元可以用 `SetPrefix` 单独指定包的安装目录。和 CLI 前缀一样，禁止文件系统根、主目录、工程根及其上级、与 VMake 存储重叠的路径和工程内 `install/` 之外的路径。工程外的新目录或空目录由 VMake 写入 `.vmake-install` 标记；已有非空目录必须带标记。单独指定的外部目录不清空，也不随默认目录回滚。
- 多构建单元共用一个前缀，包级 `SetPrefix` 解析后必须等于该前缀。此前被静默忽略的不同前缀现在会报错。要区分布局，使用 `SetInstallDir` 或 `AddInstalls` 的 `dest` 子路径；要整体迁移，使用 `--prefix`。

## CleanContext

清理阶段上下文，用于定义自定义清理逻辑。`vmake clean` 时在目录清理前执行。

```go
type CleanContext struct {
    ConfigAccessor
    // ...
}

func (ctx *CleanContext) SourceDir() string
func (ctx *CleanContext) BuildDir() string
func (ctx *CleanContext) PackageName() string

func (ctx *CleanContext) Run(name string, args ...string)             // 在 BuildDir 运行命令（失败时抛出 BuildScriptError，由执行边界返回）
func (ctx *CleanContext) RunIn(dir, name string, args ...string)      // 在指定目录运行命令（失败时抛出 BuildScriptError，由执行边界返回）
func (ctx *CleanContext) RunEnv(env map[string]string, name string, args ...string) error
func (ctx *CleanContext) Make(args ...string) error
```

使用示例：

```go
p.OnClean(func(ctx *api.CleanContext) {
    ctx.RunIn(ctx.SourceDir(), "make", "clean")
})
```

## Target

构建目标定义。新 target 默认是 `TargetBinary` 且参与默认构建；重复调用 `Target(name)` 返回同一对象。

```go
// 类型设置
func (t *Target) SetKind(kind TargetKind) *Target
func (t *Target) SetDefault(isDefault bool) *Target   // 默认 true；设为 false 声明为按需目标（不作为默认根，不参与 pkg:* / UseRequires()，仅在被活动目标显式引用时进入构建闭包）
func (t *Target) SetTest(v bool) *Target              // 标记为测试目标（不改变 isDefault；普通 build/安装与 pkg:* 跳过，--tests/vmake test 才构建；非测试目标显式依赖测试目标报错）
func (t *Target) SetSkip(reason string) *Target       // 声明式跳过 SetTest(true) 的 TargetBinary（非空原因；跳过编译/链接并记为 status:"skipped"，不可被未跳过的目标依赖）
func (t *Target) SetTestSerial(v bool) *Target        // SetTest(true) 的 TargetBinary 在并行测试结束后串行执行
func (t *Target) SetTestTimeout(seconds int) *Target  // SetTest(true) 的 TargetBinary 默认单测超时秒数（>= 0；CLI --test-timeout 非 0 时覆盖此值；超时退出码 124）
func (t *Target) SetLinkable(v bool) *Target          // 默认为 true；设为 false 时 TargetObject/TargetStatic 仍正常编译并暴露给 DepOutput/AddObjectInputs 但不会自动链接进下游目标，聚合 TargetVoid 则阻断链接产物转发与 C++ 链接器穿透（仍保留顺序与 AddPublic* 传播）

// 源文件与头文件
func (t *Target) AddFiles(files ...any) *Target
func (t *Target) AddIncludes(dirs ...any) *Target
func (t *Target) AddPublicIncludes(args ...any) *Target  // dirs + optional @"pattern"

// 编译配置
func (t *Target) AddDefines(defines ...any) *Target
func (t *Target) AddPublicDefines(defines ...any) *Target  // 沿 AddDeps 传播给直接及传递依赖方

// 链接配置
func (t *Target) AddLinks(libs ...any) *Target
func (t *Target) AddPublicLinks(libs ...any) *Target       // 沿 AddDeps 传播给直接及传递依赖方
func (t *Target) AddProvidedLibs(libs ...string) *Target
func (t *Target) AddDeps(targets ...any) *Target           // 公开目标依赖：支持 string、[]string（如 ctx.If/ctx.Select）；支持同包 target、"pkg:target"、"pkg:*"，以及规范包路径（按 "pkg:*" 展开为该包默认非测试目标）。沿公开边传递编译期与链接期 Public* 属性
func (t *Target) AddPrivateDeps(targets ...any) *Target    // 私有目标依赖：同 AddDeps 引用语法；本 target 可见一跳 Public* 与直接链接输入，但向上游消费方截断编译期 PublicIncludes/PublicDefines/PublicCFlags/PublicCxxFlags 与头文件边界权限（仍保留链接期 PublicLdFlags/PublicLinks 与 C++ 链接器检测）
func (t *Target) AddObjectInputs(targets ...any) *Target   // 声明式对象吸收（仅 TargetObject / TargetStatic）：吸收具体 TargetObject 的 .o（允许 SetLinkable(false)/SetDefault(false)/SetPrebuilt，允许零自有源文件；跨包须直接 AddRequires、符合 internal/ 可见性且 host 属性一致）；仅传递排序、.o 合并/归档、C++ 链接器检测与 PublicLdFlags/PublicLinks，不传播编译期 Public*
func (t *Target) UseRequires() *Target                     // 自动将本包当前生效的所有 AddRequires 包作为 "pkg:*"（仅默认非测试目标）依赖加入本 target

// 编译/链接选项
func (t *Target) AddCFlags(flags ...any) *Target
func (t *Target) AddPublicCFlags(flags ...any) *Target     // 沿 AddDeps 传播给直接及传递依赖方
func (t *Target) AddCxxFlags(flags ...any) *Target
func (t *Target) AddPublicCxxFlags(flags ...any) *Target   // 沿 AddDeps 传播给直接及传递依赖方
func (t *Target) AddLdFlags(flags ...any) *Target
func (t *Target) AddPublicLdFlags(flags ...any) *Target    // 沿 AddDeps 传播给直接及传递依赖方

// 第三方包、具名输出与增量 Void 构建
func (t *Target) SetBuildFunc(fn func(p *Package) error) *Target         // 仅 TargetVoid 执行；调度器会在执行前自动创建全部声明 Outputs 的父目录
func (t *Target) AddInputs(files ...any) *Target                         // 增量输入：支持相对 SourceDir 的 glob（如 "**/*.go"，拒绝 ".." 逃逸与空匹配）以及不含通配符的字面绝对路径（如 ScriptModuleDir/TargetOutput）
func (t *Target) AddOutputs(files ...any) *Target                        // TargetVoid 增量输出文件（相对路径未以 BuildDir 开头时基于 BuildDir 解析）
func (t *Target) AddNamedOutput(name, path string) *Target               // 注册具名输出并加入 Outputs（空名或同目标重名报 BuildScriptError）
func (t *Target) AddNamedPostLinkOutput(name, path string) *Target       // 注册具名 post-link 输出并加入 PostLinkOutputs（AddPostLinkBin/Hex 自动注册 "bin"/"hex"）
func (t *Target) UseTargetOutput(ref string, name ...string) string      // 一步绑定 AddPrivateDeps（跨单元为 unitDep）+ AddInputs + TargetOutput，返回产物绝对路径或符号引用
func (t *Target) UseOptionalTargetOutput(ref string, name ...string) string // 同 UseTargetOutput，但仅当请求的具名输出在合法目标上缺失时返回 "" 且不加边/输入
func (t *Target) AddActionInput(key string, value any) *Target           // 将结构化参数（string/bool/整型/浮点/[]string）纳入增量动作签名与 --explain 诊断（空键/重键/非法类型报 BuildScriptError）
func (t *Target) SetPrebuilt(path string) *Target                        // 预编译目标，跳过编译（Windows 宿主或有后链接步骤时复制到输出路径，其余情况使用符号链接；TargetVoid 忽略；重复调用 fatal）

// RTOS/嵌入式
func (t *Target) SetLinkerScript(path string) *Target    // 仅 TargetBinary：传递 -T 给链接器（Darwin 目标报错；其他 kind 忽略；重复调用抛出 BuildScriptError）
func (t *Target) UseDependencyLinkerScript() *Target       // 仅 TargetBinary：从依赖自动继承 linker script（找不到时报错）
func (t *Target) SetVersionScript(path string) *Target     // 版本脚本，链接时加 -Wl,--version-script=；仅 Shared/Binary 且仅 ELF（Windows/macOS 目标报错）；路径拼接在包 SourceDir 之后（绝对路径不会保留为绝对路径）；重复调用 fatal
func (t *Target) AddExcludeLibs(libs ...string) *Target    // Shared/Binary 链接时加 -Wl,--exclude-libs=（仅 ELF；追加；ld 按去掉 .a 的完整库名匹配，写 libfoo 而非 foo）
func (t *Target) SetSymbolBinding(mode string) *Target     // Shared/Binary："static" → -Wl,-Bsymbolic；"static-functions" → -Wl,-Bsymbolic-functions（仅 ELF）；空串清除；其他值 fatal
func (t *Target) SetSymbolPrefix(prefix string) *Target    // post-link 追加 objcopy --prefix-symbols=<prefix>（需所选工具链提供 objcopy，GNU objcopy 不支持 Mach-O；重复调用 fatal）
func (t *Target) SetKeepGlobalSymbols(path string) *Target // post-link 追加 objcopy --keep-global-symbols=<path> {output} 并自动将 path 加入 AddPostLinkDeps（重复调用 fatal）
func (t *Target) AddPostLink(tool string, args ...string) *Target  // 后链接步骤（仅工具链内置 objcopy/size/objdump/nm/strip），支持 {output} 占位符
func (t *Target) AddPostLinkOutputs(paths ...string) *Target
func (t *Target) AddPostLinkDeps(files ...string) *Target  // 声明 post-link 步骤依赖的额外输入文件（SourceDir 相对路径；不展开 {output}）；非 Void 目标上任一变化（内容或权限变化、文件缺失）触发 relink + 重跑全部 post-link
func (t *Target) AddPostLinkHex() *Target               // objcopy -O ihex {output} {output}.hex
func (t *Target) AddPostLinkBin() *Target               // objcopy -O binary {output} {output}.bin
func (t *Target) AddPostLinkSize() *Target              // size {output}
func (t *Target) AddPostLinkStrip() *Target             // strip -o {output}.stripped {output}
func (t *Target) AddBinHeader(inputs ...any) *Target    // 将二进制文件转换为 .h 头文件（GenRule），输入相对 SourceDir，输出到构建目录的 generated/<stem>.h，包含路径自动添加

// 安装控制（内部三态：普通非宿主 C/C++ 目标默认安装；TargetVoid 与宿主工具包所有目标默认不安装；显式 SetInstall 最高优先）
func (t *Target) SetInstallDir(dir string) *Target     // 安装到前缀下的该子目录（普通目标默认按 kind 进入 bin/lib，显式安装的 TargetVoid 默认进入安装前缀根目录）
func (t *Target) SetInstall(install bool) *Target      // 显式开启或关闭该 target 的安装（SetInstall(true) 的 TargetVoid 自动安装其声明 Outputs）

// 移除方法
func (t *Target) RemoveCFlags(flags ...string) *Target
func (t *Target) RemovePublicCFlags(flags ...string) *Target
func (t *Target) RemoveCxxFlags(flags ...string) *Target
func (t *Target) RemovePublicCxxFlags(flags ...string) *Target
func (t *Target) RemoveLdFlags(flags ...string) *Target
func (t *Target) RemovePublicLdFlags(flags ...string) *Target
func (t *Target) RemoveDefines(defines ...string) *Target
func (t *Target) RemovePublicDefines(defines ...string) *Target
func (t *Target) RemoveIncludes(dirs ...string) *Target
func (t *Target) RemovePublicIncludes(dirs ...string) *Target
func (t *Target) RemoveLinks(libs ...string) *Target
func (t *Target) RemovePublicLinks(libs ...string) *Target
func (t *Target) RemoveProvidedLibs(libs ...string) *Target
func (t *Target) RemoveDeps(targets ...any) *Target
func (t *Target) RemovePrivateDeps(targets ...any) *Target
func (t *Target) RemoveObjectInputs(targets ...any) *Target
func (t *Target) RemoveInputs(files ...any) *Target
func (t *Target) RemoveOutputs(files ...string) *Target
func (t *Target) RemoveFiles(files ...any) *Target   // 从 AddFiles 扩展结果中排除文件（模式匹配）

// 获取方法
func (t *Target) Name() string
func (t *Target) Kind() TargetKind
func (t *Target) IsDefault() bool
func (t *Target) IsTest() bool
func (t *Target) IsTestSerial() bool
func (t *Target) IsLinkable() bool
func (t *Target) SkipReason() string
func (t *Target) TestTimeout() int
func (t *Target) Files() []string
func (t *Target) Includes() []string
func (t *Target) PublicIncludes() []string
func (t *Target) Defines() []string
func (t *Target) PublicDefines() []string
func (t *Target) IncludeRule(dir string) []string
func (t *Target) HasDep(depRef string) bool
func (t *Target) HasPrivateDep(depRef string) bool
func (t *Target) Links() []string
func (t *Target) PublicLinks() []string
func (t *Target) ProvidedLibs() []string
func (t *Target) Deps() []string
func (t *Target) PrivateDeps() []string
func (t *Target) ObjectInputs() []string
func (t *Target) UsesRequires() bool
func (t *Target) CFlags() []string
func (t *Target) PublicCFlags() []string
func (t *Target) CxxFlags() []string
func (t *Target) PublicCxxFlags() []string
func (t *Target) LdFlags() []string
func (t *Target) PublicLdFlags() []string
func (t *Target) Inputs() []string
func (t *Target) Outputs() []string
func (t *Target) NamedOutputs() map[string]string
func (t *Target) ActionInputs() map[string]any
func (t *Target) InstallDir() string
func (t *Target) NoInstall() bool
func (t *Target) BuildFunc() func(*Package) error
func (t *Target) Prebuilt() string
func (t *Target) LinkerScript() string
func (t *Target) UseDepLinkerScript() bool
func (t *Target) VersionScript() string
func (t *Target) ExcludeLibs() []string
func (t *Target) SymbolBinding() string
func (t *Target) SymbolPrefix() string
func (t *Target) KeepGlobalSymbols() string
func (t *Target) PostLinkSteps() []PostLinkStep
func (t *Target) PostLinkOutputs() []string
func (t *Target) PostLinkDeps() []string
func (t *Target) ExcludedFiles() []string
func (t *Target) GenRules() []GenRule
```
`...any` 方法（`AddFiles`/`AddIncludes`/`AddPublicIncludes`/`AddDefines`/`AddPublicDefines`/`AddLinks`/`AddPublicLinks`/`AddCFlags`/`AddPublicCFlags`/`AddCxxFlags`/`AddPublicCxxFlags`/`AddLdFlags`/`AddPublicLdFlags`/`AddDeps`/`AddPrivateDeps`/`AddObjectInputs`/`AddRequires`/`AddSourceRequires`/`AddGlobalCFlags`/`AddGlobalCxxFlags`/`AddGlobalLdFlags`/`AddGlobalLinks`/`AddGlobalDefines`/`AddInputs`/`AddOutputs`/`RemoveFiles`/`RemoveDeps`/`RemovePrivateDeps`/`RemoveObjectInputs`/`AddBinHeader`）接受 `string`、`[]string` 或 `[]any`。注意 yaegi 限制：不能对 `...any` 参数使用 `[]string...` 展开，直接传 `[]string` 即可（方法内部会展开）。`...string` 方法（`AddProvidedLibs`、`AddExcludeLibs`、`Remove*` 标量移除方法、`AddPostLink` 的参数、`AddPostLinkDeps`/`AddPostLinkOutputs`）可以 `[]string...` 展开，但不能传 `[]any`。

`AddPostLinkOutputs` 显式声明整个目标的后链接产物，支持 `{output}` 占位符；相对路径基于包的 SourceDir，绝对路径保持不变，主产物不会重复计入。非 Void 目标的任一声明产物缺失会触发重新链接并运行全部后链接步骤；`TargetVoid` 没有链接记录，后链接步骤每次构建都会执行，声明的产物缺失会直接报错。安装阶段只自动安装声明的额外产物，且主产物不存在时不会继续安装这些产物。`AddPostLinkHex/Bin/Strip` 自动声明各自产物，`AddPostLinkSize` 和 `SetSymbolPrefix` 不产生额外产物。

`AddPostLink` 的参数不再用于推断产物。已有自定义步骤需要补充输出声明，例如下面的 `.debug` 是第一步的输出，也是第二步的输入：

```go
ctx.Target("app").
    AddPostLink("objcopy", "--only-keep-debug", "{output}", "{output}.debug").
    AddPostLinkOutputs("{output}.debug").
    AddPostLink("objcopy", "--add-gnu-debuglink={output}.debug", "{output}")
```

`AddPublicIncludes` 支持 `@"pattern"` 作为最后一个参数进行 match。Pattern 应用到前面所有目录（省略目录默认为 `"."`）。Pattern 使用 `path.Match` 语法。

```go
// 安装所有 .h 文件到 dependents
ctx.Target("mylib").AddPublicIncludes("include")

// 只安装匹配 *.h 的文件
ctx.Target("mylib").AddPublicIncludes("include", "@*.h")

// 只匹配 foo*.h 到 src 目录
ctx.Target("mylib").AddPublicIncludes("include", "src", "@foo*.h")
```

### AddDeps 依赖引用格式

`AddDeps(targets ...any)` 的每个展开后的字符串参数是一个依赖引用（`pkg/api/depref.go` `ParseDepRef`），支持 4 种格式：

| 格式 | 示例 | 含义 |
|------|------|------|
| 同包 target | `AddDeps("utils")`、`AddDeps(":utils")` | 声明包自己的 `utils` target |
| 跨包 target | `AddDeps("//lib:utils")`、`AddDeps("official/zlib:z")` | 指定包的指定 target（构建顺序 + 链接 + PublicIncludes 传播） |
| 通配依赖 | `AddDeps("//lib:*")`、`AddDeps("official/zlib:*")` | 该包默认非测试目标（`IsDefault() && !IsTest()`）+ 传递包依赖 |
| 规范包路径（以 `//` 开头或含 `/` 且不含 `:`） | `AddDeps("//lib")`、`AddDeps("official/zlib")` | 该包默认非测试目标 + 传递包依赖闭包 |

规则：

- **声明时校验**（fatal `*BuildScriptError`）：含空白字符、多个 `:`、`:` 后目标名为空，以及畸形包路径。`:target` 表示同包目标，`:*` 非法。空字符串参数被 `AddDeps`/`AddPrivateDeps`/`AddObjectInputs` 静默跳过，重复引用在图构建时去重。
- **按需目标与 `pkg:*` 边界**：`SetDefault(false)` 声明按需目标，与 `SetTest(true)` 一同排除在 `pkg:*` / `UseRequires()` 展开之外；被活动目标显式引用（`<pkg>:<target>`、同包裸名或跨单元 `@<unit>:<pkg>:<target>`）时自动进入活动构建闭包。非测试目标显式依赖 `SetTest(true)` 目标在图构建和 `deps check` 均报错。
- **容器内 `//` 相对路径**：在 native 模块容器（如 `subtest/mother`）内部，`"//sub_b"` / `"//sub_b:utils_b"` 自动解析为同容器内的 `subtest/mother/sub_b`；在本地工作区内部，`"//"` 表示根包，`"//lib"` 表示 `<workDir>/lib`。跨包引用一律使用规范包 ID，不再有裸名或短名猜测。
- **图构建时报错**：target 不存在或跨包 `AddObjectInputs` 缺少直接 `AddRequires` → `missing-dependency`；包不在构建图中 → `package not found in build graph`；循环依赖 → 错误（包引用递归由 `api.CheckCycle` 报告，target 级环由拓扑排序报告）；`AddObjectInputs` 跨 host/target 边界 → `host-dependency`；非法对象输入（非 `TargetObject`、通配/裸包引用、声明在非 `TargetObject`/`TargetStatic` 目标上）→ `invalid-object-input`。跨单元引用不能传给 `AddDeps`；通过 `UseTargetOutput` 声明跨单元产物依赖。
- **传播与对象合成**：`AddDeps` 传递编译期与链接期 `Public*`；`AddPrivateDeps` 仅对声明者一跳生效，向上游截断编译期 `Public*` 与头文件边界（菱形并集公开优先），保留链接期 `PublicLdFlags`/`PublicLinks` 与 C++ 链接器检测。`TargetStatic`/`TargetObject` 仍不合并依赖的静态库，但可通过 `AddObjectInputs` 显式吸收具体 `TargetObject` 的 `.o` 产物（`TargetObject` 使用 `cc -r -nostdlib` 合并，`TargetStatic` 归档进 `.a`，零自有源文件合法）。

`api.ParseDepRef(ref string) (*api.DepRef, error)` 可单独解析引用，返回的 `api.DepRef` 含 `Raw`、`Pkg`、`Target`、`Wildcard`、`Qualified`；格式非法时返回 `error`，`AddDeps` 会把它转成 `*BuildScriptError`。

## 模块容器与构建包（VMake 2.0）

VMake 2.0 将**模块容器**（git 仓库/分发与版本单元，由 `vmake.json` 的 `modules` 声明）与**构建包**（任意含 `build.go` 的目录，路径即身份）彻底解耦。完整设计见 `docs/adr/0001-separate-module-containers-from-packages.md` 与 `GLOSSARY.md`。

要点：

- **路径即身份、O(1) 懒加载**：本地构建包规范 ID 为 `"//"` 或 `"//<rel/path>"`；native 容器成员规范 ID 为 `<repo>/<module>` 或 `<repo>/<module>/<rel/path>`；registry 包为 `<repo>/<pkg>`（归属容器 `<repo>`）。构建包只在被 `vmake.json` `roots` 或 `AddRequires` 引用时按路径直接加载，不做全目录扫描。包 ID 与容器 ID 的每个 `/` 分段必须是可移植路径段：仅允许 `[A-Za-z0-9._-]`，拒绝 `.`/`..`、反斜杠、控制字符、Windows 非法字符 `<>:"|?*`、尾随点/空格和 Windows 保留设备名（CON/PRN/AUX/NUL/COM1-9/LPT1-9，大小写不敏感）；非法引用在声明/校验时失败，本地 `//`/`//<rel>` 与外部 `<repo>/<module>[/<rel>]` 语法保持不变。
- **纯 ID `AddRequires` 与 `vmake.json` 约束**：`AddRequires` 只接受纯规范包 ID（不再接受内联版本约束）；外部容器约束声明在 `vmake.json` 的 `modules` 字段，独立上游 `SetGit` 包的约束声明在 `sources` 字段。native 容器不要求根目录必须存在 `build.go`。
- **容器内 `//` 互引**：native 容器成员内部通过 `"//<rel/path>"` 引用同容器的兄弟构建包（在 `AddRequires`/`AddDeps`/`DepOutput`/`DepBuildDir`/`DepSrcDir`/`TargetOutput`/`UseTargetOutput`/`ImportConfig` 中一致适用）。
- **版本锁与正交 `SetGit`**：`.vmake/vmake.lock` 采用 schema v2：`containers` 锁定外部容器的版本与 commit，`sources` 锁定所有声明 `SetGit` 的独立上游源码（registry 包、本地 `SetGit` 包、native `SetGit` 成员）。

示例见 `test_data/25_subpackage`（含本地 fixture native 仓）。

## 文件 IO 与工作目录（ScriptFS）

目标按拓扑顺序串行执行。VMake 在以下回调期间切换进程工作目录，退出时恢复上一层目录；`os.Getwd()`、`filepath.Abs` 和 `api.CopyFile` 使用相同基准。

- `Main`、`OnPackage`、`OnConfig`、`OnConfigureDeps`、选项的 `OnApply` 和 `ShowIf`：声明它们的配方目录 `RecipeDir()`。
- `OnBuild`、`Generate`、`GenerateFile`、`SetBuildFunc`、`OnInstall`、`OnClean`：源码目录 `SourceDir()`。声明时源码尚未物化则回退到配方目录。
- 迁移 `SetGit` 脚本时，访问 wrapper 中的文件请显式使用 `filepath.Join(ctx.RecipeDir(), ...)`。`AddFiles` 等声明式路径的解析规则不变。

远程包绑定到项目内该包唯一的工作树（`.vmake_deps/`），所有配置共享；补丁与配置会就地修改这棵树，不会写回上游。

`vmake pkg link <target> <path>` 是例外：目标成为 `InPlace` 来源，`ctx.SourceDir()` 指向本地 git 工作树，远程包的 `BuildDir()`/`InstallDir()` 仍在 `.vmake_deps/out/<canonical-key>/<keyDir>/`，本地包仍在配方目录的 `build/<keyDir>/` 构建；被 link 的目标不读取版本/tag/lock 约束。link 原生模块容器时，容器内构建包按路径从同一棵 link 树加载；其中带 `SetGit` 独立上游源码的构建包仍物化到 `.vmake_deps/src/<canonical-key>/src`。link 会删除目标已有的物化工作树和 `state.json`，保留输出与同级其他源码树；`vmake pkg unlink` 后下一次构建重新物化。

以下为路径解析示意（伪代码；写入和外部命令放在执行回调中）：

```text
data, err := os.ReadFile("configs/app.conf")
os.WriteFile("generated.c", src, 0644)
wd, _ := os.Getwd()
cmd := exec.Command("git", "status")
```

覆盖范围：`os.Open/OpenFile/Create/ReadFile/WriteFile/Stat/Lstat/Mkdir/MkdirAll/Remove/RemoveAll/Rename/ReadDir/Getwd/TempDir/CreateTemp`、`filepath.Walk/WalkDir`、`exec.Command`（未显式设置 `Dir` 时）。绝对路径原样通过；`os.Getwd()` 返回 ScriptFS 基准目录。只读查询模式使用同一 ScriptFS 基准但不切换进程工作目录（`api.execInDir` 改为在脚本作用域内提供目录），并且只允许上述能力中的读取部分；相对路径读取仍以当前包的 `RecipeDir()`/`SourceDir()`/`BuildDir()` 回调目录解析。

限制：
- `os.Exit`、`syscall`、`flag`、`testing` 和 `os.File.Chdir` 不属于脚本能力。它们会在解释/加载阶段或运行阶段转为脚本错误；回调应返回错误，命令应使用 `ctx.Run`/`ctx.RunIn`。`flag`/`testing` 的标准库入口可能绕过 ScriptFS 直接退出进程，因此导入会被静态拒绝。`log` 的 `Default()`/`New()` logger 与顶层 `Fatal*` 均提供 panic 版包装，不调用真实 `os.Exit`；`log/slog` 没有致命退出入口。
- `os.Chdir` 返回错误——进程工作目录由回调执行边界管理；请用 `ctx.RunIn(dir, ...)` 或绝对路径。只读查询中 `os.Chdir`/`os.File.Chdir` 以 `read-only inspection` 错误拒绝且不切换进程目录。
- 禁止自行切换进程目录（包括 `File.Chdir`）。回调返回前须等待依赖该目录的后台工作结束。`ctx.Exec` 在 `SourceDir()` 中运行；`ctx.RunIn` 的相对目录以回调目录为基准。`ctx.Run`、`ctx.RunEnv` 和 `ctx.Make` 默认在 `BuildDir()` 中运行。
- 每个解释回调均受 `--script-timeout <duration>` 的单次墙钟限制（默认 `0` 不限制），覆盖生命周期回调、生成器、安装过滤、KConfig 的 Eval/Render/Load/RenderText 钩子以及插件 Main/Cobra 命令钩子（Run/PreRun/PostRun/Args/Help/Usage/ValidArgsFunction/FlagErrorFunc 等）。`RegisterFlagCompletionFunc` 的补全回调保存在 Cobra 包级全局表，注册后无法安全包装，不在 watchdog 覆盖内。SIGINT/SIGTERM 先取消外部命令，宽限期内保持信号捕获，解释器未在约两秒宽限期内返回时进程受控退出；报告写入 `cancelled`。超时写入 `failed` 和 `VMAKE_E_SCRIPT_TIMEOUT`。这是一种进程级 watchdog，不是 OS 沙箱；反射/低层动态绕过、`runtime.Goexit` 终止当前 goroutine 等不经过 panic/返回的路径不在静态或 watchdog 保证内，未知或跨文件接收者的 `Chdir` 会被保守拒绝。
- 构建产物请继续用 `ctx.BuildDir()`；外部命令用 `ctx.Run`/`ctx.RunIn`（显式 Dir）

`build`/`rebuild`/`test` 的脚本回调 panic、被拒绝的 `os.Exit` 或受控超时/中断会在上述支持路径上写入 `failed`/`cancelled` 终态；`clean` 不发布构建报告。外部 SIGKILL、宿主崩溃、报告首次写盘失败或绕过受控解释器的动态入口不在此保证内，`running` 记录本身不是存活证明。

## 条件依赖

```go
p.AddRequiresIf(api.All(api.Enabled("wifi"), api.Not(api.Enabled("offline"))), "//net")
p.AddRequiresBy("board", api.Case("evb", "//board/evb"), api.Case("virtual"), api.Default("//board/common"))
```

在 `Main` 中声明，在 `OnConfig` 中定义本包选项或全局选项。谓词为 `api.Eq`、`api.Ne`、`api.In`、`api.NotIn`；`api.Enabled` 等价于与 `true` 比较。用 `api.All`、`api.Any`、`api.Not` 组合。禁止跨包选项、无效枚举值和空组合。`api.Cases(mapping)...` 按键排序展开。显式空分支不回退到默认分支。所有分支都参与发现和校验；过滤后按实际命中顺序对规范包 ID 去重。包依赖不替代目标依赖。

## 关键类型

```go
// 回调类型别名
type ConfigFunc func(ctx *ConfigContext)
type BuildFunc func(ctx *BuildContext)
type InstallFunc func(ctx *InstallContext)
type CleanFunc func(ctx *CleanContext)
type PackageFunc func(p *Package)

// 结构体
type PkgDirs struct {
    SourceDir, BuildDir, InstallDir string
}

type PackageMeta struct {
    Repo string
    Name string
}
func (m *PackageMeta) FullName() string

type Platform struct {
    OS     string
    Triple string
}
func (p Platform) OSOrHost() string

type DefaultFlags struct {
    CFlags, CxxFlags, LdFlags []string
}

type TargetKind string
const (
    TargetBinary TargetKind = "binary"
    TargetStatic TargetKind = "static"
    TargetShared TargetKind = "shared"
    TargetObject TargetKind = "object"
    TargetVoid   TargetKind = "void"      // 第三方包包装或聚合目标；SetBuildFunc 仅对该 kind 执行；带 BuildFunc/Outputs/ProvidedLibs 时按包装目标处理（未声明 ProvidedLibs 时自动链接安装目录中的同名静态库 lib<name>.a）；三者皆空时作为聚合目标自动向消费方转发直接依赖的链接产物（可递归穿透多层聚合目标，SetLinkable(false) 可显式阻断）
)
func TargetFilename(kind TargetKind, name, targetOS string) string  // 按目标系统命名主产物；TargetKind.Ext() 和 Prefix() 只针对宿主系统

type OptionType int
const (
    OptionBool   OptionType = iota
    OptionString
    OptionInt
    OptionChoice
)

type SourceOrigin int
const (
    SourceLocal  SourceOrigin = iota
    SourceRemote
)

type InstalledPackage struct {
    Name       string
    Version    string
    InstallDir string
    IncludeDir string
    LibDir     string
    BinDir     string
    Libs       []string
    Deps       []string
}

type InstallItem struct {
    Src  string
    Dest string
}
type InstallFilterFunc func(path string, isTargetOutput bool) bool

type RequireInfo struct {
    Name       string
    Constraint string
}

type Requires struct { ... }
func (r *Requires) Add(deps ...any)
func (r *Requires) AddInfos(infos ...RequireInfo)
func (r *Requires) Get() []RequireInfo
func (r *Requires) Reset()

type DepRef struct {
    Raw       string
    Pkg       string
    Target    string
    Wildcard  bool
    Qualified bool
}

type PostLinkStep struct {
    Tool string
    Args []string
}

type GenRuleKind string
const GenRuleBinHeader GenRuleKind = "binheader"

type GenRule struct { ... }
func (r *GenRule) Kind() GenRuleKind
func (r *GenRule) Input() string
func (r *GenRule) OutputStem() string
```

### 语义版本 (`pkg/api/semver.go`)

#### 版本格式

```
[v]MAJOR[.MINOR][.PATCH][-PRERELEASE]
```

| 示例 | 解析结果 |
|------|---------|
| `1.2.3` | `{1, 2, 3, ""}` |
| `v2.0` | `{2, 0, 0, ""}` |
| `1.0.0-rc.1` | `{1, 0, 0, "rc.1"}` |
| `1.0.0-alpha.1` | `{1, 0, 0, "alpha.1"}` |

`v` 前缀可选。MINOR 和 PATCH 缺省为 0。

#### 约束运算符

| 运算符 | 含义 | 示例 | 匹配 | 不匹配 |
|--------|------|------|------|--------|
| `>=` | 大于等于（**默认**），锁定 major | `>=1.2` | `1.2.0`, `1.9.9` | `2.0.0`, `1.1.0` |
| `>` | 大于，锁定 major | `>1.0.0` | `1.0.1` | `1.0.0`, `2.0.0` |
| `<=` | 小于等于，不锁定 major | `<=2.0` | `1.9.0`, `2.0.0` | `2.0.1` |
| `<` | 小于，不锁定 major | `<3.0` | `2.9.9` | `3.0.0` |
| `=` | 精确匹配（含 pre-release） | `=1.2.3` | `1.2.3` | `1.2.4` |
| `~` | 锁定 major.minor，patch >= | `~1.2.3` | `1.2.3`, `1.2.9` | `1.3.0`, `1.1.9` |
| （无） | 等同 `>=` | `1.2` | 同 `>=1.2` | |

#### Major 兼容性锁定

`>=` 运算符当 major > 0 时自动锁定同一 major 版本范围，确保只在兼容范围内选择版本：

- `>=1.2` → 只匹配 `1.x.x`（不匹配 `2.0.0`）
- `>=2.0` → 只匹配 `2.x.x`（不匹配 `3.0.0`，也不匹配 `1.9.9`）
- `>=0.0.0`（空约束）→ **不锁定**，匹配所有非 pre-release 版本（包括 `1.x`, `2.x`）

`>` 运算符与 `>=` 一样锁定 major（锚点 major > 0 时）：`>1.0.0` 只匹配 `1.x.x` 且大于 `1.0.0`（不匹配 `2.0.0`）。

`<=`, `<` 运算符**不锁定** major——用于跨版本范围比较。

#### Pre-release 规则

- 有 pre-release 的版本**低于**同版本无 pre-release 的：`1.0.0-rc.1 < 1.0.0`
- 带 pre-release 的版本只有在约束本身含 pre-release 且 major.minor.patch 相同时才会被选中：`>=1.4.0-rc.1` 可选中 `1.4.0-rc.1`；`>=1.0.0` 不会选中 `1.4.0-rc.1`
- Pre-release 按点号分段逐段比较：
  - 纯数字段按数值比较：`1.0.0-1 < 1.0.0-10`
  - 字符串段按字典序比较：`1.0.0-alpha < 1.0.0-beta`
  - **数字 < 字母**：`1.0.0-1 < 1.0.0-alpha`

#### 版本选择算法

1. 过滤满足**所有**约束的版本
2. 按 semver 降序排序
3. 返回**最高**的匹配版本

多约束为 AND 语义：版本必须同时满足**所有**约束（含各约束的 major 锁定），无交集时报错。`>=1.2` 和 `<1.5` 兼容（在交集中选最高），`>=1.0` 和 `>=2.0` 无交集（major 锁定冲突），报错。

#### API

```go
type Version struct {
    Major, Minor, Patch int
    Pre                 string
}

type Constraint struct {
    Op      string    // ">=", "<=", ">", "<", "=", "~"
    Version Version
}

func ParseVersion(s string) (Version, bool)
func (v Version) Compare(other Version) int
func (v Version) String() string
func ParseConstraint(s string) (Constraint, bool)
func (c Constraint) Match(v Version) bool
func MatchVersion(available []string, constraint string) (string, bool)
```

## 构建标志

| 标志 | 短选项 | 说明 |
|------|--------|------|
| `--toolchain` | | 覆盖工具链 |
| `--install` | `-i` | 构建后安装 |
| `--prefix` | `-p` | 安装前缀（默认 `./install/`）；项目内只允许默认 `install/` 及其子目录，其他项目内路径会被拒绝以避免清理源码；项目外自定义路径必须为空目录或带有上次 vmake 写入的 `.vmake-install` 标记，否则拒绝清理 |
| `--install-type` | | `runtime`（默认）或 `sdk` |
| `--manifest` | | 从清单文件固定版本 |
| `--tests` | | 包含测试目标 |
| `--package` | | 仅构建/安装匹配包的活跃目标及其依赖；可重复，跨请求单元全局选择，每个条目必须至少匹配一个活跃目标，未匹配单元跳过但保留所需跨单元目标依赖 |
| `--target` | | 仅构建/安装匹配 `<package>:<target>` 的活跃目标及其依赖；可重复，校验与跨单元语义同 `--package`；安装复用同一过滤后的闭包 |
| `--jobs` | `-j` | 当前目标内部编译及 Make/CMake helper 的并行度（0 = CPU 数，1 = 串行）；目标按拓扑顺序串行执行 |
| `--keep-going` | `-k` | 某目标失败后继续构建当前及后续构建单元的独立目标，跳过依赖失败产物的目标，最终返回失败 |
| `--explain` | | 输出编译/链接目标重建原因 |

## 构建配置校验与升级

`configs/**/*.json` 仍使用 `"version":"1"`，`extends` 继承和 `null` 清除语义不变。加载时，所有层级的配置对象都拒绝未知字段；`entries` 中每个非空条目必须是对象，只允许 `options`、`kconfig` 和 `selected_preset`。按报错中的位置和允许字段修正拼写，例如把 `option` 改成 `options`。删除旧的 `entries.<pkg>.version`，改用 `vmake deps pin` 或 `vmake deps update` 管理依赖版本。

`build` 和 `inspect` 按构建单元检查全局选项和生效构建包的选项名，未知键会报错并列出可用选项。普通全局选项放在 `global.options`，工程工具链放在 `global.toolchain`；包级 `toolchain`、`target_os` 和 `target_triple` 的既有规则不变。`shared` 只在对应构建包生效的单元提供默认值。例如，只有 `app` 声明全局选项 `board` 时，`shared.global.options.board` 和广播 `-s board=revC` 都只在 `app` 生效；显式 `-s @boot:board=revC` 会报错，即使共享配置中已有 `board`。整个工作区未声明的共享全局选项仍会报错。选项类型、枚举值和全局宏导出错误用选项名定位，不回显错误输入。合法选项值仍可出现在检查结果和构建报告中，不要用构建选项传递密钥。

如果 `//app` 用全局选项 `board` 判断条件依赖，仍应在 `global.options.board` 设置它。遇到 `entries.//app.options.board: option is global` 时，把该选项移到 `global.options`，不要在包条目里修改它的值。

指定 `--unit` 时，选项名检查范围包括所选单元与实际依赖的上游单元。试探不存在的可选输出不会引入生产单元；`inspect --no-targets` 不声明目标，只检查所选单元。升级前或在 CI 中运行 `vmake config check --all` 预检所有配置，它还会检查包是否存在、是否可达以及目标声明。

## 全局选项

内置全局选项（`pkg/api/global.go`）：

```go
const (
    OptimizationOptionName = "optimization"
    DebugInfoOptionName    = "debug_info"
    AssertionsOptionName   = "assertions"
    ToolchainOptionName    = "toolchain"
)
```

每个脚本解释器的 `BuiltInGlobalOptions` 都是内置 `optimization`、`debug_info`、`assertions` 定义的独立副本。修改它不会影响 `MergeGlobalOptions` 或其他解释器。`toolchain` 由 `MergeGlobalOptions` 按已安装工具链动态加入。`api.GroupGlobal`（`"Global"`，定义在 `pkg/api/option.go`）可用于 `SetGroup`：它会把通过 `ctx.Option` 声明的普通选项标记为全局选项；`ctx.GlobalOption` 是同一操作的简写。

项目平台选项（`pkg/api/platform.go`）由项目按需声明，用于交叉编译：

```go
const (
    TargetOSOptionName     = "target_os"
    TargetTripleOptionName = "target_triple"
)
```

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.GlobalOption(api.TargetOSOptionName).SetType(api.OptionString)
    ctx.GlobalOption(api.TargetTripleOptionName).SetType(api.OptionString)
})
```

声明这两个选项用于在 TUI/`vmake config --set` 中可见和可覆盖，值本身可以留空：工具链 `toolchain.json` 中的 `target_os` / `target_triple` 默认值会填补未设置的值。`target_os` 决定产物命名、链接策略和 CMake 的 `CMAKE_SYSTEM_NAME`（`target_os=none` 映射为 `Generic`），空值取运行 vmake 的主机系统；`target_triple` 提供 `Configure` 的 `--host=` 与 `CMAKE_*_COMPILER_TARGET`。用户配置（`configs/` 当前生效配置文件的 `global.options` 或包级配置，默认文件为 `configs/default.json`）与项目声明的非空默认值均优先于工具链默认值。包内通过 `ctx.Option` 声明的非全局 `target_os`/`target_triple` 默认值优先于全局值（包级配置值仍最优先）；配置中的空字符串视为未设置，会落到下一级默认值，最终落到工具链默认值。当前芯片 profile 的 `TargetOS`/`TargetTriple` 位于项目全局值与工具链默认值之间。

### 芯片画像（ChipProfile）

芯片包用 `ChipProfile` 同时声明芯片名称、首选工具链和平台默认值：

```go
const ChipOptionName = "chip"

type ChipProfile struct {
    Name               string
    PreferredToolchain string
    TargetOS           string
    TargetTriple       string
}

func (ctx *ConfigContext) SetChipProfile(profile ChipProfile) *ConfigContext
```

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.SetChipProfile(api.ChipProfile{
        Name:               "py32f539",
        PreferredToolchain: "arm-none-eabi",
        TargetOS:           "none",
        TargetTriple:       "arm-none-eabi",
    })
})
```

- 收集所有已解析包（本地、native 与 registry）的芯片画像；同一芯片 `Name` 的重复声明必须完全一致，否则在配置阶段报错，即使其中一个包未进入最终 needed 集合。
- 构建、`vmake config` 配置工作台（含多单元各构建单元的实时预览）与 `vmake doctor` 统一在 `FilterDeps` 过滤后的生效包集合（`needed`）中唯一确定生效芯片画像，无论项目是通过全局 `chip` 选项还是通过 `board` 等包级选项的 `AddRequiresBy`选板/选芯；不同 `Name` 的未生效芯片包不参与冲突，不含芯片包的构建单元（如纯固件打包单元）保持回退 `host`。
- 若项目需要显式芯片选择器，可在 root 包声明全局 `chip` choice（例如 `ctx.GlobalOption(api.ChipOptionName).SetDefault("py32f539").SetValues("py32f539")`）；vmake 会把已发现芯片画像的 `Name` 追加到已声明 choice 的 `Values()`，但不会自动创建 `chip` 选项，也不再强制依赖全局 `chip` 才能在 TUI 中联动。
- 多个生效芯片包声明不同芯片画像时视为非法冲突：构建直接报错，TUI 在未显式配置 `toolchain` 时展示 `<冲突>` / `<conflict>` 与底部诊断告警（不回退 `host`），`vmake doctor` 输出错误诊断（不对该单元回退检查 `host`）。显式 `--toolchain`/`global.toolchain` 存在时绕过冲突校验；若仍能从生效包唯一确定芯片画像，则保留其平台默认值。
- 当前生效芯片画像的 `PreferredToolchain` 位于活动配置之后、`host` 之前；其 `TargetOS`/`TargetTriple` 位于项目全局值与工具链默认值之间。选择显式不同的工具链时，工具链的 target 优先；同一 target triple 的替代工具链仍使用芯片画像的平台默认值。
- TUI 在编辑 `chip` 或 `board` 等影响依赖图的选项时，会按最新生效包集合实时刷新全局 `toolchain`/`target_os`/`target_triple` 预览并标注派生来源（`[← chip:<name>]` / `[← tc:<name>]`）；保存时推导出的值保持非显式、不会写入配置，显式配置的值始终保留。
- `AddRequiresBy` 可根据所声明的 `chip` 或 `board` 选项选择板级和芯片依赖。

构建模式是三个互相独立的内置全局选项，没有单独的 `mode` 选项，也没有 `--mode` 标志：

| 轴 | 取值 | 默认 | 产生的标志/宏 |
|----|------|------|---------------|
| `optimization` | `0` `1` `2` `3` `s` | `0` | `-O<level>` |
| `debug_info` | `on` `off` | `on` | `-g` |
| `assertions` | `on` `off` | `on` | `off` 时定义 `NDEBUG`（`assert` 失效） |

默认是未优化的调试构建（`-O0 -g`，无 `NDEBUG`）。发布型构建是 `--set optimization=2 --set assertions=off`；`-O2 -g` 只需 `--set optimization=2`；`-Os` 是 `--set optimization=s`。轴值只替换自己那一个轴，彼此不影响。构建轴是全局选项：把 `entries.<pkg>.options.optimization` 移到 `global.options.optimization`。`NDEBUG` 是 vmake 唯一拥有的断言开关；`-DDEBUG` 属于项目自定义宏，需自己 `AddDefines`。CMake 配置由 `optimization`/`debug_info` 推导：Debug（`0`+`on`）、RelWithDebInfo（优化+`on`）、MinSizeRel（`s`+`off`）、Release（其余）。

```go
func ResolveBuildAxes(values map[string]any) BuildAxes    // 全局轴值覆盖 0/on/on 默认值
func BuildAxesFlags(axes BuildAxes) (cflags, defines []string) // -O<level>、-g、NDEBUG
func BuildAxesCMakeBuildType(axes BuildAxes) string       // Debug/RelWithDebInfo/Release/MinSizeRel
func BuildAxesKeySignature(axes BuildAxes) string         // BuildKey 材料：opt=0;dbg=on;assert=on
```

三个轴值都是 BuildKey 材料（`opt=0;dbg=on;assert=on`），改动任一轴会重建所有包。CMake 只有四种预设配置，`-Os -g` 或"优化 + 断言开"无法精确表达，此时用 `SetCMakeBuildType` 显式指定。可重复使用的组合放在受版本控制的配置里（`configs/release.json` + `vmake build -c release`），不再有内置预设选项。

全局选项合并：`ConfigAccessor.MergeGlobals(globalOptions, globalVals)` 合并全局选项/值作为回退。合并后 `ctx.Bool()` 和 `ctx.String()` 可同时读取本地和全局值。

用户定义全局选项：

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.GlobalOption("ssl").
        SetType(api.OptionBool).
        SetDefault(true).
        SetDescription("Enable SSL support")
})
```

全局选项在所有 Package 间共享。如果多个 Package 定义同名全局选项，类型和默认值必须一致，取值列表也须一致（内置 `optimization`/`debug_info`/`assertions`/`toolchain` 只校验类型和默认值，不比较 `SetValues`）；`SetMacroName` 允许只在部分声明中给出，但非空的宏名必须一致（声明按包名顺序确定性合并，`SetDescription`/`SetGroup` 等展示字段取第一个声明）。

### 全局选项自动导出 CONFIG_ 宏

通过 `ctx.GlobalOption(...)` 声明的自定义全局选项会自动导出为全局 `-D CONFIG_*` 宏，对构建中的每个包可见，值取当前配置（`configs/` 当前生效配置文件的 `global.options`，默认文件为 `configs/default.json`；未配置时取默认值）。修改配置后宏随之改变，并因进入全局 flags 哈希而使所有包的 BuildKey 失效，无需在 `SetOnApply` 里手写宏字符串。

| 类型 | 默认宏 | -D 内容 |
|------|--------|---------|
| Bool true | `CONFIG_<NAME>` | `-DCONFIG_<NAME>=1` |
| Bool false | 同上 | 不生成 |
| Int | 同上 | `-DCONFIG_<NAME>=<value>` |
| String | 同上 | `-DCONFIG_<NAME>="<value>"` |
| Choice | `CONFIG_<NAME>` + `CONFIG_<NAME>_<VALUE>` | 两条 |

Choice 的默认派生后缀 `<VALUE>` 会转为大写并把 `-`、`+` 和 legacy 路径分隔符 `/` 替换为 `_`（例如 `puya/py32f539/hl/hlt53-k137` → `CONFIG_BOARD_PUYA_PY32F539_HL_HLT53_K137=1`，同时保留 `CONFIG_BOARD="puya/py32f539/hl/hlt53-k137"`）；空格、引号、`#`、换行、NUL/控制字符、`.` 等其他字符不会静默替换，仍在声明、配置校验或生成阶段报错。`SetMacroName(name)` 可覆盖宏名（对全局选项与包级选项均有效，包级选项通过 `GenerateConfigDefines`／`GenerateConfigHeader` 生成时同样使用该自定义宏名）：普通名字整体替换默认名（Choice 仍会额外生成 `<自定义名>_<VALUE>`）；包含 `%s`/`%v` 时把选项值渲染进宏名（`SetMacroName("PY32F539xx%s")` + 值 `M` → `-DPY32F539xxM=1`），且只生成渲染后的宏。

选项名只能包含 ASCII 字母、数字、`_`、`-`（历史 `+` 也归一为 `_`），转换后的 `CONFIG_<NAME>` 必须是合法 C 标识符；包含空白、引号、`#`、换行、`/`、`:` 等字符会在 `ctx.Option`／`ValidateOption` 报错。`SetMacroName` 的固定名必须是合法 C 标识符；模板必须以合法标识符开头，最多包含一个 `%s`/`%v`，前后只能有标识符字符（例如 `CONFIG_%s`、`PY32F539xx%s`），不得含空白、`#`、引号、换行、多余 `%` 或其他符号；默认值、全部 choice 值以及运行时配置值渲染出的宏名都必须通过 `[A-Za-z_][A-Za-z0-9_]*` 校验（例如 `PREFIX%s` 配 `a b` 或 `M-1` 会报错）。

字符串宏值在 `-D` 与 `#define` 中使用同一个 C 字符串字面量转义：`\` → `\\`、`"` → `\"`、换行 → `\n`、回车 → `\r`、制表符 → `\t`，其余控制字节使用三位八进制转义（如 NUL → `\000`），并避免 C trigraph 序列；因此值不会产生裸换行、额外 `#define` 行或破坏 `-D` 参数。Choice 值派生出的 `<NAME>_<VALUE>` 后缀同样必须是合法标识符（`arm-cortex` → `CONFIG_ARCH_ARM_CORTEX=1`，`puya/py32f539/hl/hlt53-k137` → `CONFIG_BOARD_PUYA_PY32F539_HL_HLT53_K137=1`）；只有 `-`、`+`、`/` 会归一为 `_`，空格、引号、`#`、换行、NUL/控制字符、`.` 等值仍会在声明、配置校验或生成阶段报错。`SetMacroName` 模板中的 `%s`/`%v` 渲染不走 choice 后缀归一，渲染结果含 `/` 仍按非法 C 标识符拒绝。`ConfigToDefines`／`ConfigToHeader` 是脚本接口，遇到非法宏名或值会抛出可恢复的 `*BuildScriptError`；宿主的构建、查询与 `autoconf.h` 生成路径会在写文件或添加 `-D` 前返回错误，不生成坏头文件。

`optimization`、`debug_info`、`assertions`、`toolchain`、`target_os`、`target_triple` 默认不导出；重新声明该选项并设置 `SetMacroName` 即可导出（内置选项的重声明需与内置类型和默认值一致，宏名冲突时配置阶段报错）。两个全局选项生成同名宏但取值不同时，配置阶段报错；取值相同则去重。

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.GlobalOption("cpu_clock_hz").SetDefault(416000000)
    ctx.GlobalOption("mcu").
        SetDefault("py32f539").SetValues("py32f539")
    ctx.GlobalOption("variant").
        SetDefault("M").SetValues("G", "L", "M").
        SetMacroName("PY32F539xx%s")
})
```

这里的 `mcu` 只是普通全局选项示例，不会触发芯片 profile 解析；vmake 的芯片选择器是 `chip`，任何声明了 `ChipProfile` 的包（本地或远程）都参与。

`vmake config --set variant=L` 后，每个包获得：

```
-DCONFIG_CPU_CLOCK_HZ=416000000
-DCONFIG_MCU="py32f539" -DCONFIG_MCU_PY32F539=1
-DPY32F539xxL=1
```

这是全局投影，与包内 `GenerateConfigDefines` 的展开相互独立；依赖其他选项的复杂条件（如 `wifi || ble` 才定义某宏）仍可把两个选项导出为同名宏（同值去重），或使用 `SetOnApply`。

全局宏按本单元生效的全局选项生成。把选项从包级改为全局后，应将配置值从 `entries.<pkg>.options` 迁至 `global.options`。

## 工具函数

### 文件复制 (`pkg/api/copy.go`)

```go
func CopyFile(src, dest string) error
func CopyDir(src, dest string) error
func CopyDirWithFilter(src, dest string, filter CopyFilter) error
func CopyDirIfExists(src, dst string) error
func MatchPatterns(patterns []string, name string) bool

type CopyFilter func(path string, isDir bool) bool
```

`CopyDir` 自动跳过 `.git` 目录。`CopyDirWithFilter` 通过 filter 回调控制复制行为。

`CopyFile` 拒绝把文件复制到自身，包括软链接和硬链接指向同一文件的情况；此时保留原内容。复制到已有硬链接时原地写入，复制到软链接时写入链接指向的文件（不存在则创建）。`CopyDir` 拒绝源目录链接进入目标目录或其子目录。过滤器可以明确排除断链；未被排除的断链仍会报错。

### 包引用与宿主工具命名

```go
func SplitPackageRef(ref string) (repo, name string, ok bool)  // "official/zlib" -> ("official", "zlib", true)
func HostExeName(name string) string                           // 宿主机可执行文件名（Windows 自动附加 ".exe"）
```

### 构建模式标志

```go
func ResolveBuildAxes(values map[string]any) BuildAxes        // optimization/debug_info/assertions 覆盖默认 0/on/on
func BuildAxesFlags(axes BuildAxes) (cflags []string, defines []string)
func BuildAxesCMakeBuildType(axes BuildAxes) string
func BuildAxesKeySignature(axes BuildAxes) string
```

## 安装类型过滤

`--install-type` 控制 `vmake build --install` 安装哪些文件：

| 文件类型 | runtime | sdk |
|---------|---------|-----|
| binary → `bin/` | ✓ | ✓ |
| shared (.so/.dylib/.dll) → `lib/` | ✓ | ✓ |
| static (.a) → `lib/` | ✗ | ✓ |
| public includes → `include/` | ✗ | ✓ |
| object 目标产物 | ✗ | ✗ |
| AddInstalls 自定义文件 | ✓ | ✓ |

默认 `runtime`，只安装运行时所需文件（二进制和动态库）。`sdk` 还会安装静态库和公共头文件，适合需要二次开发的场景。测试目标和 object 目标从不安装；`TargetVoid` 与宿主工具包中的所有目标默认不安装，仅在显式调用 `SetInstall(true)` 时自动安装其声明的 `Outputs`（默认装入安装前缀根目录，支持 `SetInstallDir`）及 post-link 产物。

## 安装清单

`vmake build --install` 在安装前缀生成 `manifest.json`，记录构建元数据和每个包（含被活跃构建包导入的纯脚本辅助包外部容器）的版本信息：

- 本地包：`source: "local"`，含 `ref`（git 完整哈希）和 `path`（相对路径）
- Native 包：`source: "native"`，含 `url` 和 `ref`（git tag）
- Registry 包：`source: "registry"`，含 `url` 和 `ref`

通过 `vmake manifest show <path>` 查看，`vmake manifest checkout <path> [name]` 恢复到记录的版本。

## KConfig（固件配置）

KConfig 用于管理基于 `make defconfig` / `make menuconfig` 的固件项目配置（如 Linux 内核、U-Boot、Busybox）。也可以在 `OnConfig` 里声明配置树，让 `vmake config` 直接渲染并保存 `.config`，不再依赖外部 menuconfig 程序。

### KConfig 入口

KConfig 声明与运行均在上下文中：在 `OnConfig` 里用 `ctx.KConfig(name)` 创建条目（每包一个，重复调用 fatal），在 `SetBuildFunc` 里用 `ctx.EnsureConfig(srcDir)` 检查/生成 `.config`。 `SetBuildConfigPath` 把该包的 KConfig 内容放到构建产物目录内的相对路径（例如 `kconfig/config.txt`），使共享包可在各构建单元保留独立的生成配置；路径必须留在 `BuildDir()` 内，绝对路径或 `..` 逃逸会在调用 `SetBuildConfigPath` 时报告脚本错误。`SetConfigPath` 同样只接受 `SrcDir()` 内的相对本地路径（默认 `.config`），拒绝绝对路径、Windows volume、反斜杠、控制字符和 `..` 段；claim、恢复、preset 与 TUI menuconfig 会复核并解析文件/父目录 symlink、symlink 链：规范化后的真实目标必须在规范化 `SrcDir()` 内，逃逸（包括目标缺失）或环会报错，不会读写 `SrcDir()` 外文件；`SrcDir()` 内的缺失目标/父目录按规范化路径处理。初始 `<Repo>/Kconfig` 也做同样的 Repo 根包含校验。内置解析的 `$(shell,...)` 默认禁用，必须通过条目 `SetAllowShell(true)` 显式开启；默认超时 30 秒（`SetShellTimeout(d)` 可调），非零退出、启动失败、缺少 POSIX `sh` 或超时会返回带位置的错误且不缓存失败。shell 子进程只继承 `SetEnv` 显式键和最小宿主运行键（`PATH`/`HOME`/`TMPDIR`/`TEMP`/`TMP`，Windows 另含 `SYSTEMROOT`/`COMSPEC`）；`$(VAR)` 先读显式 env，再只读回退到宿主环境。`source`/`osource`/`rsource`/`orsource` 只允许 Repo 根内路径（拒绝绝对路径、反斜杠、控制字符、symlink 逃逸和越界 glob），并检测循环、限制深度 64 与总文件数 10000。共享包对源码树 `.config`（未设置 `BuildConfigPath`）的内容要求在所有单元间一致，设置 `BuildConfigPath` 后，产物相对路径、配置文本或有效预设、补丁等输入参与 BuildKey，单元名和磁盘残留文件不参与。不同配置写入不同目录；有效依赖该包的消费者也会切换构建键，避免复用链接了另一配置的产物。相同 BuildKey 可跨单元复用。`SetSeed` 在配方目录求值。`SetSrcDir` 相对实际源码根目录解析，优先于 `EnsureConfig` 的回退目录。生成预设前会创建父目录并传入 `KCONFIG_CONFIG`，包括文件名为 `.config` 的情况。`Package` 上不再有 `AddKConfig`/`KConfigEntries`/`SelectedPreset`/`EnsureConfig`（ADR-0007）。

```go
func (ctx *ConfigContext) KConfig(name string) *KConfigEntry
func (ctx *BuildContext) EnsureConfig(srcDir string) bool  // 配置缺失/为空时执行 make <preset> 并应用 patches；需要生成但未选 preset、make 或补丁失败时 fatal
```

### ConfigContext KConfig 方法

```go
func (ctx *ConfigContext) KConfig(name string) *KConfigEntry  // 创建 KConfigEntry（与 Package 关联；每包仅支持一个，重复调用 fatal）
```

### KConfigEntry

```go
// 获取方法
func (k *KConfigEntry) Name() string
func (k *KConfigEntry) Description() string
func (k *KConfigEntry) ConfigPath() string     // 默认 ".config"；必须是 SrcDir() 内的相对本地路径
func (k *KConfigEntry) BuildConfigPath() string // 构建产物内相对路径；为空时使用源码树 ConfigPath
func (k *KConfigEntry) AllowShell() bool       // 默认 false
func (k *KConfigEntry) ShellTimeout() time.Duration // 默认 30s；<=0 归一为默认值
func (k *KConfigEntry) SrcDir() string
func (k *KConfigEntry) Presets() []string
func (k *KConfigEntry) DefaultPreset() string
func (k *KConfigEntry) SelectedPreset() string
func (k *KConfigEntry) MenuconfigCmd() string
func (k *KConfigEntry) MenuconfigArgs() []string
func (k *KConfigEntry) Patches() map[string]string
func (k *KConfigEntry) RootDir() string
func (k *KConfigEntry) Prefix() string
func (k *KConfigEntry) SeedText() string
func (k *KConfigEntry) Env() map[string]string
func (k *KConfigEntry) HiddenSymbols() []string
func (k *KConfigEntry) ForcedValues() map[string]string

// 设置方法（链式调用）
func (k *KConfigEntry) SetDescription(desc string) *KConfigEntry
func (k *KConfigEntry) SetConfigPath(path string) *KConfigEntry // 仅接受 SrcDir() 内相对本地路径；拒绝绝对路径、volume、反斜杠、控制字符与 ".."；运行时拒绝 symlink 逃逸/环
func (k *KConfigEntry) SetBuildConfigPath(path string) *KConfigEntry // 仅接受位于 BuildDir() 内的相对路径；拒绝绝对路径与 ".." 逃逸
func (k *KConfigEntry) SetAllowShell(allow bool) *KConfigEntry // 显式允许 $(shell,...)；默认禁用
func (k *KConfigEntry) SetShellTimeout(timeout time.Duration) *KConfigEntry // 单次 shell 超时；<=0 使用默认 30s
func (k *KConfigEntry) SetSrcDir(dir string) *KConfigEntry
func (k *KConfigEntry) SetMenuconfigCmd(program string, args ...string) *KConfigEntry
func (k *KConfigEntry) AddPreset(name string) *KConfigEntry
func (k *KConfigEntry) SetDefaultPreset(presetName string) *KConfigEntry
func (k *KConfigEntry) SelectPreset(name string) *KConfigEntry
func (k *KConfigEntry) SetKConfigPatches(patches map[string]string) *KConfigEntry
func (k *KConfigEntry) SetRoot(dir string) *KConfigEntry        // 内置解析：入口目录（该目录下的 Kconfig）
func (k *KConfigEntry) SetPrefix(prefix string) *KConfigEntry   // .config 前缀，默认 CONFIG_
func (k *KConfigEntry) SetSeed(fn func() string) *KConfigEntry  // 无 profile 文本时的 .config
func (k *KConfigEntry) SetEnv(env map[string]string) *KConfigEntry
func (k *KConfigEntry) SetHiddenSymbols(names ...string) *KConfigEntry
func (k *KConfigEntry) SetForcedValues(values map[string]string) *KConfigEntry
func (k *KConfigEntry) SetTree(tree *KConfigTree) *KConfigEntry
func (k *KConfigEntry) OnEval(fn func(map[string]string) EvalResult) *KConfigEntry
func (k *KConfigEntry) OnRender(fn func(map[string]string) RenderResult) *KConfigEntry
func (k *KConfigEntry) OnLoad(fn func(string) LoadResult) *KConfigEntry
func (k *KConfigEntry) OnRenderText(fn func(values map[string]string, text string) RenderResult) *KConfigEntry
```

### 内置解析（推荐）

设置 `SetRoot` 且不设置 `SetTree`/`OnEval`/`OnLoad` 时，vmake 用 `pkg/kconfig` 解析整棵树，脚本只声明输入：

```go
ctx.KConfig("linux").
    SetSrcDir("linux").
    SetRoot(".").
    SetConfigPath(".config").
    SetPrefix("CONFIG_").
    SetSeed(func() string { return "CONFIG_DEBUG_VERSION=y\n" }).
    SetEnv(map[string]string{"ARCH": "x86_64", "SRCARCH": "x86"}).
    SetAllowShell(true).
    SetHiddenSymbols("COMPILE_DEBUG").
    SetForcedValues(map[string]string{"COMPILE_DEBUG": "y", "DEBUG_VERSION": "y"})

```

在 `OnBuild` 中读取结果并登记延迟生成：

```go
ctx.Target("linux").SetKind(api.TargetVoid)
result, ok := ctx.KConfigResult("linux")
if !ok {
    panic("linux configuration unavailable")
}
ctx.WriteBuildFile("config.h", result.Autoconf)
ctx.WriteBuildFile("config.gni", result.Config)
```

- `KConfigResult{Values, Types, Config, Autoconf, Warnings}`：符号名不带前缀；`Values`/`Types` 永不为 nil。
- 构建文本的优先级：restore 后的 `<SrcDir>/<ConfigPath>`（含 patches）→ profile 文本 → `SetSeed`。`SetSeed` 只在 profile 没有文本时调用一次。
- `SetForcedValues` 在求值后钉住值，绕过硬性可见性；适合构建策略符号。
- `SetEnv` 的键同时用于 `$(VAR)` 和 `$(shell,...)` 子进程；shell 子进程只拿到显式键与最小宿主运行键，不复用完整宿主环境。`$(shell,...)` 默认禁用，需 `SetAllowShell(true)`；超时默认 30s，失败与超时不缓存。`source` 包含限制在 Repo 根内并拒绝环、过深嵌套（>64）、文件数超限（>10000）与 symlink 逃逸。
- `OnRenderText(values, text)` 组合默认渲染：保存时 `values` 是编辑值、`text` 是默认渲染；构建时 `values` 是 restore/profile/seed 文本里解析出的值（求值前），`text` 是该文本，返回的 `text` 才参与解析。钩子的 `Diagnostics` 在构建时进入 `KConfigResult.Warnings`。 四个 KConfig 钩子均在声明它的脚本 `RecipeDir()` 中执行，并在返回或 panic 后恢复调用前的工作目录；回调内相对路径按该目录解析。 四个 KConfig 钩子均由脚本 watchdog 包裹：panic 转为脚本错误/诊断，超时或中断按上述终态与退出码处理。
- 树的可见性、默认值、`select`/`imply`、choice、tristate 全部由解析器负责；`SetHiddenSymbols` 只影响菜单，不影响结果。
- 保存的 `.config` 会进入 profile 的 `kconfig` 字段，下一次构建优先使用它。

### KConfig 配置树（回调模式 / 逃生口）

显式声明配置树后，`vmake config` 的 package 页面出现 `kconfig` 入口（替代 `menuconfig`），TUI 渲染这棵树并把结果写回配置文件的 `kconfig` 字段；构建前仍由 `restoreKConfigFiles` 写入 `.config`，补丁照常应用。

回调体省略，以下为伪代码：

```text
tree := api.NewKConfigTree()
drivers := tree.AddMenu("Device Drivers")
drivers.AddConfig("NET").SetType(api.KConfigBool).SetDefault("y").SetPrompt("Networking support")
drivers.AddConfig("LOCALVERSION").SetType(api.KConfigString).SetDefault("-vmake")

ctx.KConfig("linux").
    SetTree(tree).
    OnLoad(func(text string) api.LoadResult { /* 解析 .config -> values */ }).
    OnEval(func(values map[string]string) api.EvalResult { /* 计算可见性/默认值 */ }).
    OnRender(func(values map[string]string) api.RenderResult { /* values -> .config */ })
```

- 节点种类：`KConfigKindMenu` / `KConfigKindSymbol` / `KConfigKindChoice` / `KConfigKindComment`；类型：`KConfigBool` / `KConfigTristate` / `KConfigString` / `KConfigInt` / `KConfigHex`。
- `OnLoad` 在页面打开时把已有 `.config` 还原成 `values`；返回 `LoadResult{Values, Diagnostics}`。
- `OnEval` 在每次改值后调用，返回 `EvalResult{States, Diagnostics}`；`NodeState{Hidden, Disabled, Value}` 的零值表示可见、可用。宿主不理解 `depends on` / `select` / `choice`，语义全部由脚本负责。
- `OnRender` 在按 Esc 保存时调用，返回 `RenderResult{Text, Diagnostics}`；`Text` 为空且带诊断时不落盘。
- 菜单/choice 的节点 ID 默认是 `menu:<prompt>` / `choice:<prompt>`，可用 `SetID` 覆盖；符号 ID 就是符号名。
- `SetTree` 需要同时提供 `OnRender` 才会启用树模式；缺少时保留原 `menuconfig` 入口。
- 配置树在 `OnConfig` 执行时构造：脚本解析 Kconfig 时源码必须可读（配置阶段尚未实现远程源码的按需物化）。
- 内置解析（`SetRoot`）与回调模式互斥：只要设置了 `SetTree`/`OnEval`/`OnLoad`，vmake 就完全交给脚本，`SetRoot` 被忽略。回调模式是脚本接管的逃生口，不经过内置解析器的 `$(shell,...)`/`source` 限制（`OnRender` 配合 `SetTree` 使用）；`SetConfigPath` 的路径与 symlink 校验仍对所有 KConfig 条目生效。
- 保存的树文本优先于 preset 切换；切换 preset 会丢弃当前未保存的树编辑。

树与节点的构造 API：

```go
func NewKConfigTree() *KConfigTree
func (t *KConfigTree) AddMenu(prompt string) *KConfigNode
func (t *KConfigTree) AddConfig(name string) *KConfigNode
func (t *KConfigTree) AddChoice(prompt string) *KConfigNode
func (t *KConfigTree) AddComment(text string) *KConfigNode
func (n *KConfigNode) AddMenu(prompt string) *KConfigNode
func (n *KConfigNode) AddConfig(name string) *KConfigNode
func (n *KConfigNode) AddChoice(prompt string) *KConfigNode
func (n *KConfigNode) AddComment(text string) *KConfigNode
func (n *KConfigNode) SetID(id string) *KConfigNode
func (n *KConfigNode) SetPrompt(prompt string) *KConfigNode
func (n *KConfigNode) SetHelp(help string) *KConfigNode
func (n *KConfigNode) SetType(typ KConfigType) *KConfigNode
func (n *KConfigNode) SetDefault(value string) *KConfigNode
```

`SetMenuconfigCmd` 分别接收可执行程序和参数，例如 `SetMenuconfigCmd("C:/Program Files/Kconfig/menu.exe", "--config", "project config")`。命令在 `SrcDir` 下执行，参数不经过 shell 拆分。未设置时运行所选工具链的 `make menuconfig`；生成 preset 始终使用所选工具链的 make，与自定义 menuconfig 命令无关。当 `ConfigPath` 非默认（`.config`）时，vmake 通过 `KCONFIG_CONFIG` 环境变量把目标配置文件位置传给预设生成、menuconfig 与 `EnsureConfig`；自定义 menuconfig 命令需要遵循该变量，否则修改不会写回目标文件。

TUI 仅在需要生成 preset 或运行默认 menuconfig 时解析 make。没有需要生成的 preset 时，自定义 menuconfig 程序无需安装 make。明确选择新预设后，即使旧 `.config` 非空也会生成。TUI 在程序返回时读取结果，恢复声明的配置文件后才更新启动单元的草稿；`.config.old` 和生成头等其他副作用不在保护范围内。普通 C/C++ 构建也不要求默认 make；工具链中显式配置的 MAKE 仍会严格校验。

### 工具函数

```go
func ApplyKConfigPatches(configPath string, patches map[string]string) error
```

对 `.config` 文件执行字符串替换（在 defconfig 之后应用补丁）。

### 使用示例

```go
func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.KConfig("uboot").
            SetDescription("U-Boot configuration").
            AddPreset("evk_rk3568_defconfig").
            AddPreset("evk_rk3588_defconfig").
            SetDefaultPreset("evk_rk3568_defconfig").
            SetKConfigPatches(map[string]string{
                "CONFIG_LOCALVERSION=\"-custom\"": "CONFIG_LOCALVERSION=\"-myboard\"",
            })
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("uboot").
            SetKind(api.TargetVoid).
            SetBuildFunc(func(pkg *api.Package) error {
                srcDir := ctx.SourceDir()
                ctx.EnsureConfig(srcDir) // ConfigPath() 配置不存在或为空时执行 make <preset> 并应用 patches
                return ctx.Make("-C", filepath.ToSlash(srcDir))
            })
    })
}
```

## 配置导出

VMake 支持两种将配置选项导出给 C 代码的方式。两种方式独立使用，按需选择。

### GenerateConfigHeader — 生成 autoconf.h

在 `OnBuild` 中调用 `ctx.GenerateConfigHeader()`，vmake 会在构建目录的 `generated/autoconf.h` 中生成类似 Linux 内核的配置头文件，并自动将 `generated/` 加入该包所有目标的包含路径。

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.Option("feature_foo").
        SetType(api.OptionBool).
        SetDefault(true).
        SetDescription("Enable feature foo")

    ctx.Option("buffer_size").
        SetType(api.OptionInt).
        SetDefault(4096).
        SetDescription("Buffer size")

    ctx.Option("device_name").
        SetType(api.OptionString).
        SetDefault("uart0").
        SetDescription("Device name")

    ctx.Option("platform").
        SetType(api.OptionChoice).
        SetDefault("linux").
        SetValues("linux", "macos", "windows").
        SetDescription("Target platform")
})

p.OnBuild(func(ctx *api.BuildContext) {
    ctx.GenerateConfigHeader()

    ctx.Target("app").
        SetKind(api.TargetBinary).
        AddFiles("src/*.c")
})
```

生成的 `generated/autoconf.h`：

```c
#ifndef VMAKE_AUTOCONF_H
#define VMAKE_AUTOCONF_H

#define CONFIG_BUFFER_SIZE 4096
#define CONFIG_DEVICE_NAME "uart0"
#define CONFIG_FEATURE_FOO 1
#define CONFIG_PLATFORM "linux"
#define CONFIG_PLATFORM_LINUX 1

#endif
```

选项按名称排序生成，未声明的选项不会出现在输出中；Bool 选项为 false 时写成 `/* #undef CONFIG_<NAME> */`。

在 C 代码中使用：

```c
#include "autoconf.h"

#ifdef CONFIG_FEATURE_FOO
void foo_init(void) { ... }
#endif
```

### GenerateConfigDefines — 编译器 -D 宏

在 `OnBuild` 中调用 `ctx.GenerateConfigDefines()`，vmake 会自动将所有配置选项转为 `-D` 编译器宏，添加到该包的所有目标。

```go
p.OnBuild(func(ctx *api.BuildContext) {
    ctx.GenerateConfigDefines()

    ctx.Target("app").
        SetKind(api.TargetBinary).
        AddFiles("src/*.c")
})
```

等效于手动添加：

```
-DCONFIG_BUFFER_SIZE=4096 -DCONFIG_DEVICE_NAME="uart0"
-DCONFIG_FEATURE_FOO=1 -DCONFIG_PLATFORM="linux" -DCONFIG_PLATFORM_LINUX=1
```

Bool 选项为 false 时不生成 `-D` 宏（与 `#ifdef` 语义一致）。

在 C 代码中使用：

```c
if (CONFIG_FEATURE_FOO == 1) { ... }
printf("size=%d\n", CONFIG_BUFFER_SIZE);
```

### 宏命名规则

| 选项类型 | 宏名称 | Header 格式 | -D 格式 |
|---------|--------|-------------|---------|
| Bool (true) | `CONFIG_<NAME>` | `#define CONFIG_<NAME> 1` | `-DCONFIG_<NAME>=1` |
| Bool (false) | `CONFIG_<NAME>` | `/* #undef CONFIG_<NAME> */` | 不生成 |
| Int | `CONFIG_<NAME>` | `#define CONFIG_<NAME> <value>` | `-DCONFIG_<NAME>=<value>` |
| String | `CONFIG_<NAME>` | `#define CONFIG_<NAME> "<value>"` | `-DCONFIG_<NAME>="<value>"` |
| Choice | `CONFIG_<NAME>` + `CONFIG_<NAME>_<VALUE>` | `#define` 两个宏 | `-D` 两个宏 |

宏名称规则：`CONFIG_` + 选项名大写 + `-` 替换为 `_`。全局选项不参与本包生成：自定义全局选项由全局导出机制统一生成，见「全局选项自动导出 CONFIG_ 宏」。

### 注意事项

- 两种方式可以同时使用，语义一致：Bool false 时 header 写 `/* #undef */`，defines 不生成 `-D`，`#ifdef` 行为相同
- `GenerateConfigHeader` 适合需要 `#ifdef` 条件编译的场景（嵌入式/固件风格）
- `GenerateConfigDefines` 适合不需要头文件、直接通过编译器宏传递配置的场景
- **公开头文件不要 `#include "autoconf.h"`**：`autoconf.h` 仅限包内使用，不应出现在通过 `AddPublicIncludes` 暴露的头文件中。跨包配置共享应使用 `-D` 宏（`GenerateConfigDefines` + `ImportConfig`）

### 配置跨包传播

分布式工程中，包的配置选项默认只在定义它的包内生效。通过以下 API 实现跨包配置共享：

| API | 调用者 | 作用 |
|-----|--------|------|
| `ImportConfig(names...)` | 依赖方 | 向 `importConfigs` 追加规范包 ID；实际的配置合并和 `-D` 注入在 `GenerateConfigDefines` 的处理块中完成 |
| `SyncConfigDefines(names...)` | 入口/编排包 | 等价于 `GenerateConfigDefines` + `ImportConfig`，一次性同步多个依赖构建包 |

`ImportConfig` 按规范包 ID 直接合并被导入包的选项（无需被依赖方做任何导出声明）；只有 `GenerateConfigDefines`（或 `SyncConfigDefines`）才会注入 `-D`。同时调用 `GenerateConfigHeader` 时，导入的选项也会合并进本包视角的 `autoconf.h`。

示例——芯片包定义配置，驱动包导入，固件入口包统一同步：

```go
// chip/build.go — 芯片包（被依赖方）
p.OnBuild(func(ctx *api.BuildContext) {
    ctx.GenerateConfigDefines()

    ctx.Target("chip").SetKind(api.TargetStatic).
        AddFiles("src/*.c")
})

// driver/build.go — 驱动包（依赖 //chip，导入其配置）
p.OnBuild(func(ctx *api.BuildContext) {
    ctx.GenerateConfigDefines()
    ctx.ImportConfig("//chip")

    ctx.Target("driver").SetKind(api.TargetStatic).
        AddFiles("src/*.c")
})

// firmware/build.go — 入口构建包（编排者，一次性同步所有依赖包）
p.OnBuild(func(ctx *api.BuildContext) {
    ctx.SyncConfigDefines("//chip", "//driver", "//rtos")

    ctx.Target("firmware").SetKind(api.TargetBinary).
        AddFiles("src/*.c")
})
```

传播的配置以 `-D` 编译器宏形式注入到当前包的所有目标。选项合并时，本包选项优先于导入选项（同名不覆盖）。

`autoconf.h` 不跨包传播——每个包的 `autoconf.h` 只包含本包视角的合并选项，不会通过 `AddPublicIncludes` 暴露给下游。

## SplitPackageRef (`pkg/api/pkgref.go`)

```go
func SplitPackageRef(ref string) (repo, name string, ok bool)
// "official/zlib" -> ("official", "zlib", true)
// "zlib" -> ("", "zlib", false)
```

用于解析 `repo/name` 格式的包引用。对 `//`、`//path` 等本地包或不含 `/` 的名称，`ok=false`，`name` 为原字符串。

## 使用示例

### 简单项目 (`test_data/01_simple_c`)

```go
func Main(p *api.Package) {
    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("hello").
            SetKind(api.TargetBinary).
            AddFiles("src/*.c")
    })
}
```

### 多目标项目 (`test_data/03_multi_target`)

```go
func Main(p *api.Package) {
    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("mylib").
            SetKind(api.TargetStatic).
            AddFiles("src/mylib.c").
            AddIncludes("include")

        ctx.Target("myapp").
            SetKind(api.TargetBinary).
            AddFiles("src/main.c").
            AddIncludes("include").
            AddDeps("mylib")

        ctx.Target("tests").
            SetKind(api.TargetBinary).
            AddFiles("tests/*.c").
            AddDeps("mylib").
            SetTest(true)  // 测试目标：vmake build 默认跳过，--tests / vmake test 时才构建
    })
}
```

### 多模块项目 (`test_data/04_multi_module`)

```
project/
├── build.go          # 定义全局选项
├── lib/build.go      # 库
└── app/build.go      # 应用（依赖库）
```

**build.go**:
```go
func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.Option("feature_x").
            SetType(api.OptionBool).
            SetDefault(true).
            SetDescription("Enable feature X")
    })
}
```

**app/build.go**:
```go
func Main(p *api.Package) {
    p.AddRequires("//lib")
    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("app").
            SetKind(api.TargetBinary).
            AddFiles("*.c").
            AddDeps("//lib:*")   // 只展开默认的非测试目标
    })
}
```

### 条件表达式 (`test_data/05_conditional`)

```go
func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.Option("debug").
            SetType(api.OptionBool).
            SetDefault(false).
            SetDescription("Enable debug mode").
            SetGroup("General")

        ctx.Option("platform").
            SetType(api.OptionChoice).
            SetDefault("linux").
            SetValues("linux", "macos", "windows").
            SetDescription("Target platform").
            SetGroup("Platform")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("app").
            SetKind(api.TargetBinary).
            AddFiles("src/*.c").
            AddDefines(ctx.If("debug", "DEBUG_MODE")).
            AddCFlags(ctx.If("debug", "-g", "-O0")).
            // use: if !ctx.When("debug", true) { target.AddCFlags("-O2") }
            AddCFlags(ctx.Select("platform", map[string]string{
                "linux":   "-DLINUX",
                "macos":   "-DMACOS",
                "windows": "-DWINDOWS",
            }))
    })
}
```

### 使用第三方包 (`test_data/08_with_package`)

```go
func Main(p *api.Package) {
    p.AddRequires("official/zlib")

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("zlib_test").
            SetKind(api.TargetBinary).
            AddFiles("src/*.c").
            AddDeps("official/zlib")
    })
}
```

### 使用 Git Patch 修复第三方包

```go
func Main(p *api.Package) {
    p.OnPackage(func(pkg *api.Package) {
        pkg.SetGit("https://github.com/example/foo.git").
            AddVersion("1.2.0", "v1.2.0").
            AddPatches("patches/fix-build.patch", "patches/fix-warnings.patch")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("foo").
            SetKind(api.TargetStatic).
            AddFiles("src/*.c").
            AddPublicIncludes("src/include")
    })
}
```

> **兼容性说明**：`AddPatches` / `SetPatches` 仅支持 vmake 托管的 Git 源码树（远程包，或声明了 `SetGit` 的本地/子包）。普通本地源码（未声明 `SetGit`）、`vmake pkg link` 链接目录以及 `0.0.0-path` 本地路径模块属于用户自管工作区，声明补丁会在写文件前报错 `source ... is user-managed` 并保持本地文件不变。

受管树的补丁在源码物化后、构建前按声明顺序通过 `git apply --3way` 自动应用；整套补丁完成后会记录在受管树的 `state.json`（`patchesApplied`）中，后续构建自动跳过（即使多个补丁连续修改同一行也不会重复打补丁）。若补丁列表或内容发生变化，vmake 会先将受管工作树恢复到锁定提交再按顺序重新应用。

### 第三方包定义 (`official_repo/z/zlib`)

```go
func Main(p *api.Package) {
    p.OnPackage(func(pkg *api.Package) {
        pkg.SetHomepage("http://www.zlib.net").
            SetDescription("Compression library").
            SetLicense("zlib").
            SetGit(
                "https://gitee.com/mirrors/zlib.git",
                "https://github.com/madler/zlib.git",
            ).
            AddVersion("1.3.1", "v1.3.1").
            AddVersion("1.2.13", "v1.2.13")
    })

    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.Option("shared").
            SetType(api.OptionBool).
            SetDefault(false).
            SetDescription("Build shared library")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("zlib").
            SetKind(api.TargetVoid).
            AddProvidedLibs("z").
            SetBuildFunc(func(pkg *api.Package) error {
                ctx.CMakeConfigure(
                    "-DBUILD_SHARED_LIBS=" + ctx.BoolStr("shared"),
                )
                ctx.CMakeBuild()
                ctx.CMakeInstall()
                return nil
            })
    })
}
```

### Native 仓库包定义

Native 仓库的 `build.go` 与本地项目完全相同 — 不需要 `OnPackage`、`SetGit`、`AddVersion`。版本由 git tag 自动提取。

```go
func Main(p *api.Package) {
    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("mylib").
            SetKind(api.TargetStatic).
            AddFiles("src/*.c").
            AddPublicIncludes("include")
    })
}
```

使用前需要添加 native 仓库：

```bash
vmake repo add --native myorg "https://git.example.com/{name}.git"
```

在消费方项目中声明依赖：

```go
p.AddRequires("myorg/mylib")

p.OnBuild(func(ctx *api.BuildContext) {
    ctx.Target("app").
        SetKind(api.TargetBinary).
        AddFiles("src/main.c").
        AddDeps("myorg/mylib")
})
```

两种仓库类型对比：

| | Index 仓库 | Native 仓库 |
|--|--|--|
| **用途** | 包装第三方 C/C++ 库 | VMake 原生包，跨项目共享 |
| **build.go** | 包装器（调用 CMake 等） | 真正的构建描述（同本地项目） |
| **源码位置** | build.go 在仓库中，源码在别处 | build.go 在包的 git 仓库根目录 |
| **版本来源** | `AddVersion()` 手动映射 | git tag（自动过滤有效 semver） |
| **添加命令** | `vmake repo add name url` | `vmake repo add --native name "https://..../{name}.git"` |
| **更新** | `vmake repo update name` | `vmake deps update repo/name` |

## 扩展插件 API

扩展插件用于扩展 vmake CLI 命令和工具链管理。详见 [扩展插件指南](EXTENSION_PLUGIN.md)。
