# ADR-0012: 产物引用一致性与 OnBuild 纯声明约束

- **Status:** Accepted
- **Date:** 2026-12-14
- **Related:** [ADR-0005](0005-host-packages-and-target-outputs.md)、[ADR-0006](0006-multi-unit-builds.md)、[ADR-0009](0009-pure-declarative-onbuild.md)、[ADR-0011](0011-target-encapsulation-and-object-composition.md)、[DD-50](../DESIGN_DECISIONS.md#dd-50-产物引用一致性与-onbuild-纯声明约束)

## 背景

`TargetVoid` 可以生成 `firmware.bin`，消费方却可能拿到未展开的 `{output}.bin`。撤销普通产物后，残留的名称还能让可选引用建立依赖。两种情况都会让脚本登记的输入与实际产出不一致。另一方面，检查和构建都会运行 `OnBuild`，因此直接在声明中执行 CMake 会让检查也发起构建。

## 决策

1. **生产与消费共用产物放置。** `pkg/api` 拥有目标的产物声明，`pkg/build` 统一解释平台命名、普通产物与后链接产物的实际路径，`pkg/pipeline` 负责可见性与跨构建单元解析。声明期可以保留符号引用，不为查询物化源码。`TargetVoid` 的后链接模板有展开基准，不代表它有可匿名选取的输出；零个或多个普通输出时仍须指定名称。
2. **名称随声明撤销。** 同一目标内名称唯一，多个名称可指向同一路径。`RemoveOutputs` 按原始字符串精确匹配，撤销所有匹配的普通产物及其关联名称，不影响独立声明的后链接产物。释放的名称可重新登记。对已撤销的名称，严格引用报错，可选引用返回空串且不加边或输入；其他错误不能当作缺名处理。
3. **成功绑定的结果在声明结束时必须仍然有效。** `UseTargetOutput` 和 `UseOptionalTargetOutput` 已返回的路径可能被闭包捕获，无法通过改写输入列表修复。完成全部声明回调后，若已绑定的产物消失或改指其他路径，报告脚本错误；恢复原绑定则允许。声明期按产物声明核对，不能仅比较可能不变的符号引用。`ctx.TargetOutput` 仍是单纯查询，不建立绑定。单元内私有目标依赖和跨单元仅传文件的规则不变。
4. **阶段运行时在启动命令前检查执行权限。** 直接在 `OnBuild` 中调用 `Run`、`RunIn`、`RunEnv`、`Exec`、`Make`、`Configure`、`EnsureConfig`、`CMakeConfigure`、`CMakeBuild` 或 `CMakeInstall`，须以 `BuildScriptError` 指明构建包、调用和迁移方式。只读草稿检查始终拒绝执行，不依赖工具链或执行上下文是否存在。查询、参数设置与登记延迟动作仍合法。正常执行 `SetBuildFunc`、`Generate`、`GenerateFile` 回调及合法的 `OnClean` 操作不受声明期限制。不恢复 dry-run，不拦截任意 Go 调用。

## 兼容性与迁移

以上为采用者授权的 DD-34 限定例外，不增删脚本公开方法。仅靠 `OnBuild` 直接执行 CMake 的工程改用显式 `TargetVoid` 和 `SetBuildFunc`，使外部构建参与调度与失败定位。构建报告计入真实目标和回调，不保留虚假的零目标计数；`externalStages` 仍按实际执行次数统计，保留 CMake 自身的增量判断。没有外部构建动作的零目标声明不因此失效。
