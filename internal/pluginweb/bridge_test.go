package pluginweb

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/egoist/mygo"

	gp "gode/pkg/godeplugin"
)

type assets map[string]string

func (a assets) Entry() string { return "ui/index.html" }
func (a assets) Lookup(k string) (string, string, bool) {
	data, ok := a[k]
	return data, "text/html; charset=utf-8", ok
}

func TestCallerBoundResourcesAndRevocation(t *testing.T) {
	var hub router
	pages := [2]mygo.Page{}
	live := true
	inputs := 0
	submit := func(_ context.Context, msg Message) bool { inputs++; return string(msg.Payload) == `{"add":1}` }
	makeBinding := func(index int, label string) *Binding {
		b := hub.bind(&pages[index], assets{"ui/index.html": label}, func() bool { return live }, submit)
		b.Update(State{Revision: 0, ViewVersion: 1, Data: json.RawMessage(`{"title":"` + label + `"}`)}, true)
		return b
	}
	one := makeBinding(0, "first")
	two := makeBinding(1, "second")
	defer two.Close()
	if one.URL() == two.URL() {
		t.Fatal("shared origin")
	}
	req := func(page *mygo.Page, origin, path, method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		hub.serve(page, w, r)
		return w
	}
	read := func(page *mygo.Page, path string) *httptest.ResponseRecorder {
		return req(page, one.origin, path, "GET", "")
	}
	if got := read(&pages[0], "/ui/index.html"); got.Code != 200 || got.Body.String() != "first" || !strings.Contains(got.Header().Get("Content-Security-Policy"), "connect-src 'self'") || got.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal(got)
	}
	for _, path := range []string{"/ui/index.html", "/_gode/state", "/_gode/bridge.js"} {
		if read(nil, path).Code < 400 || read(&pages[1], path).Code < 400 {
			t.Fatal("forged origin", path)
		}
	}
	for _, path := range []string{"/", "/ui/", "/ui/a.js", "/ui/../ui/index.html", "/ui/%69ndex.html", "/ui/index.html?x=1", "//ui/index.html", "/ui/%2e%2e/main.go", "/_gode/event"} {
		if got := read(&pages[0], path); got.Code < 400 {
			t.Fatal("unlisted page", path)
		}
	}
	if got := read(&pages[0], "/_gode/state"); got.Code != 200 || !strings.Contains(got.Body.String(), "first") || strings.Contains(got.Body.String(), "second") {
		t.Fatal("wrong state")
	}
	post := func(body string) int { return req(&pages[0], one.origin, "/_gode/event", "POST", body).Code }
	event := `{"type":"message","revision":0,"viewVersion":1,"seq":1,"payload":{"add":1}}`
	for _, bad := range []string{strings.Replace(event, "message", "save", 1), strings.Replace(event, `"revision":0,`, "", 1), strings.Replace(event, `"revision":0`, `"revision":9`, 1), strings.Replace(event, `"seq":1`, `"seq":2`, 1), strings.Replace(event, `"seq":1`, `"seq":1,"seq":1`, 1), strings.Replace(event, `"seq":1`, `"seq":1,"sessionId":"other"`, 1), strings.Repeat("X", gp.MaxWebMessageBytes+1)} {
		if post(bad) < 400 {
			t.Fatalf("accepted invalid event %.120s", bad)
		}
	}
	if got := req(&pages[1], one.origin, "/_gode/event", "POST", event); got.Code < 400 {
		t.Fatal("cross-page event")
	}
	if post(event) != 202 || post(event) < 400 || inputs != 1 {
		t.Fatal("missing event or replay", inputs)
	}
	one.Update(State{Revision: 1, ViewVersion: 1, ReadOnly: true, Data: json.RawMessage("{}")}, true)
	if post(`{"type":"message","revision":1,"viewVersion":1,"seq":2,"payload":{"add":1}}`) < 400 || inputs != 1 {
		t.Fatal("read-only submit")
	}
	live = false
	if read(&pages[0], "/_gode/state").Code < 400 {
		t.Fatal("retired plugin")
	}
	live = true
	one.Close()
	one.Close()
	if read(&pages[0], "/ui/index.html").Code < 400 || post(event) < 400 {
		t.Fatal("closed page remained live")
	}
	if got := req(&pages[1], two.origin, "/ui/index.html", "GET", ""); got.Body.String() != "second" {
		t.Fatal("sibling closed")
	}
}

