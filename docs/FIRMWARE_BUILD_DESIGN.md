# VMake 嵌入式固件构建扩展设计

## 概述

扩展 vmake 从应用编译工具升级为能构建完整嵌入式 Linux/RTOS 固件的工具。

**核心原则：一切皆包，一切皆依赖。**

uboot、kernel、busybox、app、分区、firmware 都是包。它们在 `Main(p *api.Package)` 中声明元数据、上游源码（`SetGit`）、包依赖（`AddRequires*`）并注册生命周期回调；随后 VMake 封存包定义、发现依赖，依次执行 `OnConfig`、`OnConfigureDeps`、`OnBuild`（纯声明并在返回时冻结）以及调度期的 `SetBuildFunc(act *api.ActionContext)` 与安装，`OnClean` 在清理时执行。vmake 通过依赖图自动确定拓扑序，从最底层的组件到最终的固件镜像，逐层构建。

**设计思路：**
1. **KConfig 管理** — `vmake config` 嵌套管理 U-Boot/Kernel/Busybox 的 `.config`，统一的预设和 menuconfig 流程
2. **依赖驱动构建** — 包与包之间只有依赖关系，目标通过 `t.UseTargetOutput(ref, name...)`（配合具名输出 `AddNamedOutput`）消费上游构建产物，通过 `ctx.DepSourceDir(pkg)` / `ctx.LookupDepSourceDir(pkg)` 读取上游源码树
3. **分区即包** — rootfs、boot、data 等分区只是 `SetBuildFunc` 做目录合成 + 调用外部工具生成分区镜像的普通包，没有特殊 API
4. **固件即包** — firmware 只是依赖各分区镜像输出的最后一个包

---

## 1. 统一构建模式

### 1.1 包的五阶段闭环生命周期

每个包都遵循相同的五阶段闭环生命周期（ADR-0017）：

```
Main(p) → 依赖发现 → OnConfig(ctx) → FilterDeps + OnConfigureDeps(ctx) → OnBuild(ctx) → SetBuildFunc(act) / Install / OnClean(ctx)
```

| 阶段 | 职责 | 常见操作 |
|------|------|----------|
| **Main(p)** | 包级元数据、上游 Git 与依赖声明 | `p.SetGit(...)`、`p.AddVersion(...)`、`p.AddPatches(...)`、`p.AddRequires("//busybox", "//myapp")` |
| **OnConfig** | 纯声明配置项、KConfig 与 `When` 规则 | `ctx.Option("debug")`、`ctx.KConfig("busybox")`、`ctx.SetChipProfile(...)`、`ctx.SetCompilerIndependent(true)` |
| **OnConfigureDeps** | 自顶向下派生下层依赖包或子单元默认选项 | `ctx.SetDefault(depPkg, opt, val)`、`ctx.RequireUnit(...)` |
| **OnBuild** | 纯声明构建目标、具名输出、代码生成与安装项（返回即冻结） | `ctx.Target("xxx").SetKind(...)`、`t.UseTargetOutput(...)`、`t.AddNamedOutput(...)`、`ctx.AddInstalls(...)` |
| **SetBuildFunc / OnClean** | 执行外部构建命令或自定义清理 | `act.EnsureConfig(...)`、`act.Make(...)`、`ctx.Cmd("make", "clean").Dir(ctx.SourceDir()).Run()` |

### 1.2 包类型对比

所有包都遵循同一个模式，差异仅在于每个阶段的具体实现：

| 包 | AddRequires | OnConfig | OnBuild | BuildFunc 做什么 |
|----|-----------|----------|---------|-----------------|
| **uboot** | — | `KConfig("u-boot")` | TargetVoid | `EnsureConfig && make && make install` |
| **kernel** | — | `KConfig("linux")` | TargetVoid | `EnsureConfig && make && make install` |
| **busybox** | — | `KConfig("busybox")` | TargetVoid | `EnsureConfig && make && make install` |
| **myapp** | — | `Option("debug")` | TargetBinary | vmake 自动编译链接 |
| **rootfs** | `[busybox, myapp]` | — | TargetVoid | overlay + collect → staging → `mksquashfs` → `rootfs.sqsh` |
| **boot** | `[linux]` | — | TargetVoid | zImage + dtb + overlay → staging → `mkimage` → `boot.img` |
| **data** | `[myapp]` | — | TargetVoid | overlay → staging → `genext2fs` → `data.ext4` |
| **firmware** | `[rootfs, boot]` | — | TargetVoid | 收集各分区镜像文件 → 合成 `firmware.img` |

**关键观察：**

- uboot/kernel/busybox 的 OnConfig 和 OnBuild 结构完全一致，只是 make 命令不同
- myapp 用 vmake 原生 TargetBinary 编译，不需要 BuildFunc
- 分区包（rootfs/boot/data）的 OnBuild 结构一致：闭包捕获依赖路径 + SetBuildFunc 合成 staging + 调用外部工具生成分区镜像
- firmware 只是最后一个分区包，它的 BuildFunc 收集各分区镜像文件合成最终固件

