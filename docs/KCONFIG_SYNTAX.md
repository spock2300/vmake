# Kconfig 文件语法与求值参考

本文覆盖 VMake 固件与内核流程涉及的三类 Kconfig 文件，以及内置解析器（`pkg/kconfig`）与外部 `menuconfig`/preset 双模式的语法、求值与读写边界。

| 文件 | 角色 | 产生方 |
|------|------|--------|
| `Kconfig`、`Kconfig.*` | 符号、菜单、依赖与默认值定义 | 源码树（Linux / U-Boot / BusyBox / RTOS 等） |
| `configs/*_defconfig` | 最小预设片段（仅写偏离默认值的符号） | 源码树或 `make savedefconfig` |
| `.config`（`SetConfigPath`） | 求值落盘结果，一行一个符号 | 内置解析：`pkg/kconfig`；外部模式：`make <preset>` / `menuconfig` |

VMake 支持两种共用同一份 `configs/*.json` `kconfig` 文本存储的驱动方式（架构决议见 [ADR-0003](adr/0003-kconfig-pipeline.md)）：

- **内置解析（推荐，`SetRoot(dir)`）**：`pkg/kconfig` 直接解析求值 Linux 家族 Kconfig 树（支持 `tristate`/`modules`、`$(...)` 展开、`imply`/`visible if`/`rsource` 等），`vmake config` 原生渲染菜单，构建期向 `OnBuild` 注入纯数据 `KConfigResult`，无需外部 `make`。
- **外部 preset / menuconfig（未设 `SetRoot`）**：`ActionContext.EnsureConfig` 执行所选工具链的 `make <preset>`，交互界面调用 `make menuconfig` 或 `SetMenuconfigCmd`，VMake 负责按单元合并恢复并应用 `SetKConfigPatches` 行补丁。

---

## 1. 词法与 `$(...)` 展开

Kconfig 是面向行的大小写敏感语言，没有反斜杠续行符：

- **关键字与符号**：语句关键字位于行首（忽略前导空白）；符号名为 `[A-Za-z0-9_]+`（Kconfig 定义中写 `NET`，`.config` 与 C 宏中加前缀 `CONFIG_NET`）。
- **字符串与注释**：支持 `"..."` 与 `'...'`，`\` 仅转义紧跟的单个字符（`\"`、`\'`、`\\`）。未加引号的 `#` 到行尾为注释，但 `help` 文本块内部的 `#` 属于正文。
- **`$(NAME)` 与 `$(shell,...)` 展开**：
  - Kconfig 文件内可通过 `NAME := 值` 或 `NAME += 值` 定义前端变量。
  - `$(VAR)` 先查 `SetEnv` 显式键值，再只读回退宿主进程环境变量。
  - `$(shell,...)` **默认禁用**：仅在条目显式调用 `SetAllowShell(true)` 时启用，默认单次超时 30 秒（`SetShellTimeout(d)`）。子进程仅继承宿主最小运行键（`PATH`/`HOME`/`TMPDIR`/`TEMP`/`TMP`，Windows 另含 `SYSTEMROOT`/`COMSPEC`）及 `SetEnv` 显式键，绝不泄露其他宿主环境变量；非零退出、超时或缺少 POSIX `sh` 直接返回带 `file:line` 的错误且不缓存失败结果。

---

## 2. 语句

| 语句 | 语法与结束边界 | 语义 |
|------|----------------|------|
| `mainmenu "标题"` | 单行 | 配置标题（同时写入 `.config` 头部注释第三行） |
| `config SYM` / `menuconfig SYM` | 至下一条语句 | 定义符号（可多处重复定义合并属性，但类型须一致且 `prompt` 最多一次；无 `prompt` 为不可见符号；`menuconfig` 提示前端折叠依赖该符号的子项） |
| `menu "标题"` … `endmenu` | 块 | 菜单分组（仅支持 `depends on` 与 `visible if`；块内所有条目继承菜单的 `depends on`） |
| `choice` … `endchoice` | 块 | 互斥单选组，成员为 `config` 条目，`default SYM` 指定默认成员 |
| `if EXPR` … `endif` | 块 | 等价于向块内所有条目追加 `depends on EXPR` |
| `comment "文本"` | 至下一条语句 | 仅展示于菜单与 `.config` 注释，支持 `depends on`，不产生符号 |
| `source` / `rsource` / `osource` / `orsource` | 单行 | 包含其他文件：`source`/`osource` 相对 `SetRoot` 根目录，`rsource`/`orsource` 相对当前文件目录；`o*` 缺失时静默跳过 |
| `NAME := 值` / `NAME += 值` | 单行 | 前端局部变量赋值，不写入 `.config` |

