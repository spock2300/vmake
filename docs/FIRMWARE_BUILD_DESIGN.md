# VMake 嵌入式固件构建扩展设计

## 概述

扩展 vmake 从应用编译工具升级为能构建完整嵌入式 Linux/RTOS 固件的工具。

**核心原则：一切皆包，一切皆依赖。**

uboot、kernel、busybox、app、分区、firmware 都是包。它们遵循完全相同的四阶段生命周期（OnRequire → OnConfig → OnBuild → OnInstall），只是每个阶段的实现不同。另有 `OnPackage` 单槽回调，在 `Main` 返回后、本包 `OnRequire` 执行前运行一次；`OnClean` 在清理时执行。vmake 通过依赖图自动确定拓扑序，从最底层的工具链组件到最终的固件镜像，逐层构建。

**设计思路：**
1. **KConfig 管理** — `vmake config` 嵌套管理 U-Boot/Kernel/Busybox 的 `.config`，统一的预设和 menuconfig 流程
2. **依赖驱动构建** — 包与包之间只有依赖关系，BuildFunc 只关心自己的事，从 `pkg.Deps()` 和 `DepOutput()` 获取依赖产物
3. **分区即包** — rootfs、boot、data 等分区只是 BuildFunc 做目录合成 + 调用外部工具生成分区镜像的普通包，没有特殊 API
4. **固件即包** — firmware 只是依赖各分区镜像文件的最后一个包

---

## 1. 统一构建模式

### 1.1 包的四阶段生命周期

每个包都遵循相同的四阶段生命周期：

```
OnRequire → OnConfig → OnBuild → OnInstall
```

`OnPackage` 不是第五个构建阶段：它是在 `Main` 返回后、本包 `OnRequire` 发现依赖之前执行一次的单槽回调（每包只能注册一个），用于设置 `SetGit`、`SetKConfig` 等包级元数据。

可选的清理阶段：

```
OnClean（vmake clean 时执行，用于自定义清理逻辑如 make clean）
```

| 阶段 | 职责 | 常见操作 |
|------|------|----------|
| **OnPackage** | 包级元数据 | `SetGit(...)`、`SetKConfig(...)` |
| **OnRequire** | 声明依赖 | `AddRequires("busybox", "myapp")` |
| **OnConfig** | 声明配置项 | `Option("debug")`、`KConfig("busybox")` |
| **OnBuild** | 定义构建目标 | `Target("xxx").SetKind(...)` + `SetBuildFunc(...)` |
| **OnInstall** | 声明安装项 | `AddInstalls("_install/bin", "bin")` |
| **OnClean** | 自定义清理 | `ctx.RunIn(ctx.SrcDir(), "make", "clean")` |

### 1.2 包类型对比

所有包都遵循同一个模式，差异仅在于每个阶段的具体实现：

| 包 | OnRequire | OnConfig | OnBuild | BuildFunc 做什么 |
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

BuildFunc 中访问依赖产物有两种方式：

**有 InstallDir 的包**（`pkg.Deps()` 自动填充）：

`populateDepsFromGraph` 填充目标依赖边展开后的包（`AddDeps("pkg")`/`AddDeps("pkg:*")` 会展开为该包的 target 及其传递包依赖），且只保留 `InstallDir` 非空的包。本地包没有 `InstallDir`，因此实际可见的通常是远程包的构建暂存安装目录。没有 `InstallDir` 的包会被跳过。

```go
for _, dep := range pkg.Deps() {
    dep.InstallDir  // 完整安装目录（远程包的 out/.../install）
    dep.BinDir      // <InstallDir>/bin；vmake 的 target 自动发布不会写入这里
    dep.LibDir      // 通常为 <InstallDir>/lib（存在 lib64 时为 lib64）
}
```

构建阶段的自动发布把所有非 Void/Object、非测试 target 的产物复制到 `<InstallDir>/lib`（包括可执行文件），不会写入 `<InstallDir>/bin`；只有执行 `vmake build --install` 时，安装器才按 target 类型写入所选 prefix 的 `bin/`、`lib/` 等目录。依赖的可执行文件应通过 `DepOutput`/`DepBuildDir` 获取，或由该包自己的构建/安装步骤显式放入 `bin/`。

**无 InstallDir 的包**（闭包捕获 `DepOutput` / `DepBuildDir`）：