### 1.3 依赖产物访问

在 `OnBuild` 与 `SetBuildFunc` 中，消费上游依赖产物有两种标准方式：

1. **外部构建暂存库（`StagingDir()` + `AddProvidedLibs` / `SetPrebuilt`）**：
   第三方 CMake/Make 包装包将头文件和库安装到本包的 `StagingDir()`（远程包默认为 `.vmake_deps/out/<canonical-key>/<keyDir>/install/`，本地包默认为 `BuildDir()/staging`，可通过 `ctx.SetStagingDir(dir)` 覆盖），再通过 `AddProvidedLibs("z")` 或 `SetPrebuilt(ctx.StagingPath("lib", "libz.a"))` + `AddPublicIncludes(ctx.StagingPath("include"))` 暴露给下游 `AddDeps` 目标自动链接。

2. **一步产物绑定（`t.UseTargetOutput` / `t.UseOptionalTargetOutput`）**：
   对于可执行文件、固件二进制、`TargetVoid` 分区镜像或目录产物，生产方目标通过 `AddOutputs` / `AddNamedOutput(name, path)`（相对路径锚定到 `BuildDir()`）声明输出，消费方目标在 `OnBuild` 中调用 `t.UseTargetOutput(ref, name...)` 一步完成私有依赖边（或跨单元 `unitDep`）、增量输入登记与真实产物路径绑定：

```go
p.OnBuild(func(ctx *api.BuildContext) {
    t := ctx.Target("rootfs").SetKind(api.TargetVoid)
    appBin := t.UseTargetOutput("//myapp:myapp")
    bbInstall := t.UseTargetOutput("//busybox:busybox", "install_dir")
    t.AddNamedOutput("image", "rootfs.sqsh").
        SetBuildFunc(func(act *api.ActionContext) error {
            // appBin 与 bbInstall 已在布局期解析为真实路径，并通过闭包传入执行期
            _, _ = appBin, bbInstall
            return nil
        })
})
```

---

## 2. 配置存储

### 2.1 config.json 格式

`.config` 文件（含 `#` 注释行）完整编码为 JSON 字符串：

```json
{
  "version": "1",
  "global": {
    "toolchain": "host",
    "options": {"optimization": "2", "debug_info": "off", "assertions": "off"}
  },
  "entries": {
    "//u-boot": {
      "selected_preset": "sandbox_defconfig",
      "kconfig": "# CONFIG_LOCALVERSION_AUTO is not set\nCONFIG_SYS_TEXT_BASE=0x00200000\nCONFIG_CMD_BOOTM=y\nCONFIG_BOOTDELAY=3\n..."
    },
    "//linux": {
      "selected_preset": "x86_64_defconfig",
      "kconfig": "#\n# Automatically generated file; DO NOT EDIT.\n# Linux/x86 6.6.0 Kernel Configuration\n#\nCONFIG_EXT4_FS=y\nCONFIG_NETFILTER=y\n..."
    },
    "//busybox": {
      "selected_preset": "defconfig",
      "kconfig": "#\n# Automatically generated make config: don't edit\n# CONFIG_FEATURE_MOUNT_NFS is not set\nCONFIG_FEATURE_SH_IS_ASH=y\n..."
    }
  }
}
```

### 2.2 编码规则

- 原始 `.config` 内容按 UTF-8 读取
- 换行符编码为 `\n`，双引号转义 `\"`，反斜杠转义 `\\`
- 完整保留所有 `#` 注释行

### 2.3 同步流程

| 时机 | 操作 |
|------|------|
| OnConfig 之后、OnBuild 之前 | config.json kconfig → 源码目录 `.config` |
| menuconfig 后 | 即时读取结果，恢复声明文件，修改归属启动单元的草稿 |
| 切换 preset | TUI 保存时更新 `selected_preset` 并清空 kconfig；下次构建调用 `EnsureConfig` 时由 `make <presetName>` 重新生成（不回写 config.json） |

---

## 3. KConfig 管理

Kconfig 源文件与 `.config` 的语法参考见 [KCONFIG_SYNTAX.md](KCONFIG_SYNTAX.md)。

`KConfigEntry` 同时支持外部 preset/menuconfig 模式与内置解析模式（`SetRoot(dir)`）：声明 `SetRoot` 后 `vmake config` 内置 TUI 直接用 `pkg/kconfig` 解析渲染，保存结果进入配置文件的 `kconfig` 字段，构建期通过 `ctx.KConfigResult(name)` / `act.KConfigResult(name)` 读取求值结果。

### 3.1 新增类型

```go
type KConfigEntry struct {
    name            string
    description     string
    configPath      string
    buildConfigPath string
    srcDir          string
    menuconfigCmd   string
    menuconfigArgs  []string
    presets         []string
    defaultPreset   string
    patchValues     map[string]string
}
```