**`source` 安全边界**：初始 `<Repo>/Kconfig` 与所有包含路径（含通配展开结果及符号链接解析后的真实路径）必须严格位于规范化的 `SetRoot` 根目录内；拒绝绝对路径、Windows 盘符、反斜杠、控制字符、越界 `..`、符号链接逃逸及包含环（嵌套深度上限 64，解析文件总数上限 10000）。

---

## 3. 符号类型

每个符号必须有且仅有一个类型（`bool "提示"` 等价于 `bool` + `prompt "提示"`）：

| 类型 | 取值域 | `.config` 落盘形式 | 说明 |
|------|--------|-------------------|------|
| `bool` | `y` / `n` | `CONFIG_X=y` 或 `# CONFIG_X is not set` | 不可取 `m` |
| `tristate` | `y` / `m` / `n` | 同上，另可 `CONFIG_X=m` | 仅当存在带 `modules` 属性的符号且其值为 `y`/`m` 时 `m` 生效，否则归一为 `y` |
| `string` | 字符串 | `CONFIG_X="text"` | 必须带双引号，内部 `"` 与 `\` 转义 |
| `int` | 十进制整数 | `CONFIG_X=123` | 支持负号，禁止非零前导 `0`，可用 `range` 约束 |
| `hex` | 十六进制整数 | `CONFIG_X=0x1f` | 读取时 `0x` 可省，写出时统一带 `0x`，可用 `range` 约束 |

类型简写 `def_bool <expr> [if <expr>]` 与 `def_tristate <expr> [if <expr>]` 等价于同时声明类型与一条 `default`（最新上游实现另有 `def_string`/`def_int`/`def_hex`）。

---

## 4. 属性

`prompt`、`default`、`depends on`、`select`、`imply`、`range` 均支持尾随 `if EXPR`（仅约束该条属性自身）：

- **`prompt "文本" [if EXPR]`**：菜单显示名（每符号最多一条；无 `prompt` 的符号无法被用户或 `.config` 直接赋值）。
- **`default <expr> [if EXPR]`**：无有效显式值时按声明顺序取**第一条 `if` 成立**的 `default`（即使该条值为 `n`，也不再继续匹配后续 `default`）。
- **`depends on <expr> [if EXPR]`**：多条按 `&&` 合并，同时约束可见性与 `default`；依赖为 `n` 时 `.config` 中的显式赋值被忽略。
- **`select <sym> [if EXPR]`**：强反向依赖（仅限 `bool`/`tristate`），无视目标符号自身的 `depends on` 将其值下限抬升至当前符号值（若目标依赖未满足则产生 `unmet direct dependencies` 警告；只应对无 `prompt` 辅助符号使用）。
- **`imply <sym> [if EXPR]`**：弱反向依赖，仅抬升目标符号默认值，仍受目标自身 `depends on` 与显式赋值约束。
- **`range <min> <max> [if EXPR]`**：限制 `int`/`hex` 范围（边界可为符号），越界值夹逼至最近边界。
- **`visible if <expr>`**：仅用于 `menu`，隐藏菜单显示但不禁用块内符号求值。
- **`help`**：以首行缩进为基准的帮助文本块，遇到更浅缩进的非空行结束。
- **`modules` / `transitional` / `optional`**：`modules` 标记全局模块开关符号（旧内核 `≤5.10` 写作 `option modules`）；`transitional` 参与求值但不写出新 `.config`；`choice` 的 `optional`（`≤6.7`）允许全不选。

---

## 5. 表达式与求值语义

### 5.1 运算符优先级（由低到高，依 `parser.y`）

1. `||`（取较大三值）
2. `&&`（取较小三值）
3. `=`、`!=`
4. `<`、`>`、`<=`、`>=`（含字符串时按字典序，`int`/`hex` 按数值）
5. `!`（`y` 与 `n` 互换，`m` 不变；即 `!A && B` 解析为 `(!A) && B`）
6. `(...)`

三值映射 `n=0`、`m=1`、`y=2`；单独引用的非 `bool`/`tristate` 符号在布尔上下文中求值为 `n`；表达式结果非 `n`（`m` 或 `y`）即为成立/可见。

### 5.2 求值顺序

1. **可见性**：所有继承与自身 `depends on` 的 `&&` 结果，且至少一条 `prompt` 的 `if` 条件非 `n`（无 `prompt` 恒不可见）。
2. **`bool`/`tristate` 取值**：可见且有 `.config` 显式值时取 `min(显式值, 可见性)`；否则取首条命中 `default`（叠加 `imply`）；随后与所有指向它的 `select` 下限取 `max`；无有效 `MODULES` 时 `m` 归一为 `y`。
3. **`string`/`int`/`hex` 取值**：可见且有显式值时取显式值（经 `range` 夹逼），否则取首条命中 `default`，仍无则取 `""` / `0` / `0x0`。
4. **不动点与环检测**：依赖图反复求值至稳定；`depends on` / `select` 成环直接报 `recursive dependency detected`。不可见符号虽忽略 `.config` 输入赋值，但求值结果非 `n` 时仍会写出到 `.config`。

---

## 6. `.config`、`defconfig` 与 `autoconf.h`

- **`.config` 读写**：同一符号重复出现时后者覆盖前者；未知符号产生 `unknown symbol` 警告并丢弃；非注释、非空且不以 `<PREFIX>` 开头的行报 `unexpected data` 警告；输入接受 `CONFIG_X=n`，写出统一使用 `# CONFIG_X is not set`。
- **`defconfig` 片段**：仅保存偏离 Kconfig 默认值的符号，切勿把当前默认值全量固化进 `defconfig`。
- **`autoconf.h` 映射**：`CONFIG_X=y` → `#define CONFIG_X 1`；`CONFIG_X=m` → `#define CONFIG_X_MODULE 1`；`# CONFIG_X is not set` → 不定义（注：仓库内 `test_linux/17_firmware/scripts/gen-autoconf.sh` 测试脚本将其写为 `0`，仅代表该 fixture 自定义脚本行为）；`string`/`int`/`hex` 原样输出字面量（`hex` 补齐 `0x`）。

