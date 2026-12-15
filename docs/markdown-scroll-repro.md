# Markdown 连续滚动复现

配套阅读 [优化方案](markdown-preview-plan.md) · [开发接力](markdown-preview-handoff.md)

这个实验测量已打开的文档中，**正文每移动 24 个逻辑像素要等多久**。更新日志和插件页用于检查路径查询，万段纯文字用于检查长文布局。

## 在临时目录运行

在 Gode 仓库根目录用 Bash 或 Zsh 运行。需要本地有 `v0.7.5` 标签、Go 工具链和项目依赖。命令把下方示例提取到临时副本，原工作区和 Git 索引保持不变。要比较后续提交，只换 `rev`，输入仍取同一版更新日志。`git archive` 只包含已提交的文件。

比较发布版与当前工作区时，两次都设 `rev=v0.7.6`。首次直接运行，第二次在 `cd "$work"` 前加下面这行，把候选实现复制到临时目录。这样同时包含路径和布局两项优化。若要单独比较长文布局，基线需保留第一阶段的路径缓存。各阶段使用的版本和指标见[接力记录](markdown-preview-handoff.md)。

```bash
cp internal/ui/{app,editor_view,media_preview,markdown_links,markdown_prose,plugin_doc_tab,plugin_state,refactor_dialogs,windows}.go "$work/internal/ui/"
```

```sh
(
  set -eu
  set -o pipefail
  rev=v0.7.5
  work=$(mktemp -d)
  echo "$work"
  git archive "$rev" | tar -xf - -C "$work"
  git show v0.7.5:CHANGELOG.md > "$work/scroll-input.md"
  awk '/^```go$/ {show=1; next} show && /^```$/ {exit} show' \
    docs/markdown-scroll-repro.md > "$work/internal/ui/scroll_probe_test.go"
  cd "$work"
  CGO_ENABLED=0 go test -count=1 -v -run '^TestPreviewScrollProbe$' ./internal/ui
)
```

## 怎么读结果

| 用例 | 输入和测量范围 |
| --- | --- |
| `preview` | 更新日志，单独调用本地预览，居中、目录关闭 |
| `app` | 同一文件经编辑器打开，调用整个 `App.view`，隐藏侧栏、底栏和 Git 日志 |
| `plugin` | 模拟插件文档，更新日志作正文，目录打开，附 100 条各含一个路径的评论。没有网络请求 |
| `prose` | 10,000 段不含路径和图表的中英文正文，单独调用本地预览 |

后缀是注入 `a.files` 的记录数，模拟文件没有落盘。每组预热 20 次，随后向下 40 次、向上 40 次，共做 3 轮。每次只计 `Tester.Scroll`，另行核对可见正文的位移，允许 0.1 个逻辑像素的舍入误差。断言失败时先查命中区域、输入方向和正文是否真的移动，不能把空滚动计成提速。

输出给出 240 次输入的中位数、P95、P99、最大值及超过 8.33 ms 和 16.67 ms 的次数。分位数按耗时升序取第 228 和 238 个值。两个阈值对应 120 Hz 和 60 Hz 的一帧时长。**超时次数不能当成掉帧数**。这里没有系统窗口、真实惯性滚动或屏幕合成，也没有测 WebView。

同机依次测基线和候选版，建议交替跑三轮，保留每轮结果。定位 CPU 开销时可以在临时副本里单独测 `-run '^TestPreviewScrollProbe$/^preview-10000$' -cpuprofile=scroll.cpu`，再执行 `go tool pprof -top -cum scroll.cpu`。采样轮与常规计时分开。

## 测量示例

这里直接调用待测版本的视图。示例不替换路径解析器或布局代码，使用哪些优化取决于测试副本的源码。