### 3.2 ConfigContext 扩展

```go
func (ctx *ConfigContext) KConfig(name string) *KConfigEntry
```

### 3.3 KConfigEntry API

```go
func (k *KConfigEntry) AddPreset(name string) *KConfigEntry
func (k *KConfigEntry) SetDefaultPreset(presetName string) *KConfigEntry
func (k *KConfigEntry) SetDescription(desc string) *KConfigEntry
func (k *KConfigEntry) SetConfigPath(path string) *KConfigEntry      // KConfig 源码目录内相对路径（symlink 规范化后仍须在内）
func (k *KConfigEntry) SetBuildConfigPath(path string) *KConfigEntry // BuildDir() 内相对路径
func (k *KConfigEntry) SetSrcDir(dir string) *KConfigEntry
func (k *KConfigEntry) SetMenuconfigCmd(program string, args ...string) *KConfigEntry
func (k *KConfigEntry) SetKConfigPatches(patches map[string]string) *KConfigEntry
func (k *KConfigEntry) SetRoot(dir string) *KConfigEntry
func (k *KConfigEntry) SetPrefix(prefix string) *KConfigEntry
func (k *KConfigEntry) SetSeed(fn func() string) *KConfigEntry
func (k *KConfigEntry) SetEnv(env map[string]string) *KConfigEntry
func (k *KConfigEntry) SetAllowShell(allow bool) *KConfigEntry
func (k *KConfigEntry) SetShellTimeout(timeout time.Duration) *KConfigEntry
func (k *KConfigEntry) SetHiddenSymbols(names ...string) *KConfigEntry
func (k *KConfigEntry) SetForcedValues(values map[string]string) *KConfigEntry
func (k *KConfigEntry) OnRenderText(fn func(values map[string]string, text string) RenderResult) *KConfigEntry
```

### 3.4 使用模式

uboot、kernel、busybox 的 KConfig 用法完全一致，只是包名和预设名不同：

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.KConfig("u-boot").
        SetDescription("U-Boot configuration").
        AddPreset("sandbox_defconfig").
        AddPreset("rk3568_defconfig").
        SetDefaultPreset("sandbox_defconfig").
        SetMenuconfigCmd("make", "menuconfig")
})

p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.KConfig("linux").
        SetDescription("Linux kernel configuration").
        AddPreset("x86_64_defconfig").
        AddPreset("rk3568_defconfig").
        SetDefaultPreset("x86_64_defconfig").
        SetMenuconfigCmd("make", "menuconfig")
})

p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.KConfig("busybox").
        SetDescription("BusyBox applet configuration").
        AddPreset("defconfig").
        SetDefaultPreset("defconfig").
        SetKConfigPatches(map[string]string{
            "CONFIG_TC=y": "# CONFIG_TC is not set",
        })
})
```

### 3.5 预设配置

预设是 **defconfig 名称**（make target），不是文件路径。`make <presetName>` 生成 `.config`。

例如 `sandbox_defconfig`、`x86_64_defconfig`、`defconfig` 都是源码树中原生的 make target，直接传入 `AddPreset()` 即可。

---

## 3.6 EnsureConfig + SetKConfigPatches

### EnsureConfig

```go
func (act *ActionContext) EnsureConfig(srcDir string) bool
```

`EnsureConfig` 优先使用配置文件的合并意图。仅要求预设时首次调用生成它，无显式要求时才检查已有配置（`SetConfigPath` 路径，默认 `.config`）是否存在且非空，若缺失则自动生成：

1. 检查 `srcDir/<ConfigPath>` 是否存在且 `size > 0`
2. 若缺失或为空，以 `KCONFIG_CONFIG` 指向该文件执行 `make <selectedPreset>` 生成配置（默认路径不设置该变量）
3. 若包有 KConfig 条目，调用 `api.BindPatchedKConfig` 应用 post-defconfig 补丁
4. 返回 `bool`：`true` 表示刚生成了配置，`false` 表示已存在

返回值只表示本次是否生成配置，不表示成功/失败：需要生成但缺少预设、`make` 失败或补丁应用失败都会通过 `fatalScript` 中止脚本，不会返回 `false`。若配置已存在且非空，则直接返回 `false`，不会要求预设。

导入 `path/filepath` 后，在 `SetBuildFunc` 中使用；KBuild 的 guarded reset 保留 Makefile 对编译 flags 的控制：

```go
srcDir := act.SourceDir()
act.EnsureConfig(srcDir)
const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
act.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags)
```

### SetKConfigPatches

```go
func (k *KConfigEntry) SetKConfigPatches(patches map[string]string) *KConfigEntry
```

Post-defconfig 值补丁，用于在 `make <preset>` 生成 `.config` 后覆盖特定配置项。例如：

```go
SetKConfigPatches(map[string]string{
    "CONFIG_TC=y": "# CONFIG_TC is not set",
})
```

补丁是 post-defconfig 生成步骤的一部分，只在以下条件生效：
- **EnsureConfig**：仅在 `.config` 缺失/为空、刚执行 preset 生成后应用
- **恢复阶段**：在临时文件上应用补丁，再比较结果；相同内容保留原文件时间。
- **TUI 外部编辑**：新生成的预设会应用补丁；已有草稿文本优先。

保存的配置文本会在下次恢复时应用新的补丁值。底层通过 `api.BindPatchedKConfig(text, patches)` 对 `.config` 文本做行前缀替换。

---

## 3.7 外部增量构建

默认情况下，本地和远程包的 `TargetVoid` 回调在每个构建会话执行一次（若同时通过 `AddInputs` 和 `AddOutputs` 声明了输入与输出，则在产物完整且输入未变化时跳过回调）。同步子图与主图共享会话，已完成 target 不重复执行。回调内的 Make/CMake 负责读取配置、检查依赖及增量执行；失败后下一次构建仍进入回调。VMake target 按依赖 DAG 拓扑顺序串行执行，`-j` 控制当前 target 内部编译及 Make/CMake helper 的并行度（ADR-0015）。

---

## 4. vmake config TUI 扩展

### 4.1 界面

```
VMake Configuration
├── [Global]
│   ├── toolchain        [host                    ]
│   ├── optimization     [2                 ▶◀]
│   ├── debug_info       [off               ▶◀]
│   └── assertions       [off               ▶◀]
├── myapp
│   └── debug            [ ] Enable debug mode
├── u-boot
│   ├── preset           [sandbox_defconfig    ▶◀]
│   └── Run menuconfig...
├── linux
│   ├── preset           [x86_64_defconfig    ▶◀]
│   └── Run menuconfig...
└── busybox
    ├── preset           [defconfig            ▶◀]
    └── Run menuconfig...
