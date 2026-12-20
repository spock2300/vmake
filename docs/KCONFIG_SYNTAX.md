# Kconfig 文件语法参考

本文覆盖 vmake 固件流程涉及的两种 "Kconfig 文件"：

| 文件 | 角色 | 谁产生 |
|------|------|--------|
| `Kconfig`、`Kconfig.*` | 符号、菜单、依赖、默认值的**定义** | 固件源码树（内核 / U-Boot / BusyBox 等） |
| `configs/*_defconfig` | **预设片段**：只写与默认值不同的符号 | 固件源码树，或 `make savedefconfig` |
| `.config`（`KConfigEntry.ConfigPath()`） | 定义求值后的**结果**，一行一个符号 | 内置解析：vmake；外部模式：项目的 `make <preset>` / `make menuconfig` |

vmake 支持两种驱动方式：

- **内置解析（推荐）**：`OnConfig` 里用 `SetRoot` 声明 Kconfig 入口目录，vmake 的 `pkg/kconfig` 解析并求值整棵树，`vmake config` 直接渲染菜单，构建时把 `KConfigResult` 交给脚本。`make defconfig` / `make menuconfig` 不再是必需。
- **外部 menuconfig / preset**：不调用 `SetRoot` 时保持原行为，`EnsureConfig` 执行 `make <preset>`，TUI 执行 `make menuconfig` 或 `SetMenuconfigCmd`，vmake 只保存、恢复并按行打补丁 `.config`。

两种模式共用同一份 `.config` 文本和 profile 存储。本文的语言参考对两种模式都适用：

- 语法以**目标源码树**内置的 Kconfig 前端为准；不同版本的关键字集合有差异（见 4.14）。内置解析器实现了 Linux 家族的语言（tristate/MODULES、预处理、imply/optional/visible-if 等，见 `docs/adr/0003-kconfig-pipeline.md`）。
- 本文描述 Linux 内核（以及 U-Boot、BusyBox 等上游同源实现）的行为，用于写 `Kconfig`、写 `configs/*_defconfig`、判断某个 `.config` 值为什么没生效。
- `.vmake/` 与 `configs/*.json` 不是 Kconfig，它们是 vmake 的 JSON 配置；其中 `kconfig` 字段只是 `.config` 全文的字符串副本。

事实来源见文末 "参考"。

---

## 1. 词法

Kconfig 是**面向行**的语言：每行要么以关键字开头（一条语句），要么是上一条语句的属性行。

| 元素 | 形式 | 说明 |
|------|------|------|
| 关键字 | `config`、`menu`、`default`… | 必须出现在行首（前导空白忽略），大小写敏感 |
| 符号名 | `[A-Za-z0-9_]+` | Kconfig 中写 `NET`；`.config` 和 C 代码中写 `CONFIG_NET` |
| 字符串 | `"..."` 或 `'...'` | 引号内任意字符；`\` 转义下一个字符（`\"`、`\'`、`\\`） |
| 常量 | 数字、引号字符串 | 只出现在表达式和 `default` / `range` 中 |
| 注释 | `#` 到行尾 | 未加引号的 `#`；`help` 文本内部的 `#` 是正文 |
| 变量 | `$(NAME)` | 由 Kconfig 前端环境展开（见 1.3） |
| 续行 | 无 | Kconfig 没有续行符；`help` 文本靠缩进界定 |

缩进不影响语法（`help` 文本除外），上游风格是 Tab 缩进。

### 1.1 注释

```kconfig
# 整行注释
config NET          # 行尾注释同样有效
	bool "Networking"
```

`help` 文本中的 `#` 不是注释：

```kconfig
config FOO
	bool "foo"
	help
	  Set CONFIG_FOO=y in your .config
	  # 这一行是帮助文本，不是注释
```

### 1.2 字符串转义

```kconfig
config LOCALVERSION
	string "Local version"
	default "-vmake \"quoted\" \\ path"
```

