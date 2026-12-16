package ai

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

// ApprovalDecision represents the user's choice on a Sticky Approval Card.
type ApprovalDecision int

const (
	DecisionDeny         ApprovalDecision = iota // deny this tool call
	DecisionAllowOnce                            // allow only this single invocation
	DecisionAllowSession                         // allow this tool category for the rest of this session
)

// PendingApproval describes one high-impact built-in Agent tool call currently
// waiting on the user's Sticky Approval Card (completely separate from external
// Passenger MCP permissions).
type PendingApproval struct {
	directWords []string // validated, structured Gode tool inputs only
	backendID   string
	canRemember bool
	Grant       *CommandGrant   `json:"-"` // derived by the broker from the original request
	Provider    string          `json:"provider,omitempty"`
	Command     *CommandContext `json:"command,omitempty"`

	ID          string    `json:"id"`
	SessionID   string    `json:"session_id"`
	ToolName    string    `json:"tool_name"`
	Category    string    `json:"category"` // "exec", "test", "debug", "git_write", "edit", "delete"
	Verb        string    `json:"verb"`
	Target      string    `json:"target"`
	Reason      string    `json:"reason"`
	ReasonEN    string    `json:"reason_en,omitempty"` // optional English translation
	InputJSON   string    `json:"input_json,omitempty"`
	Preview     string    `json:"preview,omitempty"` // optional compact diff/command preview
	RequestedAt time.Time `json:"requested_at"`
}

type approvalWaiter struct {
	prepare chan struct{} // closed when this command reaches the head, nil when visible
	ctx     context.Context
	req     PendingApproval
	ch      chan ApprovalDecision
}

type questionWaiter struct {
	req PendingQuestion
	ch  chan string
}

// ApprovalBroker coordinates built-in Agent tool approvals and interactive
// agent questions independently from external Passenger MCP clients.
type ApprovalBroker struct {
	grants          map[string][]CommandGrant
	grantEpoch      map[string]uint64
	grantAllowed    func(PendingApproval) bool
	mu              sync.Mutex
	seq             uint64
	pendingBySess   map[string][]*approvalWaiter
	questionsBySess map[string]*questionWaiter
	sessionApproved map[string]map[string]bool // sessionID -> category -> auto-allowed
	onChange        func()
}

// NewApprovalBroker creates an ApprovalBroker for built-in AI sessions.
func NewApprovalBroker(onChange func()) *ApprovalBroker {
	return &ApprovalBroker{
		pendingBySess:   make(map[string][]*approvalWaiter),
		grants:          make(map[string][]CommandGrant),
		grantEpoch:      make(map[string]uint64),
		questionsBySess: make(map[string]*questionWaiter),
		sessionApproved: make(map[string]map[string]bool),
		onChange:        onChange,
	}
}

// AllowsCategoryGrant excludes command and destructive tools from the
// legacy broad, tool-category shortcuts.
func (p PendingApproval) AllowsCategoryGrant() bool {
	if p.Command != nil || isCommandTool(p.ToolName, "") || p.Category == "git_write" || p.Category == "exec" || p.Category == "delete" {
		return false
	}
	switch p.ToolName {
	case "workspace_delete_path", "workspace_rename_path", "git_stage", "git_commit":
		return false
	}
	return true
}

// Pending returns a copy of the pending approval for sessionID, if any.
func (b *ApprovalBroker) Pending(sessionID string) *PendingApproval {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return firstApproval(b.pendingBySess[sessionID])
}

func firstApproval(queue []*approvalWaiter) *PendingApproval {
	if len(queue) == 0 || queue[0].prepare != nil {
		return nil
	}
	cp := queue[0].req.clone()
	return &cp
}

func (cp PendingApproval) clone() PendingApproval {
	if cp.Grant != nil {
		g := cp.Grant.clone()
		cp.Grant = &g
	}
	if cp.Command != nil {
		c := *cp.Command
		c.args = slices.Clone(c.args)
		cp.Command = &c
	}
	return cp
}

