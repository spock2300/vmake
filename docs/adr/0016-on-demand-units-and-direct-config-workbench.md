# ADR-0016: 按需构建单元闭包与原地直控配置管理器

- **Status:** Accepted
- **Refines:** [ADR-0006](0006-multi-unit-builds.md), [ADR-0010](0010-conditional-package-reachability.md)

## 背景

[ADR-0006](0006-multi-unit-builds.md) 将多镜像工程统一为多**构建单元**，但默认将配置文件中声明的全部单元无条件纳入 `OnBuild` 与编译闭包，导致未启用引导程序的直刷配置无法在 `units` 中保留引导单元，采用者只能维护割裂的多份配置文件或在多处手工联动修改。同时，[ADR-0010](0010-conditional-package-reachability.md) 确立了“仅构建根可达性决定包生效、不持久化包启用位”的正确存储模型，但交互界面将**未生效构建包**抽离至底部折叠分组且把编辑限定在单单元已有作用域，使 `vmake config` 表现为被动依赖浏览器而非主动配置管理器。

## 决策

1. **交付单元种子与懒求值按需构建单元闭包**：
   - 多单元配置在未指定 `--unit` 时，以全部**交付单元**（`install: true`；多单元配置至少须包含一个交付单元）为种子集，沿 `OnBuild` 中声明的 `@<unit>:<pkg>:<target>` 跨单元产物/元数据引用闭包动态求取本次**生效构建单元**；未被闭包引用的 `install: false` 单元为**未生效构建单元**，在 `build` 与带目标图的 `inspect` 中连配置期 `OnConfigureDeps`/工具链准备也按需推迟（懒求值），仅在被上游引用、`config check` 或 `inspect --no-targets` 时求值。显式传入 `--unit` 时仍以所选单元为种子构建其上游闭包。
   - 完整 `vmake inspect` 在 `units[]` 输出**生效构建单元**的目标图并附带 `inactiveUnits[]`；`vmake inspect --no-targets` 继续返回全部已声明单元的配置视图；`build/vmake-build.json` 仅记录**生效构建单元**；无 `--unit` 的 `vmake clean` 清理全部已声明单元。
2. **原地 `@shared:` 选项值作用域与单元静态可达裁剪**：
   - **配置会话**与 CLI（`vmake config --set/--unset @shared:[pkg:]opt=val`）同源支持**共享配置作用域**；TUI 顶栏仅展示真实的**构建单元**（不设重复包树的独立 `[shared]` 页签），每个单元严格展示从其 `roots` 沿静态 `AddRequires*` 可达的构建包（纯 `SetCompilerIndependent(true)` 单元自动隐藏无效的 `Global` 编译选项）。
   - 已从 `shared` 继承的选项，以及被多个构建单元共同依赖的 `SetCompilerIndependent(true)` 纯策略包选项，在未发生单元级或 `extends` 覆写时默认原地写回 `shared` 并实时同步所有单元（零 `pkg/api` 拓扑侵入）；在选项行按 `w` 可随时在 `[共享]` 与 `[本单元]` 写入域之间切换。全局 `/` 搜索跨单元检索并自动跳转。
3. **原地三态模块树与最小路径直接启停**：
   - 保持 [ADR-0010](0010-conditional-package-reachability.md) 不持久化包级 `enabled` 位的不变量，取消底部 `Inactive` 组，将当前单元静态可达包保留在所属容器目录树原位（无生效后代的外部子目录默认折叠），按三态呈现与操作：`●` 基础必选包、`[x]` 生效可选包、`[ ]` **未生效构建包**。
   - 在可选包节点按 `Space` 执行**直接启停**：若当前作用域存在唯一无歧义（或唯一仅激活目标包自身的最小单包）无阻塞方案且无兄弟包联动移除，直接就地翻转上游控制项并保持树焦点；存在多路径歧义、多消费者影响或校验阻塞时弹出候选方案确认框。

## 备选方案与后果

- **在 `configs/*.json` 为构建包或构建单元持久化显式 `enabled` 布尔位**：会与 `AddRequiresIf` 条件及跨单元 `@<unit>:` 引用形成双份冲突状态。按可达性闭包激活并由**直接启停**就地改写上游控制项，零 Schema 冗余。
- **在 `vmake config` 扫描未声明 `AddRequires` 的外部导出目录（第四态 `◌`）或内置档案文件管理器**：未接入依赖图的包无法由 JSON 启停，还会污染纯打包/引导单元并迫使清单与 `pkg/api` 增加目录过滤扩展；配置文件管理已由 `vmake config list|use|copy|-c` 正交承担。保持每单元严格展示自身静态可达图维护成本最低。
