# Gode IDE — 前端架构与实现计划（MyGo v0.11.1）

> 本计划与交互原型 [prototype.html](./prototype.html) 一一对应，作为 `gode` MyGo 原生前端重构与功能落地的正式设计蓝图。

设计总原则：**视觉基底与动效以 Winc 为主（浮岛卡片 + 4 套主题 + 轻盈克制），冲突解决与键位习惯采用 IntelliJ IDEA / GoLand，AI 原生联动与调试/测试/性能分析吸收 Passenger 精华。**

---

## 1. 视觉规范与设计 Token

### 1.1 岛式布局几何规范 (`internal/theme/metrics.go`)
| 常量 | 逻辑像素 (px) | 用途 |
| :--- | :---: | :--- |
| `IslandMargin` | `6` | 窗口四边到浮岛卡片的外边距 |
| `IslandGap` | `6` | 侧栏浮岛 ↔ 编辑区浮岛 ↔ 底部/右侧面板浮岛间距 |
| `RadiusIsland` | `10` | 浮岛卡片与大弹窗圆角 |
| `RadiusPopup` | `10` | 补全列表、分支选择器、上下文菜单圆角 |
| `RadiusBar` | `8` | 悬浮搜索条、标签切换卡圆角 |
| `RadiusTab` | `7` | 顶栏标签胶囊圆角 |
| `RadiusRow` | `5` | 树节点、菜单行、工具按钮悬停圆角 |
| `TopBarHeight` | `38` | 侧栏/编辑区顶栏统一高度（macOS `TitleBarHiddenInset`） |
| `TabHeight` | `26` | 胶囊标签高度（相邻非激活标签间绘制 `14px` 竖分割线） |
| `StatusBarHeight` | `26` | 底部状态栏高度（直接落在 `FrameBg` 上） |
| `TrafficLightLeft` | `20` | macOS 红黄绿灯 + 侧栏折叠按钮固定锚点 |
| `SidebarDefaultW` / `MinW` / `MaxW` | `248` / `180` / `440` | 左侧边栏宽度约束 |
| `PanelDefaultH` / `RightDockW` | `244` / `420` | 底部 / 右侧可停靠面板默认尺寸 |
| `CodeLineHeight` | `22` (`23` in 3-Way Merge) | 代码区固定行高 |

### 1.2 四套 Winc 主题色板 (`internal/theme/palettes.go`)
| 语义 Token | 墨蓝 Dark | 晴空 Light | 炭火 Ember | 深夜 Midnight |
| :--- | :--- | :--- | :--- | :--- |
| `FrameBg` | `#101114` | `#EBECF0` | `#313335` | `#181A1C` |
| `CardBg` | `#181A1E` | `#FFFFFF` | `#2B2B2B` | `#121514` |
| `GroupBg` | `#23262C` | `#F5F6F8` | `#393B3E` | `#1A1D20` |
| `PopupBg` | `#1E2025` | `#FFFFFF` | `#383A3D` | `#1E2124` |
| `Border` | `#2E3138` | `#E1E3E8` | `#46484B` | `#2A2E33` |
| `Text` / `TextMuted` / `TextDim` | `#BCBEC4` / `#868A91` / `#5F636B` | `#1E222B` / `#5D6472` / `#8C93A0` | `#BBBBBB` / `#8C8F94` / `#64676C` | `#C8CDD6` / `#868C96` / `#575D66` |
| `Accent` / `AccentFill` | `#548AF7` / `#3574F0` | `#3574F0` / `#3574F0` | `#4B8BBE` / `#365880` | `#5A92F6` / `#346CE0` |
| `Selected` / `Hover` | `#2E436E` / `#2A2D34` | `#D4E2FF` / `#ECEEF2` | `#214283` / `#44474A` | `#273A5E` / `#22262C` |
| `DiffMod` / `DiffAdd` / `DiffDel` | 蓝 `#548AF7` / 绿 `#73BD79` / 灰 `#868A91` | 蓝 `#3574F0` / 绿 `#2E8B57` / 灰 `#8C93A0` | 同 Dark | 同 Dark |
| `Conflict` / `AIViolet` | `#F75464` / `#A78BFA` | `#DB3B4B` / `#7C3AED` | `#F75464` / `#B794F4` | `#F75464` / `#A78BFA` |

### 1.3 Winc 动效时长 (`internal/theme/motion.go`)
- 侧栏滑出/收起：`200ms` (`ElementTransition`)
- 树形/分支树/大纲折叠：`160ms` (`ui.Collapsible` + `Motion{Collapse: true}`)
- 标签/滑块/开关：`150ms`
- 弹窗淡入/淡出：`220ms` / `150ms`
- 浮层弹出：`150ms`
- Diff 定位脉冲：`600ms`；Commit 详情淡入：`120ms`

---

## 2. 包架构与模块划分
- `internal/theme/`：`palettes.go`、`metrics.go`、`motion.go`、`icons.go`
- `internal/config/`：`settings.go`（`~/.config/gode/settings.json` 持久化）
- `internal/keymap/`：`keymap.go`（预设/冲突检测）、`idea_xml.go`（JetBrains GoLand/IDEA XML 解析与本机扫描）
- `internal/git/`：`service.go`、`diff.go`（行+词级 diff & 部分暂存）、`log.go`（提交图泳道）、`branch.go`（`/` 分组树 + Worktree）、`blame.go`、`merge.go`（3-way Base/Ours/Theirs 解析与写回）
- `internal/ui/`：
  - `app.go`、`sidebar.go`、`tabs.go`、`statusbar.go`
  - `editor_view.go`（`editor.View` + Sticky Scroll + 折叠 + Blame + 补全/文档卡 + 测试运行图标）
  - `diff_view.go`（Winc 并排贝塞尔 Diff + 部分暂存 + Blame 列）
  - `merge_dialog.go`（IDEA 冲突列表 + 三栏合并弹窗：Base 可编辑、词级高亮、魔棒、双侧顺序合并、中间栏撤销/重置）
  - `git_log.go`、`branch_picker.go`、`search_dialog.go`
  - `panel.go`（Debug 升级 + 多会话 Ghostty 终端 + Problems + Tests 树 + pprof Profiler + MCP 控制台）
  - `mcp_guard.go`（Passenger 120s 权限审批弹窗 + 顶栏 Agent 跟随胶囊）
  - `settings_dialog.go`、`ui_test.go`

---

## 3. 五阶段实施路线
1. **Phase 1**：Winc 浮岛壳层 + 4 套主题 + `config` 持久化 + `keymap` & IDEA XML 导入 + 分类设置弹窗 + 胶囊标签与面包屑。
2. **Phase 2**：编辑器全面升级（Sticky Scroll、代码折叠、LSP 补全+文档卡）+ 悬浮全局搜索 `⌘⇧F` + `⌃Tab` 切换卡 + 多会话 Ghostty 终端。
3. **Phase 3**：纯 Go `internal/git` 引擎 + Winc 并排贝塞尔 Diff & Blame + `/` 分支树与 Worktree 弹窗 + IDEA 冲突列表与三栏合并弹窗。
4. **Phase 4**：Passenger AI-Native 套件（120s MCP 权限审批、Agent 跟随胶囊、Delve Goroutine/Smart Step Into/返回值、Go Tests 树、pprof 热点面板、MCP 网关控制台）。
5. **Phase 5**：实机启动 `bin/gode` 与本机 Winc 逐项视觉/动效对照精修 + `mygo vet` / `ui.NewTester` / `-race` / 跨平台编译全量验收。
