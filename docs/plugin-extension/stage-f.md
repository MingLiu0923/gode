# 阶段 F · 插件开发、调试与分发验收

2026-12-15 · [平台规划](../gode-plugin-platform-v2.md) · [协议](../plugin-extension-protocol.md) · [SDK](../../pkg/godeplugin/README.md) · [冻结清单](stage-f-host.sha256)

> 下文的冻结包、耗时与截图保留首次验收结果。请从[审查修复与复验](stage-f-review.md)获取当前候选包、修复后的行为和复测命令。

## 快速试用

从 Gode 独立工作树根目录运行，`PLUGINS` 指向配套的 `gode-plugins` 工作树。以下示例使用 Apple Silicon 的本地候选包。`dist/` 不进入 Git，干净检出可用文末的构建命令生成新产物。

```sh
PLUGINS="$(cd ../gode-plugins-platform-v2 && pwd)"
GODE="$PWD/dist/plugin-platform-v2-f/Gode.app/Contents/MacOS/Gode"
DIR="$PLUGINS/dist/development/spreadsheet"

"$GODE" plugin validate "$DIR"
"$GODE" plugin test "$DIR"
"$GODE" plugin dev "$DIR" --watch
```

1. `validate` 只读取成品目录。检查 ID、版本、线协议、最低宿主、当前平台程序、声明资源、菜单和权限。每个提供者独立列出渲染选择和不可用能力。`--json` 便于脚本读取。没有可用入口时返回非零状态。
2. `test` 显示该构建的 SHA-256 和权限，核对后输入 `yes`。自动化只对已审阅的构建传 `--approve SHA256`。清单、程序或已声明页面资源变化后旧摘要失效。开发摘要不包括样例和回放脚本，不等于市场归档的 SHA-256。
3. `dev` 默认把包内样例复制到新的临时工作区，退出后保留已打开的样例目录，以免丢失试用时保存的内容。使用 `--workspace DIR` 可明确选择已有工作区。开发授权仅作用于本窗口。文件打开方式仍由用户单独选择。
4. 确认「信任并加载」后，使用文件树或标签的「打开方式」。当前内置编辑器中的文件只有一个匹配的开发入口时，也可点「用开发版打开当前文件」。插件中心支持按后缀查找纯编辑器插件，查看文件类型不会启动插件。
5. 在源码目录修改插件，再执行相同的构建命令。`--watch` 不自动运行构建脚本。也可在「设置 → 插件市场 → 插件源与本地加载」选择本地成品目录。停止开发会话后恢复市场版本，遇到未保存的修改要先处理文档。

### 三个可运行的开发包

```sh
python3 -B "$PLUGINS/scripts/build-dev.py" examples/plugins/properties --output "$PLUGINS/dist/development/properties"
python3 -B "$PLUGINS/scripts/build-dev.py" "$PLUGINS/plugins/gode.spreadsheet" --output "$PLUGINS/dist/development/spreadsheet"
python3 -B "$PLUGINS/scripts/build-dev.py" "$PLUGINS/plugins/gode.canvas" --output "$PLUGINS/dist/development/canvas"
"$GODE" plugin test "$PLUGINS/dist/development/canvas" --native
```

构建脚本在相邻临时目录准备程序、`gode-plugin.json`、声明的 UI 资源、`gode-plugin.test.json` 和样例，全部成功后替换同一插件的开发产物。请选择专用目录。脚本拒绝未知的已有输出目录以及先前输出里的符号链接和额外文件。不要在输出目录中保存工作副本。正式包使用 `scripts/package-plugin.sh` 或宿主示例的 `scripts/package-properties-plugin.sh`，不分发回放样例、开发标志和构建标记。

### 调试与诊断

```sh
python3 -B "$PLUGINS/scripts/build-dev.py" examples/plugins/properties --debug --output "$PLUGINS/dist/dev-debug"
"$GODE" plugin dev "$PLUGINS/dist/dev-debug" --watch --debug
```

构建参数 `--debug` 保留 Go 符号并关闭优化、内联。启动参数 `--debug` 只为指定开发进程设置 `GODE_DEBUG_ATTACH=1`，面板显示其 PID。使用 `dlv attach <PID>`，进程更换后重新核对 PID。Gode 不开放远程调试端口，也不修改操作系统的调试权限。

[开发者面板](../../internal/ui/plugin_developer_panel.go) 显示入口、实际协商能力、已授予与拒绝的权限、进程状态、代次、会话、视图、等待发送与等待响应数。每个实例保留最近 32 次 RPC 的已知方法名、毫秒耗时和结果类别。未知方法统一显示为 `other`。不记录 RPC 正文、字段内容、绝对路径或错误原文。开发进程使用临时主目录和私有偏好，不继承正式插件的配置、凭据或持久状态写入通道，也不收集该开发进程的标准错误日志。