---

## 7. VMake Kconfig 契约与生命周期边界

在 `OnConfig` 中通过 `ctx.KConfig(name)` 声明包内唯一的 `*api.KConfigEntry`（完整方法签名以内置 `vmake` 技能 `references/api.md` 为准）：

1. **路径与构建键隔离**：
   - `SetConfigPath(path)` 必须为 Kconfig 源码目录（`SourceDir()` 或 `SetSrcDir(dir)`）内的相对路径（默认 `.config`），严格拒绝绝对路径、`..`、反斜杠、控制字符及解析符号链接后逃出源码目录的目标。非默认路径自动向外部命令注入 `KCONFIG_CONFIG`。
   - 默认源码树内 `.config` 与 `selected_preset` 不进入 `BuildKey`（由外部 Make 自管增量）；调用 `SetBuildConfigPath(rel)` 将配置文件放入 `BuildDir()` 后，其相对路径、`SetSrcDir` 与有效配置输入一并纳入该包及消费方的 `BuildKey`。
2. **构建前恢复（`restoreKConfigFiles`）与 `EnsureConfig`**：
   - 构建前按规范化目标文件路径合并所有活动单元的配置要求（多单元指向同一文件时预设名或文本及补丁必须一致，否则报错）：未配置或仅含普通选项时不触碰磁盘 `.config`；有保存的 `kconfig` 文本时先应用 `SetKConfigPatches`，**仅当最终文本与磁盘不一致时才写回**（保留 mtime 避免误触发外部全量重编）。
   - 仅指定 `selected_preset`（或 `SetDefaultPreset`）时由 `ActionContext.EnsureConfig(srcDir)` 在本次构建首次调用时执行所选工具链的 `make <preset>` 并应用 `SetKConfigPatches`（生成后返回 `true`，已恢复或已生成返回 `false`，缺预设或命令失败直接中止当前目标）。