TargetVoid 目标没有自动安装产物，通过 `DepOutput` 获取产物路径或 `DepBuildDir` 获取 BuildDir：

```go
p.OnBuild(func(ctx *api.BuildContext) {
    appBin := ctx.DepOutput("myapp:myapp")
    busyboxBuildDir := ctx.DepBuildDir("busybox:busybox")
    ctx.Target("rootfs").
        SetKind(api.TargetVoid).
        AddDeps("myapp:myapp", "busybox:busybox").
        SetBuildFunc(func(pkg *api.Package) error {
            // appBin, busyboxBuildDir 通过闭包传入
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
    "u-boot": {
      "version": "2024.01",
      "selected_preset": "sandbox_defconfig",
      "kconfig": "# CONFIG_LOCALVERSION_AUTO is not set\nCONFIG_SYS_TEXT_BASE=0x00200000\nCONFIG_CMD_BOOTM=y\nCONFIG_BOOTDELAY=3\n..."
    },
    "linux": {
      "version": "6.6",
      "selected_preset": "x86_64_defconfig",
      "kconfig": "#\n# Automatically generated file; DO NOT EDIT.\n# Linux/x86 6.6.0 Kernel Configuration\n#\nCONFIG_EXT4_FS=y\nCONFIG_NETFILTER=y\n..."
    },
    "busybox": {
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
| menuconfig 后 | 源码目录 `.config` → config.json kconfig |
| 切换 preset | TUI 保存时更新 `selected_preset` 并清空 kconfig；下次构建删除旧 `.config`，由 `make <presetName>` 重新生成（不回写 config.json） |

---

## 3. KConfig 管理

Kconfig 源文件与 `.config` 的语法参考见 [KCONFIG_SYNTAX.md](KCONFIG_SYNTAX.md)。

`KConfigEntry` 支持可选的配置树（`SetTree` + `OnEval`/`OnRender`/`OnLoad`）：声明后 `vmake config` 内置 TUI 直接渲染，保存结果进入配置文件的 `kconfig` 字段，构建前仍走 `restoreKConfigFiles`。

### 3.1 新增类型

```go
type KConfigEntry struct {
    name           string
    description    string
    configPath     string
    srcDir         string
    menuconfigCmd  string
    menuconfigArgs []string
    presets        []string
    defaultPreset  string
    selectedPreset string
    patchValues    map[string]string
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
func (k *KConfigEntry) SetConfigPath(path string) *KConfigEntry
func (k *KConfigEntry) SetSrcDir(dir string) *KConfigEntry
func (k *KConfigEntry) SetMenuconfigCmd(program string, args ...string) *KConfigEntry
func (k *KConfigEntry) Name() string
func (k *KConfigEntry) Description() string
func (k *KConfigEntry) ConfigPath() string
func (k *KConfigEntry) SrcDir() string
func (k *KConfigEntry) MenuconfigCmd() string
func (k *KConfigEntry) MenuconfigArgs() []string
func (k *KConfigEntry) Presets() []string
func (k *KConfigEntry) DefaultPreset() string
func (k *KConfigEntry) SelectedPreset() string
func (k *KConfigEntry) Patches() map[string]string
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
        SetSrcDir("src").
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
func (p *Package) EnsureConfig(srcDir string) bool
```

`EnsureConfig` 检查 KConfig 配置（`ConfigPath()`，默认 `.config`）是否存在且非空，若缺失则自动生成：

1. 检查 `srcDir/<ConfigPath>` 是否存在且 `size > 0`
2. 若缺失或为空，以 `KCONFIG_CONFIG` 指向该文件执行 `make <selectedPreset>` 生成配置（默认路径不设置该变量）
3. 若包有 KConfig 条目，调用 `ApplyKConfigPatches` 应用 post-defconfig 补丁
4. 返回 `bool`：`true` 表示刚生成了配置，`false` 表示已存在

返回值只表示本次是否生成配置，不表示成功/失败：需要生成但缺少预设、`make` 失败或补丁应用失败都会通过 `fatalScript` 中止脚本，不会返回 `false`。若配置已存在且非空，则直接返回 `false`，不会要求预设。

导入 `path/filepath` 后，在 BuildFunc 中使用；KBuild 的 guarded reset 保留 Makefile 对编译 flags 的控制：

```go
srcDir := pkg.SourceDir()
pkg.EnsureConfig(srcDir)
const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
if err := pkg.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags); err != nil {
    return err
}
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
- **restoreKConfigFiles**：仅在 config.json 的 kconfig 内容与磁盘 `.config` 不同、写入后应用；内容已一致时直接跳过，因此只修改 `SetKConfigPatches` 不会让已有配置重新应用补丁
- **TUI ensureConfigCmd**：仅在 `.config` 不存在/为空时生成后应用；已有非空 `.config` 会直接进入 menuconfig，不重新应用补丁

