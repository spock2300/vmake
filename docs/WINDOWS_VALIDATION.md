# Windows ARM 构建验证

本轮支持 Windows x64 主机构建裸机 / RTOS，使用 GNU ARM 工具链生成 ELF、HEX 和 BIN。当时的验证未覆盖旧版子图功能。

> 本文是截至 2026-09-22 的验证记录。Wine、本地环境和远程 CI 的观察属于当时的历史结果，本次文档修订没有重新执行；可与当前代码/脚本核对的部分已按 HEAD 更新。Wine 结果不等同于 Windows 真机验收。

## 工具链与扩展

ARM 工具链定义为仓库内的 `test_windows/arm_toolchain.json`；CI 通过 `test_windows/setup_toolchain.py` 从定义中的官方 `url` 下载资产、按 SHA256 校验，安装到 `$VMAKE_HOME/extensions/ci-arm`（未设置时默认 `~/.vmake`），并把该目录初始化为带 `origin`（`https://github.com/spock2300/vmake-tools.git`）的独立 Git 工作树根，以满足 Issue06 的 URL 绑定 fail-closed 信任边界；随后 `vmake ext trust ci-arm` 记录该 origin 并允许扫描 `arm-none-eabi/toolchain.json`。vmake 自身扫描扩展仓库并注册工具链定义，不需要插件。定义根据运行主机的 `GOOS/GOARCH` 从 `installations` 中选择平台条目，并通过 `target_os = "none"`、`target_triple = "arm-none-eabi"` 提供目标默认值。`test_windows/arm_firmware/build.go` 在 `OnConfig` 中只声明这两个全局选项（不写默认值），CPU 选项由 `AddGlobalCFlags`／`AddGlobalLdFlags` 提供 `-mcpu=cortex-m4 -mthumb --specs=nosys.specs`，与主机平台和工具链定义分开。

Windows 资产为 `arm-gnu-toolchain-15.3.rel1-mingw-w64-x86_64-arm-none-eabi.zip`，SHA256 为 `b85669d3408e2ae713b17b0cc59bc4ea26369a7f2bd19108fd11df7095f159e6`；本地 `~/.vmake/extensions/vmake-tools` 仓库以 Git LFS 同时保留 Linux TAR、Windows ZIP 与 macOS ARM64 TAR，按平台只取所需资产；Windows CI 的 `ci-arm` 是独立初始化的扩展目录，origin 固定指向该仓库 URL。

安装目录为 `~/.vmake/toolchains/<os>/<arch>/<name>/<version>`。解压、哈希和工具校验成功后才发布目录。旧的安装目录保留；旧 `host`、`install` 字段需要按 README 迁移，`default_flags` 移入项目 `build.go`；`target_os`、`target_triple` 可保留在工具链定义中作为默认值。

## 已执行的验证

环境为 Linux、Go 1.27.1（当时使用的工具链；当前 `go.mod` 要求 Go 1.26.0）、`CGO_ENABLED=0`、deepin-wine11-stable 11.0，以及上述 Windows/Linux ARM GNU 15.3.rel1 编译器。