```

### 4.2 preset 切换

使用左右箭头键循环切换预设。切换 preset 时仅在 TUI 内记录新选择，保存时写入 config.json：

1. 更新 config.json 中的 `selected_preset`
2. 换预设清除旧文本；有继承文本时用 `null` 遮断。随后新编辑的文本优先。
3. 不删除旧 `.config`。当共享文件要求新 preset 时，首次 `EnsureConfig` 以它重新生成。

### 4.3 Run menuconfig 流程

`tea.Exec` 在一次终端交接中运行受保护的编辑：

1. 在 `.vmake/_kconfig/edit.json` 持久化原件或缺失状态。先用草稿或保存文本，切换预设后强制生成，不能误用旧文件。
2. 在 KConfig 源码目录执行 `SetMenuconfigCmd` 指定的程序与参数（默认所选工具链的 `make menuconfig`），不拆分含空格的路径或参数。
3. 即时读取结果，恢复声明文件后交还原单元草稿；保存时不再读源码树。中断及保护范围见 [VMAKE_HOME](VMAKE_HOME.md)。

---

## 5. 交叉编译与四个包目录

### 5.1 四个包目录的关系

VMake 在构建与动作上下文上明确区分四个包目录：`RecipeDir()`（`build.go` 所在目录）、`SourceDir()`（物化上游源码目录）、`BuildDir()`/`BuildPath(...)`（按 `BuildKey` 隔离的构建目录）以及 `StagingDir()`/`StagingPath(...)`（外部构建暂存前缀，远程包默认为其 `install/`，本地包默认为 `BuildDir()/staging`，可由 `SetStagingDir` 覆盖）。

对于不同类型的包，BuildDir 的设置不同：

| 包类型 | BuildDir | 原因 |
|--------|----------|------|
| 本地包 | `<RecipeDir>/build/<keyDir>/` | 与源码分离；key 含工具链+模式+选项+全局 flags/commit |
| 远程包 | `<项目>/.vmake_deps/out/<canonical-key>/<keyDir>/build/` | 项目内工作树；`canonical-key` 是包/容器规范 ID 的路径投影（native 成员为 `<repo>/<mod>__<member>`）。InstallDir 为同级 `install/` |

其中 `keyDir` 是完整构建键的前 16 位（`build.KeyDir`），键本身由 `build.BuildKeyE(toolchain, modeAxes, options, extra)` 生成。远程包的 `extra` 包含版本、commit、全局 flags 哈希和补丁哈希；本地包的 `extra` 只包含已物化源码 commit 和全局 flags 哈希，版本与补丁哈希不进入本地键（`pkg/pipeline/keys.go`）。构建脚本文本不进入 `BuildKey`（编译/链接命令、include/define 与文件列表由动作签名捕获，仅修改注释不会轮换 `BuildDir`）。因此远程包在不同工具链/构建轴/选项/版本/补丁下隔离；本地 `SetGit` 包的版本变化会通过 commit 改变键，补丁变化只重置工作树并复用同一构建目录；普通本地包的源码由用户管理，VMake 拒绝对它应用补丁。原生模块根包和子包的独立 `SetGit` 源码都使用独立于容器的[工作树](VMAKE_HOME.md#项目本地目录vmake_deps)。

### 5.2 交叉编译环境变量

vmake 的 `Toolchain` 结构已提供 `TargetTriple`（目标三元组）和 `Prefix`（编译器前缀）字段。`Toolchain.Env()` 会生成包含 `CROSS_COMPILE`、`CC`、`CXX` 等环境变量的 map。

`ActionContext.Make()` 自动传递 `act.Env()`，选择已配置的 Make 工具并应用会话的 jobs 预算。它默认使用 `act.BuildDir()`；源码内构建传入 `-C`，目录必须是绝对路径并经 `filepath.ToSlash` 转换。

KBuild 系统（kernel/uboot/busybox）使用自己的 C/CXX/链接参数，先在最外层 Make 清除 VMake 注入的这些 flags，同时保留递归 Make 的设置。导入 `path/filepath` 后，在 `SetBuildFunc` 中调用：

```go
srcDir := act.SourceDir()
const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
act.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags)
```

不自行计算 CPU 数或传入固定 `-j`；VMake 的会话预算统一控制 Make/CMake helper。

### 5.3 ActionContext 执行方法说明

| 方法 | 工作目录 | 环境变量 | 失败行为 |
|------|----------|----------|----------|
| `act.Make(args...)` | `act.BuildDir()` | 自动传递 `act.Env()` | 无返回值；失败抛出 `*BuildScriptError`，由执行边界回收 |
| `act.Run(cmd, args...)` | `act.BuildDir()` | 工具链 `CommandEnv()` | 无返回值；失败抛出 `*BuildScriptError`，由执行边界回收 |
| `act.Cmd(cmd, args...).Dir(dir).Env(env).Run()` | 指定 `dir`（默认 `act.BuildDir()`） | 工具链 `CommandEnv()` + `env` | `.Run()` / `.Output()` 失败抛出脚本错误；需自行处理错误时用 `.TryRun()` / `.TryOutput()` |

> `act.Run()`、`act.Make()`、`act.CMake*()` 与 `cmd.Run()` 均为无返回值 fail-fast 语句，直接调用即可（不要写 `return act.Make(...)`）。需要在其他目录或附加环境变量下执行外部命令时，使用链式 `act.Cmd(name, args...).Dir(dir).Env(extra)`。

---

## 6. 典型包示例

### 6.1 uboot

```go
package main

