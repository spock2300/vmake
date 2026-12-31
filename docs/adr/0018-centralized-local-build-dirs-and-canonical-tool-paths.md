# ADR-0018: 非根本地构建包 BuildDir 集中化、路径脚手架压缩与工具路径单一规则

- **Status:** Accepted
- **Refines:** [ADR-0008](0008-orthogonal-recipe-and-source-store.md)

## 背景

先前实现存在三处路径预算与一致性冲突：
1. 非根本地构建包 `//<rel>` 将 `BuildDir` 放在 `<RecipeDir>/build/<keyDir>`，单仓深层目录深度被原样叠加进产物路径，且在各包源码目录散落 `build/`。
2. 外部依赖与内部构建目录串联 `<24-slug>-<16hex>/<16hex>/build/object/<16hex>` 及 `rsp-<16hex>.rsp`，仅固定脚手架即消耗 Windows `MAX_PATH`（259 可用 UTF-16 单元）过半预算。
3. Windows 工具参数无条件对同盘路径执行 `filepath.Rel(workDir, path)`，跨出 `workDir` 时拼出长串 `../../..`，使 `CWD + rel` 比绝对路径更长，并导致不同深度构建包无法复用同一 `@response` 文件，同时外部源码绝对路径会污染 `__FILE__` 与 DWARF 调试目录。

## 决策

1. **本地构建包 `BuildDir` 集中至工程根 `<project>/build/`**：根构建包 `//` 保持 `<project>/build/<keyDir>`；非根本地构建包 `//<rel>` 统一映射为 `<project>/build/_pkgs/<slug-12hex>/<keyDir>`（常量深度、构建包源码目录零污染）。
2. **压缩内部路径脚手架**：`SourceStore` 容器内路径段与非根本地构建包段共享 `internal/pathseg.CompactSlug`（`<=12` 字符可读前缀加 `12` 位十六进制摘要）；`BuildDir` 内部编译对象桶、响应文件与状态记录统一采用 `obj/<12hex>/`、`state/rsp/<12hex>.rsp` 与 `state/<12hex>.{link,void}.json`（`BuildKey` 目录保持 16 位十六进制）。
3. **单一 Windows 工具路径规则与 `MAX_PATH` 预检**：在编译、响应文件、归档、链接及后处理全链路统一约定——仅位于 `workDir` 子树内（`filepath.IsLocal`、无 `..`）的路径保持正斜杠相对拼写，跨出 `workDir` 的路径直接采用规范化正斜杠绝对路径，并对所有工具输出、头文件搜索目录、路径标志、响应文件、链接输入输出及后处理路径执行 `< 260` UTF-16 单元预检。
4. **目标级前缀无关 `-ffile-prefix-map`**：目标解析阶段对工程根及位于工程根外的容器工作树/源码/配方/构建目录收集互不为前缀的根集合，默认注入 `-ffile-prefix-map=<root>=.`（若目标显式声明同前缀 `-f*-prefix-map=` 则避让以保证 GCC 与 Clang 行为一致），使 `__FILE__` 与 DWARF 编译目录跨机器可复现且不改变 `.d` 依赖文件与编译器诊断真实路径。

## 后果

深层本地单仓与外部模块容器内的构建包在 Windows 下同时释放目录预算并消除 `../../..` 膨胀，不同深度的消费包得以共享内容寻址 `@response` 文件，编译产物不再泄漏本机绝对路径。现有工程升级后会切换至新的集中式本地输出目录并触发一次带 `-ffile-prefix-map` 签名的重编；`vmake clean --all` 与 `distclean` 同时清理集中式 `_pkgs/` 与历史遗留的 `<pkgDir>/build/<keyDir>`。