3. **`SetKConfigPatches` 行替换限制**：按 key 字典序匹配单行（key 含 `=` 时匹配以此为前缀的行；不含 `=` 时匹配 `key + "="` 开头的行），整行替换为 value（禁止含换行）。因两条规则均不匹配 `# CONFIG_X is not set`，**行补丁无法开启处于关闭状态的符号**；开启符号须通过内置解析、`kconfig` 文本或修改 preset 完成。
4. **内置解析流水线（`SetRoot(dir)`）**：
   - 构建期在 `OnBuild` 前按 `恢复后的文件 → profile kconfig 文本 → SetSeed(fn)`（`SetSeed` 在 `RecipeDir()` 下仅当无 profile 文本时调用一次）读取输入，完成求值后依次应用 `SetForcedValues`（无视上游 `if` 可见性钉住构建策略符号）与 `OnRenderText`，并将 `api.KConfigResult{Values, Types, Config, Autoconf, Warnings}` 绑定到 `ctx.KConfigResult(name)` 供 `WriteBuildFile` 写出头文件。
   - `SetHiddenSymbols` 仅从 `vmake config` 菜单树隐藏指定符号，不影响求值。
5. **外部 `menuconfig` 崩溃保护**：TUI 启动外部编辑器前在工程锁内写入 `.vmake/_kconfig/edit.json`（含原文件 SHA-256 与 Base64），结束后采集结果并恢复原工作树文件；若强杀留下 `edit.json`，后续命令拒绝自动覆盖，须按 [ARCHITECTURE.md](ARCHITECTURE.md) 核对摘要手工恢复后再删除该记录。

---

## 8. 最小示例与常见故障排查

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.KConfig("kernel").
        SetRoot("kconfig").
        SetSeed(func() string { return "CONFIG_NET=y\n" }).
        SetForcedValues(map[string]string{"MODULES": "n"})
})

p.OnBuild(func(ctx *api.BuildContext) {
    res := ctx.KConfigResult("kernel")
    ctx.WriteBuildFile("generated/autoconf.h", res.Autoconf)
    ctx.Target("kern").
        SetKind(api.TargetStatic).
        AddFiles("src/*.c").
        AddPublicIncludes(ctx.BuildPath("generated"))
})
```

| 现象 | 根因与处理 |
|------|------------|
| 写入 `.config` 的 `CONFIG_A=y` 求值后仍为 `n` | `A` 的 `depends on` 未满足或 `A` 无 `prompt`（不可见符号只接受 `default`/`select`/`imply`） |
| `SetKConfigPatches` 未把 `# CONFIG_X is not set` 改为 `=y` | 行补丁仅匹配 `KEY=` 前缀行；改用内置 `SetForcedValues`、`SetSeed`、preset 或保存 `kconfig` 文本 |
| `Kconfig $(shell,...) is disabled by default` | 确需执行外部脚本时在 `KConfigEntry` 上显式声明 `SetAllowShell(true)` |
| `Kconfig path ... escapes` / `SetConfigPath` 报错 | 包含文件、`.config` 或符号链接目标越出源码根目录；保持相对路径与软链目标均在根内 |
| `has unmet direct dependencies` / `recursive dependency` | `select` 绕过了被选符号的 `depends on`，或 `depends on`/`select` 形成闭环；改用 `depends on` 并拆环 |

## 9. 参考

- Linux 内核源码参考：`Documentation/kbuild/kconfig-language.rst`、`scripts/kconfig/{parser.y,lexer.l,confdata.c,symbol.c}`
- 仓库内文档与示例：[ARCHITECTURE.md](ARCHITECTURE.md)、[ADR-0003](adr/0003-kconfig-pipeline.md)、`test_linux/17_firmware/{linux,uboot}/Kconfig`