import (
    "path/filepath"

    "github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.KConfig("u-boot").
            SetDescription("U-Boot configuration").
            AddPreset("sandbox_defconfig").
            AddPreset("rk3568_defconfig").
            AddPreset("stm32_defconfig").
            SetDefaultPreset("sandbox_defconfig").
            SetMenuconfigCmd("make", "menuconfig")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("uboot").
            SetKind(api.TargetVoid).
            AddNamedOutput("bin", "u-boot.bin").
            SetBuildFunc(func(act *api.ActionContext) error {
                srcDir := act.SourceDir()
                act.EnsureConfig(srcDir)
                const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
                act.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags)
                act.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags, "DESTDIR="+filepath.ToSlash(act.BuildDir()), "install")
                return nil
            })
    })
}
```

### 6.2 kernel

```go
package main

import (
    "path/filepath"

    "github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.KConfig("linux").
            SetDescription("Linux kernel configuration").
            AddPreset("x86_64_defconfig").
            AddPreset("rk3568_defconfig").
            AddPreset("stm32_defconfig").
            SetDefaultPreset("x86_64_defconfig").
            SetMenuconfigCmd("make", "menuconfig")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("linux").
            SetKind(api.TargetVoid).
            AddNamedOutput("zImage", "zImage").
            SetBuildFunc(func(act *api.ActionContext) error {
                srcDir := act.SourceDir()
                act.EnsureConfig(srcDir)
                const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
                act.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags)
                act.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags, "DESTDIR="+filepath.ToSlash(act.BuildDir()), "install")
                return nil
            })
    })
}
```

kernel 只创建一个 TargetVoid，`SetBuildFunc` 在源码目录完成构建并把产物发布到 `act.BuildDir()`。

### 6.3 busybox

```go
package main