// AnyPending returns the oldest request, so status bar clicks are stable.
func (b *ApprovalBroker) AnyPending() *PendingApproval {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var oldest []*approvalWaiter
	for _, q := range b.pendingBySess {
		if len(q) > 0 && q[0].prepare == nil && (len(oldest) == 0 || q[0].req.RequestedAt.Before(oldest[0].req.RequestedAt)) {
			oldest = q
		}
	}
	return firstApproval(oldest)
}

// Request blocks until the user resolves the approval card for sessionID or ctx cancels.
// Returns nil when approved, or a descriptive error when denied/cancelled.
func (b *ApprovalBroker) Request(ctx context.Context, req PendingApproval) error {
	_, err := b.RequestDecision(ctx, req)
	return err
}

// RequestDecision blocks like Request and also returns the exact ApprovalDecision
// selected by the user (useful for ACP session/request_permission option mapping).
func (b *ApprovalBroker) RequestDecision(ctx context.Context, req PendingApproval) (ApprovalDecision, error) {
	if b == nil {
		return DecisionAllowOnce, nil
	}
	if err := ctx.Err(); err != nil {
		return DecisionDeny, err
	}
	req = req.clone()
	req.Grant = nil
	b.mu.Lock()
	if cats := b.sessionApproved[req.SessionID]; req.AllowsCategoryGrant() && cats[req.Category] {
		b.mu.Unlock()
		return DecisionAllowSession, nil
	}
	b.seq++
	req.ID = fmt.Sprintf("appr-%d", b.seq)
	req.RequestedAt = time.Now()
	w := &approvalWaiter{
		ctx: ctx,
		req: req,
		ch:  make(chan ApprovalDecision, 1),
	}
	queue := b.pendingBySess[req.SessionID]
	if req.canRemember && req.Command != nil {
		w.prepare = make(chan struct{})
		if len(queue) == 0 {
			close(w.prepare)
		}
	}
	b.pendingBySess[req.SessionID] = append(queue, w)
	b.mu.Unlock()

	if w.prepare != nil {
		// A preceding decision may change both the grants and the index.
		// Never present or consume a queued command using a stale snapshot.
		select {
		case <-w.prepare:
		case <-ctx.Done():
			b.withdraw(w)
			return DecisionDeny, ctx.Err()
		case <-w.ch:
			return DecisionDeny, context.Canceled
		}
		granted, err := b.prepareCommand(w)
		if err != nil {
			return DecisionDeny, err
		}
		if granted {
			return DecisionAllowOnce, nil
		}
	}
	b.notify()
	select {
	case dec := <-w.ch:
		switch dec {
		case DecisionAllowOnce, DecisionAllowSession:
			return dec, nil
		default:
			if req.ReasonEN != "" {
				return DecisionDeny, scheduleErrorf("user denied %s (%s)", "用户拒绝执行 %s（%s）", req.ToolName, req.Target)
			}
			return DecisionDeny, fmt.Errorf("用户拒绝执行 %s (%s)", req.Verb, req.Target)
		}
	case <-ctx.Done():
		b.withdraw(w)
		if req.ReasonEN != "" {
			return DecisionDeny, ctx.Err()
		}
		return DecisionDeny, errors.New("操作已取消")
	}
}

func (b *ApprovalBroker) withdraw(w *approvalWaiter) {
	b.mu.Lock()
	queue := b.pendingBySess[w.req.SessionID]
	if i := slices.Index(queue, w); i >= 0 {
		b.removeLocked(w.req.SessionID, queue, i)
	}
	b.mu.Unlock()
	b.notify()
}

func (b *ApprovalBroker) removeLocked(sid string, q []*approvalWaiter, i int) {
	q = slices.Delete(q, i, i+1)
	if len(q) == 0 {
		delete(b.pendingBySess, sid)
	} else {
		b.pendingBySess[sid] = q
		if i == 0 && q[0].prepare != nil {
			close(q[0].prepare)
		}
	}
}

