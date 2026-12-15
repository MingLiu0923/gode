# Gode 原生 Mermaid 扩展方案

2026-12-15 · 已接入七种图表的基础语法 · [首批四种图表](https://github.com/banmashushu/gode/tree/b6fdb3df1526269e7750709ef074f5ba1722f1e9) · [渲染架构](mermaid-native-design.md) · [打开完整示例](mermaid-native-examples.md)

**本页的七张图默认使用原生预览。** 选择「兼容预览」可逐张与[内置 Mermaid 12.4.1](../internal/ui/mermaid/README.md) 对照。选择「恢复自动」或修改图表源码后，Gode 重新判断该图能否原生显示。遇到暂不支持的语法时，兼容引擎接收整份原文，其他图块不受影响。

## 1. 交付顺序和边界

| 顺序 | 图种 | 原生支持范围 | 先交给 WebView 的情况 |
| --- | --- | --- | --- |
| 1 | [饼图](https://mermaid.js.org/syntax/pie.html) | `pie`、标题、`showData`、唯一标签和有限正数 | 重名、零值、尚未验证的标签转义 |
| 2 | [时间线](https://mermaid.js.org/syntax/timeline.html) | `timeline`、标题、分组、时期、多事件和续行 | 显式方向、重名分组、富文本、可能拆错的冒号 |
| 3 | [用户旅程图](https://mermaid.js.org/syntax/userJourney.html) | `journey`、分组、1 到 5 的整数评分、多参与者 | 小数评分、语句分隔符有歧义、复杂标记 |
| 4 | [类图](https://mermaid.js.org/syntax/classDiagram.html) | `classDiagram`、字段、方法、继承和简单关联 | 命名空间、泛型、多重性、组合与聚合、无法布线的关系 |
| 5 | [实体关系图](https://mermaid.js.org/syntax/entityRelationshipDiagram.html) | `erDiagram`、属性、键、实虚线、两端基数 | 分组、别名冲突、无法保持标记方向的连线 |
| 6 | [状态图](https://mermaid.js.org/syntax/stateDiagram.html) | `stateDiagram-v2`、起止状态、带文字的迁移、简单回边 | 复合状态、并发分区、自环、旧版 `stateDiagram` |
| 7 | [XY 图](https://mermaid.js.org/syntax/xyChart.html) | `xychart`、`xychart-beta` 的分类横轴、数值纵轴、柱形与折线 | 长度不匹配、重名分类、缺失点、水平布局、多轴及复杂刻度 |

[饼图](../internal/diagram/pie.go)复用椭圆和多边形。[时间线](../internal/diagram/timeline.go)与[用户旅程](../internal/diagram/journey.go)共用[列布局](../internal/diagram/timeline_columns.go)。[类图](../internal/diagram/class.go)、[实体关系图](../internal/diagram/er.go)和[状态图](../internal/diagram/state.go)共用[关系校验](../internal/diagram/relation.go)和[端点布局](../internal/diagram/relation_layout.go)。[XY 图](../internal/diagram/xychart.go)有独立的[坐标轴与系列布局](../internal/diagram/xychart_layout.go)。Git 分支图、象限图和桑基图等仍使用离线 WebView。

## 2. 接入点和回退规则

### 只在解析层选择图种

[parse.go](../internal/diagram/parse.go) 的 `parserFor` 按图头选择静态函数，保留 `graph` 别名，`xychart` 和 `xychart-beta` 使用同一个适配器。查找时忽略图头大小写，正文保留原始大小写。

1. 保留字节数、UTF-8、空字节检查。标准化 BOM 和 CRLF 后按物理行扫描，注释和空行仍占行号。只用第一条有效语句识别图头。
2. 暂存首个不支持的原因，继续检查后续行和语句上限。遇到 `Limit` 立即停止。最后才调用解析器，避免未知图头掩盖超限输入。
3. 每个图种在 `internal/diagram/<kind>.go` 做语法筛选、第三方解析和结果比对。对同名项、续行、重复关系按声明顺序分配 ID 和图内行号。只在解析副本上将整行注释替换为空行，保留原文用于复制和兼容预览。
4. 返回实现 [Model.Layout](../internal/diagram/scene.go) 的只读模型。布局使用传入的 `Measure` 测量文本，生成 `Scene.Items`、`ID`、`Tip`、`Line`。图形和标签共用同一业务项的 ID 与行号。布局不持有窗口、主题、编辑器或 WebView。

图种未准备好时，保留适配器的单元测试，暂不登记图头。若已上线的图种发现语义偏差，可单独撤掉该图头和别名的分发，或只将有问题的语法标为 `Unsupported`，原文仍可在兼容模式阅读。

### 一张图只选择一个渲染器

| 结果 | [预览面板](../internal/ui/mermaid_panel.go) 的行为 |
| --- | --- |
| 完整表达输入且布局成功 | 使用原生画布，保留手动「兼容预览」 |
| 未接入、有效语法暂不支持、解析丢失语义或布局无法可靠显示 | 返回带行号的 `Unsupported`。自动模式将这一张图的完整原文交给离线 WebView，「仅原生」显示原因与源码 |
| 能确定的错误，例如缺引号、非数值评分 | 返回 `Invalid`，标明原文行号，保留源码。无法判断是否合法的扩展语法交给兼容引擎 |
| 超限或超时 | 返回 `Limit`，显示原因与源码。禁止换引擎重试 |
| 系统 WebView 不可用 | 提示并显示可复制源码，不影响同一文档其他图块 |

沿用现有指令、HTML、样式、链接和回调检查。第三方库能解析但会忽略的属性必须在原文中识别，禁止丢掉这些语句后继续声称原生绘制成功。后台异常保留现有错误处理，不将未知异常一律转入 WebView。

[渲染请求](../internal/ui/mermaid_render.go) 继续区分解析失败和布局失败。前者在同一源码下调宽或换字体时保持兼容视图，后者可复用模型重排。编辑和撤销后重新判断。原生点击只回传图内从 1 开始的行号，面板负责围栏偏移和文档版本校验，只读插件与 AI 消息仅展示对应源码行。

## 3. 七种图的实现与验证样例

以下示例同时用于自动回归和手工验收。适配器调用 [mermaid-go v0.1.0](https://github.com/f1sherb0y/mermaid-go/tree/v0.1.0/diagrams) 后检查解析结果是否完整，避免把库静默丢弃的内容画成缺少数据的图。

### 3.1 饼图

```mermaid
pie showData title 进度
    "完成" : 3
    "待办" : 1
```

`pie.Parse` 返回标题、`ShowData` 和两个分项。这个例子中，完成占 75%，待办占 25%。点击扇区和同一项的图例应分别落到第 2 或第 3 行。

- 用 `float64` 累加，逐个检查有限性和非负性，拒绝非有限总和。重复标签的试验中，库只保留第一项。全零和 `NaN` 也能通过库解析。先在原文检查重复项和数值，重名、零值走兼容预览，明确非法的数值返回 `Invalid`，避免除零。
- 从正上方顺时针绘制。首版使用现有 `Polygon` 表达圆心和圆弧采样点，最后一项闭合到起点。单项 100% 用 `Ellipse`。按半径和允许的弦高误差决定采样数，对每段和总点数设上限。扇区与图例按声明顺序显示，共享颜色、ID 和行号。
- 复用 [Scene.Hit](../internal/diagram/hit.go) 的多边形判断，测试大于半圆、极小扇区、边界和图外空白。小于 1% 的分项与内置引擎一样保留在图例里，其他分项分配圆周。若所有分项都小于 1%，则绘制全部。扇区放不下百分比时为整个图例增加百分比列，窄栏将图例移到下方。保留数值和文字，避免只靠颜色区分。

### 3.2 时间线

```mermaid
timeline
    title 发布
    section 验收
    周五 : 打包
         : 测试
    周一 : 上线
```

`timeline.Parse` 得到两个时期、三个事件。「测试」属于周五，但应跳到第 5 行。把周一改成周五后仍应保留两个时期。用分组序号、时期序号和事件序号关联原始行，同名文本不能充当键。

按声明顺序从左到右排布，每个时期独占一列。先计算时期和多行事件卡片的宽高，再布置组标题和轴线。横向空间不足时允许滚动。多事件导致图过高时复用「展开长图」和「查看大图」，测试跳转到最后一条事件。

### 3.3 用户旅程图

```mermaid
journey
    title 试用
    section 预览
      打开: 5: 甲, 乙
      调整: 2: 甲
```

`journey.Parse` 得到两项任务，第一项属于两人。将评分改为 `x` 时库仍返回任务，评分变成 `NaN`。适配器在计算坐标前验证评分，遇到这种输入应定位到第 4 行。

沿用时间线的分组测量和列宽计算，任务按顺序排列，评分决定标记高度。参与者跨组使用固定的图例顺序。同列的任务、参与者标记和评分指向同一行。多参与者时增加列宽，不能覆盖相邻任务。

### 3.4 类图

```mermaid
classDiagram
    class Repo {
        +String name
        +save()
    }
    Store <|-- Repo
```

`class.Parse(src, config.Defaults())` 返回两个 `classBox` 和一条关系。字段和方法在 `Node.Extra` 中。按类名、字段、方法分区测量，显示可见性。点击字段、方法、关系应分别定位到第 3、4、6 行。继承的空心三角形在 `Store` 端，不能根据布局后的左右位置推断方向。

### 3.5 实体关系图

```mermaid
erDiagram
    USER ||--o{ TASK : owns
    USER {
        int id PK
    }
```

`er.Parse(src, config.Defaults())` 返回两个 `erBox`。读取 `Extra` 中的属性、别名和键。属性按类型、名称和键分列，主键行应定位到第 4 行。关系起点的 `only_one` 与终点的 `zero_or_more` 分别转换成双线与圆圈加鸦脚。将 `--` 改为 `..` 后，试验中 `Pattern` 从 `solid` 变为 `dashed`，基数保持不变。

### 3.6 状态图

```mermaid
stateDiagram-v2
    [*] --> Idle
    Idle --> Busy : start
    Busy --> Idle : done
    Idle --> [*]
```

`state.Parse(src, config.Defaults())` 得到四个状态和四条迁移。起点与终点的原文均为 `[*]`，需保留两个独立 ID。传入 `nil` 配置会在当前依赖中触发空指针异常，统一使用只读默认配置。增加 `Busy --> Busy : wait` 后应保留第五条边，尚无可靠自环路由时整图走兼容预览。

**关系图共用的布局。** 复用[流程图布局](../internal/diagram/flowchart.go)按节点尺寸和边标签调用 Dagre 的部分，保留原流程图的循环边检查。类图、实体关系图、状态图各自转换 `render.Data`，以节点 ID、端点和关系出现次序关联原文。按实际端点切线生成独立的多边形、圆和短线作为标记，同时缩短连线，给端点和标签留出空间。标记与边共用命中 ID。状态图为反向边预留独立通道，路由失败时返回 `Unsupported`，不能省掉回边。

### 3.7 XY 图

```mermaid
xychart
    x-axis [a, b, c]
    y-axis 0 --> 10
    bar [2, 3, 4]
    line [3, 5, 8]
```

`xychart.Parse` 可以读取两个图头。示例有三个分类和两组数据。先测量刻度和轴标题，再绘制网格、柱形、折线及数据点。悬浮显示系列、分类和值。点击柱或点应分别跳到第 4 或 5 行。

将柱形改为 `bar [2, 3]` 时库给第三个分类填入 `NaN`。先核对原文长度，再检查所有点和轴范围，不能把缺失的值绘成零。首版把长度不一致的图交回兼容引擎。窄栏为每个分类保留最小宽度，允许横向浏览。

## 4. 长图、性能和故障处理

- 所有图使用[同一个画布](../internal/ui/mermaid_canvas.go)和[大图视图](../internal/ui/mermaid_viewer.go)。初始适宽比例下限保持 80%。在正文中让纵向滚动优先交给文档，长图支持展开。独立文件使用可用高度。只有能分离头部的场景才设置 `HeaderItems` 与 `HeaderHeight`。测试宽图拖至最右、长图滚至最下，关闭大图后正文位置不变。
- 继续使用每窗口两个任务槽位、5 秒截止时间、最多 16 张图和约 8 MiB 的缓存预算。保留 256 KiB、4,096 行、4,096 条语句、1,000 个节点、2,000 条边、32 层嵌套和 32,000 个绘制项的适用上限。图种专属的数量和几何检查要在分配大数组前完成。超时结果不得覆盖新版本，底层同步调用结束前仍占用原槽位。
- 额外限制为 128 个扇区、单图 32,768 个采样点、1,000 个事件或任务、2,000 个数据点的上限。超限返回 `Limit`。缓存按输入、模型的 `EstimatedBytes()`、图元、采样点和文字估算占用。
- 单独记录首次解析、布局、重排和滚动。针对 0、1、10 张图的文档在相同窗口和缩放下采集 240 次滚动，确认滚动位置实际变化。记录中位数、P95、超过 16.7 ms 的次数和分配量。同一已挂载且预热完成的图块在平移、缩放和主题切换时不得重新解析或布局。跨屏卸载与重新挂载单独统计。无窗口处理时间不能直接当作显示帧率。

## 5. 验收和性能记录

- [解析入口测试](../internal/diagram/parse_test.go)覆盖图头别名、BOM、CRLF、注释、行号、未知图头、指令和输入上限。每种适配器另有布局、语义和诊断测试。
- [自动切换测试](../internal/ui/mermaid_auto_test.go)覆盖七段新语法、旧图种、单图回退、重复图块、未闭合围栏和后台结果晚到。[交互测试](../internal/ui/mermaid_native_test.go)检查点击源码行、只读来源、编辑和撤销、缓存和主题切换。[长图测试](../internal/ui/mermaid_long_test.go)覆盖展开、全图缩放、固定表头和末端导航。
- 2026-12-15 在 macOS 上通过 MyGo 无窗口渲染检查七张图在 315 和 580 逻辑像素宽度下的布局，分别覆盖深浅主题。另在本机 WKWebView 中加载打包的页面、脚本与 Mermaid 资源，七个样例在两种主题都生成了尺寸有效的 SVG。仍需在 Windows 和 Linux 桌面复核系统字体、实际输入和系统 WebView。
- [基准测试](../internal/ui/mermaid_benchmark_test.go)分别测量解析、复用模型的布局和滚动。以下为 Apple M4 上一次无窗口采样，使用 960 × 640 视口，预热后每步滚动 40 个逻辑像素，向下 120 次再返回起点。每次检查滚动位移，结束时检查预热图形仍在缓存中。

| 图表数 | 中位耗时 | P95 | 超过 16.67 ms | 平均分配 |
| --- | --- | --- | --- | --- |
| 0 | 0.282 ms | 0.343 ms | 0 / 240 | 208 B |
| 1 | 0.417 ms | 0.484 ms | 0 / 240 | 2,719 B |
| 10 | 0.557 ms | 0.813 ms | 0 / 240 | 45,029 B |

结果只包含 MyGo 测试窗口的事件处理和绘制，未包含系统合成或 WebView。

在仓库根目录执行以下检查。第一组覆盖图种和预览面板，后一组检查竞态、完整 UI 和跨平台构建。正式发布仍按 [AGENTS.md](../AGENTS.md) 执行。

```sh
CGO_ENABLED=0 go test -count=1 ./internal/diagram/...
CGO_ENABLED=0 go test -count=1 -run 'Test(Mermaid|LocalMermaid)' ./internal/ui/...
CGO_ENABLED=0 go test -run '^$' -bench '^BenchmarkMermaid' -benchtime=240x -benchmem ./internal/ui/...
go test -race -count=1 ./internal/diagram/...
CGO_ENABLED=0 go test -count=1 ./internal/ui/...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...
```
