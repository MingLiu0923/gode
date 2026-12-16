package pluginweb

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
)

// ViewMemory belongs to a single logical pane. It is not persisted, forwarded
// to native code as a command, or shared across documents. Only opaque state
// such as scroll/zoom and selection should be stored here.
type ViewMemory struct {
	mu   sync.Mutex
	data json.RawMessage
	// Draft is also read by native save/close commands on the UI thread.
	// The page can update it only after its binding and sequence validate.
	Draft atomic.Bool
	// DraftChanged is a wakeup for the native tab. Configure it before binding.
	DraftChanged func()
	owner        *Binding
	pending      chan bool
}

func (m *ViewMemory) Dirty() bool { return m.Draft.Load() }

// BeginReload waits for the current page to report its input state after
// the host disables editing. This closes the race with an input or an IME
// event still in flight when the watcher notices a new build.
func (m *ViewMemory) BeginReload() <-chan bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resolve(false)
	ch := make(chan bool, 1)
	m.pending = ch
	if m.owner == nil || m.Dirty() {
		m.resolve(!m.Dirty())
	}
	return ch
}

func (m *ViewMemory) resolve(ok bool) {
	if m.pending != nil {
		m.pending <- ok
		m.pending = nil
	}
}

func (m *ViewMemory) detach(b *Binding) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.owner == b {
		m.owner = nil
		m.resolve(false)
	}
}

func (m *ViewMemory) snapshot(b *Binding) json.RawMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.owner != b {
		m.resolve(false)
		m.owner = b
	}
	return slices.Clone(m.data)
}
func (b *Binding) remember(w http.ResponseWriter, r *http.Request) {
	const limit = 8 << 10
	if r.Body == nil || r.ContentLength > limit || r.Header.Get("Content-Type") != "application/json" {
		w.WriteHeader(400)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	var msg struct {
		Seq   uint64          `json:"seq"`
		Draft *bool           `json:"draft"`
		State json.RawMessage `json:"state"`
	}
	if err != nil || len(raw) > limit || jsonv2.Unmarshal(raw, &msg, jsonv2.RejectUnknownMembers(true)) != nil ||
		msg.Seq == 0 || msg.Draft == nil && len(msg.State) == 0 || len(msg.State) > 0 && msg.State[0] != '{' {
		w.WriteHeader(400)
		return
	}
	var notify func()
	b.mu.Lock()
	defer func() {
		b.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
	m := b.state.Memory
	if !b.Live() || len(b.encoded) == 0 || m == nil || msg.Seq != b.state.Seq || b.state.Busy && !b.state.Reloading {
		w.WriteHeader(409)
		return
	}
	m.mu.Lock()
	if m.owner != b || b.ctx.Err() != nil || b.state.Reloading && (m.pending == nil || msg.Draft == nil) {
		m.mu.Unlock()
		w.WriteHeader(409)
		return
	}
	if msg.Draft != nil {
		dirty := *msg.Draft && !b.state.ReadOnly
		if m.Draft.Swap(dirty) != dirty {
			notify = m.DraftChanged
		}
	}
	if len(msg.State) > 0 {
		m.data = slices.Clone(msg.State)
	}
	if b.state.Reloading {
		m.resolve(!m.Dirty())
	}
	m.mu.Unlock()
	w.WriteHeader(204)
}