- Linux 与 Windows/amd64 的 vmake 均编译成功，交付 EXE 的 Go 构建信息确认 `CGO_ENABLED=0`。
- Linux 作用域单元测试和 vet；Linux ARM 构建、安装与增量回归。
- Wine 下实际选择并安装 Windows ZIP，编译 C、C++、`.s`、`.S`、静态库，使用链接脚本生成 ELF、HEX、BIN。
- 验证无修改时跳过、头文件和汇编包含文件修改后重编译、链接脚本修改后重新链接、删除 HEX/BIN 后恢复、rebuild 和 distclean。
- 中文、空格工程目录和超过 260 字符的产物路径；vmake 在 Windows 上把每个 target 共享的 include/define/flags 与每条链接/归档命令的完整参数写入内容寻址的 `state/rsp/rsp-<hash>.rsp`，同一 options 集合（同语言、同 flags）的 TU 与后续构建复用同一文件（C/C++ flags 不同时按集合各一份），命令行只保留随命令变化的路径；测试用 2400 个独立宏定义验证长参数（超过 32 KB）仍只产生一份共享 response file。
- Windows 文件/目录链接、错误链接类型修复、循环检测、目录复制、平台脚本筛选、脚本哈希、深层包名和跨进程文件锁回归。
- Windows Git 冷克隆、Git 跟踪的符号链接、离线共享缓存、固定提交校验、源码刷新和不可变补丁副本测试，均无跳过。Wine 中 MSYS shell 无法正常运行，此项使用临时目录里的官方 BusyBox MinGit 完成，生产代码未增加绕过。
- Linux 快照全量比较通过；预期变化来自编译数据库新增 `arguments`、工具链指纹变化和已迁移的构建脚本，基线已同步。
- 真实 GNU Make 验证含空格工具路径、交叉编译前缀、`EnsureConfig` 和 `CleanContext.Make`；当前 API 的 `ActionContext.Env()` 会解析配置的工具路径（有合法绝对 `InstallPath` 且工具名为相对路径时取 `<InstallPath>/bin`，绝对路径直接解析，无 `InstallPath` 时按 PATH 查找）并转换为斜杠路径；相对或非规范 `InstallPath` 在定义校验阶段即报错，不参与解析。

固定 ARM 测试位于 `test_windows/arm_firmware`；验证入口为 `test_windows/verify_arm.py`。`arm_expected.json` 固定入口地址 `0x08000001` 及 BIN/HEX 哈希；Linux 与 Wine 生成的烧录文件哈希一致。

## 2026-09-22 review 修复回归

本次在已有修改上修复 8 项 review 问题，并保留双平台 ARM 工具链分发配置。构建和测试均使用 `CGO_ENABLED=0`。

| 修复项 | 验证内容 |
| --- | --- |
| 自复制保护 | 同路径、软链接及硬链接别名均报错且原内容不变；普通覆盖无尾部残留；拒绝源目录链接进入目标树 |
| 工具链错误隔离 | 健康、旧版、损坏及不支持当前宿主的 manifest 共存；健康选择成功，错误选择和 `inspect` 明确失败；内置 ext 跳过插件执行，前置全局参数及真实本地 Git update/remove 可用 |
| Windows CI 执行目录 | prerequisites 在 `test_data/01_simple_c` 执行 `../../vmake.exe doctor --toolchain host`；保留原生及 ARM 后续步骤 |
| Clang 汇编 | Linux 上实际运行 GCC/Clang `.s`、`.S`，验证无修改跳过、嵌套 `.include` 和预处理依赖的修改及删除、同名源文件并行编译、失败清理和编译数据库；检查 COFF/ELF 对象格式 |
| make 按需解析 | 无默认 make 时普通编译可用；显式 MAKE 仍严格校验；doctor 提示需要 make 的具体操作 |
| 断链过滤 | glob 和过滤复制跳过无关断链；匹配或保留的断链、目录循环仍报错 |
| 显式 post-link 产物 | debuglink 连续构建不重链；删除声明的 DEBUG/HEX/BIN/STRIP 后恢复；安装只包含声明的额外产物 |
| 自定义 menuconfig | 已有配置时自定义程序无需 make，独立 argv 和 KConfig 源码目录保持；生成 preset 或默认菜单才解析 make |

重名定义按名称隔离：同名冲突会使该名称不可选，而不是只禁用后加载的那份定义；其他名称不受影响。

Linux 作用域单测与 vet 通过：

```bash
CGO_ENABLED=0 go test ./cmd/vmake/... ./pkg/... ./internal/...
CGO_ENABLED=0 go vet ./cmd/vmake/... ./pkg/... ./internal/...
```