## 热加载的安全边界

| 触发条件 | 宿主行为 |
| --- | --- |
| 同目录、ID 不变、没有新增权限 | 每 600 ms 扫描一次，连续两次完整摘要一致才受理。版本号未变时也能识别内容变化。重复检查相同内容不会重启正常实例 |
| 仅修改 HTML、CSS、JS 或已声明资源 | 重建对应独立页面，继续使用原进程和撤销历史。页面可通过 `setViewState` 保留当前分栏的缩放、平移、选择等信息。请求上限为 8 KiB，内容只在内存中 |
| 输入、组词、拖动、保存中或外部修改 | 未提交时保留原实例。活动页面需在两秒内确认输入状态。超时同样保留原实例，完成操作后可按「重试」 |
| 清单或程序发生变化 | 在专用目录复核摘要并私下握手。再次检查编辑状态，冻结写入，核对磁盘基线和所有会话。脏文档要求插件版本不变，新旧模型序列化均逐字节匹配已确认备份。恢复分栏和可验证的视图选择，不回放修改操作 |
| 候选退出、超时或部分恢复失败 | 正式切换前有 450 ms 的进程观察期，随后核对每个会话及文件。任一失败时不发布候选，解冻原进程并释放候选。成功时一次性发布，旧代次失效，完整切换会明确提示撤销历史已重置 |
| 新权限或变更 ID | 新增权限列出差异并等待重新确认。拒绝保留原授权和当前实例。ID 变化时先结束本次开发，再建立新会话 |
| 切换完成后的后续崩溃 | 按最后一份成功备份进入文件恢复流程，不用旧代次的快照覆盖之后的新编辑。页面草稿标记只保护热刷新，不能代替正式保存或崩溃备份 |

[候选管理](../../internal/plugins/dev_transition.go) · [文档迁移](../../internal/plugins/dev_restore.go) · [输入确认](../../internal/pluginweb/memory.go) · [故障回放](../../internal/plugins/dev_replay.go)

## 分发与兼容

- 线协议仍为 1。宿主和公开 SDK 共享[兼容样例](../../pkg/godeplugin/testdata/compatibility.json)以及包含 15 对请求和响应的 [CSV 交互记录](csv-session.json)。原有五组覆盖旧入口、新编辑器、WebView 回退、v1 与面板混合、未来可选能力。审查后新增独立命令与绑定到扩展的命令两组。
- 市场索引的 `capabilityProfile` 可省略。存在时逐入口评估首选、备选、部分支持与缺失能力，下载后和真实清单比对。安装还需核验平台、最低版本、包标识、摘要及权限。更新按当前授权计算新增项，取消后保留旧包。移除的权限不再保留，之后重新申请仍需确认。
- [双仓工作流](../../.github/workflows/plugin-platform.yml) 在三个系统上运行本仓库的契约测试。跨仓构建仅在相关主分支推送或手动选择可信引用时运行，检出不保留 Git 凭据。本地已运行[双仓校验脚本](../../scripts/check-plugin-pair.py)，未推送分支或触发远端工作流。
- 开发工具及本地候选包没有修改官方市场索引或正式版本号。正式上架前需填写实际提供所需能力的最低宿主版本，并单独执行发布流程。

### 平台与隔离级别

| 平台 | 原生插件进程 | 页面能力与验收范围 |
| --- | --- | --- |
| macOS arm64 | 当前用户，独立进程，无系统级沙箱 | 在真实桌面验证非持久 WebView、本地资源白名单、页面身份和消息隔离。无法启用受限页面时按清单回退 |
| Linux amd64 | 当前用户，独立进程，无系统级沙箱 | 宿主与测试程序交叉编译。默认只协商原生渲染器。未进行该系统的桌面、输入法及多屏验收 |
| Windows amd64 | 当前用户，独立进程，无系统级沙箱 | 宿主与测试程序交叉编译。使用独立构建副本和摘要复核，默认原生回退。未进行该系统的桌面、输入法及多屏验收 |

**只运行可信的本机插件。** 清单权限控制宿主愿意提供的服务。操作系统仍允许本机程序以当前用户身份自行访问文件、网络和其他系统接口。临时目录与受限页面不构成程序沙箱。

## 本地验收记录

### 候选产物

宿主由独立分支的工作树构建，基础版本仍显示 0.7.12。以摘要区分本地候选版。表格与画布各自提供 macOS 和 Linux 的 amd64、arm64 包，以及 Windows amd64 包。示例和验收记录由 Git 忽略。