`\` 只转义**紧跟的一个字符**；未转义的引号会提前结束字符串。

### 1.3 `$(NAME)` 展开

`$(NAME)` 由前端在读取时展开：

- 环境变量（内核构建中由 Make 导出 `ARCH`、`SRCARCH`、`srctree`、`CC_VERSION_TEXT` 等）
- 前端函数（内核 `scripts/Kconfig.include` 提供 `$(shell,...)`、`$(cc-option,...)`、`$(success,...)`、`$(error-if,...)` 等）

这些函数是**构建系统的扩展**，不是 Kconfig 语言本身；U-Boot、BusyBox、Buildroot 提供的函数集合各不相同。Kconfig 内的赋值语句（`NAME := 值`、`NAME += 值`）可以定义局部变量供后续 `$(NAME)` 使用。

`$(shell,...)` 默认禁用：只有条目显式调用 `SetAllowShell(true)` 才执行，错误信息会提示该入口。启用后默认超时 30 秒（可用 `SetShellTimeout(d)` 调整，`<=0` 使用默认值）；非零退出、启动失败、缺少 POSIX `sh` 或超时都会返回带 `file:line` 的错误，不缓存失败结果，成功结果才缓存。子进程 `PATH`/`HOME`/`TMPDIR`/`TEMP`/`TMP`（Windows 另含 `SYSTEMROOT`/`COMSPEC`）来自宿主，其余只包含 `SetEnv` 显式提供的键，不继承其他宿主环境变量（例如令牌/密钥）。`$(VAR)` 先读 `Inputs.Env`/`SetEnv`，再只读回退到宿主进程环境；这与 shell 子进程的环境不同。Windows 或受限宿主没有 `sh` 时应保持禁用，不要期待静默空输出。

---

## 2. 语句

| 语句 | 写法 | 结束标记 | 作用 |
|------|------|----------|------|
| `mainmenu` | `mainmenu "标题"` | 行 | 配置前端标题；同时是 `.config` 头部第三行 |
| `config` | `config SYMBOL` | 下一条语句 | 定义一个符号，后续缩进行是它的属性 |
| `menuconfig` | `menuconfig SYMBOL` | 下一条语句 | 同 `config`，额外提示前端把子项折叠为它下面的一个菜单入口 |
| `menu` | `menu "标题"` | `endmenu` | 菜单分组；块内条目**继承**菜单的依赖 |
| `choice` | `choice` | `endchoice` | 单选组；块内每个 `config` 是候选项 |
| `comment` | `comment "文本"` | 下一条语句 | 只用于展示的说明项，可带 `depends on` |
| `if` | `if EXPR` | `endif` | 把 `EXPR` 追加到块内所有条目的依赖 |
| `source` | `source "路径"` | 行 | 读入另一个 Kconfig 文件 |
| 赋值 | `NAME := 值`、`NAME += 值` | 行 | 定义前端变量，供 `$(NAME)` 使用 |

### 2.1 `config` / `menuconfig`

```kconfig
config NET_DHCP
	bool "DHCP support"
	depends on NET
	default y
	help
	  Say Y here to enable the DHCP client.
```

- 同一符号可以在多处 `config` 定义，类型必须一致，prompt 只能出现一次；属性会合并。
- 没有 prompt 的符号是**不可见符号**：无法直接修改，值只来自 `default` / `select` / `imply`（见 6.4）。
- `menuconfig` 的子项必须依赖该符号（`if M` 块或 `depends on M`），否则会显示在它外面。

### 2.2 `menu` / `endmenu`

```kconfig
menu "Device Drivers"
	depends on DRIVERS

config NET
	bool "Networking support"

endmenu
```

块内每一条的依赖都追加 `DRIVERS`；菜单不可见时整块不可见。菜单属性只有 `depends on` 和 `visible if`。

### 2.3 `choice` / `endchoice`

```kconfig
choice
	prompt "Compression"
	default GZIP

config GZIP
	bool "gzip"

config XZ
	bool "xz"

endchoice
```

一个 choice 组里最多选中一个成员；`default SYMBOL` 指定默认项。成员在 `.config` 中仍然是普通的 `CONFIG_GZIP=y` / `# CONFIG_XZ is not set`。

### 2.4 `if` / `endif`

```kconfig
config MODULES
	bool "Enable loadable module support"

if MODULES
config MODVERSIONS
	bool "Set version information on all module symbols"
endif
```

等价于给块内每条属性加 `if MODULES`。

### 2.5 `comment`

```kconfig
comment "module support disabled"
	depends on !MODULES
```

只出现在菜单和 `.config` 的 `#` 注释中，不产生符号。

### 2.6 `source`

```kconfig
source "arch/$SRCARCH/Kconfig"
```

- `source` / `osource` 的相对路径以 **Repo 根**（内置解析的 `SetRoot` 目录，等价于 `$(srctree)`）为基准；`rsource` / `orsource` 以当前文件所在目录为基准。
- 被 `source` 的文件无条件读入；是否可见由各条目的依赖决定。
- `rsource`（相对于当前文件）、`osource`（可选读入）、`orsource`（相对且可选）是 Buildroot / Zephyr 等派生实现的关键字，Linux 内核不接受。
- 初始入口 `<Repo>/Kconfig` 本身也必须是 Repo 根内文件：如果它是逃出 Repo 的 symlink，读取前会报包含错误，而不是解析外部文件。
- 这些路径必须位于 Repo 根内：拒绝绝对路径、Windows volume、反斜杠和 NUL/控制字符；`..` 不能让 clean 后的目标逃出 Repo，glob 的每个匹配也逐一校验，symlink 解析后的目标同样不得逃出 Repo，越界会报错。缺失的硬 `source` 报错，`osource`/`orsource` 缺失则忽略。
- 自引用、两文件互引、`rsource`/`osource` 环（含 symlink 别名）都会报错并给出循环链；嵌套深度上限 64，解析文件总数上限 10000，超限返回错误而不是无限递归。

### 2.7 赋值

```kconfig
MY_VERSION := 1.2
MY_FLAGS += -DDEBUG
```

只影响 Kconfig 前端变量，不写入 `.config`。

---

## 3. 符号类型

每个符号必须有且只有一个类型：