已有配置需要删除 `.config`，或清空 config.json 中该包的 kconfig（preset 切换路径）后重新生成，才会采用新的补丁值。底层实现为 `api.ApplyKConfigPatches(configPath, patches)`，对 `.config` 文件做字符串替换。

---

## 3.7 外部增量构建

默认情况下，本地和远程包的 `TargetVoid` 回调在每个构建会话执行一次（若同时通过 `AddInputs` 和 `AddOutputs` 声明了输入与输出，则在产物完整且输入未变化时跳过回调）。同步子图与主图共享会话，已完成 target 不重复执行。回调内的 Make/CMake 负责读取配置、检查依赖及增量执行；失败后下一次构建仍进入回调。所有 VMake target 串行，`-j` 作为 target 内部编译及 Make/CMake helper 的并行上限。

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
2. 若该包未运行过 menuconfig，保存时将 kconfig 清空（preset 已变更，旧配置不再有效）
3. 旧 `.config` 文件的删除延迟到下次构建：restoreKConfigFiles 检测到「有条目但 kconfig 为空」时删除 `.config`，随后由 EnsureConfig 以新 preset 重新生成

### 4.3 Run menuconfig 流程

menuconfig 采用两步执行：

**Step 1: ensureConfigCmd**
1. 检查 `.config` 是否存在且非空
2. 若不存在或为空，使用所选工具链的 make 执行 `<preset>` 生成初始配置
3. 若刚生成配置且有 `SetKConfigPatches`，应用补丁；已有非空 `.config` 直接跳过本步骤

**Step 2: runMenuconfigCmd**
1. 在源码目录执行 `MenuconfigCmd()` 程序与 `MenuconfigArgs()` 参数（默认使用所选工具链的 `make menuconfig`），不拆分包含空格的程序路径或参数
2. 用户退出后读取修改后的 `.config`
3. 编码为 JSON 字符串 → 更新 config.json

---

## 5. 交叉编译与 BuildDir

### 5.1 BuildDir 与 SourceDir 的关系

vmake 的 `Package` 有三个目录：`SourceDir`（源码目录）、`BuildDir`（构建目录）、`InstallDir`（安装目录）。

对于不同类型的包，BuildDir 的设置不同：

| 包类型 | BuildDir | 原因 |
|--------|----------|------|
| 本地包 | `<SourceDir>/build/<keyDir>/` | 与源码分离；key 含工具链+模式+选项+全局 flags/commit |
| 远程包 | `<项目>/.vmake_deps/out/<canonical-key>/<keyDir>/build/` | 项目内工作树；`canonical-key` 是包/容器规范 ID 的路径投影（native 成员为 `<repo>/<mod>__<member>`）。InstallDir 为同级 `install/` |

其中 `keyDir` 是完整构建键的前 16 位（`build.KeyDir`），键本身由 `build.BuildKeyE(toolchain, modeAxes, options, extra)` 生成。远程包的 `extra` 包含版本、commit、全局 flags 哈希和补丁哈希；本地包的 `extra` 只包含已物化源码 commit 和全局 flags 哈希，版本与补丁哈希不进入本地键（`pkg/pipeline/keys.go`）。构建脚本文本不进入 `BuildKey`（编译/链接命令、include/define 与文件列表由动作签名捕获，仅修改注释不会轮换 `BuildDir`）。因此远程包在不同工具链/构建轴/选项/版本/补丁下隔离；本地 `SetGit` 包的版本变化会通过 commit 改变键，补丁变化只重置工作树并复用同一构建目录；普通本地包没有版本/工作树物化，补丁直接作用在包目录。

### 5.2 交叉编译环境变量

vmake 的 `Toolchain` 结构已提供 `TargetTriple`（目标三元组）和 `Prefix`（编译器前缀）字段。`Toolchain.Env()` 会生成包含 `CROSS_COMPILE`、`CC`、`CXX` 等环境变量的 map。