| 文件 | SHA-256 |
| --- | --- |
| `dist/plugin-platform-v2-f/SHA256SUMS` | `723736157babcd767812f4f840c53e223db6eb06ac61f29e360cd09ce6e440f1` |
| `Gode.app/Contents/MacOS/Gode` | `a1f9ef5bdffa51faaaa2ace2fc759475afd72deee1221cf7420dedb2492a9b64` |
| `dist/plugin-platform-v2-f-examples/properties.zip` | `6f71809e16269cd4351f3a64cce0012e6c8d6a0aee86618427ab7f8941cc8ab3` |
| 插件仓库 `dist/stage-f/spreadsheet/` 的 macOS arm64 包 | `337f9dd78861001336278fbb63ec2f732de71c1c31df087e82be128cedaa3fdd` |
| 插件仓库 `dist/stage-f/canvas/` 的 macOS arm64 包 | `052b188765bd177c4a8531ab8a491bc69ca11290dd8be91c347f7a9634ca615c` |

- `dist/plugin-platform-v2-f-acceptance/market/` 保存初装、拒绝扩权、升级成功和卸载后的临时安装记录。`tests/` 保存自动化回归、滚动计时和双仓校验摘要。`screens/` 为无窗口 UI 测试生成的授权、暂停、回退和权限差异界面。
- `trial/` 包含独立编译的表单样例源码、两个仅供验收的 0.1.1 测试包和修改后的样例。测试包使用与原示例相同的 ID，只能在空白测试配置中作为模拟升级使用。请勿上传到市场或覆盖日常安装。
- 插件仓库的 `dist/development/` 是本机开发包，`dist/stage-f/` 是安装包及本地索引。索引引用本机文件 URL，移动目录后需重新生成。旧阶段的安装包与校验清单保留。

### 同一宿主上的桌面检查

使用独立临时用户目录和仅含三款示例的本地市场。为与正在运行的日常版本区分，测试应用副本仅修改应用名称、标识和文件关联。实际可执行文件与签名校验通过的候选版逐字节相同。安装、拒绝新增权限、更新、禁用、重新启用和卸载前后校验程序摘要不变。

| 插件 | 路径与实际结果 |
| --- | --- |
| Properties | 从 0.1.0 更新到本地试验包 0.1.1。只新增工作区读取，取消后仍保留 0.1.0 及两项文档权限。确认后双击 `.pilotprefs` 调用插件提供的「切换到预发布」按钮。保存只把 `localhost` 改成 `staging.example`，其他字节未变 |
| Spreadsheet | 从阶段 C 的 0.1.0 实际归档升级到 0.2.0。插件中心新增 `.xlsx`，同时保留 `.csv`、`.tsv`。在桌面打开示例工作簿并切换到「汇总」，原工作簿未改变 |
| Diagram Canvas | 以阶段 E 归档为初始 0.1.0，使用重新标记的本地 0.1.1 验收包更新。开发目录在当前窗口临时覆盖，停止后恢复已安装版本。只改 CSS 时进程代次不变 |
| 入口与进程 | 单独安装纯编辑器时显示 1 个已启用，装齐显示 3 个，查看详情不启动进程。全部停用后 3 个已安装、0 个启用，重新启用但不打开文件时保持停止。卸载后记录与目录均为空 |

另外在开发构建上实测 Delve 附加自建 Properties 进程，识别 `main.main` 后分离。测试同版本重建、无效提供者及取消新权限后仍能保存原有编辑。画布在输入中拒绝换页，提交后页面来源改变，缩放 103%、节点选择、未保存标题和撤销历史保留。只换同版本二进制时进程变更，已确认内容恢复、撤销历史重置，新进程保存后 6 个节点及 6 条连线未变。

实机曾出现页面确认超时，原实例和草稿保留，重试成功。新进程切换和页面刷新均不保证浏览器尚未交给插件的任意 JavaScript 状态可跨进程恢复。标题和节点输入框曾因保留焦点而滞后显示撤销结果，已改为只保护真实输入及组词状态，页面实测和三项脚本回归通过。

### 自动化覆盖

- 宿主 `CGO_ENABLED=0 go test -p 2 -count=1 ./...` 通过，覆盖 27 个有测试的包。启用大文件、旧版 Atlassian 0.3.1 原包、本机三款示例、开发目录和滚动测试。旧版插件通过回环模拟服务验证，未修改原安装包。
- 核心包、插件管理、页面、SDK、示例和开发 UI 专项竞态测试通过。初轮竞态测试的 IPC 关闭用例出现一次两秒超时，单独重复 12 次及后续两轮降低包并发的整组测试均通过，没有更改 IPC 代码或测试超时。
- 插件仓库的全部 Go 测试和竞态测试通过。`go vet ./...`、`go tool mygo vet .`、Go 格式检查、Python 清单与资源检查、画布输入脚本测试通过。Linux 和 Windows amd64 交叉构建包括宿主、CLI、插件管理、UI、页面和 SDK 测试程序。
- 双仓校验比对 22 份 SDK 实现与契约文件。表单 1 组、表格 3 组、画布页面及原生回退各 4 组，共 12 组。编辑样例覆盖分块快照、阻塞发送超时、重复操作、拒写、备份、模拟外部修改、持久化后进程退出、确认丢失和恢复。工具面板各自验证打开、视图与关闭。10 个平台归档均通过摘要、大小、权限与能力复核。
- [安装生命周期测试](../../internal/plugins/distribution_acceptance_test.go) 还检查使用中的文档阻止替换、旧句柄失效和卸载清理。无本地旧包的 CI 使用临时重标版本作为升级起点。独立的 macOS 双页面检查连续四轮共 8 个独立来源，回环测试端点收到 0 次意外请求。

