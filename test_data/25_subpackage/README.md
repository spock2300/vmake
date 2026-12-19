# 25_subpackage — 子包（Sub-Package）

验证 native 远程包内的嵌套 build.go 被识别为子包（`父包/相对路径`），覆盖：

- 外部包按全名引用子包（`AddRequires("subtest/mother/sub_a")`、`AddDeps("subtest/mother/sub_a:*")`）
- 子包之间用短名互引（sub_a 的 `ctx.AddRequires("sub_b")` 与 `AddDeps("sub_b:utils_b")`）
- `pkg:target` 与 `pkg:*` 两种依赖形式
- 子包版本跟随父包（lockfile 只记录 `subtest/mother`）
- 子包懒加载（`sub_unused` 的 build.go 故意包含语法错误，但只要未被依赖就不能被加载）

## 前置

```sh
VMAKE_HOME=/tmp/vmake-25-home sh ./setup.sh
```

setup.sh 要求 `VMAKE_HOME` 指向一个隔离的存储根（不会写真实 `~/.vmake`），每次都会从
`.fixture-src/mother/` 重建本地 bare git 仓（`.fixture/mother.git`，tag v1.0.0），并在
`$VMAKE_HOME/repos/subtest` 注册/信任 native 仓库 `subtest`（URL 模板
`file://.../.fixture/{name}.git`）。commit 时间固定，因此重复重建不会改变 build key。
快照测试会自动用临时 `VMAKE_HOME` 调用 setup.sh。

## 运行

```sh
../../vmake build --install
./install/bin/app   # 输出 43（utils_b=21 → utils_a=42 + base=1）
```

修改 `.fixture-src/` 后重建 fixture（setup.sh 会处理 `.fixture`），并清理项目状态：

```sh
VMAKE_HOME=/tmp/vmake-25-home sh ./setup.sh
rm -rf .vmake .vmake_deps install build
```

注意：本测试未覆盖子包 `SetGit`（fixture URL 是机器相关绝对路径，写进 build.go 会破坏可移植性）。
