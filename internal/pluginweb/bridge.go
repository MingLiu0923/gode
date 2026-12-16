// Package pluginweb serves offline plugin views. It never exposes a Go
// binding, filesystem root, session token or general RPC method to JavaScript.
package pluginweb

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	gp "gode/pkg/godeplugin"
)

const scheme = "gode-extension"
const policy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; media-src 'none'; object-src 'none'; worker-src 'none'; frame-src 'none'; child-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

//go:embed bridge.js
var bridgeJS string

type Resources interface {
	Entry() string
	Lookup(name string) (data, mime string, ok bool)
}

// State contains only the chosen provider's data for this one view.
type State struct {
	Memory      *ViewMemory     `json:"-"`
	ViewState   json.RawMessage `json:"viewState,omitempty"`
	Seq         uint64          `json:"seq"`
	Revision    uint64          `json:"revision"`
	ViewVersion uint64          `json:"viewVersion"`
	Dark        bool            `json:"dark"`
	Locale      string          `json:"locale"`
	ReadOnly    bool            `json:"readOnly"`
	Busy        bool            `json:"busy"`
	Reloading   bool            `json:"reloading,omitempty"`
	Data        json.RawMessage `json:"data"`
}

type Message struct {
	owner                 *Binding
	seq                   uint64
	Revision, ViewVersion uint64
	Payload               json.RawMessage
}

// Current rechecks the exact publication, even if the plugin refreshed
// state without changing its document revision or coordinate mapping.
func (m Message) Current() bool {
	b := m.owner
	if b == nil || !b.Live() {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.accepts && b.posting && b.state.Seq == m.seq
}

type Submit func(context.Context, Message) bool
type router struct {
	mu    sync.RWMutex
	pages map[*mygo.Page]*Binding
}

type Binding struct {
	owner  *router
	page   *mygo.Page
	origin string
	files  Resources
	active func() bool
	submit Submit
	ctx    context.Context
	cancel context.CancelFunc

	mu               sync.Mutex
	state            State
	encoded          []byte
	accepts, posting bool
}

var routes router

func init() {
	if err := mygo.Protocol.HandleFunc(scheme, func(w http.ResponseWriter, r *http.Request) {
		routes.serve(mygo.CallerPage(r.Context()), w, r)
	}); err != nil {
		panic(err)
	}
}

func (h *router) bind(page *mygo.Page, files Resources, active func() bool, submit Submit) *Binding {
	ctx, cancel := context.WithCancel(context.Background())
	b := &Binding{owner: h, page: page, origin: scheme + "://" + strings.ToLower(rand.Text()) + ".invalid", files: files, active: active, submit: submit, ctx: ctx, cancel: cancel}
	h.mu.Lock()
	if h.pages == nil {
		h.pages = make(map[*mygo.Page]*Binding)
	}
	if old := h.pages[page]; old != nil {
		old.cancel()
	}
	h.pages[page] = b
	h.mu.Unlock()
	return b
}

func (b *Binding) URL() string { return b.origin + "/" + b.files.Entry() }
func (b *Binding) Live() bool  { return b.ctx.Err() == nil && b.active() }
func (b *Binding) Close() {
	b.cancel()
	b.mu.Lock()
	if m := b.state.Memory; m != nil {
		m.detach(b)
	}
	b.mu.Unlock()
	b.owner.mu.Lock()
	if b.owner.pages[b.page] == b {
		delete(b.owner.pages, b.page)
	}
	b.owner.mu.Unlock()
}

func (b *Binding) Update(st State, accepts bool) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return 0
	}
	if m := b.state.Memory; m != nil && m != st.Memory {
		m.detach(b)
	}
	st.Busy = st.Busy || st.Reloading
	st.Seq = b.state.Seq + 1
	if st.Memory != nil {
		st.ViewState = st.Memory.snapshot(b)
	}
	encoded, err := json.Marshal(st)
	if err != nil || len(encoded) > gp.MaxViewBytes+16384 {
		if st.Memory != nil {
			st.Memory.detach(b)
		}
		b.cancel()
		return 0
	}
	b.state, b.encoded, b.accepts, b.posting = st, encoded, accepts && !st.Busy && !st.ReadOnly, false
	return st.Seq
}

func (h *router) serve(page *mygo.Page, w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	b := h.pages[page]
	h.mu.RUnlock()
	u := r.URL
	// Do not use a caller-supplied origin or an opaque URL as authority.
	if page == nil || b == nil || !b.Live() || u.Scheme != scheme || u.Host != r.Host || scheme+"://"+u.Host != b.origin ||
		u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.User != nil || path.Clean(u.Path) != u.Path ||
		!strings.HasPrefix(u.Path, "/") || strings.ContainsAny(u.Path, "%\\\x00") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	headers := w.Header()
	headers.Del("Access-Control-Allow-Origin")
	headers.Set("Content-Security-Policy", policy)
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("Referrer-Policy", "no-referrer")
	headers.Set("X-DNS-Prefetch-Control", "off")
	headers.Set("Cache-Control", "no-store")
	headers.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), clipboard-read=(), clipboard-write=(), display-capture=()")
	if r.Method == "POST" && u.Path == "/_gode/event" {
		b.event(w, r)
		return
	}
	if r.Method == "POST" && u.Path == "/_gode/view" {
		b.remember(w, r)
		return
	}
	if r.Method != "GET" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	switch u.Path {
	case "/_gode/state":
		b.mu.Lock()
		encoded := b.encoded
		b.mu.Unlock()
		if len(encoded) == 0 || !b.Live() {
			w.WriteHeader(http.StatusGone)
			return
		}
		headers.Set("Content-Type", "application/json")
		_, _ = w.Write(encoded)
	case "/_gode/bridge.js":
		headers.Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = io.WriteString(w, bridgeJS)
	default:
		data, mime, ok := b.files.Lookup(u.Path[1:])
		if !ok || !b.Live() {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		headers.Set("Content-Type", mime)
		_, _ = io.WriteString(w, data)
	}
}

func (b *Binding) event(w http.ResponseWriter, r *http.Request) {
	if r.Body == nil || r.ContentLength > gp.MaxWebMessageBytes || r.Header.Get("Content-Type") != "application/json" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, gp.MaxWebMessageBytes+1))
	var body struct {
		Type        string          `json:"type"`
		Revision    *uint64         `json:"revision"`
		ViewVersion uint64          `json:"viewVersion"`
		Seq         uint64          `json:"seq"`
		Payload     json.RawMessage `json:"payload"`
	}
	if err != nil || len(data) > gp.MaxWebMessageBytes || jsonv2.Unmarshal(data, &body, jsonv2.RejectUnknownMembers(true)) != nil ||
		body.Type != "message" || body.Revision == nil || len(body.Payload) < 2 || body.Payload[0] != '{' || body.ViewVersion == 0 || body.Seq == 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	ready := b.accepts && !b.posting && b.state.Seq == body.Seq && b.state.Revision == *body.Revision && b.state.ViewVersion == body.ViewVersion
	if ready {
		b.posting = true
	}
	b.mu.Unlock()
	if !ready || !b.Live() {
		w.WriteHeader(http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(b.ctx, 3*time.Second)
	defer cancel()
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	if b.submit(ctx, Message{owner: b, seq: body.Seq, Revision: *body.Revision, ViewVersion: body.ViewVersion, Payload: body.Payload}) {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	b.mu.Lock()
	if b.state.Seq == body.Seq {
		b.posting = false
	}
	b.mu.Unlock()
	w.WriteHeader(http.StatusConflict)
}
