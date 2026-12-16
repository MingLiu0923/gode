# 阶段 C 验收与阶段 D 交接

2026-12-15 · [平台方案](../gode-plugin-platform-v2.md) · [网格契约](../plugin-extension-protocol.md#网格契约) · [Go SDK](../../pkg/godeplugin/README.md) · [宿主校验清单](stage-c-host.sha256)

## 使用表格编辑器

| 组件 | 位置 | 职责 |
| --- | --- | --- |
| 宿主 | Gode 工作树的 `dist/plugin-platform-v2-c/` | 打开方式、原生网格、选区、复制粘贴、文件授权、保存和恢复 |
| 插件 | `gode-plugins` 工作树的 `plugins/gode.spreadsheet/` | CSV 与 TSV 的解析、稳定身份、排序、筛选、原子编辑和保真输出 |
| 安装包 | 插件工作树的 `dist/spreadsheet/` | `gode.spreadsheet` 0.1.0，含五个平台的独立包与 `SHA256SUMS.txt` |

这些产物用于本地验证，未上架或发布新版本。宿主沿用基线版本号，确认构建时请检查摘要。构建目录受 Git 忽略，源码中的校验清单不能替代原二进制文件。跨设备交接时请同时复制冻结目录和清单。

1. 运行该宿主。macOS Apple Silicon 使用 `dist/plugin-platform-v2-c/Gode.app`。在「设置 → 插件 → 插件源与本地加载 → 通过安装包 URL 直接安装」输入本机安装包绝对路径和对应的 SHA-256。macOS 使用 `darwin-arm64.tar.gz` 或 `darwin-amd64.tar.gz` 结尾的插件包，Linux 使用相应的 `linux-*.tar.gz`，Windows x64 使用 `windows-amd64.zip`。
2. 核对插件 ID、摘要、`document:read` 与 `document:write` 后授权。插件以本机独立进程运行，当前没有系统级沙箱。仅安装可信程序。
3. 把插件目录中的 `sample.csv` 或 `sample.tsv` 复制到测试工作区。在文件树或文件标签上右键，选择「打开方式 → 分隔文本表格」。也可以选择只读、设为工作区默认或用户默认。仅安装插件或单击临时预览不会抢占原来的查看器。
4. 点击选中，拖动或按 Shift 配合方向键扩大选区。双击、按 F2 或直接输入进入编辑，顶部显示原始值。用 Tab 或 Enter 提交并移动，Esc 放弃草稿。支持系统的复制、粘贴、撤销、重做和保存快捷键。右键或通过网格右上角的菜单增删行列、重命名列。
5. 点击表头依次升序、降序、恢复原顺序。筛选框输入关键词后按 Enter 生效，清空后再次按 Enter 取消筛选。分栏里各自的排序、筛选和滚动位置独立，修改与撤销历史共享。保存会写回完整原件，排序和筛选不会重排行或删除隐藏行。

## 格式与边界

- 只编辑工作区内符合权限要求的 UTF-8 普通文件。`.csv` 使用逗号，`.tsv` 使用制表符。首条逻辑记录作为表头，可包含空名称和重名。无表头文件的第一条记录会出现在标题中。排序按文本比较，数字、日期、前导零、长整数和等号开头的表达式都保留为文本。
- 插件保留 BOM、各记录的换行、未修改字段的原始引号、嵌入换行、尾部空字段和不等长行。非法编码、NUL 或歧义引号不会被容错改写。打开失败后保留内置处理。空表可先通过菜单插入行或列。
- 文档与序列化输出上限各 64 MiB，单块 512 KiB。示例插件最多支持 1,048,576 个数据行和 16,384 列。单页最多 200 行 × 64 列、2 MiB。浏览默认按 64 行 × 16 列分块，只请求可见块，每个分栏最多两个在途查询和 12 个缓存页。
- 单次粘贴最多 10,000 格。剪贴板文本和最终编辑负载分别限 2 MiB。矩形须落在当前表格范围内，越界请先插入行列。宿主只为选区补查缺失的稳定 ID，遇到变更、重复 ID、只读格或无效数据时取消整批写入。一次成功粘贴对应一次撤销。
- 原件手动保存。插件确认修改后沿用阶段 B 的私有恢复副本、外部变更检测和另存副本流程。恢复只保证到上次成功备份。未提交草稿或尚未备份的变更可能无法恢复。

## 本地复测

在插件工作树执行以下命令。包名中的平台应与运行测试的操作系统一致。

```sh
go test -race -count=1 ./...
./scripts/package-plugin.sh plugins/gode.spreadsheet dist/spreadsheet
(cd dist/spreadsheet && shasum -a 256 -c SHA256SUMS.txt)
```

在 Gode 工作树运行。示例路径按 Apple Silicon 填写，`PLUGINS` 指向独立插件工作树的绝对路径。真实插件测试在临时用户目录执行，不需要预先安装到日常使用的 Gode。

```sh
export GODE_TEST_GRID_PLUGIN="$PLUGINS/dist/spreadsheet/gode-plugin-spreadsheet_0.1.0_darwin-arm64.tar.gz"
go test -race -count=1 ./pkg/godeplugin/... ./internal/plugins/...
CGO_ENABLED=0 go test -count=1 -run '^Test(Grid|NativeGrid|SpreadsheetArchive)' ./internal/ui/...
GODE_TEST_GRID_PERF=1 CGO_ENABLED=0 go test -count=1 -v -run '^TestSpreadsheetArchiveSparseScroll$' ./internal/ui/...
```

[整包测试](../../internal/ui/plugin_grid_archive_test.go) 覆盖权限确认、按需启动、排序后的编辑与粘贴、10,000 格同批提交和撤销、剪贴板隔离、只读、结构操作、筛选分栏、破损输入回退、崩溃恢复和卸载。未设置 `GODE_TEST_GRID_PLUGIN` 时只跳过需要外部包的测试。通用网格、查询协议与非 SDK 异常进程测试仍可在 Gode 仓库内独立运行。

## 性能与交互记录

2026-12-15 在 Apple M4、macOS arm64、Go 1.27.3 上运行上述整包测试。每次在临时目录安装真实的 `gode.spreadsheet` 0.1.0 子进程，创建 10 万行 × 100 列的稀疏 CSV，在 1340 × 760 的 MyGo 无窗口测试界面连续滚动 240 次。每次都检查视口前进及首个可见单元格的稳定行 ID。以下时间单位为毫秒。

| 轮次 | 选择编辑器到可操作 | 输入处理 P95 | 输入处理最慢 | 含分页和重绘 P95 | 含分页和重绘最慢 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1 | 470.04 | 6.67 | 24.46 | 11.57 | 24.46 |
| 2 | 378.31 | 6.72 | 36.77 | 11.64 | 36.77 |
| 3 | 385.77 | 6.56 | 9.56 | 11.50 | 12.50 |

三轮均发出 28 次分页查询，每个分栏的缓存峰值为 12 页，在途查询峰值为 2 个。最后缓存的页面按 JSON 重新编码共 579,578 字节，该数值不含 Go 对象开销。首屏计时不含安装和应用启动。输入处理统计滚动操作本身，含分页和重绘的统计还等待缺页回复和相应重绘。P95 达到 16.7 ms 目标，仍有个别长帧。该测试不测量屏幕合成或实际刷新率。

另在 macOS 实际窗口中按名称排序，将一个 2 × 2 区域粘贴到排序后的前两行，验证一次撤销、重做和保存。对比文件确认写入的是原第 11 和第 3 条数据记录，原始行序不变。筛选至一条记录后再保存，磁盘上仍有全部 12 条记录。Linux、Windows 宿主仅完成交叉构建和测试程序编译。

## 阶段 D 使用同一宿主

本次使用 [freeze-grid-host.sh](../../scripts/freeze-grid-host.sh) 固化宿主。macOS 构建沿用仓库的 AppKit 焦点修正和本地签名，另附 Linux 和 Windows 的 amd64 可执行文件。安装、升级表格插件前后都要在 Gode 工作树运行以下命令。

```sh
./scripts/freeze-grid-host.sh --verify
cmp docs/plugin-extension/stage-c-host.sha256 dist/plugin-platform-v2-c/SHA256SUMS
```

本次清单自身的 SHA-256 为 `8ebb53a4b78b49c2a71fb56af567f89051315a49e8f89e8e44f796f71092bd61`。校验脚本逐文件比对摘要，`cmp` 再检查清单是否与阶段 C 留存版本一致。重新构建的产物应使用新目录，不能替换这次验收基线。若确需重新选定基线，在 macOS 的 Gode 工作树运行 `./scripts/freeze-grid-host.sh /path/to/new-baseline`，完成回归后重新记录摘要。

接下来仅修改表格插件。增加 `source: "bytes"` 的工作簿入口，用 `tabs` 与 `grid` 表达工作表切换。核对原始值与显示值、公式、样式、合并区域和未编辑工作表。不能保真的工作簿降为只读或显式导出。如果现有协议缺少通用能力，先记录缺口和失败样例，再决定如何演进。本阶段没有实现 XLSX 写入。
