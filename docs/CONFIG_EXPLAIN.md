# 构建包为何没有参与构建？

假设 `//app` 在 `http` 或 `websocket` 为真时依赖 `//webclient`。调整 `//webclient` 的超时只是预配置，不会让它参与构建。要找控制项，请从包的入边开始，看来源包是否生效、哪个条件成立，以及是否有从当前构建单元入口到它的路径。

```sh
vmake config explain //webclient
vmake config explain //webclient --goal active --check --json
vmake config explain @app://webclient --goal inactive
vmake config explain //webclient --unit app -s @app://app:http=true
```

前两个示例用于单单元工程，后两个用于多单元工程。用 `-c <配置>` 选择配置；`-s` 只影响本次调用（与 `build -s` / `inspect -s` 一致：多单元可带 `@单元:` 指定单元，未带前缀时广播到声明了该选项的匹配单元，溯源记为 `override`）。只解释时默认列出所有单元，允许重复 `--unit`。多单元分析必须用 `@单元:包` 或 `--unit` 明确选择一个单元。

默认不搜索。`--goal active` 和 `--goal inactive` 分别尝试启用和停用。上例中，任一开关都可能启用客户端；两个开关都开着时，只关一个并不能停用它。建议可能来自祖先，也可能改变其他包、芯片或工具链。不会改入口、跨单元拼接路径或自动选择方案。

`--check` 对可试改的建议分别严格校验整个配置；没有指定目标或没有候选时检查当前草稿。预览已阻塞的候选不会再做严格检查。只读命令不写配置、锁文件、构建报告或安装产物，没有应用开关。打开工程仍须解析依赖并遵守仓库信任策略；严格检查不替你下载缺失源码。检查成功不代表编译、链接或硬件验证成功。

## 交互编辑

`vmake config` 中，未生效包优先显示条件，生效包优先显示选项。宽屏并排显示包、依赖和当前页；中等宽度分页，小窗口只显示焦点栏。小于 50 列或 8 行时先放大终端。

- `i` 看条件，`v` 切页，`Tab` 切换焦点。方向键选择，`Enter` 折叠组合条件或定位控制项，`?` 查看详情，`Esc` 返回。包内选项仍可单独预配置。
- `e` 分析当前包的相反状态，左右选择方案，上下滚动。`Ctrl+K` 检查所选建议；在编辑页按同一组合键检查当前草稿。`Esc` 取消等待并丢弃结果，运行中的回调可能仍需返回。
- 查看影响后按 `Enter` 进入确认，再按 `Enter` 应用到草稿，`Esc` 返回。阻塞方案不能应用。`U` 撤销本单元最近一组引导修改；之后手改同一项、保存或重载会使撤销失效。
- 试改影响相对于当前草稿；`Ctrl+D` 比较编辑基准与当前草稿。`Ctrl+S` 才保存并退出。

## JSON 与退出码

`--json` 输出单个文档。`schemaVersion` 为 `1`，`units[]` 按配置顺序列出 `unit`、`package`、`active`、`root`，以及可用的 `path`、`otherUnits`、`incoming` 和 `outgoing`。每条边有 `from`、`to`、`sourceActive`、`matched`，`conditions` 列出替代条件及子条件。`private` 或 `unknown` 不能当作可编辑的假值。

指定目标才有顶层 `goal` 和单元内 `analysis`。其 `status` 为 `satisfied`、`suggestions`、`blocked`、`manual` 或 `no-suggestion`。`trials` 是搜索预览次数；`complete=false` 表示结果不完整，可能仍有可用建议。当前上限为逆向 8 层、每组 8 项、32 个候选、8 次预览、展示 3 组。即使完整，也只覆盖生成的候选，不承诺穷举或全局最优。

`suggestions[]` 包含 `edits`、`impact`、`check` 和可选的 `blocked`。预览失败时 `impact.after.unavailable=true`，此时只看诊断，不要把空值当作平台或构建设置的变化。一个方案因配置校验失败而阻塞，不影响其他方案的检查。`edits[].package` 为空表示全局项。检查状态为 `unchecked`、`passed` 或 `failed`；先看 `blocked`，不要把 `unchecked` 当成通过。检查当前草稿时看顶层 `draftCheck` 和 `issues`。

命令成功给出分析结果时返回 0，包括阻塞、没有建议、结果不完整或检查发现问题。无法分析、未知包或不存在的多单元名称返回 1。错误参数、冲突选择、单单元指定 `--unit` 等用法错误返回 2。