```go
package ui

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gode/internal/engine"
	"gode/internal/theme"
	"gode/pkg/godeplugin"
)

func TestPreviewScrollProbe(t *testing.T) {
	data, err := os.ReadFile("../../scroll-input.md")
	if err != nil {
		t.Fatal(err)
	}
	var prose strings.Builder
	prose.WriteString("# 技术记录\n\n")
	for i := range 10000 {
		fmt.Fprintf(&prose, "第 %05d 段记录本次交付计划和进度，正文可以正常阅读。文本包含中英文说明和编号，便于连续阅读。Markdown preview and scrolling.\n\n", i)
	}
	p := theme.Resolve(theme.Dark, true)
	for _, kind := range []string{"preview", "app", "plugin", "prose"} {
		for _, n := range []int{0, 10000} {
			t.Run(fmt.Sprintf("%s-%d", kind, n), func(t *testing.T) {
				src := string(data)
				if kind == "prose" {
					src = prose.String()
				}
				a, dir := &App{}, t.TempDir()
				if kind == "app" || kind == "plugin" {
					a, dir = newMediaTestApp(t, map[string][]byte{"notes.md": data})
				}
				path := filepath.Join(dir, "notes.md")
				a.cfg.MarkdownMaxWidth = true
				buf := editor.NewBuffer(src)
				view := func(c *ui.Context) { a.markdownPreviewView(c, p, buf.String(), path) }
				w, h := 1080, 800
				switch kind {
				case "app":
					a.openFileTab(path)
					a.showSidebar, a.ai.show, a.showBottom, a.showGitLog = false, false, false, false
					a.mdPreviewMode = 1
					view, w, h = a.view, 1360, 840
				case "plugin":
					doc := &godeplugin.DocumentView{Title: "Demo", MarkdownBody: src}
					for i := range 100 {
						comment := fmt.Sprintf("参考 `pkg/m%03d/entry.go`。", i)
						doc.Comments = append(doc.Comments, godeplugin.CommentItem{Markdown: comment})
					}
					pt := &pluginDocTab{Key: "demo", View: doc, TOCOpen: true}
					view = func(c *ui.Context) { a.pluginDocTabView(c, p, pt) }
				}
				a.files = make([]engine.FileEntry, n)
				for i := range a.files {
					name := fmt.Sprintf("internal/module_%05d/fixture_%05d.go", i, i)
					a.files[i] = engine.FileEntry{RelPath: name, AbsPath: filepath.Join(dir, name)}
				}
				tt := ui.NewTester(view, w, h)
				tt.Frame()
				var samples []time.Duration
				var label string
				var pos ui.Rect
				var over120, over60 int
				for i := -20; i < 240; i++ {
					if pos.Y < 160 || pos.Y+pos.H > 700 {
						label = ""
						for _, s := range tt.Texts() {
							if len(s) < 16 {
								continue
							}
							r, ok := tt.Find(s)
							if ok && r.X < float32(w)*0.7 && r.Y > 270 && r.H > 0 && r.Y+r.H < 600 {
								label, pos = s, r
								break
							}
						}
					}
					if label == "" || len(a.files) != n {
						t.Fatalf("missing anchor or changed file count at %d", i)
					}
					dy := float32(24)
					if (i < 0 && i >= -10) || i%80 >= 40 {
						dy = -dy
					}
					start := time.Now()
					tt.Scroll(float32(w)/2, 415, 0, dy)
					elapsed := time.Since(start)
					next, ok := tt.Find(label)
					if !ok || math.Abs(float64(pos.Y-next.Y-dy)) > 0.1 {
						t.Fatalf("event %d: %q moved %v, want %v", i, label, pos.Y-next.Y, dy)
					}
					pos = next
					if i >= 0 {
						samples = append(samples, elapsed)
						if elapsed > time.Second/120 {
							over120++
						}
						if elapsed > time.Second/60 {
							over60++
						}
					}
				}
				slices.Sort(samples)
				t.Logf("n=%d median=%v p95=%v p99=%v max=%v over120=%d over60=%d",
					len(samples), (samples[119]+samples[120])/2, samples[227], samples[237], samples[239], over120, over60)
			})
		}
	}
}
```