| 类型 | 取值 | `.config` 写法 | 说明 |
|------|------|----------------|------|
| `bool` | `y` / `n` | `CONFIG_X=y` 或 `# CONFIG_X is not set` | 不能取 `m` |
| `tristate` | `y` / `m` / `n` | 同上，另可 `CONFIG_X=m` | 只有存在 `modules` 符号且其值为 `y`/`m` 时 `m` 才有效，否则 `m` 归一为 `y` |
| `string` | 任意字符串 | `CONFIG_X="text"` | 必须带引号 |
| `int` | 十进制整数 | `CONFIG_X=123` | 可用 `range` 限制 |
| `hex` | 十六进制整数 | `CONFIG_X=0x1f` | 可用 `range` 限制 |

类型行可以同时给出 prompt：

```kconfig
bool "Networking support"
```

等价于：

```kconfig
bool
prompt "Networking support"
```

### 3.1 类型简写

```kconfig
def_bool <expr> [if <expr>]
def_tristate <expr> [if <expr>]
```

等价于"类型 + 一条 default"。`def_string` / `def_int` / `def_hex` 只出现在最新的 Kconfig 实现中（6.16 及更早没有），旧实现只接受 `def_bool` / `def_tristate`；写之前确认目标源码树支持。

### 3.2 类型冲突

同一符号多次定义时类型必须一致；`bool` 与 `tristate` 混用会报类型冲突，`int` / `hex` / `string` 同理。重复定义是常见写法（平台相关补充默认值），但只允许一个 prompt。

---

## 4. 属性

| 属性 | 适用对象 | 作用 |
|------|----------|------|
| 类型 + 可选 prompt | `config` / `menuconfig` / `choice` | 见第 3 节；`choice` 在 6.7 及更早接受 `bool` / `tristate`，6.12 起只接受 `bool`，最新实现固定为 `bool` |
| `prompt "文本" [if EXPR]` | `config` / `menuconfig` / `choice` | 菜单可见名称；每项最多一个 |
| `default <expr> [if EXPR]` | `config` / `menuconfig` / `choice`（符号） | 可多条；第一条 `if` 成立的生效 |
| `depends on <expr> [if EXPR]` | 全部 | 可多条，按 `&&` 合并 |
| `select <symbol> [if EXPR]` | `config` / `menuconfig` | 反向依赖：抬升被选符号的下限 |
| `imply <symbol> [if EXPR]` | `config` / `menuconfig` | 弱反向依赖：只改被指向符号的默认值 |
| `range <min> <max> [if EXPR]` | `int` / `hex` | 输入范围，`min`/`max` 可为符号 |
| `visible if <expr>` | `menu` | 只影响显示，不影响可选择性 |
| `help` | `config` / `menuconfig` / `choice` | 帮助文本，缩进决定结束 |
| `modules` | `config` / `menuconfig` | 声明 `MODULES` 符号，使 `m` 状态生效 |
| `transitional` | `config` / `menuconfig` | 配置迁移用：参与求值但不写入新 `.config`（仅最新实现，6.16 及更早没有） |
| `optional` | `choice` | 允许全不选（6.7 及更早支持；6.12 起移除） |
| `option …` | `config` / `menuconfig` | 旧写法（≤5.10），见 4.14 |

### 4.1 `prompt`

```kconfig
prompt "Networking support" if NET_SUPPORT
```

prompt 的 `if` 只限制**这一条**的可见性，与 `depends on` 不同；没有 prompt 的符号在菜单中不可见。

### 4.2 `default`

```kconfig
default y if PCI
default n
```

- 只在符号没有显式配置值（或该值被可见性屏蔽）时使用。
- 多条 default 中，**第一条 `if` 成立的生效**，即使它的值是 `n`，也不会继续尝试后面的 default：

```kconfig
config FOO
	bool "foo"
	default n if BAR    # BAR=y 时取 n
	default y           # 不会再看这一条
```

- `default` 的值可以是符号、常量或表达式。

### 4.3 `depends on`

```kconfig
depends on NET
depends on NET && !NET_FAST
depends on NET if EXPERT      # 仅在 EXPERT 时依赖 NET
```

- 多条 `depends on` 按 `&&` 合并。
- 依赖同时作用于该条目的 prompt 和 default：依赖不满足时条目不可见，`.config` 里的显式赋值也被忽略。
- `menu` / `if` 的依赖会追加到块内所有条目。

### 4.4 `select`

```kconfig
config USB_STORAGE
	bool "USB storage"
	select SCSI
```

- 把被选符号的值抬到至少当前符号的值（`m`/`y`），**不检查被选符号的依赖**。
- 只能用于 `bool` / `tristate` 符号。
- 被选符号依赖不满足时，内核会打印 `has unmet direct dependencies` 警告 —— 这是 `select` 被滥用的信号。
- 上游建议只对**没有 prompt** 的辅助符号使用 `select`。

### 4.5 `imply`

```kconfig
config FOO
	tristate "foo"
	imply BAZ
```

`imply` 只提高 BAZ 的**默认值**；BAZ 仍可被显式配置或它自己的依赖设为 `n`。需要强制时用 `select`。

### 4.6 `range`

```kconfig
config ENV_SIZE
	hex "Environment size"
	range 0x1000 0x100000
	default 0x10000
```

只对 `int` / `hex` 有效；输入越界时被夹到最近的边界。

### 4.7 `visible if`

```kconfig
menu "Debug options"
	visible if DEBUG_KERNEL
	depends on EXPERT
endmenu
```