`Package.Make()` 自动传递 `pkg.Env()`，选择已配置的 Make 工具并应用会话的 jobs 预算。它默认使用 BuildDir；源码内构建传入第二个 `-C`，目录必须是绝对路径并经 `filepath.ToSlash` 转换。

KBuild 系统（kernel/uboot/busybox）使用自己的 C/CXX/链接参数，先在最外层 Make 清除 VMake 注入的这些 flags，同时保留递归 Make 的设置。导入 `path/filepath` 后，在 BuildFunc 中调用：

```go
srcDir := pkg.SrcDir()
const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
return pkg.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags)
```

不自行计算 CPU 数或传入固定 `-j`；VMake 的会话预算统一控制 Make/CMake helper。

### 5.3 Package 执行方法说明

| 方法 | 工作目录 | 环境变量 | 失败行为 |
|------|----------|----------|----------|
| `pkg.Make(args...)` | BuildDir | 自动传递 pkg.Env() | 返回 error |
| `pkg.Run(cmd, args...)` | BuildDir | 无 | 脚本错误，由执行边界回收 |
| `pkg.RunEnv(env, cmd, args...)` | BuildDir | 指定 env map | 返回 error |
| `pkg.RunIn(dir, cmd, args...)` | 指定 dir | 无 | 脚本错误，由执行边界回收 |

> `Run()` 和 `RunIn()` 返回值为空，失败会中止脚本，由执行边界返回错误并释放资源；`Make()` 和 `RunEnv()` 返回 error，BuildFunc 中应检查返回值（或直接 `return pkg.Make(...)`）。`pkg.Run()` 固定在 BuildDir 中执行，指定其他目录使用 `RunIn()`。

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
        ctx.Target("uboot").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error {
            srcDir := pkg.SourceDir()
            pkg.EnsureConfig(srcDir)
            const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
            if err := pkg.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags); err != nil {
                return err
            }
            return pkg.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags, "DESTDIR="+filepath.ToSlash(pkg.BuildDir()), "install")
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
        ctx.Target("linux").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error {
            srcDir := pkg.SourceDir()
            pkg.EnsureConfig(srcDir)
            const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
            if err := pkg.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags); err != nil {
                return err
            }
            return pkg.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags, "DESTDIR="+filepath.ToSlash(pkg.BuildDir()), "install")
        })
    })
}
```

kernel 只创建一个 TargetVoid，BuildFunc 在源码目录完成构建。

### 6.3 busybox

```go
package main

import (
    "path/filepath"

    "github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
    p.OnPackage(func(p *api.Package) {
        p.SetGit("https://git.busybox.net/busybox")
    })

    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.KConfig("busybox").
            SetDescription("BusyBox applet configuration").
            SetSrcDir("src").
            AddPreset("defconfig").
            SetDefaultPreset("defconfig").
            SetKConfigPatches(map[string]string{
                "CONFIG_TC=y": "# CONFIG_TC is not set",
            })
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("busybox").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error {
            srcDir := pkg.SrcDir()
            pkg.EnsureConfig(srcDir)
            const ownFlags = "ifndef VMAKE_FIRMWARE_FLAGS_RESET\nundefine CFLAGS\nundefine CXXFLAGS\nundefine LDFLAGS\nexport VMAKE_FIRMWARE_FLAGS_RESET := 1\nendif"
            if err := pkg.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags); err != nil {
                return err
            }
            installDir := filepath.Join(pkg.BuildDir(), "_install")
            return pkg.Make("-C", filepath.ToSlash(srcDir), "--eval", ownFlags, "CONFIG_PREFIX="+filepath.ToSlash(installDir), "install")
        })
    })
}
```

Busybox 使用 `SetSrcDir("src")` 指定源码子目录，`SetKConfigPatches` 在 defconfig 生成后覆盖特定选项。`make CONFIG_PREFIX=<dir> install` 在 BuildDir 下生成 `_install` 目录：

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
    p.OnRequire(func(ctx *api.RequireContext) {
        ctx.AddRequires("busybox", "myapp")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        appOutput := ctx.DepOutput("myapp:myapp")
        busyboxBuildDir := ctx.DepBuildDir("busybox:busybox")

        ctx.Target("rootfs").SetKind(api.TargetVoid).
            AddDeps("busybox:busybox", "myapp:myapp").
            SetBuildFunc(func(pkg *api.Package) error {
            staging := filepath.Join(pkg.BuildDir(), "staging")
            imageFile := filepath.Join(pkg.BuildDir(), "rootfs.sqsh")
            os.RemoveAll(staging)

            api.CopyDir(filepath.Join(pkg.SourceDir(), "overlay"), staging)

            bbInstall := filepath.Join(busyboxBuildDir, "_install")
            if _, err := os.Stat(bbInstall); err == nil {
                api.CopyDirIfExists(filepath.Join(bbInstall, "bin"), filepath.Join(staging, "bin"))
                api.CopyDirIfExists(filepath.Join(bbInstall, "sbin"), filepath.Join(staging, "sbin"))
                api.CopyDirIfExists(filepath.Join(bbInstall, "usr"), filepath.Join(staging, "usr"))
            }

            if appOutput != "" {
                os.MkdirAll(filepath.Join(staging, "usr", "bin"), 0755)
                api.CopyFile(appOutput, filepath.Join(staging, "usr", "bin", filepath.Base(appOutput)))
            }

            os.Remove(imageFile)
            return pkg.Run("mksquashfs", staging, imageFile, "-noappend")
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

BuildFunc 先复制 overlay，再收集依赖产物覆盖写入，最后调用外部工具（如 `mksquashfs`）将 staging 目录打包为分区镜像文件。依赖产物优先级高于 overlay 同名文件。

> 文件操作使用 `pkg/api/copy.go` 提供的 `api.CopyFile`、`api.CopyDir`、`api.CopyDirIfExists`，这些函数属于 `api` 包，build.go 插件可以直接 import 使用。

### 6.6 固件包（firmware）

firmware 只是依赖各分区的最后一个包，BuildFunc 收集各分区镜像文件合成最终固件：

```go
package main