// Resolve is for callers that explicitly want the current head. UI callbacks
// always use ResolveRequest with the ID of the displayed request.
func (b *ApprovalBroker) Resolve(sessionID string, dec ApprovalDecision) bool {
	return b.resolve(sessionID, "", dec)
}

func (b *ApprovalBroker) ResolveRequest(sessionID, id string, dec ApprovalDecision) bool {
	return id != "" && b.resolve(sessionID, id, dec)
}

func (b *ApprovalBroker) resolve(sid, id string, dec ApprovalDecision) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	q := b.pendingBySess[sid]
	if len(q) == 0 || q[0].prepare != nil || (id != "" && q[0].req.ID != id) || q[0].ctx.Err() != nil {
		b.mu.Unlock()
		return false
	}
	w := q[0]
	if dec == DecisionAllowSession && w.req.Command != nil {
		b.mu.Unlock()
		return b.RememberCommand(sid, id, false)
	}
	if dec == DecisionAllowOnce && w.req.Grant != nil && w.req.Grant.IsGitWrite() {
		currentID := w.req.ID
		b.mu.Unlock()
		return b.confirmCommand(sid, currentID, dec, false)
	}
	if dec == DecisionAllowSession && !w.req.AllowsCategoryGrant() || dec != DecisionDeny && w.req.Command != nil && (!w.req.Command.Complete() || dec != DecisionAllowOnce) {
		b.mu.Unlock()
		return false
	}
	b.removeLocked(sid, q, 0)
	if dec == DecisionAllowSession {
		if b.sessionApproved[sid] == nil {
			b.sessionApproved[sid] = make(map[string]bool)
		}
		b.sessionApproved[sid][w.req.Category] = true
	}
	w.ch <- dec
	b.mu.Unlock()
	b.notify()
	return true
}

// ClearSession removes any session-scoped approval grants and cancels pending
// approvals or interactive questions when a session is deleted.
func (b *ApprovalBroker) ClearSession(sessionID string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	for _, w := range b.pendingBySess[sessionID] {
		w.ch <- DecisionDeny
	}
	delete(b.pendingBySess, sessionID)
	if qw := b.questionsBySess[sessionID]; qw != nil {
		select {
		case qw.ch <- "":
		default:
		}
		delete(b.questionsBySess, sessionID)
	}
	delete(b.sessionApproved, sessionID)
	delete(b.grants, sessionID)
	// In-flight checks also compare waiter identity. No pending waiter
	// survives ClearSession, so this generation need not be retained.
	delete(b.grantEpoch, sessionID)
	b.mu.Unlock()
	b.notify()
}

// PendingQuestion returns a copy of the pending interactive question for sessionID, if any.
func (b *ApprovalBroker) PendingQuestion(sessionID string) *PendingQuestion {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	qw := b.questionsBySess[sessionID]
	if qw == nil {
		return nil
	}
	cp := qw.req
	cp.Options = append([]QuestionOption(nil), qw.req.Options...)
	return &cp
}

// RequestQuestion blocks until the user answers the interactive question card
// for sessionID or ctx cancels.
func (b *ApprovalBroker) RequestQuestion(ctx context.Context, req PendingQuestion) (string, error) {
	if b == nil {
		return "", errors.New("交互式追问服务未初始化")
	}
	b.mu.Lock()
	if b.questionsBySess == nil {
		b.questionsBySess = make(map[string]*questionWaiter)
	}
	b.seq++
	req.ID = fmt.Sprintf("q-%d", b.seq)
	req.RequestedAt = time.Now()
	qw := &questionWaiter{
		req: req,
		ch:  make(chan string, 1),
	}
	b.questionsBySess[req.SessionID] = qw
	b.mu.Unlock()

	b.notify()

	defer func() {
		b.mu.Lock()
		if b.questionsBySess[req.SessionID] == qw {
			delete(b.questionsBySess, req.SessionID)
		}
		b.mu.Unlock()
		b.notify()
	}()

	select {
	case ans := <-qw.ch:
		ans = strings.TrimSpace(ans)
		if ans == "" {
			return "", errors.New("用户跳过了追问")
		}
		return ans, nil
	case <-ctx.Done():
		return "", errors.New("操作已取消")
	}
}

