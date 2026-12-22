# ADR-0016: 按需构建单元闭包与原地直控配置管理器

- **Status:** Accepted
- **Refines:** [ADR-0006](0006-multi-unit-builds.md), [ADR-0010](0010-conditional-package-reachability.md)

## 背景

[ADR-0006](0006-multi-unit-builds.md) 将多镜像工程统一为多**构建单元**，但默认将配置文件中声明的全部单元无条件纳入 `OnBuild` 与编译闭包，导致未启用引导程序的直刷配置无法在 `units` 中保留引导单元，采用者只能维护割裂的多份配置文件或在多处手工联动修改。同时，[ADR-0010](0010-conditional-package-reachability.md) 确立了“仅构建根可达性决定包生效、不持久化包启用位”的正确存储模型，但交互界面将**未生效构建包**抽离至底部折叠分组、把编辑限定在单单元已有作用域、且隐藏了外部**模块容器**的**未接入导出包**，使 `vmake config` 表现为被动依赖浏览器而非主动配置管理器。

## 决策

1. **交付单元种子与懒求值按需构建单元闭包**：
   - 多单元配置在未指定 `--unit` 时，以全部**交付单元**（`install: true`；多单元配置至少须包含一个交付单元）为种子集，沿 `OnBuild` 中声明的 `@<unit>:<pkg>:<target>` 跨单元产物/元数据引用闭包动态求取本次**生效构建单元**；未被闭包引用的 `install: false` 单元为**未生效构建单元**，在 `build` 与带目标图的 `inspect` 中连配置期 `OnConfigureDeps`/工具链准备也按需推迟（懒求值），仅在被上游引用、`config check` 或 `inspect --no-targets` 时求值。显式传入 `--unit` 时仍以所选单元为种子构建其上游闭包。
   - 完整 `vmake inspect` 在 `units[]` 输出**生效构建单元**的目标图并附带 `inactiveUnits[]`；`vmake inspect --no-targets` 继续返回全部已声明单元的配置视图；`build/vmake-build.json` 仅记录**生效构建单元**；无 `--unit` 的 `vmake clean` 清理全部已声明单元。
2. **原地 `@shared:` 选项值作用域与单元静态可达裁剪**：
   - **配置会话**与 CLI（`vmake config --set/--unset @shared:[pkg:]opt=val`）同源支持**共享配置作用域**；TUI 顶栏仅展示真实的**构建单元**（不设重复包树的独立 `[shared]` 页签），每个单元完整展示从其 `roots` 沿静态 `AddRequires*` 可达的构建包（纯 `SetCompilerIndependent(true)` 单元自动隐藏无效的 `Global` 编译选项）。
   - 已从 `shared` 继承或通过 `opt.SetShared(true)` 声明为跨单元契约的选项在未发生本单元覆写时默认原地写回 `shared` 并实时同步所有单元；在选项行按 `w` 可随时在 `[共享]` 与 `[本单元]` 写入域之间切换。全局 `/` 搜索跨单元检索并自动跳转；TUI 内置 `configs/` 档案切换（写 `.vmake/local.json`）与 `Save As` 另存。
3. **原地四态模块树、最小路径直接启停与导出目录过滤**：
   - 保持 [ADR-0010](0010-conditional-package-reachability.md) 不持久化包级 `enabled` 位的不变量，取消底部 `Inactive` 组，所有包保留在所属容器目录树原位，按四态呈现与操作：`●` 基础必选包、`[x]` 生效可选包、`[ ]` **未生效构建包**、`◌` **未接入导出包**（扫描已导入容器的**容器导出表**，支持 `"exports": {"name": {"target": "//...", "catalog": false}}` 隐藏非用户目录项与 `p.SetUsageHint(...)` 自定义分层接入提示，选中时懒加载 `OnConfig` 只读预览）。
   - 在可选包节点按 `Space` 执行**直接启停**：若当前作用域存在唯一无歧义（或唯一仅激活目标包自身的最小单包）无阻塞方案且无兄弟包联动移除，直接就地翻转上游控制项并保持树焦点；存在多路径歧义、多消费者影响或校验阻塞时弹出候选方案确认框。

## 备选方案与后果

- **在 `configs/*.json` 为构建包或构建单元持久化显式 `enabled` 布尔位**：会与 `AddRequiresIf` 条件及跨单元 `@<unit>:` 引用形成双份冲突状态。按可达性闭包激活并由**直接启停**就地改写上游控制项，零 Schema 冗余。
- **让 `vmake config` 自动改写 `build.go` 注入 `AddRequires` 或跨单元反推 `OnBuild` Go 分支**：硬件驱动接入仍需 C 代码引脚与总线实例化，反推任意 Go 代码不可判定且脆弱；只读展示**未接入导出包**指引与按需单元状态提示维护成本最低。