import (
    "fmt"
    "os"
    "path/filepath"

    "github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
    p.OnRequire(func(ctx *api.RequireContext) {
        ctx.AddRequires("uboot", "linux", "rootfs", "app")
    })

    p.OnBuild(func(ctx *api.BuildContext) {
        ubootBuildDir := ctx.DepBuildDir("uboot:uboot")
        linuxBuildDir := ctx.DepBuildDir("linux:linux")
        rootfsBuildDir := ctx.DepBuildDir("rootfs:rootfs")
        appBuildDir := ctx.DepBuildDir("app:app")

        ctx.Target("firmware").SetKind(api.TargetVoid).
            AddDeps("uboot:uboot", "linux:linux", "rootfs:rootfs", "app:app").
            SetBuildFunc(func(pkg *api.Package) error {
            ubootBin := filepath.Join(ubootBuildDir, "u-boot.bin")
            zImage := filepath.Join(linuxBuildDir, "zImage")
            rootfsImg := filepath.Join(rootfsBuildDir, "rootfs.sqsh")
            appImg := filepath.Join(appBuildDir, "app.sqsh")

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

            return packImage(layout, filepath.Join(pkg.BuildDir(), "firmware.img"))
        })
    })
}
```

> firmware 的 BuildFunc 使用 `ctx.DepBuildDir()` 获取各依赖包的 BuildDir，再拼接分区镜像文件名。`DepBuildDir` 等效于 `filepath.Dir(DepOutput(...))`，是推荐 API。

---

## 7. 分区镜像路径约定

获取依赖包 BuildDir 的推荐方式是 `ctx.DepBuildDir("<pkg>:<target>")`：

```go
busyboxBuildDir := ctx.DepBuildDir("busybox:busybox")
```

路径关系：

```
DepBuildDir("busybox:busybox")  = <SourceDir>/build/<keyDir>/       (本地包；SetGit 时源码位于 <SourceDir>/src/)
                                    └── _install/     (make install 产物)

DepBuildDir("rootfs:rootfs")    = <SourceDir>/build/<keyDir>/
                                    ├── staging/      (中间目录)
                                    └── rootfs.sqsh   (分区镜像)

远程包 BuildDir                 = <项目>/.vmake_deps/out/<canonical-key>/<keyDir>/build/
                                    (owner 为根父包；普通包 member 为空字符串)