Wine 下重新运行了文件系统、glob、复制、工具链定义隔离、扩展恢复、doctor 及 TUI 定向测试。新增回归均通过；已有 `TestEnsureConfigUsesSelectedMakeInsteadOfMenuconfig` 因使用 POSIX 测试脚本，在 Windows 按设计跳过，Linux 已覆盖。Windows ARM 全套验证再次通过，包括中文空格目录、248 个 UTF-16 单元的进程工作目录、超过 260 字符的产物路径和超过 32 KB 的编译参数；Linux ARM 也再次通过。Windows 验证未运行子图。

交叉 review 另外修正了 Windows 上 `./{output}.bin` 的模板展开：执行命令、增量检查和安装共用同一展开规则。Windows 定向回归验证现有产物不重链、额外产物安装成功、删除后触发重链，并排除重复声明的主产物。

Linux snapshot 全量比较通过。本次基线更新来自移除内置 `MAKE="make"` 后的工具链标识与 buildKey 变化，编译参数本身未变。项目 22 与 firmware17 把依赖共享库的绝对路径写入 ELF 的 `DT_NEEDED`，因此部分二进制哈希也变化。使用仅恢复旧 MAKE 字段的二进制做同源 A/B，确认这些 ELF 仅 `.dynstr` 和 `.note.gnu.build-id` 不同；归一化 buildKey/build-id 后完整文件一致，编译数据库也精确复现旧、新基线哈希。未修改子图实现；Linux 子图快照仅随通用 buildKey 变化更新。

自定义 `AddPostLink` 需要用 `AddOutputs`（或 `AddNamedOutput`）声明额外产物，才能获得缺失产物恢复与自动安装。HEX/BIN/Strip 辅助方法已自动声明；命令中的 `--add-gnu-debuglink={output}.debug` 不再被当作输出声明。Clang 必须使用其驱动支持的外部 GNU assembler，通过现有工具链参数配置 `--target` 和 `-B`；本次不扩展 Clang 裸机支持，Windows ARM 继续使用 GNU ARM GCC。

Deepin Wine 会缓存同一路径下的 PE 镜像。本次替换 EXE 后曾在 Go 入口之前因旧缓存启动失败；保留并移走专用 Wine prefix 的 `.cache` 后，原路径的最终 EXE 正常运行并通过 ARM 验证。生产代码未因此增加兼容绕过。复测同一路径下的新 EXE 时应使用干净的 Wine 镜像缓存。

## CMake API 通用封装回归

CMake 的 configure、build、install 统一使用 `CMakeBuildDir()` 和 `StagingDir()`（`StagingPath(...)`），默认构建目录为 `BuildDir()/cmake`。本地暂存安装使用 `BuildDir()/staging`，远程包默认保留其包级 `install/` 前缀。构建脚本通过 `SetCMakeBuildDir`、`SetStagingDir`、`SetCMakeBuildType` 修改目录和默认配置，通用编译器解析、ASM 驱动、工程全局 flags、并行及安装参数由 API 管理。内置 skill、API 文档和第三方库示例均优先使用这三个 API。

Linux 上使用真实 CMake 3.31.4 和 Ninja 运行 `python3 test_windows/verify_cmake.py ./vmake --arm`，验证了中文空格目录中的 C/CXX/ASM、静态库与 MODULE 库、可执行文件、安装、增量跳过和输入修改后的重建。覆盖 Ninja、显式配置集合的 Ninja Multi-Config、configure preset，以及 GNU ARM 裸机静态库；检查了产物的 ELF 架构和 VMake prebuilt 发布目录隔离。多配置生成器的可用配置集合由工程或 preset 声明，API 只统一选择配置。CMake build preset 会覆盖显式构建目录，因此 API 明确拒绝该参数，保留 configure preset 支持。

HK MCU SDK 的 libc 已使用通用 CMake API。原 Wi-Fi/BLE 配置及隔离副本中的 LVGL Widgets/QSPI 配置均完成 `distclean`、构建安装及增量检查；原配置、vendor 哈希及已有 picolibc 补丁保持不变。固件 ELF/HEX/BIN、资源和 demo 检查通过。Linux 作用域单测、vet 和 snapshot 通过，snapshot 基线无需更新。