`visible if` 只控制菜单**显示**；`depends on` 同时限制块内条目的可选择性。

### 4.8 `help`

```kconfig
config FOO
	bool "foo"
	help
	  First line of help.
	  Indented continuation.

	  A blank line then a less-indented line ends the block.
```

帮助文本以**第一行的缩进**为基准，遇到缩进更浅的行结束；块内可以有空行。

### 4.9 `modules`

声明 `MODULES` 符号（即旧写法 `option modules`），使全局 `tristate` 的 `m` 状态可用；最多一个符号带此属性。源码树里没有 `MODULES` 符号时，`m` 值会被当作 `y`。

### 4.10 `transitional`

用于配置项迁移：符号正常参与求值，但不写进新生成的 `.config`。要求没有 prompt，且不能带其他属性。该关键字只出现在最新的 Kconfig 实现中；6.16 及更早的源码树不接受它。

### 4.11 `optional`（choice）

允许 choice 组不选任何成员。6.7 及更早支持，6.12 及以后不再接受该关键字；同样目的可以用额外的一个 "none" 成员表达。

### 4.12 选项的 `if` 位置

`prompt`、`default`、`select`、`imply`、`range`、`depends on` 都接受尾随 `if EXPR`。它只限制**该条属性**：

```kconfig
bool "foo" if BAR          # 只有 BAR 时才显示 foo
default y if BAR           # 只有 BAR 时取默认值 y
depends on BAZ if QUX      # 只有 QUX 时才依赖 BAZ
```

### 4.13 属性适用范围

| 属性 | `config`/`menuconfig` | `menu` | `choice` | `comment` |
|------|:---:|:---:|:---:|:---:|
| 类型 | ✓ | | ✓（`bool` / `tristate`，6.12 起仅 `bool`） | |
| `prompt` | ✓ | | ✓ | |
| `default` | ✓ | | ✓（符号） | |
| `depends on` | ✓ | ✓ | ✓ | ✓ |
| `select` / `imply` | ✓ | | | |
| `range` | ✓ | | | |
| `visible if` | | ✓ | | |
| `help` | ✓ | | ✓ | |
| `modules` / `transitional` | ✓ | | | |

### 4.14 旧写法 `option`

5.10 及更早的 Kconfig 支持：

```kconfig
config MODULES
	bool "Enable loadable module support"
	option modules

config HAVE_ARCH
	bool
	option allnoconfig_y
```

5.15 起 `option` 关键字被移除：`modules` 改为独立属性，`option env="VAR"` 改用 `$(VAR)` 展开。看到 `option` 时说明目标源码树的 Kconfig 较旧，以该树为准。

---

## 5. 表达式

### 5.1 语法

```ebnf
<expr> ::= <symbol>                       (1)
         | <symbol> '=' <symbol>          (2)
         | <symbol> '!=' <symbol>         (3)
         | <symbol> '<'  <symbol>         (4)
         | <symbol> '>'  <symbol>         (4)
         | <symbol> '<=' <symbol>         (4)
         | <symbol> '>=' <symbol>         (4)
         | '(' <expr> ')'                 (5)
         | '!' <expr>                     (6)
         | <expr> '&&' <expr>             (7)
         | <expr> '||' <expr>             (8)
```

### 5.2 运算符优先级

由低到高（依据 `scripts/kconfig/parser.y` 的 precedence 声明）：

1. `||`
2. `&&`
3. `=`、`!=`
4. `<`、`>`、`<=`、`>=`
5. `!`
6. 括号

也就是说 `!A && B` 解析为 `(!A) && B`，`A = B && C` 解析为 `(A = B) && C`。上游 `kconfig-language.rst` 中表达式列表的排列与这条优先级不一致，以 `parser.y` 的实际解析行为为准。

### 5.3 取值

- 表达式结果是三值 `n` / `m` / `y`（内部为 0 / 1 / 2）。
- 单独的 `bool` / `tristate` 符号 → 它的值；其他类型符号 → `n`。
- `&&` 取两者较小值，`||` 取较大值，`!` 把 `y`/`n` 互换、`m` 保持不变。
- `=` / `!=`：两个值相等/不等（字符串常量需加引号）。
- `<` / `>` / `<=` / `>=`：按类型比较：任一侧为字符串时按字典序，`int`/`hex` 按整数。
- 条目可见的条件是表达式结果不为 `n`（即 `m` 或 `y`）。

```kconfig
depends on NET && !NET_FAST
depends on ARCH_X86 || ARCH_ARM
depends on VERSION = "2.0"
depends on !(FOO && BAR)
```

---

## 6. 求值语义

Kconfig 前端按下面的顺序决定每个符号的最终值（与 `.config` 中写了什么无关的部分同样重要）。

### 6.1 可见性

```
可见性 = 所有 depends on 的 AND（menu / if / choice 块继承的依赖已合并进来）
       ∧ 至少一个 prompt 的 if 条件成立（没有 prompt 则不可见）
```

父菜单不可见时子项不可见。

### 6.2 `bool` / `tristate` 的值