```

> `DepBuildDir(depRef)` 内部实现为 `filepath.Dir(ctx.DepOutput(depRef))`。TargetVoid 没有实际产物文件，`DepOutput` 返回的路径指向 `<BuildDir>/<targetName>`，该文件不存在但路径有效。下游包通过 `DepBuildDir` 获取 BuildDir，再按约定拼接文件名。

---

## 8. 构建流程

```
vmake build
│
├── Phase 0: 加载配置
│   └── 读取 config.json（含 kconfig 字符串）
│
├── Phase 1: OnRequire → 解析依赖图
│   │
│   │   myapp ──┐
│   │   busybox ─┤
│   │            ├── rootfs ──┐
│   │   linux ──┤             ├── firmware
│   │            ├── boot ────┘
│   │   uboot ──────────────────┘
│   │
│
├── Phase 2a: OnConfig → 收集 Options + KConfig 条目 → 运行 OnApply 回调
│   └── KConfig 条目注册完毕，但尚未恢复 .config
│
├── Phase 2b: FilterDeps → 使用已解析的包级配置重新执行 OnRequire，替换节点依赖，
│              BFS 收集实际需要的包（移除未选中的条件依赖）
│
├── FilterDeps 之后：物化远程包源码 → 写入 .vmake/vmake.lock → 应用补丁
│
├── Phase 2.5: 恢复 .config（FilterDeps 之后、OnBuild 之前）
│   └── 对每个有 kconfig 的包，按拓扑序调用 restoreKConfigFiles：
│       ├── config.json 无该包条目 → 跳过（不删除 .config）
│       ├── config.json 有条目但 kconfig 为空（preset 切换）→ 删除 .config
│       ├── config.json 有 kconfig 内容但与磁盘一致 → 跳过（避免 mtime 变化导致缓存失效）
│       └── config.json 有 kconfig 内容且与磁盘不同 → 写入 .config + ApplyKConfigPatches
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

`OnRequire`/`AddRequires` 仅声明依赖关系，**不会**自动创建构建图的边。目标必须通过 `AddDeps` 显式声明构建依赖（支持 `"pkg:target"` 指定 target、`"pkg:*"` 通配所有 target），否则拓扑排序不会产生正确的构建顺序。

v1 中曾提供 `autoWireRequireDeps()` 自动将 `AddRequires` 声明的依赖补全到未显式 `AddDeps` 的目标上。该机制在 v2 中被移除，每个目标必须显式声明构建图边。

迁移方法：运行 `vmake doctor` 检测仍依赖自动补全的 build.go（`AddRequires` 而目标无 `AddDeps`），确保每个需要依赖其他包的目标都显式调用 `AddDeps`。

---

## 10. 完整目录结构

```
my-firmware/
├── .vmake/
│   └── config.json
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
│   │   ├── src/                  (SetGit 时源码工作树为 .vmake_deps/src/local/uboot/src，ctx.SourceDir() 直接指向它)
│   │   │   └── ...
│   │   └── build.go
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
| **1** | `Package.Make()` 交叉编译扩展：自动传递 `pkg.Env()` | 已完成 |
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
| 交叉编译 | Make() 自动传递 Env() | 不改变 BuildFunc 使用方式，`pkg.Make()` 自动携带 CROSS_COMPILE |
| BuildDir | 与 SourceDir 分离 | 本地包 `<SourceDir>/build/<keyDir>/`，远程包 `<项目>/.vmake_deps/out/<canonical-key>/<keyDir>/build/`；`pkg link` 只改变 SourceDir，产物仍在 `.vmake_deps/out/` |
| 本地源码 link | `pkg link` | 使用本地 git 工作树，忽略版本/tag/约束；link 时删除该包物化 `src`/`state.json`，保留输出与 native 子包第三方源码；unlink 后下一次构建重新物化 |
| 外部增量构建 | TargetVoid + Make/CMake | 每会话进入一次回调，由外部工具检查配置、依赖和产物 |
| 分区 | 普通包 | BuildFunc 做 overlay + collect + 外部工具生成分区镜像，不新增 API |
| 固件 | 普通包 | 收集分区镜像文件 → 合成固件，完全用户可控 |
| 依赖产物路径 | DepBuildDir | 封装 `filepath.Dir(DepOutput(...))`，推荐 API |
| 文件操作 | api.CopyFile/CopyDir | 属于 pkg/api 包，build.go 插件可直接 import |
| autoWire | autoWireRequireDeps（v2 已移除） | v2 中移除，每个目标必须显式 AddDeps |
| pkg.Deps() | 目标依赖边展开后的包（含传递包依赖）且 InstallDir 非空 | 由 `populateDepsFromGraph` 填充；本地包无 InstallDir，实际主要是远程包的 staging |