import (
    "path/filepath"

    "github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
    p.SetGit("https://git.busybox.net/busybox")

    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.KConfig("busybox").
            SetDescription("BusyBox applet configuration").
            AddPreset("defconfig").
            SetDefaultPreset("defconfig").
            SetKConfigPatches(map[string]string{
                "CONFIG_TC=y": "# CONFIG_TC is not set",
            })
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("busybox").
            SetKind(api.TargetVoid).
            AddNamedOutput("install_dir", "_install").
            SetBuildFunc(func(act *api.ActionContext) error {
                srcDir := act.SourceDir()
                act.EnsureConfig(srcDir)
                const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
                act.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags)
                installDir := act.BuildPath("_install")
                act.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags, "CONFIG_PREFIX="+filepath.ToSlash(installDir), "install")
                return nil
            })
    })
}
```

BusyBox 的 Makefile 就在 `SetGit` 物化的源码根目录，无需调用 `SetSrcDir`。`SetKConfigPatches` 在 defconfig 生成后覆盖特定选项。`make CONFIG_PREFIX=<dir> install` 在 BuildDir 下生成 `_install` 目录：

```
<BuildDir>/_install/
├── bin/
│   ├── sh -> busybox
│   ├── ls -> busybox
│   └── ...
├── sbin/
│   ├── init -> busybox
│   └── ...
└── usr/
    ├── bin/
    └── sbin/
```

### 6.4 应用（myapp）

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.Option("debug").SetType(api.OptionBool).SetDefault(false)
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("myapp").
            SetKind(api.TargetBinary).
            AddFiles("src/*.c").
            AddIncludes("include")
    })
}
```

vmake 自动编译、链接，`vmake build --install` 自动安装到 `<prefix>/bin/myapp`。

### 6.5 分区包（rootfs）

```go
package main

import (
    "os"
    "path/filepath"

    "github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
    p.AddRequires("//busybox", "//myapp")

    p.OnBuild(func(ctx *api.BuildContext) {
        rootfs := ctx.Target("rootfs").SetKind(api.TargetVoid)
        appOutput := rootfs.UseTargetOutput("//myapp:myapp")
        bbInstall := rootfs.UseTargetOutput("//busybox:busybox", "install_dir")

        rootfs.AddNamedOutput("image", "rootfs.sqsh").
            SetBuildFunc(func(act *api.ActionContext) error {
                staging := act.BuildPath("rootfs_tree")
                imageFile := act.BuildPath("rootfs.sqsh")
                _ = os.RemoveAll(staging)

                if err := api.CopyDir(act.RecipePath("overlay"), staging); err != nil {
                    return err
                }

                if _, err := os.Stat(bbInstall); err == nil {
                    _ = api.CopyDirIfExists(filepath.Join(bbInstall, "bin"), filepath.Join(staging, "bin"))
                    _ = api.CopyDirIfExists(filepath.Join(bbInstall, "sbin"), filepath.Join(staging, "sbin"))
                    _ = api.CopyDirIfExists(filepath.Join(bbInstall, "usr"), filepath.Join(staging, "usr"))
                }

                if appOutput != "" {
                    if err := os.MkdirAll(filepath.Join(staging, "usr", "bin"), 0755); err != nil {
                        return err
                    }
                    if err := api.CopyFile(appOutput, filepath.Join(staging, "usr", "bin", filepath.Base(appOutput))); err != nil {
                        return err
                    }
                }

                _ = os.Remove(imageFile)
                act.Run("mksquashfs", staging, imageFile, "-noappend")
                return nil
            })
    })
}
```

rootfs 的 overlay 是分区的基础目录骨架：

```
partitions/rootfs/
├── overlay/
│   ├── etc/
│   │   ├── init.d/
│   │   ├── passwd
│   │   ├── fstab
│   │   └── inittab
│   └── var/
│       └── log/
└── build.go
```

`SetBuildFunc` 先复制 overlay，再收集依赖产物覆盖写入，最后调用外部工具（如 `mksquashfs`）将暂存目录打包为分区镜像文件。依赖产物优先级高于 overlay 同名文件。

> 文件操作使用 `pkg/api/copy.go` 提供的 `api.CopyFile`、`api.CopyDir`、`api.CopyDirIfExists`，这些函数属于 `api` 包，build.go 脚本可以直接 import 使用。

### 6.6 固件包（firmware）

firmware 只是依赖各分区的最后一个包（可声明 `ctx.SetCompilerIndependent(true)` 免除打包节点的编译器探针），`SetBuildFunc` 收集各分区具名输出镜像文件合成最终固件：

```go
package main

import (
    "fmt"
    "os"

    "github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
    p.AddRequires("//uboot", "//linux", "//rootfs", "//app")

    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.SetCompilerIndependent(true)
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        fw := ctx.Target("firmware").SetKind(api.TargetVoid).SetInstall(true)
        ubootBin := fw.UseTargetOutput("//uboot:uboot", "bin")
        zImage := fw.UseTargetOutput("//linux:linux", "zImage")
        rootfsImg := fw.UseTargetOutput("//rootfs:rootfs", "image")
        appImg := fw.UseTargetOutput("//app:app", "image")

        fw.AddOutputs("firmware.img").
            SetBuildFunc(func(act *api.ActionContext) error {
                for _, f := range []string{ubootBin, zImage, rootfsImg, appImg} {
                    if _, err := os.Stat(f); err != nil {
                        return fmt.Errorf("missing partition image: %s", f)
                    }
                }

                layout := []Partition{
                    {"uboot", ubootBin, 0},
                    {"kernel", zImage, 0},
                    {"rootfs", rootfsImg, 0},
                    {"app", appImg, 0},
                }

                return packImage(layout, act.BuildPath("firmware.img"))
            })
    })
}
```

