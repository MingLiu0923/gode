package ui

import (
	"compress/gzip"
	"context"
	"embed"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"gode/internal/theme"
)

//go:embed mermaid/index.html mermaid/render.js mermaid/mermaid.min.js.gz mermaid/LICENSE
var mermaidFiles embed.FS

const mermaidURL = "gode-mermaid://localhost/index.html"

func init() {
	// An app-local protocol, never an HTTP listener. The handler serves only
	// static assets. Diagram source is sent to the individual view as JSON.
	if err := mygo.Protocol.HandleFunc("gode-mermaid", serveMermaid); err != nil {
		panic(err)
	}
}

func serveMermaid(w http.ResponseWriter, r *http.Request) {
	if r.Host != "localhost" || r.Method != "GET" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch r.URL.Path {
	case "/index.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case "/render.js", "/mermaid.min.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case "/LICENSE":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	default:
		http.NotFound(w, r)
		return
	}
	name := "mermaid" + r.URL.Path
	if r.URL.Path == "/mermaid.min.js" {
		f, err := mermaidFiles.Open(name + ".gz")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer f.Close()
		z, err := gzip.NewReader(f)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer z.Close()
		_, _ = io.Copy(w, z)
		return
	}
	data, err := mermaidFiles.ReadFile(name)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	_, _ = w.Write(data)
}

func isMermaidFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mmd", ".mermaid":
		return true
	}
	return false
}

// Use the same renderer for a standalone file and an inline code block.
// Ensure no backticks inside a label can terminate the synthetic fence.
func mermaidMarkdown(src string) string {
	longest, n := 2, 0
	for _, c := range src {
		if c == '`' {
			n++
			longest = max(longest, n)
		} else {
			n = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	return fence + "mermaid\n" + src + "\n" + fence + "\n"
}

func mermaidRenderRequest(src string, dark bool, revision int) string {
	b, _ := json.Marshal(map[string]any{"source": src, "dark": dark, "revision": revision})
	return string(b)
}

// The element owns this state through ui.Local. Removing a block (or closing
// its tab) destroys its view and cancels delayed updates. State stays on the
// window's UI thread; rendering never blocks the editor.
type diagramPreview struct {
	view                            *mygo.WebView
	pending                         *time.Timer
	ready, closed, failed, showCode bool
	source                          string
	dark                            bool
	revision                        int
	height                          float32
}

func (d *diagramPreview) Close() error {
	d.closed = true
	if d.pending != nil {
		d.pending.Stop()
	}
	if d.view != nil {
		d.view.Destroy()
	}
	return nil
}

func (d *diagramPreview) mount(w *mygo.Window) {
	if d.closed {
		return
	}
	v, err := w.NewWebView(mygo.WebViewOptions{
		URL: mermaidURL, Page: mygo.PageOptions{Untrusted: true}, Transparent: true,
	})
	if err != nil {
		d.failed = true
		return
	}
	d.view = v
	page := v.Page()
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e.URL != mermaidURL {
			e.PreventDefault()
		}
	})
	page.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		e.PreventDefault()
		if h, err := strconv.Atoi(strings.TrimPrefix(e.Title, "diagram-height-")); err == nil && h > 0 {
			w.Update(func() {
				if !d.closed {
					d.height = float32(min(640, max(100, h+6)))
				}
			})
		}
	})
	page.OnDidFailLoad(func(*mygo.LoadError) { w.Update(func() { d.failed = true }) })
	page.OnDidFinishLoad(func() {
		w.Update(func() {
			if d.closed {
				return
			}
			d.ready = true
			d.render(w)
		})
	})
}

func (d *diagramPreview) render(w *mygo.Window) {
	if !d.ready || d.closed {
		return
	}
	rev := d.revision
	req := mermaidRenderRequest(d.source, d.dark, rev)
	page := d.view.Page()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := page.EvalContext(ctx, "window.drawDiagram("+req+")"); err != nil {
			w.Update(func() {
				if !d.closed && d.revision == rev {
					d.failed = true
				}
			})
		}
	}()
}

func (d *diagramPreview) update(w *mygo.Window, src string, dark bool) {
	if d.source == src && d.dark == dark && d.revision != 0 {
		return
	}
	d.source, d.dark = src, dark
	d.revision++
	if d.revision == 1 {
		w.Update(func() { d.mount(w) })
		return
	}
	if d.pending != nil {
		d.pending.Stop()
	}
	if !d.ready {
		return
	}
	rev := d.revision
	d.pending = time.AfterFunc(200*time.Millisecond, func() {
		w.Update(func() {
			if rev == d.revision {
				d.render(w)
			}
		})
	})
}

func (a *App) enableMermaid(opts *markdown.Options, p theme.Palette) {
	if opts.Code == nil {
		opts.Code = make(map[string]func(*ui.Context, *markdown.CodeBlockView))
	}
	opts.Code["mermaid"] = func(c *ui.Context, b *markdown.CodeBlockView) {
		if b.Open {
			markdown.DefaultCodeBlock(c, b)
			return
		}
		box := ui.Column(c.Key("mermaid")).FillWidth().MinWidth(0).BorderWidth(1).BorderColor(p.Border).Radius(theme.RadiusRow).Clip()
		d := ui.Local(box, "preview", func() diagramPreview { return diagramPreview{height: 240} })
		available := a.win != nil && !d.failed
		if available {
			d.update(a.win, b.Code(), p.Dark)
		}
		box.Children(func() {
			ui.Row(c).FillWidth().Height(32).Padding(0, 8).Gap(5).Background(p.GroupBg).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Mermaid").Bold().FontSize(11.5).TextColor(p.TextMuted)
				ui.Box(c).Grow(1)
				if available {
					if d.ready && !d.showCode {
						for _, button := range []struct{ label, scale string }{{"−", "0.8"}, {tr("适应", "Fit"), "0"}, {"+", "1.25"}} {
							if wincPillBtn(c, p, "zoom-"+button.scale, button.label, false) {
								go d.view.Page().Eval("window.zoomDiagram(" + button.scale + ")")
							}
						}
					}
					label := tr("源码", "Source")
					if d.showCode {
						label = tr("预览", "Preview")
					}
					if wincPillBtn(c, p, "diagram-toggle", label, false) {
						d.showCode = !d.showCode
					}
				}
				b.CopyButton(c)
			})
			switch {
			case !available || d.showCode:
				if d.failed {
					ui.Text(c, tr("系统 WebView 不可用，显示源码。", "System WebView unavailable. Showing source.")).FontSize(11).TextColor(p.Warning)
				}
				b.Body(c)
			case d.view == nil:
				ui.Text(c, tr("正在加载图表…", "Loading diagram…")).FontSize(12).TextColor(p.TextMuted)
			default:
				ui.WebView(c, d.view).Height(d.height).Shrink(0).FillWidth()
			}
		})
	}
}