`/home/spock/.vmake/repos/official` 的七个 CMake wrapper 已同步：cjson、curl、libsrtp2、mbedtls、usrsctp、wolfssl、zlib。移除手工并行参数，cjson 使用安装目录 getter，usrsctp 的局部 C flags 与工程全局 flags 合并。隔离缓存中的 cjson、curl、libsrtp2、mbedtls、usrsctp、zlib 构建、安装及增量检查通过。wolfssl 5.7.2 在 GCC 12.3 下于 `src/tls.c:1066` 触发 `-Werror=stringop-overflow`；同源码、原功能选项和旧构建参数也复现。仅在独立诊断工程加入 `-Wno-error=stringop-overflow` 后，经未修改的官方 wrapper 完成 API 三阶段及增量验证；官方配置和第三方源码未加入该抑制措施，默认构建仍受此既有问题影响。

Windows EXE 使用 `CGO_ENABLED=0` 交叉编译。Wine 下复跑 ARM 固件、中文空格与长路径、超过 32 KB 参数、安装和增量验证，CMake API 定向单测也单独验证 Windows 路径行为。Wine 未用于实际运行 Windows CMake；原生 Windows workflow 新增 `verify_cmake.py ./vmake.exe --arm`，覆盖 CMake 的 native 与 ARM 三阶段构建。该 CI 本轮未触发，仍须独立验收。

## 原生 Windows CI

`.github/workflows/windows.yml` 在 `pull_request`、每周 `schedule` 与手工 `workflow_dispatch` 触发。所有步骤先用 `scripts/ci_preflight.py` 在仓库外创建一次性 `HOME`/`VMAKE_HOME`/`VMAKE_CACHE`/`TMPDIR`/`GOCACHE`/`GOMODCACHE` 临时根并验证 Git 不会发现外层仓库，随后由 `scripts/ci_checkout_guard.py` 在构建/测试前捕获并在结束时核对 branch/HEAD/index/tracked diff（兼容 detached HEAD；发现变化即失败并上传 guard 证据）。它继续使用固定版本及 SHA256 的官方 ARM 资产，安装所需 MinGW/MSYS 工具，关闭 CGO，运行作用域内的 vet 和 `go test -json` 单测、CMake 与 ARM 验证；`scripts/ci_required_tests.py` 输出 skip 清单，并强制 Issue 09 Git 边界回归、`TestURLReadsOrigin` 与 `TestManifestPathModuleRoundTrip` 必跑且不得缺失、跳过或失败。

单测仍显式跳过 `TestDeclarePackageTargetsDeclarativeWiring`：该声明期夹具依赖宿主工具链解析与 Windows 路径规范化，目前尚未在 `windows-latest` 真机复现通过；follow-up 是在 Windows runner 去掉 `-skip` 运行，修复发现的路径/工具链差异后移除过滤。Windows snapshot 仍未启用，因为 `test_data/_snapshot/baseline-windows/` 尚未在 Windows 真机生成并提交；待基线存在后可用临时 `VMAKE_HOME` 启用 PR 子集（不得 `-update`）。本轮没有触发远程 CI；Wine 结果不等同于 Windows 真机验收。

## 测试隔离与 Linux CI 门禁

