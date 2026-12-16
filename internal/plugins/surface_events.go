package plugins

import (
	"context"
	"encoding/json"
	"os/exec"
	"slices"
	"sync"
	"time"

	gp "gode/pkg/godeplugin"
)

// One queue belongs to one process generation. Writing never holds a
// document gate, the catalog lock, or the notification reader. A slow
// consumer can lose replaceable hints but cannot block save replies.
type surfaceHints struct {
	mu                        sync.Mutex
	owner                     *catalogPlugin
	manager                   *Manager
	cmd                       *exec.Cmd
	window, workspace         string
	views                     map[*EditorSession]map[string]bool
	topics                    map[hintKey]*eventTopic
	version                   uint64
	snapshot, sending, resync bool
	flush                     *time.Timer
	invalidations             map[invalidateKey]gp.Invalidation
	posted                    bool
}

type hintKey struct{ topic, scopeID string }
type eventTopic struct {
	gp.Subscription
	seq     uint64
	pending *gp.WorkspaceEvent
}

type invalidateKey struct {
	session *EditorSession
	view    string
}

func (h *surfaceHints) attach(s *EditorSession, view string) {
	if !slices.Contains(s.caps, gp.CapabilityEvents) || !s.Alive() {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.stopped.Load() || !s.Alive() {
		return
	}
	if h.cmd != s.cmd {
		h.cmd = s.cmd
		h.views = make(map[*EditorSession]map[string]bool)
		h.window, h.workspace = randomHex(16), randomHex(16)
		h.topics = nil
		h.invalidations = nil
	}
	if h.views[s] == nil {
		h.views[s] = make(map[string]bool)
	}
	if !h.views[s][view] {
		h.views[s][view] = true
		h.replaceLocked()
	}
}

func (h *surfaceHints) detach(s *EditorSession, view string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.views[s] == nil {
		return
	}
	delete(h.views[s], view)
	if view == "" || len(h.views[s]) == 0 {
		delete(h.views, s)
	}
	for k := range h.invalidations {
		if k.session == s && (view == "" || view == k.view) {
			delete(h.invalidations, k)
		}
	}
	h.replaceLocked()
}

func (h *surfaceHints) replaceLocked() {
	next := map[hintKey]*eventTopic{}
	for s := range h.views {
		for _, item := range h.owner.manifest.Contributes.Subscriptions {
			scope := h.window
			switch item.Scope {
			case "session":
				if s.panel || s.documentID == "" {
					continue
				}
				scope = s.id
			case "workspace":
				if !s.workspaceCurrent() || len(s.workspace.mounts) == 0 || !hasPermission(h.owner.permissions, gp.PermissionWorkspaceRead) {
					continue
				}
				scope = h.workspace
			}
			k := hintKey{item.Topic, scope}
			if next[k] != nil {
				continue
			}
			if prev := h.topics[k]; prev != nil {
				next[k] = prev
				continue
			}
			next[k] = &eventTopic{Subscription: gp.Subscription{ID: randomHex(16), Topic: item.Topic, Scope: item.Scope, ScopeID: scope}}
		}
	}
	h.topics = next
	h.version++
	h.snapshot = true
	h.scheduleLocked(0)
}

func (h *surfaceHints) scheduleLocked(after time.Duration) {
	if h.flush == nil && !h.sending {
		h.flush = time.AfterFunc(after, h.send)
	}
}

func (h *surfaceHints) publish(topic, id, origin string, body any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cmd == nil || len(h.views) == 0 {
		return
	}
	if id == "" {
		id = h.window
		if topic == "workspace.filesChanged" {
			id = h.workspace
		}
	}
	t := h.topics[hintKey{topic, id}]
	if t == nil {
		return
	}
	raw, err := json.Marshal(body)
	if err != nil || len(raw) > gp.MaxEffectBytes {
		return
	}
	// Each topic has one pending value. Replacing it coalesces bursts of the
	// same resource without creating artificial sequence gaps.
	if t.pending == nil {
		count := 0
		for _, n := range h.topics {
			if n.pending != nil {
				count++
			}
		}
		if count >= gp.MaxEventQueue {
			h.resync = true
			return
		}
	}
	t.pending = &gp.WorkspaceEvent{Topic: topic, SubscriptionID: t.ID, ScopeID: id, Origin: origin, Payload: raw}
	h.scheduleLocked(100 * time.Millisecond)
}

func (h *surfaceHints) send() {
	h.mu.Lock()
	h.flush = nil
	h.sending = true
	cmd, version, replace := h.cmd, h.version, h.snapshot
	h.snapshot = false
	list := gp.Subscriptions{Subscriptions: make([]gp.Subscription, 0, len(h.topics))}
	events := make([]gp.WorkspaceEvent, 0)
	for _, n := range h.topics {
		if replace {
			list.Subscriptions = append(list.Subscriptions, n.Subscription)
		}
		if n.pending == nil {
			continue
		}
		n.seq++
		n.pending.Seq, n.pending.Resync = n.seq, h.resync
		events = append(events, *n.pending)
		n.pending = nil
	}
	h.resync = false
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	current := func() bool {
		h.mu.Lock()
		same := h.version == version && h.cmd == cmd
		h.mu.Unlock()
		return same && h.manager.current(h.owner)
	}
	send := func(method string, payload any) bool {
		return current() && h.owner.instance.sendHint(ctx, cmd, method, payload, current) == nil
	}
	success := !replace || send(gp.MethodSubscriptions, list)
	for _, e := range events {
		if !success {
			break
		}
		success = send(gp.MethodWorkspaceEvent, e)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sending = false
	if !success && h.cmd == cmd {
		h.resync = true
	}
	dirty := h.snapshot
	for _, n := range h.topics {
		dirty = dirty || n.pending != nil
	}
	if dirty {
		h.scheduleLocked(20 * time.Millisecond)
	}
}

func (p *Instance) sendHint(ctx context.Context, cmd *exec.Cmd, method string, v any, current func() bool) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	select {
	case p.writer <- struct{}{}:
		defer func() { <-p.writer }()
	case <-ctx.Done():
		return ctx.Err()
	}
	p.mu.Lock()
	stdin, live := p.stdin, p.activeLocked(cmd) && p.state == StateRunning && slices.Contains(p.capabilities, gp.CapabilityEvents)
	p.mu.Unlock()
	// The writer might have been busy when the view was detached. Check
	// the subscription generation after acquiring it, before writing.
	if !live || stdin == nil || ctx.Err() != nil || !current() {
		return errInstanceRetired
	}
	return p.writeFrame(ctx, cmd, stdin, gp.RPCMessage{JSONRPC: "2.0", Method: method, Params: raw})
}

// A notification arriving before the reply to the current RPC must not
// wait on s.mu. Verify it again on the UI delivery turn.
func (h *surfaceHints) invalidate(cmd *exec.Cmd, n gp.Invalidation) bool {
	if !n.Valid() || h.manager.onInvalidate == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if cmd != h.cmd {
		return false
	}
	for s, views := range h.views {
		if s.id != n.SessionID || s.stopped.Load() || n.ViewID != "" && !views[n.ViewID] || n.Revision != s.revision.Load() {
			continue
		}
		k := invalidateKey{s, n.ViewID}
		if h.invalidations == nil {
			h.invalidations = make(map[invalidateKey]gp.Invalidation)
		}
		if prev, ok := h.invalidations[k]; ok && prev.Refresh == "view" {
			n.Refresh = "view"
		} else if !ok && len(h.invalidations) >= gp.MaxEventQueue {
			return false
		}
		h.invalidations[k] = n
		if !h.posted {
			h.posted = true
			time.AfterFunc(20*time.Millisecond, func() {
				if post := h.manager.postNotification; post != nil {
					post(h.deliver)
				} else {
					h.deliver()
				}
			})
		}
		return true
	}
	return false
}

func (h *surfaceHints) deliver() {
	h.mu.Lock()
	pending := h.invalidations
	h.invalidations = nil
	h.posted = false
	h.mu.Unlock()
	for key, n := range pending {
		s := key.session
		h.mu.Lock()
		views := h.views[s]
		active := len(views) > 0 && (n.ViewID == "" || views[n.ViewID])
		h.mu.Unlock()
		if active && s.Alive() && s.revision.Load() == n.Revision {
			h.manager.onInvalidate(s, n)
		}
	}
}

func (m *Manager) notify(topic string, body any) {
	for _, p := range m.snapshot().ordered {
		if m.current(p) {
			p.hints.publish(topic, "", "host", body)
		}
	}
}

func (m *Manager) NotifyTheme(dark bool) { m.notify("theme.changed", map[string]bool{"dark": dark}) }
func (m *Manager) NotifyLocale(locale string) {
	m.notify("locale.changed", map[string]string{"locale": locale})
}

func (m *Manager) NotifyFilesChanged() {
	m.notify("workspace.filesChanged", map[string]bool{"changed": true})
}

func (s *EditorSession) ExternalChange() {
	s.documentEvent("document.externalChange", "external", s.revision.Load())
}

func (s *EditorSession) documentEvent(topic, origin string, revision uint64) {
	if s != nil && s.documentID != "" && s.Alive() {
		s.owner.hints.publish(topic, s.id, origin, map[string]any{"documentId": s.documentID, "revision": revision})
	}
}