// ResolveQuestion delivers the user's selected option or custom answer to a
// blocked interactive question card for sessionID.
func (b *ApprovalBroker) ResolveQuestion(sessionID, answer string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	qw := b.questionsBySess[sessionID]
	b.mu.Unlock()
	if qw == nil {
		return false
	}
	select {
	case qw.ch <- answer:
		return true
	default:
		return false
	}
}

func (b *ApprovalBroker) notify() {
	if b.onChange != nil {
		b.onChange()
	}
}

// needsBuiltInApproval decides whether a direct tool call requires a Sticky
// Approval Card under ApprovalReview mode (per v2 spec:
//   - Read-only tools: NEVER prompt
//   - In-scope live-buffer edits (editor_edit, workspace_create_file, lsp_format):
//     write directly to buffer protected by Pre-Turn Checkpoint + Hunk review
//   - Commands/tests/debug/git writes/deletes/renames, OR writes outside ScopeRoot:
//     prompt via Sticky Approval Card!).
func needsBuiltInApproval(req TurnRequest, meta ToolMeta, targetPath string) (bool, string) {
	if meta.ReadOnly {
		return false, ""
	}
	if req.Approval == ApprovalBypass {
		return false, ""
	}
	// If user scoped this session to one root (e.g. "beta"), writing outside that root prompts unless Bypass!
	if scope := strings.TrimSpace(req.ScopeRoot); scope != "" && targetPath != "" {
		cleanScope := strings.Trim(path.Clean(strings.ReplaceAll(scope, "\\", "/")), "/")
		cleanSlash := strings.TrimPrefix(path.Clean(strings.ReplaceAll(targetPath, "\\", "/")), "./")
		cleanSlash = strings.TrimPrefix(cleanSlash, "/")
		if len(req.WorkspaceRoots) > 1 && (cleanSlash == ".." || strings.HasPrefix(cleanSlash, "../") || (!strings.HasPrefix(cleanSlash, cleanScope+"/") && cleanSlash != cleanScope)) {
			return true, fmt.Sprintf("目标路径 %s 超出当前限定作用域 (%s)", targetPath, scope)
		}
	}
	if req.Approval == ApprovalAuto {
		return false, ""
	}
	switch meta.CanonicalName {
	case "editor_edit", "workspace_create_file", "lsp_format":
		// Safe buffer-backed edits protected by Pre-Turn Checkpoint & Hunk ✓/✕ review.
		return false, ""
	case "go_test_run", "go_build", "go_vet", "go_profile":
		return true, "执行 Go 工具链命令"
	case "debug_launch", "debug_control", "debug_eval", "debug_toggle_breakpoint":
		return true, "控制 Delve 调试器"
	case "git_stage", "git_commit":
		return true, "修改 Git 暂存区或提交历史"
	case "workspace_delete_path", "workspace_rename_path":
		return true, "删除或重命名工作区文件"
	default:
		return true, "执行写操作"
	}
}

// isDeniedByDontAsk reports whether a high-impact tool should be silently
// rejected (without popping an approval card) under ApprovalReadOnly (dontAsk).
func isDeniedByDontAsk(req TurnRequest, meta ToolMeta, targetPath string) (bool, string) {
	if req.Approval != ApprovalReadOnly || meta.ReadOnly {
		return false, ""
	}
	if need, reason := needsBuiltInApproval(TurnRequest{
		Mode:           req.Mode,
		Approval:       ApprovalReview,
		ScopeRoot:      req.ScopeRoot,
		WorkspaceRoots: req.WorkspaceRoots,
	}, meta, targetPath); need {
		return true, fmt.Sprintf("当前权限为「不询问 (dontAsk)」，已自动拦截：%s", reason)
	}
	return false, ""
}