Linux/macOS 的 `.github/workflows/ci.yml` 保留 gofmt、CGO 禁用 build/vet 与作用域单测，并新增 Linux 关键 fixture（`01_simple_c`、`02_with_config`、`03_multi_target`、`05_conditional`、`18_config_header`、`19_config_defines`、`21_root_package`，每个 fixture 使用独立临时状态）、Linux snapshot 子集（`scripts/ci-snapshot-subset.txt`，无 `-update`）、race 核心包（`./pkg/api ./pkg/config ./pkg/kconfig ./pkg/toolchain ./pkg/repo ./internal/scriptfs`）和 coverage 门禁。所有 job 在首个编译/测试前运行 `scripts/ci_preflight.py`，前后运行 `scripts/ci_checkout_guard.py`；单测/snapshot job 用 `scripts/ci_required_tests.py` 输出 skip 清单并阻断必需测试缺失或跳过。覆盖率门禁在 Linux 运行 `sh scripts/coverage.sh`：它在独立临时根执行 `-covermode=atomic` 全作用域测试，记录并校验总加权基线、`pkg/kconfig`/`internal/scriptfs` 及 `pkg/pipeline` 和 `cmd/vmake` 关键文件阈值；阈值失败时退出非 0。Windows 快照/CMake/ARM 仍需真机 runner 验收，Linux 本地结果不替代 Windows 真机结果。

本地 `SetGit` 包通过 `ctx.SourceDir()` 直接使用 `.vmake_deps/src/<canonical-key>/src`，包内无需创建 `src` 符号链接。长路径验收覆盖产物路径；启动外部进程的工作目录需保持在 Windows `MAX_PATH` 范围内，Wine 对超过该范围的工作目录也会启动失败。本轮验证了中文工程根目录，未扩展为任意 Unicode 源文件名或任意第三方工具的编码保证。

## 构建性能（2026-11-18）

Windows 上 `vmake build` 的固定开销明显高于 Linux/macOS，CMake 第三方包最明显。本轮在 Linux 上对同一代码路径做了分阶段实测并修复三处重复 I/O；Windows 真机数字需用下方基准脚本确认（本轮没有 Windows 主机）。

测量方法：`python3 test_windows/bench_build.py ./vmake --json`（临时工程，3 次取最小；CMake 的 4 个阶段变体用于归因；`--tus 50 --object-mb 1` 测大产物）。修复前后（Linux，修复前为 7cf5d4c 的干净构建）：

| 指标 | 修复前 | 修复后 |
|---|---:|---:|
| 空 void target（启动+工具解析） | 15.3ms | 16.2ms |
| `CMakeConfigure`（已缓存） | 44.3ms | 30.7ms |
| + `CMakeBuild` | 114.0ms | 90.3ms |
| + `CMakeInstall` | 133.2ms | 99.3ms |
| bare `cmake --build`（同树） | 57.9ms | 57.7ms |
| 100 TU 原生 target no-op | 35.1ms | 27.0ms |
| 50 TU × 1MB object no-op | 90.6ms | 22.9ms |
| 首次 CMake 构建 | 395.7ms | 339.7ms |

修复内容：

1. `CMakeConfigure`/`CMakeBuild`/`CMakeInstall` 原先每次都读取并 SHA-256 整个 cmake 二进制（约 12MB），Build/Install 的摘要算完即丢。现在 Build/Install 只解析路径，configure 的摘要按 stat 身份在进程内缓存，同一构建的多个 CMake 包共享一次读取；重配置写 stamp 时也不再重复读取。
2. 增量检查原先对所有产物按内容哈希，链接动作还会把该 target 的全部 object 与依赖产物/prebuilt 库当输入再哈希一次。现在产物与构建链输入（object、`DepArtifacts`、prebuilt 源）按 size/mtime/mode 校验；用户输入（源文件、头文件、脚本、`AddPostLinkDeps`）仍按内容哈希。`actionRecordVersion` 升到 4，升级后第一次构建是一次全量重建。
3. 每个 TU 的每个依赖头原先都重新 `filepath.EvalSymlinks`。现在按构建缓存，每个唯一路径只解析一次。Windows 的 `filepath.EvalSymlinks` 在 `toNorm` 中为每个路径组件调用一次 `FindFirstFile`，重复解析的代价明显高于 Linux 的 lstat。