> firmware 通过 `fw.UseTargetOutput("<pkg>:<target>", "<outputName>")` 直接绑定各上游包声明的具名输出路径（同时自动登记私有目标依赖与增量输入），无需手工拼接上游包的 `BuildDir`。

---

## 7. 分区镜像与上游源码路径传递

消费依赖包产物路径的唯一标准方式是生产方调用 `AddOutputs` / `AddNamedOutput`（相对路径锚定到生产方 `BuildDir()`），消费方调用 `t.UseTargetOutput("<pkg>:<target>", name...)`：

```go
bbInstall := rootfs.UseTargetOutput("//busybox:busybox", "install_dir")
rootfsImg := fw.UseTargetOutput("//rootfs:rootfs", "image")
```

路径关系：

```
UseTargetOutput("//busybox:busybox", "install_dir") = <busybox RecipeDir>/build/<keyDir>/_install
UseTargetOutput("//rootfs:rootfs", "image")         = <rootfs RecipeDir>/build/<keyDir>/rootfs.sqsh
远程包 BuildDir / StagingDir                        = <项目>/.vmake_deps/out/<canonical-key>/<keyDir>/{build,install}/
```

在多构建单元固件（如 `bootloader` + `app` + `firmware`）中，`UseTargetOutput` 同样支持跨单元引用 `"@<unit>:<pkg>:<target>"`（具名输出缺失可容忍时使用 `UseOptionalTargetOutput`）。当构建脚本需要读取直接依赖包（`AddRequires` 或 `AddSourceRequires`）的上游源码目录时，在 `OnBuild` 中使用 `ctx.DepSourceDir("//busybox")`（或非致命查询 `ctx.LookupDepSourceDir("//busybox")`）。

---

## 8. 构建流程

```
vmake build
│
├── Phase 0: 加载配置
│   └── 读取 config.json（含 kconfig 字符串）
│
├── Phase 1: AddRequires → 解析依赖图
│   │
│   │   myapp ──┐
│   │   busybox ─┤
│   │            ├── rootfs ──┐
│   │   linux ──┤             ├── firmware
│   │            ├── boot ────┘
│   │   uboot ──────────────────┘
│   │
│
├── Phase 2a: OnConfig → 收集 Options + KConfig 条目 + When 条件规则
│   └── KConfig 条目注册完毕，但尚未恢复 .config
│
├── Phase 2b: FilterDeps + OnConfigureDeps → 过滤条件依赖、自顶向下派生默认值、求值 needed 包的全局标志规则，
│              BFS 收集实际需要的包（移除未选中的条件依赖）
│
├── FilterDeps 之后：物化远程包源码 → 写入 .vmake/vmake.lock → 应用补丁
│
├── Phase 2.5: 恢复 .config（FilterDeps 之后、OnBuild 之前）
│   └── 对每个有 kconfig 的包，按拓扑序调用 restoreKConfigFiles：
│       ├── config.json 无该包条目 → 跳过（不删除 .config）
│       ├── 仅普通选项 → 无要求；仅 preset → 由 EnsureConfig 生成
│       ├── config.json 有 kconfig 内容但与磁盘一致 → 跳过（避免 mtime 变化导致缓存失效）
│       └── config.json 有 kconfig 内容且与磁盘不同 → 写入 .config + BindPatchedKConfig
│
├── Phase 3: OnBuild（拓扑序执行，声明目标后交由调度器构建）
│   ├── myapp TargetBinary: 编译链接
│   ├── busybox TargetVoid: EnsureConfig + make + make install
│   ├── linux TargetVoid: EnsureConfig + make + make install
│   ├── uboot TargetVoid: EnsureConfig + make + make install
│   ├── rootfs TargetVoid: overlay + collect → staging → mksquashfs → rootfs.sqsh
│   ├── boot TargetVoid: zImage + dtb + overlay → staging → mkimage → boot.img
│   └── firmware TargetVoid: collect images → firmware.img
│
└── Phase 4: 调度执行（Scheduler）→ 输出构建结果
```

---

## 9. 自动依赖补全（autoWireRequireDeps — 已移除）

> **v2 中已移除 `autoWireRequireDeps`**（违反了"无降级"原则）。

`AddRequires` 仅声明包级配置与源码闭包，**不会**自动创建目标构建图的边。目标必须通过 `AddDeps`、`AddPrivateDeps`、`AddObjectInputs`、`UseRequires` 或 `UseTargetOutput` 显式声明构建依赖（支持 `"pkg:target"` 指定 target、`"pkg:*"` 通配所有默认 target），否则拓扑排序与编译面传播不会包含该依赖。

