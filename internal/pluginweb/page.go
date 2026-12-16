package pluginweb

import (
	"errors"
	"runtime"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// Platform approval is conservative. Do not enable a backend until it has
// passed the two-page desktop test, including POST and remote blocking.
var offlineRules = sync.OnceValues(func() (*mygo.ContentRules, error) {
	return mygo.CompileContentRules("gode.extension.offline", `[
 {"trigger":{"url-filter":".*"},"action":{"type":"block"}},
 {"trigger":{"url-filter":"^gode-extension://"},"action":{"type":"ignore-previous-rules"}}
]`)
})
var pageChange = mygo.NewEvent[uint64]("gode.surface.changed")

func Available() bool {
	if runtime.GOOS != "darwin" || !mygo.App.IsReady() {
		return false
	}
	rules, err := offlineRules()
	return rules != nil && err == nil
}

type Page struct {
	View    *mygo.WebView
	binding *Binding
	load    loadMonitor
}

func New(win *mygo.Window, files Resources, live func() bool, submit Submit, failed func()) (*Page, error) {
	if win == nil || files == nil || live == nil || submit == nil || !Available() {
		return nil, errors.New("isolated WebView unavailable")
	}
	rules, err := offlineRules()
	if err != nil {
		return nil, err
	}
	// Start without a URL. The first load happens only after caller identity,
	// the local resource set, navigation policy and initial state are bound.
	v, err := win.NewWebView(mygo.WebViewOptions{Page: mygo.PageOptions{
		Untrusted: true, Session: mygo.NewEphemeralSession(), DevTools: mygo.DevToolsDisabled,
		ContentRules: []*mygo.ContentRules{rules},
	}})
	if err != nil {
		return nil, err
	}
	page := v.Page()
	b := routes.bind(page, files, live, submit)
	local := &Page{View: v, binding: b}
	page.OnWillNavigate(func(e *mygo.NavigateEvent) { e.PreventDefault() })
	page.OnPageTitleUpdated(func(e *mygo.TitleEvent) { e.PreventDefault() })
	local.load.start(10*time.Second, func() {
		if b.Live() {
			b.Close()
			if failed != nil {
				win.Update(failed)
			}
		}
	})
	page.OnDidFailLoad(func(*mygo.LoadError) { local.load.fail() })
	page.OnRenderProcessGone(func(string) { local.load.fail() })
	page.OnDidFinishLoad(func() {
		local.load.loaded()
		if b.Live() {
			win.Update(func() {})
		}
	})
	return local, nil
}

func (p *Page) Ready() bool    { return p.load.ready() }
func (p *Page) Origin() string { return p.binding.origin }
func (p *Page) Start(st State, accepts bool) error {
	if p.binding.Update(st, accepts) == 0 || !p.binding.Live() {
		return errors.New("page no longer live")
	}
	return p.View.Page().LoadURL(p.binding.URL())
}

func (p *Page) Update(st State, accepts bool) {
	if !p.binding.Live() {
		return
	}
	if seq := p.binding.Update(st, accepts); seq != 0 {
		_ = pageChange.EmitPage(p.View.Page(), seq)
	}
}

// Suspend keeps the DOM of an uncommitted edit, but revokes all access
// to the model until Update publishes a fresh sequence for this page.
func (p *Page) Suspend() {
	b := p.binding
	b.mu.Lock()
	b.encoded = nil
	b.accepts, b.posting = false, false
	b.mu.Unlock()
}

func (p *Page) Close() {
	if p != nil {
		p.load.close()
		p.binding.Close()
		p.View.Destroy()
	}
}