1. 可见且有显式配置值（`.config` 中的值）→ `值 = 显式值 AND 可见性`。
2. 否则取第一条 `if` 成立的 `default` → `值 = default 表达式 AND 该 default 的 if`。
3. `imply` 只在此基础上抬升默认值。
4. `select` 抬升下限：`最终值 = 值 OR select 下限`，可以越过依赖（并触发 `unmet direct dependencies` 警告）。
5. `m` 在没有 `MODULES` 符号（或 `MODULES=n`）时归一为 `y`；`bool` 的 `m` 也归一为 `y`。

依赖不满足时，`.config` 里的赋值会被**静默丢弃**：`CONFIG_A=y` 但 `A` 依赖的 `B` 为 `n`，计算出的 `A` 是 `n`。这是 "改了 `.config` 却没生效" 的最常见原因；`make oldconfig` / `make olddefconfig` 会按新定义重算并补写缺失符号。

### 6.3 `string` / `int` / `hex` 的值

- 可见且有显式配置值 → 用显式值；
- 否则用第一条 `if` 成立的 `default`；
- 两者都没有时取空值：`string` 为 `""`、`int` 为 `0`、`hex` 为 `0x0`。

### 6.4 不可见符号

没有 prompt 的符号无法被直接设置：

- `.config` 里对它的赋值被忽略；
- 值只来自 `default` / `select` / `imply`；
- 但值非 `n` 时**仍会写进 `.config`**，所以 `.config` 里会出现没有对应菜单项的 `CONFIG_HAVE_*` 之类符号。

### 6.5 choice

每个成员是独立的 `bool` / `tristate` 符号，最多一个为 `y`/`m`；`default SYMBOL` 指定默认项；`optional`（≤6.7）允许一个都不选。

### 6.6 求值顺序

符号之间的依赖在读取时被反复求值直到稳定；循环的 `depends on` / `select` 会报 `recursive dependency detected`，这不是语法错误，而是模型本身无解。

---

## 7. `.config` 文件格式

### 7.1 文件结构

内核 `conf_write` 生成的文件形如：

```ini
#
# Automatically generated file; DO NOT EDIT.
# Linux/x86 6.6.0 Kernel Configuration
#
CONFIG_CC_VERSION_TEXT="gcc (Ubuntu 11.4.0-1ubuntu1~22.04) 11.4.0"
CONFIG_LOCALVERSION="-vmake"
CONFIG_BOOTDELAY=3
CONFIG_SYS_TEXT_BASE=0x8000
# CONFIG_SPI is not set

#
# Device Drivers
#
CONFIG_NET=y
CONFIG_EXT4_FS=y
# end of Device Drivers
```

- 头部四行由 `mainmenu` 标题生成（第三行）；`savedefconfig` 生成的片段**没有**头部。
- `menu` / `comment` 以 `#` 注释块出现，`# end of <菜单>` 标记块结束。
- 空行只用于可读性。

### 7.2 行类型与读取规则

| 行 | 含义 | 读取规则 |
|----|------|----------|
| `CONFIG_X=y` / `=m` | bool / tristate 打开 | 值首字符必须是 `y` / `m` / `n`（bool 不能为 `m`） |
| `# CONFIG_X is not set` | bool / tristate 关闭 | 必须恰好是 `# CONFIG_X is not set` |
| `CONFIG_X="text"` | string | 必须带引号；`\` 后字符原样保留 |
| `CONFIG_X=123` | int | 可带负号；不允许前导 `0`（`0` 本身除外） |
| `CONFIG_X=0x1f` | hex | `0x` / `0X` 可省略，其余必须是十六进制数字 |
| `# 其他文本` | 注释 | 忽略 |
| 空行 | 分隔 | 忽略 |
| 其他行（不以 `CONFIG_` 开头） | 无效 | 报 `unexpected data` 警告并跳过 |

其他规则：

- 同一符号出现多次时**后面的覆盖前面的**。
- 未知符号（`Kconfig` 里没有定义）会报 `unknown symbol` 警告，值被丢弃。
- `CONFIG_X=n` 在读取时被接受，但不会被写出（写出统一用 `# CONFIG_X is not set`）。

### 7.3 写出规则

