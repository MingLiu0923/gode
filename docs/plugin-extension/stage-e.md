# 阶段 E · 离线画布与工具面板验收

2026-12-15 · [平台方案](../gode-plugin-platform-v2.md) · [交互契约](../plugin-extension-protocol.md) · [SDK](../../pkg/godeplugin/README.md) · [候选宿主摘要](stage-e-host.sha256)

## 如何试用

阶段 E 在 Gode 里提供通用的页面、工具面板、菜单、快捷键、事件和工作区服务。实际画布位于独立的 `gode-plugins` 仓库。Gode 的生产代码不识别画布的文件后缀、节点类型或命令名称。已安装的旧插件仍使用协议 1，各项新能力分别协商。

| 位置 | 内容 |
| --- | --- |
| Gode 仓库 `dist/plugin-platform-v2-e/` | 本地候选宿主。macOS 使用 `Gode.app`。另有 Linux 和 Windows amd64 可执行文件 |
| 插件仓库 `plugins/gode.canvas/` | 画布读写、历史、原生控件、离线页面、三个工具面板和 `sample.drawing` |
| 插件仓库 `dist/canvas/` | `gode.canvas` 0.1.0 的五个平台包、`SHA256SUMS.txt`、供本机使用的 `index.json` 及示例 |
| 插件仓库 `dist/canvas/preview/` | 浅色、深色、只读、原生回退预览，窗口验收保存的 `edited.drawing` 和离线检查日志 |

这些 `dist/` 目录由 Git 忽略，复制工作树时另行保留。候选宿主仍显示基础版本号 0.7.12。请使用摘要确认构建身份。两端都未打正式发行标签或上传市场。

1. 打开阶段 E 候选宿主。进入「设置 → 插件市场 → 插件源与本地加载」，填写对应平台的归档绝对路径和 `SHA256SUMS.txt` 中的摘要。也可将本机 `dist/canvas/index.json` 作为独立本地市场源。移动目录后请检查索引中使用的绝对路径。
2. 查看插件 ID 和权限后再授权。画布申请打开和保存所选文档、使用离线页面、访问工作区目录元信息和保存本插件偏好。**插件可执行文件以当前系统用户运行，未启用系统级进程沙箱。** 仅安装可信的本机程序。页面的隔离策略独立于本机进程的权限。
3. 把 `sample.drawing` 复制到工作区。没有默认关联时双击仍按内置方式打开。右键文件选择「在画布中打开」或「打开方式 → 矢量画布」。也可以创建一个空的 `.drawing` 文件。
4. 在图形模式拖动节点、添加节点或连线。改名后按 Enter 提交。用 Gode 工具栏撤销、重做、保存。通过「文件编辑器选项」可在右侧分栏打开，或重载当前页面而保留已确认的模型。
5. 点「项目画布」在侧栏浏览目录，或用「只读打开画布…」选择同一工作区的另一份文件。点「查看画布事件」打开底部记录。侧栏的「画布指南」会打开独立工具标签。插件中心支持搜索、固定和最近使用的面板入口。

## 冻结与实机记录

先固化宿主，再在另一个工作树构建并安装最终画布包。安装前后均执行下列两组校验。

```sh
./scripts/freeze-grid-host.sh --stage-e --verify
cmp docs/plugin-extension/stage-e-host.sha256 dist/plugin-platform-v2-e/SHA256SUMS
./scripts/freeze-grid-host.sh --verify
cmp docs/plugin-extension/stage-c-host.sha256 dist/plugin-platform-v2-c/SHA256SUMS
```

| 核对项 | SHA-256 |
| --- | --- |
| 阶段 E 的 `SHA256SUMS` | `5b85ef7318f291846758fa89f1cb9cf6ffdd7f5658ef864fabaea92e1555d1e4` |
| 阶段 E 的 macOS 可执行文件 | `d4b9e5ea3ef8f426cd701c2d984c21fac047178dc6462a740d0a4f40f034815d` |
| 画布 0.1.0 的 macOS arm64 归档 | `7e174b52954fc3d520d79efd093507a575766f97ba15fd6f690587fcab9c0de2` |
| 安装记录中的页面资源与贡献声明 | `c11d01f0204a0dd1b0b821b30ec3f7622f9cfba646ea6335d62cd5a140f77ee0` |
| 阶段 C 的原始 `SHA256SUMS` | `8ebb53a4b78b49c2a71fb56af567f89051315a49e8f89e8e44f796f71092bd61` |

真实窗口使用 Apple Silicon、独立临时 HOME、空白插件目录和本地文件市场。为与已运行的日常窗口区分，仅调整测试应用副本 `Info.plist` 的应用标识、名称和文件关联。可执行文件与冻结版本逐字节一致。原始 `Gode.app` 通过签名验证。