func TestRefreshRevokesAQueuedPageMessage(t *testing.T) {
	var hub router
	p := new(mygo.Page)
	latest := State{ViewVersion: 1, Data: json.RawMessage("{}")}
	var b *Binding
	b = hub.bind(p, assets{"ui/index.html": ""}, func() bool { return true }, func(_ context.Context, m Message) bool {
		if !m.Current() {
			t.Fatal("new message is stale")
		}
		// A new tree was published while this event was waiting for the UI.
		// The document revision and mapping may be unchanged.
		b.Update(latest, true)
		return m.Current()
	})
	defer b.Close()
	b.Update(latest, true)
	req := httptest.NewRequest("POST", b.origin+"/_gode/event", strings.NewReader(`{"type":"message","revision":0,"viewVersion":1,"seq":1,"payload":{"x":0}}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	hub.serve(p, w, req)
	if w.Code != 409 {
		t.Fatal("accepted stale UI delivery", w.Code)
	}
}

func TestDeveloperViewStateIsPageLocalAndBounded(t *testing.T) {
	var h router
	left, right := new(mygo.Page), new(mygo.Page)
	b := h.bind(left, assets{"ui/index.html": ""}, func() bool { return true }, nil)
	defer b.Close()
	mem := new(ViewMemory)
	updates := 0
	mem.DraftChanged = func() { updates++ }
	b.Update(State{ViewVersion: 1, Data: json.RawMessage("{}"), Memory: mem}, true)
	send := func(page *mygo.Page, body string) int {
		r := httptest.NewRequest("POST", b.origin+"/_gode/view", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.serve(page, w, r)
		return w.Code
	}
	input := `{"seq":1,"draft":true,"state":{"scroll":71}}`
	if send(right, input) < 400 || mem.Dirty() {
		t.Fatal("other page touched memory")
	}
	if send(left, input) != 204 || !mem.Dirty() {
		t.Fatal("missing draft barrier")
	}
	if send(left, input) != 204 || updates != 1 {
		t.Fatalf("draft transitions should invalidate the native window exactly once, got %d", updates)
	}
	if send(left, `{"seq":1,"draft":false,"state":{"v":"`+strings.Repeat("x", 8200)+`"}}`) < 400 || !mem.Dirty() {
		t.Fatal("oversized state")
	}
	if send(left, `{"seq":1,"draft":false}`) != 204 || mem.Dirty() {
		t.Fatal("could not release barrier")
	}
	if updates != 2 {
		t.Fatalf("missing native clean-state wakeup: %d", updates)
	}
	b.Update(State{ViewVersion: 2, Data: json.RawMessage("{}"), Memory: mem}, true)
	if send(left, input) < 400 || !strings.Contains(string(b.encoded), `"scroll":71`) {
		t.Fatal("replay or lost state")
	}
	b.Close()
	if send(left, input) < 400 {
		t.Fatal("stale capability")
	}
}

func TestReloadNeedsCurrentPageDraftAcknowledgement(t *testing.T) {
	var h router
	mem := new(ViewMemory)
	start := func() *Binding {
		b := h.bind(new(mygo.Page), assets{"ui/index.html": ""}, func() bool { return true }, nil)
		b.Update(State{ViewVersion: 1, Memory: mem}, true)
		t.Cleanup(b.Close)
		return b
	}
	send := func(b *Binding, body string) int {
		r := httptest.NewRequest("POST", b.origin+"/_gode/view", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.serve(b.page, w, r)
		return w.Code
	}
	a := start()
	b := start()
	if send(a, `{"seq":1,"draft":true}`) != 409 || mem.Dirty() {
		t.Fatal("previous mount updated a reused pane")
	}
	barrier := mem.BeginReload()
	b.Update(State{ViewVersion: 1, Busy: true, Reloading: true, Memory: mem}, true)
	if send(b, `{"seq":1,"draft":false}`) != 409 || send(b, `{"seq":2,"state":{"scroll":22}}`) != 409 {
		t.Fatal("invalid acknowledgement accepted")
	}
	select {
	case <-barrier:
		t.Fatal("continued without a draft decision")
	default:
	}
	if send(b, `{"seq":2,"draft":true}`) != 204 || <-barrier || !mem.Dirty() {
		t.Fatal("lost input in flight at reload")
	}
	b.Update(State{ViewVersion: 1, Memory: mem}, true)
	if send(b, `{"seq":3,"draft":false}`) != 204 || mem.Dirty() {
		t.Fatal("failed to unblock")
	}
	barrier = mem.BeginReload()
	b.Update(State{ViewVersion: 1, Memory: mem, Busy: true, Reloading: true}, true)
	if send(b, `{"seq":4,"draft":false,"state":{"zoom":2}}`) != 204 || !<-barrier {
		t.Fatal("no acknowledgement")
	}
	if send(b, `{"seq":4,"draft":false,"state":{"zoom":1}}`) != 409 {
		t.Fatal("late messages should not replace final viewport")
	}
	b.Close()
	next := start()
	if !strings.Contains(string(next.encoded), `"zoom":2`) {
		t.Fatal("new page lost confirmed viewport")
	}
	barrier = mem.BeginReload()
	next.Close()
	if <-barrier {
		t.Fatal("closed page acknowledged reload")
	}
	if !<-mem.BeginReload() {
		t.Fatal("unmounted view with no active input blocked reload")
	}
}

func TestSuspendedPageKeepsDraftButCannotPost(t *testing.T) {
	var hub router
	page := new(mygo.Page)
	memory := new(ViewMemory)
	b := hub.bind(page, assets{"ui/index.html": ""}, func() bool { return true }, func(context.Context, Message) bool { return true })
	defer b.Close()
	viewport := &Page{binding: b}
	state := State{ViewVersion: 1, Memory: memory, Data: json.RawMessage("{}")}
	b.Update(state, true)
	request := func(method, endpoint, data string) int {
		req := httptest.NewRequest(method, b.origin+"/_gode/"+endpoint, strings.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		hub.serve(page, w, req)
		return w.Code
	}
	if request("POST", "view", `{"seq":1,"draft":true}`) != 204 {
		t.Fatal("draft not registered")
	}
	viewport.Suspend()
	event := `{"type":"message","revision":0,"viewVersion":1,"seq":1,"payload":{"x":1}}`
	if request("GET", "state", "") < 400 || request("POST", "event", event) != 409 ||
		request("POST", "view", `{"seq":1,"draft":false}`) != 409 || !memory.Dirty() {
		t.Fatal("hidden page retained access or lost its draft")
	}
	if b.Update(state, true) != 2 || request("POST", "event", event) != 409 || !memory.Dirty() {
		t.Fatal("resuming accepted an old event or cleared pending input")
	}
	if request("POST", "view", `{"seq":2,"draft":false}`) != 204 || memory.Dirty() {
		t.Fatal("resumed draft could not be cleared")
	}
}