### 滚动计时

[稀疏表格测试](../../internal/ui/plugin_grid_archive_test.go) 每轮 10 万行 × 100 列，连续滚动 240 次，逐次检查实际视口和当前行号。处理时间记录无窗口 UI 输入和绘制。等待分页完成后的总耗时另外计算。这里无法测量真实屏幕帧率。

| 环境 | 首次可操作 | 每轮处理 P95 | 最慢处理 | 每轮含分页 P95 |
| --- | --- | --- | --- | --- |
| 同时进行桌面验收，3 轮 | 410–656 ms | 16.64、35.65、23.20 ms | 298.43 ms | 19.71–44.18 ms |
| 关闭测试窗口后单独执行，5 轮 | 403–428 ms | 8.67、7.38、6.77、6.96、6.62 ms | 22.67 ms | 11.63–11.91 ms |

各轮均为 28 次查询、峰值 2 个在途请求、最多 12 个缓存页，末次缓存 JSON 为 579,578 字节。每步等待在途读取完成，该用例取消率为 0%，快速中断另有独立测试。单独执行的五轮达到 16.7 ms 建议目标，并行验收时未稳定达到。单独 CPU 采样中软件光栅绘制累计约 23.7%，网格控件构建约 7.2%，宿主分页调用约 0.3%。这些数字不包括插件子进程 CPU，也不能据此归因并行运行的长尾。

## 复测命令

在宿主仓库根目录使用页首的 `PLUGINS` 和 `GODE`。校验现有候选与复跑双仓检查时不会覆盖冻结目录。

```sh
./scripts/freeze-grid-host.sh --verify
./scripts/freeze-grid-host.sh --stage-e --verify
./scripts/freeze-grid-host.sh --stage-f --verify
cmp docs/plugin-extension/stage-f-host.sha256 dist/plugin-platform-v2-f/SHA256SUMS
python3 -B scripts/check-plugin-pair.py "$PLUGINS" --gode "$GODE" --archives
(cd dist/plugin-platform-v2-f-acceptance && shasum -a 256 -c SHA256SUMS)
```

从干净检出复跑时，可直接执行 `python3 -B scripts/check-plugin-pair.py "$PLUGINS" --archives`，脚本会在临时目录编译宿主和示例。需要新候选时，运行 `./scripts/freeze-grid-host.sh --stage-f /path/to/new-output`。已存在的输出目录会被拒绝。独立工作树的本地验收版本未提交、未合并或发布。

```sh
export GODE_TEST_GRID_PLUGIN="$PLUGINS/dist/stage-f/spreadsheet/gode-plugin-spreadsheet_0.2.0_darwin-arm64.tar.gz"
export GODE_TEST_GRID_PREVIOUS="$PLUGINS/dist/spreadsheet/gode-plugin-spreadsheet_0.1.0_darwin-arm64.tar.gz"
export GODE_TEST_CANVAS_PLUGIN="$PLUGINS/dist/stage-f/canvas/gode-plugin-canvas_0.1.0_darwin-arm64.tar.gz"
export GODE_TEST_CANVAS_SAMPLE="$PLUGINS/plugins/gode.canvas/sample.drawing"
export GODE_TEST_PROPERTIES_ZIP="$PWD/dist/plugin-platform-v2-f-examples/properties.zip"
export GODE_TEST_CANVAS_DEV="$PLUGINS/dist/development/canvas"
export GODE_TEST_SPREADSHEET_DEV="$PLUGINS/dist/development/spreadsheet"
export GODE_TEST_PROPERTIES_DEV="$PLUGINS/dist/development/properties"
go test -count=1 -race ./internal/plugins/... ./internal/pluginweb/... ./pkg/godeplugin/...
CGO_ENABLED=0 GODE_TEST_LARGE_SURFACE=1 go test -count=1 ./internal/ui/...
CGO_ENABLED=0 GODE_TEST_GRID_PERF=1 go test -count=5 -v -run '^TestSpreadsheetArchiveSparseScroll$' ./internal/ui
CGO_ENABLED=0 go run ./internal/pluginweb/testdata/offline
```