- 安装前市场显示 0 个已安装插件。核对五项权限并确认后显示 1 个，编辑器和三个面板均注册。插件保持 `stopped` 直到明确激活。安装目录逐文件与归档一致。
- 验收样例初始 6 个节点、6 条连线。新增「核对地址」，连接到「物流配送」后使用 ⌘S 保存。读回 JSON 为 7 个节点、7 条连线，原有节点、连线和标题未变。页面重载获得新来源。左右分栏来源不同，能在左侧撤销、右侧重做，两栏共同回到保存点。
- 系统文件选择器选中另一份样例后，宿主和页面均显示只读，没有保存或修改入口。退出后该文件仍与原样例字节相同。
- 开发验证还覆盖拖动节点、修改标签、撤销、重做、目录筛选、保存偏好和通知刷新。早期构建切回标签时曾短暂空白，后续增加加载状态、10 秒超时和页面重试。重复挂载及候选版手动重载通过，未确认早期空白的唯一原因。

## 权限与平台边界

| 场景 | 实现及限制 |
| --- | --- |
| 页面 | [独立来源与请求路由](../../internal/pluginweb/bridge.go)。只启用通过隔离实测的 macOS 后端。每页独立非持久化会话，禁止跨页读取、任意导航、远程脚本和直接调用 Go。关闭页面撤销绑定。脚本和样式须在资源表内 |
| 其他平台 | Linux 和 Windows 已交叉编译宿主及测试程序，未执行当地桌面测试。当前不协商 `ui.webview/1`。有原生候选时可查看和编辑节点、名称、类型和坐标。拖动及新建连线只在图形模式提供 |
| 目录和文件 | 只有用户激活原生按钮才能请求目录或选择另一份文件。目录浏览跳过隐藏项和链接，仅返回元信息。选择器限工作区内的匹配文件。选择后重新验证身份，只开独立只读会话。没有通用路径读写接口 |
| 范围变更 | 主工作区切换后旧实例失效。附加目录变化会关闭目录面板、更新页面来源和失效旧选择，保留仍在编辑的文档。偏好按插件和工作区隔离，限 64 KiB，禁止存放凭据 |
| 异步更新 | 绑定会话、进程及视图代次。重复操作、旧序号、停用和过期授权均不能写入。通知在获得发送机会后复核订阅。通知只提示刷新，不替代保存事务。未提交的页面本地草稿不在恢复保证内 |

## 本地复测

在插件仓库中运行。重建产物时使用新输出目录，避免替换验收归档。切换平台时把下方插件名中的平台改为对应 GOOS 与 GOARCH。

```sh
python3 -B scripts/test_plugin_ui.py
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
./scripts/package-plugin.sh plugins/gode.canvas dist/canvas-check
(cd dist/canvas-check && shasum -a 256 -c SHA256SUMS.txt)
```

在 Gode 仓库中，令 `PLUGINS` 指向独立的插件工作树。测试使用临时用户目录。普通 UI 运行会跳过未配置的外部安装包用例。设置 `GODE_TEST_CANVAS_SCREENSHOTS` 可将原生回退预览写到指定目录。

```sh
export GODE_TEST_CANVAS_PLUGIN="$PLUGINS/dist/canvas/gode-plugin-canvas_0.1.0_darwin-arm64.tar.gz"
export GODE_TEST_CANVAS_SAMPLE="$PLUGINS/plugins/gode.canvas/sample.drawing"
export GODE_TEST_GRID_PLUGIN="$PLUGINS/dist/workbook/gode-plugin-spreadsheet_0.2.0_darwin-arm64.tar.gz"
export GODE_TEST_PROPERTIES_ZIP="$PWD/dist/plugins/properties.zip"
go tool mygo vet .
go test -race -count=1 ./pkg/godeplugin/... ./internal/plugins/... ./internal/pluginweb/... ./internal/config/... ./internal/engine/...
go test -count=1 ./pkg/godeplugin/... ./internal/plugins/... ./internal/pluginweb/... ./internal/config/... ./internal/engine/...
CGO_ENABLED=0 GODE_TEST_GRID_PERF=1 go test -count=1 ./internal/ui/...
```

[安装包回归](../../internal/ui/plugin_canvas_archive_test.go)覆盖同一包的两种渲染方式、菜单、只读选择、分栏旧版本拒绝、保存、撤销、资源替换与卸载。[页面路由测试](../../internal/pluginweb/bridge_test.go)覆盖页面身份、请求体、路径、重复提交和撤销绑定。[服务测试](../../internal/plugins/surface_services_test.go)覆盖跨工作区、目录游标、失效选择、文件替换、软链接和配额。普通测试不启动真实桌面。

在有图形环境的 macOS 上单独运行双页实测。它开启一个仅本机回环的测试端点，记录意外网络访问。四轮分别创建并销毁两个页面，核对真实 POST 正文、来源、页面间访问和定向刷新。本轮 8 个来源均不同，测试端点收到 0 次请求。

```sh
CGO_ENABLED=0 go run ./internal/pluginweb/testdata/offline
```

如需生成另一份候选宿主，执行 `./scripts/freeze-grid-host.sh --stage-e /path/to/new-output`，重新核对全部摘要。阶段 F 再接入开发目录授权、开发工具和热加载回滚，不复用已发布或已冻结的输出目录。