v1 中曾提供 `autoWireRequireDeps()` 自动将 `AddRequires` 声明的依赖补全到未显式 `AddDeps` 的目标上。该机制在 v2 中已移除；跨包产物消费统一收敛到自动建立目标边的 `Target.UseTargetOutput`，未声明目标依赖的跨包头文件与路径访问由构建期及 `vmake deps check` 精确拦截。

---

## 10. 完整目录结构

```
my-firmware/
├── configs/
│   └── default.json
├── .vmake_deps/
│   └── src/local/<memberDir>/src/   (本地 SetGit 源码，按包路径区分)
├── partitions/
│   ├── rootfs/
│   │   ├── overlay/
│   │   │   ├── etc/
│   │   │   └── var/
│   │   └── build.go
│   ├── boot/
│   │   ├── overlay/
│   │   └── build.go
│   └── data/
│       ├── overlay/
│       └── build.go
├── packages/
│   ├── uboot/
│   │   └── build.go              (通过 ctx.SourceDir() 访问上游源码)
│   ├── linux/
│   │   └── build.go
│   ├── busybox/
│   │   └── build.go
│   └── myapp/
│       ├── src/
│       ├── include/
│       └── build.go
├── firmware/
│   └── build.go
└── keys/
    └── private.pem
```

---

## 11. 实施计划

| Phase | 内容 | 状态 |
|-------|------|------|
| **1** | `ActionContext.Make()` 交叉编译扩展：自动传递 `act.Env()` | 已完成 |
| **2** | KConfig 基础：类型、API、config.json 扩展、编码/解码 | 已完成 |
| **3** | TUI 扩展：预设选择器、menuconfig 集成（两步执行） | 已完成 |
| **4** | 构建集成：.config 恢复（Phase 2.5）、EnsureConfig、SetKConfigPatches | 已完成 |
| **5** | 完整示例：test_linux/17_firmware 固件项目（uboot + kernel + busybox + app + 分区 + firmware） | 已完成 |
| **6** | 高级功能：FIT Image、OTA A/B、签名、多板级管理 | 后续 |

---

## 12. 关键设计决策

| 决策 | 选择 | 理由 |
|------|------|------|
| 核心原则 | 一切皆包 | uboot/kernel/busybox/app/partition/firmware 没有本质区别，统一模式降低复杂度 |
| .config 存储 | JSON 字符串 | 完整保留原始内容，含 `#` 注释 |
| KConfig | 统一 API | uboot/kernel/busybox 用完全相同的 KConfig API 管理配置 |
| TargetKind | TargetVoid | 复用现有机制，不增加复杂度 |
| 预设格式 | defconfig 名称（make target） | 兼容 U-Boot/Kernel/Busybox 原生格式，`make <preset>` 生成 .config |
| 配置生成 | EnsureConfig | 检查 .config 存在性，自动 `make <preset>` + SetKConfigPatches |
| 配置恢复 | restoreKConfigFiles skip rules | 无条目跳过、空 kconfig 删除、有内容仅变化时写入（避免 mtime 失效） |
| 交叉编译 | `act.Make()` 自动传递 `act.Env()` | 不改变 `SetBuildFunc` 使用方式，`act.Make()` 自动携带 `CROSS_COMPILE` |
| BuildDir | 与 SourceDir 分离 | 本地包 `<RecipeDir>/build/<keyDir>/`，远程包 `<项目>/.vmake_deps/out/<canonical-key>/<keyDir>/build/`，`pkg link` 保持各自的输出布局 |
| 本地源码 link | `pkg link` | 使用本地 git 工作树，忽略版本/tag/约束；link 时删除该包物化 `src`/`state.json`，保留输出与 native 子包第三方源码；unlink 后下一次构建重新物化 |
| 外部增量构建 | TargetVoid + Make/CMake | 每会话进入一次回调，由外部工具检查配置、依赖和产物 |
| 分区 | 普通包 | `SetBuildFunc` 做 overlay + collect + 外部工具生成分区镜像，不新增专用分区 API |
| 固件 | 普通包 | 收集分区具名输出镜像文件 → 合成固件，完全用户可控 |
| 依赖产物路径 | `AddNamedOutput` + `UseTargetOutput` | 一步绑定目标依赖、增量输入与真实产物路径（支持跨单元 `@<unit>:<pkg>:<target>`） |
| 文件操作 | `api.CopyFile` / `api.CopyDir` | 属于 `pkg/api` 包，`build.go` 脚本可直接 import |
| autoWire | autoWireRequireDeps（v2 已移除） | v2 中移除，每个目标必须显式 `AddDeps` / `UseRequires` / `UseTargetOutput` |
| 外部暂存库 | `StagingDir()` + `AddProvidedLibs` / `SetPrebuilt` | 第三方构建产物暂存到 `StagingDir()`（远程包 `install/` 或本地 `BuildDir()/staging`，可由 `SetStagingDir` 覆盖）并向下游暴露 |
