# Gode Mermaid 自动预览

在 Gode 中打开本文件，选择「预览」或「分栏」。甘特图、流程图、时序图和思维导图默认使用原生画布，不支持的语法或其他图种自动使用离线 WebView。可逐图选择「兼容预览」对照，也可以点「恢复自动」。下列代码都可单独保存为 `.mmd` 或 `.mermaid` 文件。

## 长图与宽图

正文里选「展开长图」后，图表和正文一起滚动，顶部保留「收起长图」。独立文件可直接滚动，横向拖动滚动条可查看超宽图。点「查看大图」可用接近整个窗口的空间阅读。选「全图」看结构，选「原始大小」读文字，按 Esc 回到原处。长时序图会固定参与者，长甘特图会固定日期。表头占用超过可用高度的三分之一时，固定效果会暂时关闭。

## 甘特图

方案评审在周五结束后跳过周末，两项开发从 12 月 14 日并行开始。集成测试要等两项开发都结束，正式上线落在 12 月 21 日。

```mermaid
gantt
    title 版本交付
    dateFormat YYYY-MM-DD
    axisFormat %m/%d
    excludes weekends
    todayMarker off
    section 研发
    方案评审   :done, design, 2026-12-10, 2d
    接口开发   :active, api, after design, 3d
    客户端开发  :client, after design, 2d
    section 验收
    集成测试  :crit, test, after api client, 2d
    正式上线  :milestone, release, after test, 0d
```

## 流程图

沿着「有」或「没有」两条分支查看汇合点。点击「读取文档」可定位到对应声明。

```mermaid
flowchart LR
    A[收到工单] --> B{有技术方案吗}
    B -->|有| C[读取文档]
    B -->|没有| D[本地草稿]
    C --> E[确认后执行]
    D --> E
```

## 时序图

「获取工单」激活工单服务，返回标题与编号后结束激活。注意跨列注释和分支范围。

```mermaid
sequenceDiagram
    participant IDE as 编辑器
    participant API as 工单服务
    participant DOC as 文档库
    IDE->>+API: 获取工单
    API-->>-IDE: 标题与编号
    IDE->>DOC: 查找技术方案
    alt 有匹配文档
        DOC-->>IDE: 方案链接
    else 暂无文档
        Note over IDE,API: 只创建本地草稿
    end
```

## 思维导图

观察根节点两侧的分支，放大后拖动查看叶子节点。

```mermaid
mindmap
    root((版本计划))
        本地预览
            源码
            分栏
        工单
            估时
            变更历史
```

## 兼容性示例

这张流程图有回边，标题栏会显示「自动兼容」。去掉最后一行回边后会自动恢复原生渲染。

```mermaid
flowchart LR
    A[等待] --> B[校验]
    B --> A
```

饼图直接使用兼容引擎。点「仅原生」可以查看未支持的原因和源码，点「恢复自动」即可回到图表。如果系统 WebView 不可用，仍能阅读、复制源码。

```mermaid
pie
    "完成" : 3
    "待办" : 1
```