Windows 上的放大因子（未在真机复测，供解读 Linux 数字）：`CreateProcess` 与 MinGW 工具启动、Defender 实时扫描、NTFS 元数据；同样的 I/O 在 Windows 上按经验通常是 Linux 的 3–10 倍。剩余且本轮未消除的固定成本：每次构建的 2 次 `<cc> --version` 与 8 个工具二进制的哈希（构建键需要）、`CMakeConfigure` 每次仍遍历 `SourceDir()` 收集指纹输入、Windows 上首次构建每 target（或每条链接/归档命令）写一次 response file（之后命中缓存，不再写删临时文件），以及真实编译/链接本身。

Windows GNU 参数落盘的现状：编译把同一 target 中 flags 相同的 TU 共享的 `-I`/`-D`/flags 写入 `<buildDir>/state/rsp/rsp-<sha256[:16]>.rsp`，链接与归档把整条 argv 写入同一目录；命令行用 `@` 引用并按 `commandPath` 相对化，缓存缺失或长度不完整时，各进程持有同目录旁的 `rsp.lock` 再次检查并发布。已发布的文件只读复用，`clean`/`distclean` 随构建目录删除。改动后真机耗时用 `test_windows/bench_build.py` 复测并补充到本节。

排查建议：`vmake build -v` 中的 `cmake configure (cached): ...` 表示只剩本轮修复的固定开销；出现 `cmake configure: fingerprint changed for ...` 则是一次完整重配置，通常由 `PATH`/`CMAKE_*` 环境变化或新增 `.cmake` 输入引起，代价远高于哈希。Windows 真机上可用 `test_windows/bench_build.py` 对比修复前后，并把 JSON 附到本文。

`python3 test_windows/verify_cmake.py ./vmake` 在 Linux 上全量通过（含 configure 计数 oracle）；`test_data/_snapshot` 的单 fixture 对比也保持一致。

Windows GCC 编译工作目录以外的源文件时，vmake 将向上跨目录的源路径折叠为绝对路径。编译器据此查找多层相对引用的头文件。外部源的 `__FILE__` 和调试信息可能包含该绝对路径。

## Response file 缓存验证（2026-11-19，Wine）

`deepin-wine11-stable`（wine-11.0）下用 `test_windows/verify_arm.py deepin-wine11-stable vmake.exe` 跑通 ARM 固件全流程（构建、安装、无修改跳过、依赖/链接脚本增量、HEX/BIN 恢复、rebuild、distclean），工程根分别验证了普通路径与 `中文 space/固件项目`。Windows 侧使用本机已有的 `vmake-tools` ARM 定义：把 `arm-gnu-toolchain-15.3.rel1-mingw-w64-x86_64-arm-none-eabi.zip` 放进 Wine profile 的 `~/.vmake/extensions/ci-arm`，`vmake ext trust ci-arm` 后由 vmake 安装到 `%USERPROFILE%\.vmake\toolchains\windows\amd64\arm-none-eabi\15.3.rel1`；不需要重新下载。

构建目录只产生 4 个内容寻址 rsp：firmware 的三个 TU 共享一份 91 B 的 `-Iinclude -O0 -g -mcpu...`，support 的 2400 个宏一份 73 KB，链接一份 434 B，`ar` 一份 103 B；没有 `vmake-*.rsp`，无修改构建与增量构建都不重写这些文件。`compile_commands.json` 仍是展开参数，产物哈希匹配 `arm_expected.json`。`verify_arm.py` 原先把工程配置写到 `.vmake/config.json`（当前 CLI 不读取该文件，ARM 工具链不会被选中），已改为 `configs/default.json`。

Wine 未覆盖宿主 MinGW 工具链的 `01_simple_c` 与 CMake 路径；原生 Windows CI 仍是最终验收，`bench_build.py` 的 Windows 数字也需在真机复测。

## 无宿主 GCC 的跨 unit 装配：Windows 真机发布门槛

**引入显式声明前的基线**：在隔离的 `deepin-wine11-stable` 11.0 环境（Windows x64 版 `vmake.exe`、ARM GNU 15.3.rel1、无宿主 GCC）中，从 `cmd/vmake/testdata/toolchain-demand` 的临时副本运行：

