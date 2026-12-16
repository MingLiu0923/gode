package engine

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// One baseline covers the whole file. A review touched by multiple chats
// cannot safely be accepted or restored by any one of them. The empty
// owner denotes an edit with no conversation, e.g. an external MCP client.
// Records are immutable. Replacing one invalidates actions from older views.
type agentReview struct {
	sessions []string
}

func (r *agentReview) withSession(id string) *agentReview {
	if r == nil {
		return &agentReview{sessions: []string{id}}
	}
	if slices.Contains(r.sessions, id) {
		return &agentReview{sessions: r.sessions}
	}
	ids := append(slices.Clone(r.sessions), id)
	sort.Strings(ids)
	return &agentReview{sessions: ids}
}

func (r AgentFileReview) Shared() bool { return len(r.SessionIDs) > 1 }

// ExclusiveTo excludes unassigned work and shared baselines.
func (r AgentFileReview) ExclusiveTo(id string) bool {
	return id != "" && r.state != nil && len(r.state.sessions) == 1 && r.state.sessions[0] == id
}

// PendingAgentReview returns lightweight metadata for editor actions.
func (e *Engine) PendingAgentReview(path string) (AgentFileReview, bool) {
	path = filepath.Clean(path)
	e.mu.RLock()
	state := e.aiEdited[path]
	e.mu.RUnlock()
	if state == nil {
		return AgentFileReview{}, false
	}
	return AgentFileReview{AbsPath: path, RelPath: e.VirtualRelPath(path), SessionIDs: slices.Clone(state.sessions), state: state}, true
}

// MarkAgentEditedForSession records the origin captured when the edit was
// requested. Completion may occur after the user opens another conversation.
func (e *Engine) MarkAgentEditedForSession(absPath, sessionID string) {
	path := filepath.Clean(absPath)
	e.mu.Lock()
	if e.aiEdited == nil {
		e.aiEdited = make(map[string]*agentReview)
	}
	e.aiEdited[path] = e.aiEdited[path].withSession(sessionID)
	e.mu.Unlock()
	e.scheduleCheckpointSave()
}

func (e *Engine) markTurnEdit(path string, cp *TurnCheckpoint) {
	var owner string
	if cp != nil {
		owner = cp.SessionID
	}
	e.MarkAgentEditedForSession(path, owner)
}

// CaptureChatEdit snapshots a manual Apply or inline edit without attaching
// it to a different conversation's in-flight checkpoint.
func (e *Engine) CaptureChatEdit(absPaths ...string) error {
	_, err := e.captureAgentEdits(WithCheckpointTurn(context.Background(), ""), absPaths...)
	return err
}

// AgentEditedReviewsForSession never treats an empty ID as a wildcard.
func (e *Engine) AgentEditedReviewsForSession(sessionID string) []AgentFileReview {
	if sessionID == "" {
		return nil
	}
	return e.agentEditedReviews(sessionID)
}

// AgentEditedReviews lists every pending file for the workspace reviewer.
func (e *Engine) AgentEditedReviews() []AgentFileReview {
	return e.agentEditedReviews("")
}

func (e *Engine) agentEditedReviews(sessionID string) []AgentFileReview {
	e.mu.RLock()
	var out []AgentFileReview
	for path, state := range e.aiEdited {
		if state == nil || sessionID != "" && !slices.Contains(state.sessions, sessionID) {
			continue
		}
		base := e.aiBaselines[path]
		out = append(out, AgentFileReview{
			AbsPath: path, SessionIDs: slices.Clone(state.sessions), state: state,
			Created: base != nil && !base.ExistedOnDisk && !base.HadOpenBuffer,
		})
	}
	e.mu.RUnlock()
	// Filter before computing diffs. Other conversations may have many
	// closed files whose contents would otherwise be read on every frame.
	for i := range out {
		r := &out[i]
		r.RelPath = e.VirtualRelPath(r.AbsPath)
		r.Hunks = e.AgentFileHunks(r.AbsPath)
		for _, h := range r.Hunks {
			r.Added += h.NewCount
			r.Deleted += h.OldCount
		}
	}
	slices.SortFunc(out, func(a, b AgentFileReview) int { return strings.Compare(a.AbsPath, b.AbsPath) })
	return out
}

func (e *Engine) PendingReviewCount() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.aiEdited)
}

func (e *Engine) IsSharedReview(absPath string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	r := e.aiEdited[filepath.Clean(absPath)]
	return r != nil && len(r.sessions) > 1
}

var ErrReviewChanged = errors.New("review changed or belongs to another conversation")

// ResolveSessionReview applies one displayed decision only to an exclusive
// file of this conversation. Never trust the caller's copy of SessionIDs.
func (e *Engine) ResolveSessionReview(sessionID string, r AgentFileReview, revert bool) error {
	if !r.ExclusiveTo(sessionID) {
		return ErrReviewChanged
	}
	return e.ResolveWorkspaceReview(r, revert)
}

// ResolveWorkspaceReview applies an explicit per-file workspace decision.
// The same identity check protects against a second edit while a confirmation
// is open. Use the checkpoint restore reservation during disk writes.
func (e *Engine) ResolveWorkspaceReview(r AgentFileReview, revert bool) error {
	path := filepath.Clean(r.AbsPath)
	key := checkpointPath(path)
	e.mu.Lock()
	if r.state == nil || e.aiEdited[path] != r.state || len(e.restoring) != 0 {
		e.mu.Unlock()
		return ErrReviewChanged
	}
	for _, cp := range e.checkpoints {
		if !cp.running {
			continue
		}
		for claim := range cp.claims {
			if pathsOverlap(claim, key) && (revert || !slices.Contains(r.state.sessions, cp.SessionID)) {
				e.mu.Unlock()
				return ErrReviewChanged
			}
		}
	}
	if !revert {
		e.clearAgentFileStateLocked(path)
		e.mu.Unlock()
		e.scheduleCheckpointSave()
		e.notifyChange()
		return nil
	}
	e.restoring = map[string]bool{key: true}
	e.mu.Unlock()
	defer func() { e.mu.Lock(); e.restoring = nil; e.mu.Unlock() }()
	return e.RevertAgentEdit(path)
}

// A native agent may keep one MCP connection across turns, including an
// ACP process warmed up before any conversation was selected. The identifier
// is for routing edits only. It grants no permissions and is never persisted.
const (
	ReviewSourceHeader = "X-Gode-Review-Source"
	ReviewSourceEnv    = "GODE_MCP_REVIEW_SOURCE"
)

type reviewSourceKey struct{}

func WithReviewSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, reviewSourceKey{}, source)
}

func ReviewSource(ctx context.Context) string {
	source, _ := ctx.Value(reviewSourceKey{}).(string)
	return source
}

func (e *Engine) BindReviewSource(turnID, source string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, cp := range e.checkpoints {
		if cp.running && cp.ID == turnID && !cp.task {
			cp.reviewSource = source
			return
		}
	}
}

func (e *Engine) reviewTurnIDLocked(ctx context.Context) string {
	if id, ok := ctx.Value(checkpointTurnKey{}).(string); ok {
		return id
	}
	if source, ok := ctx.Value(reviewSourceKey{}).(string); ok {
		if source != "" {
			for _, cp := range e.checkpoints {
				if cp.running && cp.reviewSource == source {
					return cp.ID
				}
			}
		}
		// External or expired clients must never borrow a foreground chat.
		return ""
	}
	return e.activeTurnID
}