| 类型 | 写出形式 |
|------|----------|
| bool / tristate `y` | `CONFIG_X=y` |
| bool / tristate `m` | `CONFIG_X=m` |
| bool / tristate `n` | `# CONFIG_X is not set` |
| string | `CONFIG_X="text"`，内部的 `"` 和 `\` 用 `\` 转义 |
| int | `CONFIG_X=123` |
| hex | `CONFIG_X=0x1f` |

### 7.4 `savedefconfig`

```bash
make savedefconfig        # 生成 defconfig，只包含与默认值不同的符号
make board_defconfig      # 把 configs/board_defconfig 复制为 .config 并重算
```

`defconfig` 是**片段**而不是完整配置：缺失的符号按 `Kconfig` 的默认值计算。因此 `defconfig` 里不要写 "当前默认值"，否则默认值变化后旧值会被固化。

### 7.5 `KCONFIG_CONFIG`

前端用它指定目标配置文件（默认为源码树下的 `.config`）。vmake 在 `ConfigPath()` 不是 `.config` 时把它传给 preset 生成、menuconfig 和 `EnsureConfig`；自定义前端需要遵循该变量才能写回目标文件。`SetConfigPath` 只接受 `SrcDir()` 内的相对本地路径（如 `.config`、`blocked/.config`），拒绝绝对路径、Windows volume、反斜杠、控制字符和 `..` 段；claim、恢复、TUI menuconfig 与 preset 生成都会复核该约束，并解析文件/父目录 symlink 与 symlink 链：规范化后的真实目标必须仍在规范化 `SrcDir()` 内，逃逸（即使目标缺失）或 symlink 环会报错，不会把 `KCONFIG_CONFIG` 指向源码目录外。`SrcDir()` 内的缺失目标/父目录按规范化路径处理；`SrcDir()` 自身仍允许 `..` 共享目录。

### 7.6 `autoconf.h`

内核的 `make` 会由 `.config` 生成 `include/generated/autoconf.h`（vmake 不生成它，由项目的 Makefile 负责）：

| `.config` | `autoconf.h` |
|-----------|--------------|
| `CONFIG_X=y` | `#define CONFIG_X 1` |
| `CONFIG_X=m` | `#define CONFIG_X_MODULE 1`（不定义 `CONFIG_X`） |
| `# CONFIG_X is not set` | 不输出 |
| `CONFIG_X="text"` | `#define CONFIG_X "text"`（转义同 `.config`） |
| `CONFIG_X=123` | `#define CONFIG_X 123` |
| `CONFIG_X=0x1f` | `#define CONFIG_X 0x1f`（缺 `0x` 时补上） |

注意：仓库里的固件 fixture 用自己的 `test_linux/17_firmware/scripts/gen-autoconf.sh` 生成头文件，它把 `# CONFIG_X is not set` 写成 `#define CONFIG_X 0`，与真实内核不同；写 fixture 时以脚本行为为准。

---

## 8. vmake 的读写边界

`KConfigEntry`（`pkg/api/kconfig.go`）只保存与 `.config` 相关的元数据：

| 方法 | 对应 Kconfig 概念 |
|------|-------------------|
| `AddPreset(name)` | `make <name>` 目标（defconfig 名字，**不是**文件路径） |
| `SetDefaultPreset(name)` / `SelectPreset(name)` | 未选择时/当前选中的 preset |
| `SetConfigPath(path)` | `.config` 相对路径（默认 `.config`，必须留在 `SrcDir()` 内；拒绝绝对路径/`..`/反斜杠/volume/控制字符及规范化后的 symlink 逃逸/环） |
| `SetSrcDir(dir)` | `.config` 所在目录（相对包源码根；远程包会被 rebase；允许 `..` 共享目录） |
| `SetAllowShell(allow)` / `SetShellTimeout(timeout)` | 是否允许 `$(shell,...)` 及单次超时（默认禁用、30 秒） |
| `SetMenuconfigCmd(program, args...)` | 替代 `make menuconfig` 的前端命令 |
| `SetKConfigPatches(map[string]string)` | 生成/恢复后对 `.config` 做按行替换 |

### 8.1 `EnsureConfig(srcDir)`

```
1. 已恢复保存文本或本次已为同一文件生成配置 → 返回 false
2. 没有预设要求时才复用非空文件；需要生成却无可用预设 → fatal
3. 在条目指定的源码目录执行 make <preset>（自定义路径或构建目录内的配置传 KCONFIG_CONFIG）
4. 按 SetKConfigPatches 打补丁
5. 返回 true（表示刚生成）
```

`SetSrcDir` 相对实际源码根目录解析，优先于 `EnsureConfig` 的回退目录。`SetGit` 包的 `SourceDir()` 已是 checkout 根，不要为 checkout 本身再追加 `src`。保存的文本恢复时先应用补丁，再比较最终内容。

预设选择顺序为单元配置的 `selected_preset`、脚本的 `SelectPreset`、`SetDefaultPreset`。`SetBuildConfigPath` 指定的产物路径、`SetSrcDir` 声明、配置意图和生成参数也参与有效依赖该包的消费者构建键。`SetSeed` 在配方目录求值；构建目录内遗留的配置不覆盖 seed 或已保存的文本。

### 8.2 `restoreKConfigFiles`（构建前）

按拓扑序对每个有 KConfig 条目的包：

| config.json 状态 | 动作 |
|------------------|------|
| 没有该包的条目 | 跳过，不删除磁盘 `.config` |
| 只有普通选项 | 不要求文件内容，不写入也不删除 |
| 仅有 `selected_preset` | 恢复阶段不生成；首次 `EnsureConfig` 负责生成，不复用来源不明的旧内容 |
| `kconfig` 与磁盘内容相同 | 跳过（保持 mtime，避免增量构建失效） |
| `kconfig` 与磁盘不同 | 写入 `.config`，再应用补丁 |

### 8.3 TUI（`vmake config`）