```text
vmake.exe inspect --unit firmware
vmake.exe build --unit firmware --install
```

`app` 显式用 ARM 工具链，`firmware:bundle` 只用 `UseTargetOutput("@app://app:app")` 读取 ELF。旧配方的两条命令均因 `unit "firmware"` 缺少 `gcc` 而失败。仅作为诊断对照，在后一个命令追加 `-s @firmware:toolchain=arm-none-eabi` 后，安装的 `bundle.img` 是 ARM ELF。首次、无修改重复、修改 `app/main.c` 中的标记再构建，装配回调执行次数分别为 **1 / 0 / 1**，最后一次安装内容包含新标记。这不是产品配置建议。

使用旧配方时，Wine 中的隔离 demo 与 SDK 在 `hlt53-k137` 的 `ai-companion` 和 `ota-minimal` 上均停在该宿主 GCC 检查，未生成交付物。

不能仅按 `TargetVoid` 或是否观察到 `act.Env()` 判定可复用：回调可以直接执行 `exec.Command("gcc", ...)`，不触及任何 VMake 工具访问器。实验原型在同路径将 A 替换为 B 后仍安装了 A 的输出，甚至删除编译器也返回成功。`TestIncrementalVoidRequiresCurrentCompiler` 对这一路径、执行期 `CC`/`Env` 及声明期捕获的 `Env` 均要求 A → B → 缺失分别产出 A、产出 B、失败。未声明的普通包保留原有编译器绑定。只有在 `OnConfig` 显式调用 `SetCompilerIndependent(true)` 的装配或策略包才跳过工具绑定，动作仍使用原有的增量记录。

同一隔离 Wine 环境使用新声明重跑 `cmd/vmake/testdata/toolchain-demand`：未给 `firmware` 传工具链覆盖，`inspect` 成功，三次 `build -i` 安装的 `bundle.img` 均为 ARM ELF；回调执行 **1 / 0 / 1** 次，最后一次含改后的上游标记。

在隐藏宿主 GCC 的 Linux 隔离副本中，对这两个真实产品执行 `inspect` 和 `build --unit firmware -i`，均未覆盖消费端工具链。装配目标三次状态都是 `built / up-to-date / built`；两次未改输入的 HEX 哈希一致，改上游 ELF 后哈希变化，OTA 产品也安装了 bootloader 和 OTA 包。另在外部签名配置中，同路径替换签名器内容会重包；删去签名器后，即使已有成功记录，构建仍明确报告缺少该签名器。

**待真机验证**：先在工作台和 CI 部署支持该方法的 VMake，再发布使用它的 SDK tag。在仅具备 ARM 工具链及产品所需非编译器工具的 Windows 机器上，无宿主 GCC、不传工具链覆盖，从 demo 根目录分别运行（PowerShell）：

```powershell
foreach ($sku in 'ai-companion', 'ota-minimal') {
    $cfg = "products/puya/py32f539/hl/hlt53-k137/$sku"
    vmake inspect -c $cfg --unit firmware
    vmake build -c $cfg --unit firmware -i
}
```

每个配置核对 `install/bin` 的 HEX、分区 BIN 与烧录清单；OTA 还须有 bootloader 和升级包。逐配置验证冷构建、原样重跑和上游 ELF 字节变化时，装配执行 **1 / 0 / 1** 次，构建报告的产物哈希与实际安装文件一致。Windows 交叉编译、Linux 回归和 Wine 均不计入该发布门槛。

## Header path case-folding (pending)

`pkg/build/header_check.go` 的 `pathCanonCache.realPath` 缓存目录与真实路径，不再做大小写不敏感的基名规范化。Windows 上 `#include "Foo.h"` 命中磁盘 `foo.h` 的工程需要真机验证：在 Windows 复制一个大小写不匹配的包含用例（本地包与远程包各一），确认 header audit 不误报/漏报；若确实回归，在路径规范化时处理大小写差异并加 `//go:build windows` 测试。Linux CI 无法覆盖该行为。
