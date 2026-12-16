# Properties 原生编辑器示例

这个独立进程把 UTF-8 的 `.properties` 文件显示成原生表单。它只依赖 [godeplugin SDK](../../../pkg/godeplugin/README.md) 和 Go 标准库。Gode 根据[清单](gode-plugin.json)发现文件后缀，根据插件返回的控件树绘制表单。宿主代码无需识别属性名或示例插件 ID。

## 构建和试用

在当前分支仓库根目录运行以下命令。脚本输出 ZIP 及其 SHA-256，并将[示例配置](app.properties)复制到同一目录，保留已有的同名配置文件。

```sh
./scripts/package-properties-plugin.sh --sample "$PWD/dist/plugins/properties.zip"
```

1. 运行当前分支构建的 Gode。打开一个可写的测试工作区，将 `app.properties` 放入工作区。
2. 在「设置 → 插件 → 插件源与本地加载」找到「通过安装包 URL 直接安装」。输入上一步输出的 ZIP 绝对路径和 SHA-256，点击「校验并安装」。先确认来源，再核对包 ID `example.properties` 及 `document:read`、`document:write` 两项权限。**只安装自己信任的本机程序。** 当前进程没有系统级沙箱。
3. 在文件树或标签上右键选择「打开方式 → Properties · example.properties」。也可以选择只读模式。单击临时预览仍使用内置处理。选择「工作区默认」或「用户默认」后，后续打开的同类文件会沿用该选择。通过「内置编辑器」可恢复原行为。
4. 修改 `server.host`，用 Enter、移出焦点或保存提交输入。切换 `server.enabled` 和 `server.environment`，用分组标签切换字段。`Reset` 恢复会话刚打开时的值。工具栏下拉菜单可以打开分栏、另存副本、重新载入或回到源码。两个分栏共享编辑和历史，分组与滚动独立。
5. 试用保存、撤销和重做。macOS 使用 `⌘S`、`⌘Z` 和 `⇧⌘Z`，其他桌面使用对应的 Ctrl 组合。保存全部也会提交未失焦的输入。保存失败时会保留原标签和修改。

**验证冲突**时，可先在表单里改一个值，再用外部编辑器修改同一文件。Gode 会阻止覆盖，可以先另存为工作区中的新文件。**验证恢复**时，请只在测试文件上操作。确认一次修改并等待备份完成后，让测试插件进程退出。在断开提示中查看恢复副本，或重新打开原文件。只有原文件基线、格式、提供者和版本都匹配时才能恢复编辑。恢复后历史从新会话开始，仍需手动保存。失联前尚未提交或未备份的输入可能缺失。

## 示例支持的格式

- 保留 UTF-8 BOM、注释、空白、键的顺序、重复键、原始分隔符、混合换行和未修改字段的转义形式。保存时只替换改动值的原始字节区间。数值保留文本形式，前导零不会被消除。
- 值为 `true` 或 `false` 的字段使用开关。紧邻键上一行的 `# @choices development|staging|production` 声明下拉选项。分组取键的第一个点之前的内容，2 至 8 个分组时显示标签。字段 ID 按原文件位置稳定分配。
- 示例编辑已有的单行值。新增、删除、重排键，或处理续行、含换行的转义值、非 UTF-8 编码时使用内置源码编辑器。源文件最多 1 MiB，最多 400 个键，同时受 SDK 的控件树大小限制。撤销保留至多 256 次修改，修改前后的值合计不超过 8 MiB。
- 表单校验或解析失败会保留原文件。宿主不会把截断预览当成文件内容。保存副本不会清除原标签的未保存标记。

## 实现入口

| 文件 | 用途 |
| --- | --- |
| [cmd/main.go](cmd/main.go) | 启动标准输入输出服务，注册本地提供者 `properties` |
| [provider.go](provider.go) | 解析快照，构造控件树，处理编辑历史、视图选择与序列化 |
| [provider_test.go](provider_test.go) | 逐字节验证保真、分支历史、大小限制和错误输入 |
| [宿主集成测试](../../../internal/ui/plugin_editor_test.go) | 用真实 ZIP 验证授权安装、菜单选择、中文输入、保存并关闭和卸载 |
| [二进制集成测试](../../../internal/ui/plugin_editor_bytes_test.go) | 使用另一种文件格式和提供者，验证大文件完整往返与内置二进制保护 |

## 回归命令

```sh
go test -count=1 ./examples/plugins/properties/...
GODE_TEST_PROPERTIES_ZIP="$PWD/dist/plugins/properties.zip" \
  GODE_TEST_LARGE_SURFACE=1 CGO_ENABLED=0 go test -count=1 \
  -run '^Test(PropertiesPluginArchive|FileEditor|NativeSurface)' ./internal/ui/...
```

跨平台打包时可设置 `GOOS`、`GOARCH`。每个 ZIP 仅含目标平台的一个可执行文件和清单。安装测试必须使用与运行系统相符的产物。本机试用不会向插件市场发布文件。

## 在开发窗口试用

在 Gode 仓库根目录设置 `PLUGINS` 为独立的插件仓库路径，`GODE` 为支持阶段 F 的可执行文件。使用新的输出目录，不覆盖旧的示例包。

```sh
python3 -B "$PLUGINS/scripts/build-dev.py" examples/plugins/properties --output dist/dev-properties --debug
"$GODE" plugin validate dist/dev-properties
"$GODE" plugin test dist/dev-properties
"$GODE" plugin dev dist/dev-properties --watch --debug
```

只对亲自构建和核对过的程序确认运行。[回放清单](gode-plugin.test.json) 使用 `app.properties` 的临时副本。开发窗口获准后可在插件开发面板中点「用开发版打开当前文件」，或使用文件的「打开方式」。修改源码后再次执行第一条命令。程序内容有变化才会切换，完整进程切换会重置撤销历史。详见[开发与分发验收](../../../docs/plugin-extension/stage-f.md)。