- 选择 preset → 保存时更新 `selected_preset` 并清空 `kconfig`，必要时用 `null` 遮断继承的文本。
- 同一实际文件按单元和包合并要求。无要求不参与冲突；都指定预设时名称须相同，都指定文本时内容须相同，补丁也须一致。预设与文本互斥；同一条目两者都有时以文本为准。磁盘残留不影响检查。
- 运行 menuconfig → 未设置 `SetMenuconfigCmd` 时执行所选工具链的 `make menuconfig`。只保护声明文件；即时读取结果并恢复原件后，交回启动单元草稿。失败在该入口 Enter 重试或 Ctrl+X 放弃失败的编辑，不丢弃之前的草稿。强杀留下 `.vmake/_kconfig/edit.json` 时按 [恢复步骤](VMAKE_HOME.md) 核实，切勿直接覆盖。
- preset 不是 option，不能用 `vmake config --set` 设置。

### 8.4 `SetKConfigPatches` 的匹配规则

补丁是**行替换**，不是 Kconfig 求值。对 `.config` 的每一行，按 key 字典序依次尝试：

| key 形式 | 匹配条件 | 例子 |
|----------|----------|------|
| 含 `=` | 行以 key 开头 | `CONFIG_TC=y` 命中 `CONFIG_TC=y`、`CONFIG_TC=y # note` |
| 不含 `=` | 行以 `key + "="` 开头 | `CONFIG_BOOTDELAY` 命中 `CONFIG_BOOTDELAY=3`，**不**命中 `# CONFIG_BOOTDELAY is not set` |

- map 的 value 是**整行替换内容**，不能含换行。
- 一行只应用第一个命中的 key；同时提供 `CONFIG_FOO` 和 `CONFIG_FOO=y` 时，字典序更小的 `CONFIG_FOO` 生效。
- key 未命中不报错（静默无操作）。
- 限制：**无法把 `# CONFIG_X is not set` 改成 `CONFIG_X=y`**。不含 `=` 的 key 只匹配 `CONFIG_X=` 开头的行，含 `=` 的 key 也匹配不到 `#` 开头的行。要打开被关闭的选项，请改 preset、用 menuconfig 修改后保存，或用 `kconfig` 字段直接提供目标内容。

### 8.5 与 BuildKey 的关系

`.config` 内容和 preset 不参与 BuildKey；它们位于源码树中，由外部 Make 自己判断是否需要重新编译。改变工具链、模式、选项、全局 flags、源码 commit（远程包还包括版本与补丁集）才会切换 `build/<keyDir>`。

### 8.6 内置解析（`SetRoot`）与回调逃生口

调用 `SetRoot(dir)` 后，vmake 在配置和构建两条路径上都用 `pkg/kconfig` 解析这棵树：

- **树**：`Items()` 投影成 `KConfigTree`；可见性、默认值、`select`/`imply`、choice 全由解析器负责。`SetHiddenSymbols` 把 build-policy 符号（如构建轴的 `COMPILE_*`）从菜单里移除，但值仍参与构建。
- **打开页面**：解析一次并缓存；载入 profile 文本用 `Reset`+`Apply`（Linux 树约 46 ms），每次改值做增量 `Apply`（约 6 ms）。
- **保存**：`Config()` 生成 `.config`，再交给可选的 `OnRenderText(values, text)` 改写，结果写入 `configs/*.json` 的 `kconfig` 字段。
- **构建**：文本优先级是 restore 后的 `<SrcDir>/<ConfigPath>`（含补丁）→ profile 文本 → `SetSeed`；解析后通过 `ctx.KConfigResult(name)` 读取 `KConfigResult{Values, Types, Config, Autoconf, Warnings}`，脚本自己写 `config.h`/`config.gni`。
- **seed** 只在 profile 没有 `.config` 文本时调用一次；**`SetEnv`** 显式提供 `$(VAR)` 与 `$(shell,...)` 的环境，shell 子进程只拿到这些显式键和最小的宿主运行键（不继承其余进程环境），`$(VAR)` 仍只读回退到宿主进程环境；**`$(shell,...)`** 默认禁用，需条目调用 `SetAllowShell(true)`，超时默认 30 秒（`SetShellTimeout`），失败/超时/缺少 `sh` 均报错且不缓存失败；**`SetForcedValues`** 在求值后钉住值，即使符号被 Kconfig 隐藏也生效（构建轴符号就用它）。
- 旧的 `SetTree`/`OnEval`/`OnRender`/`OnLoad` 仍然可用，且优先级最高：需要完全自定义语义时走回调；否则不要设置它们。设置 `SetTree`/`OnEval`/`OnLoad` 会进入脚本回调模式（`OnRender` 配合 `SetTree` 使用），它是脚本接管的逃生口，不经过前述内置解析器的 `$(shell,...)` 与 `source` 根包含限制；`SetConfigPath` 校验仍对所有 KConfig 条目生效。

Linux 树首次打开约 0.9 s、约 100 MB；解析结果在一条命令内缓存。API 见 `docs/BUILD_SCRIPT_API.md` 的 "KConfig 配置树（内置 TUI）"。

---

## 9. 最小示例

`Kconfig`：

```kconfig
mainmenu "Example 1.0 Configuration"

menu "General setup"

config LOCALVERSION
	string "Local version"
	default "-vmake"

config DEBUG
	bool "Debug output"
	default n

endmenu

menu "Device Drivers"

config NET
	bool "Networking support"
	default y

config NET_DHCP
	bool "DHCP support"
	depends on NET
	default y

endmenu
```

`configs/board_defconfig`（只写与默认值不同的符号）：

```ini
CONFIG_LOCALVERSION="-board"
```

`make board_defconfig` 之后的 `.config`：

```ini
#
# Automatically generated file; DO NOT EDIT.
# Example 1.0 Configuration
#
CONFIG_LOCALVERSION="-board"
# CONFIG_DEBUG is not set

#
# Device Drivers
#
CONFIG_NET=y
CONFIG_NET_DHCP=y
# end of Device Drivers
```

对应的 `autoconf.h`（内核行为）：

```c
#define CONFIG_LOCALVERSION "-board"
#define CONFIG_NET 1
#define CONFIG_NET_DHCP 1
```

在 vmake 中声明同一棵树：

```go
p.OnConfig(func(ctx *api.ConfigContext) {
    ctx.KConfig("example").
        AddPreset("board_defconfig").
        SetDefaultPreset("board_defconfig").
        SetKConfigPatches(map[string]string{
            "CONFIG_DEBUG": "# CONFIG_DEBUG is not set",
        })
})

p.OnBuild(func(ctx *api.BuildContext) {
    ctx.Target("example").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error {
        srcDir := pkg.SourceDir()
        pkg.EnsureConfig(srcDir)
        return pkg.Make("-C", filepath.ToSlash(srcDir))
    })
})
```

---

## 10. 常见错误

| 现象 | 原因 | 处理 |
|------|------|------|
| `symbol value 'x' invalid for X` | bool/tristate 行值不是 `y`/`m`/`n` | 用 `y`、`m` 或 `# CONFIG_X is not set` |
| `invalid string found` | string 值缺引号或引号未闭合 | 写成 `CONFIG_X="text"`，内部 `"`/`\` 转义 |
| `unexpected data: …` | `.config` 中出现非 `CONFIG_` 行 | 把 make 变量、脚本内容移出 `.config` |
| `unknown symbol: X` | 符号在 `Kconfig` 中不存在（拼写错误或未定义） | 检查拼写/`source` 是否覆盖该文件 |
| 改了 `.config` 不生效 | 依赖不满足，值被重算为 `n` | 检查 `depends on`；用 `make olddefconfig` 重算 |
| 改了 `.config` 被覆盖 | vmake 构建前用 config.json 的 `kconfig` 恢复 | 改 `kconfig` 字段，或清空它让 preset 重新生成 |
| `SetKConfigPatches` 不生效 | 只在生成/恢复时应用；或 key 未命中 | 删 `.config`/清空 `kconfig` 触发重生成；见 8.4 |
| 补丁无法打开选项 | 匹配规则限制 | 见 8.4 限制 |
| `No rule to make target 'x_defconfig'` | preset 名不是 Makefile 目标 | 用源码树里真实的目标名 |
| `has unmet direct dependencies` | `select` 绕过了依赖 | 给符号补依赖，或改用 `depends on` |
| `recursive dependency detected` | `depends on` / `select` 成环 | 按上游文档拆解循环 |
| `m` 值变成 `y` | 没有 `modules` 符号或 `MODULES=n` | 声明 `modules` 属性并打开 `MODULES` |
| `Kconfig $(shell,...) is disabled by default` | 未显式开启 shell | 确需时在条目上调用 `SetAllowShell(true)`，并按需用 `SetShellTimeout` 限制超时 |
| `Kconfig source cycle` 或 `source ... escapes` | `source` 成环、深/多或越出 Repo 根 | 拆分包含环，路径留在 Repo 内（含 symlink 目标） |
| `SetConfigPath` 报错 | 配置路径非 `SrcDir()` 内相对本地路径，或 symlink 解析后逃出 `SrcDir()`/成环 | 使用 `.config` 或 `blocked/.config` 一类路径，不使用绝对路径/`..`/反斜杠；让 symlink 目标留在 `SrcDir()` 内 |
| `Kconfig path ... escapes` | 初始 `Kconfig` 或 `source` 通过 symlink 指向 Repo 根外 | 把入口/包含文件放回 Repo 根内，或替换 symlink 目标 |

---

## 11. 参考

Linux 内核（Kconfig 的实现与文档，按版本读取）：

- `Documentation/kbuild/kconfig-language.rst` — 语言参考与语义说明
- `scripts/kconfig/parser.y` — 语法、关键字与运算符优先级
- `scripts/kconfig/lexer.l` — 词法、字符串与 `$(...)` 展开
- `scripts/kconfig/confdata.c` — `.config` / `autoconf.h` / `defconfig` 读写
- `scripts/kconfig/symbol.c` — 可见性、默认值、`select`/`imply` 的求值实现

仓库内相关文档与 fixture：

- `docs/FIRMWARE_BUILD_DESIGN.md` — vmake 固件流程与 KConfig 管理设计
- `docs/ARCHITECTURE.md` — `KConfigEntry`、`EnsureConfig`、`ApplyKConfigPatches`、`restoreKConfigFiles`
- `docs/BUILD_SCRIPT_API.md` — KConfig API 参考
- `test_linux/17_firmware/{linux,uboot}/Kconfig` — 最小 `Kconfig` 示例
- `test_linux/17_firmware/scripts/{gen-autoconf.sh,kconfig-menu.sh}` — fixture 自己的 `.config` 读写脚本
