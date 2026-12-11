package ai

import (
	"context"
	"errors"
	"fmt"
	"path"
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
	ID          string    `json:"id"`
	SessionID   string    `json:"session_id"`
	ToolName    string    `json:"tool_name"`
	Category    string    `json:"category"` // "exec", "test", "debug", "git_write", "edit"
	Verb        string    `json:"verb"`
	Target      string    `json:"target"`
	Reason      string    `json:"reason"`
	ReasonEN    string    `json:"reason_en,omitempty"` // optional translation for Gode's scheduled task requests
	InputJSON   string    `json:"input_json,omitempty"`
	Preview     string    `json:"preview,omitempty"` // optional compact diff/command preview
	RequestedAt time.Time `json:"requested_at"`
}

type approvalWaiter struct {
	req PendingApproval
	ch  chan ApprovalDecision
}

type questionWaiter struct {
	req PendingQuestion
	ch  chan string
}

// ApprovalBroker coordinates built-in Agent tool approvals and interactive
// agent questions independently from external Passenger MCP clients.
type ApprovalBroker struct {
	mu              sync.Mutex
	seq             uint64
	pendingBySess   map[string]*approvalWaiter
	questionsBySess map[string]*questionWaiter
	sessionApproved map[string]map[string]bool // sessionID -> category -> auto-allowed
	onChange        func()
}

// NewApprovalBroker creates an ApprovalBroker for built-in AI sessions.
func NewApprovalBroker(onChange func()) *ApprovalBroker {
	return &ApprovalBroker{
		pendingBySess:   make(map[string]*approvalWaiter),
		questionsBySess: make(map[string]*questionWaiter),
		sessionApproved: make(map[string]map[string]bool),
		onChange:        onChange,
	}
}

// Pending returns a copy of the pending approval for sessionID, if any.
func (b *ApprovalBroker) Pending(sessionID string) *PendingApproval {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	w := b.pendingBySess[sessionID]
	if w == nil {
		return nil
	}
	cp := w.req
	return &cp
}

// AnyPending returns the first pending approval across any session (for status bar alerts).
func (b *ApprovalBroker) AnyPending() *PendingApproval {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, w := range b.pendingBySess {
		if w != nil {
			cp := w.req
			return &cp
		}
	}
	return nil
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
	b.mu.Lock()
	if cats := b.sessionApproved[req.SessionID]; cats != nil && cats[req.Category] {
		b.mu.Unlock()
		return DecisionAllowSession, nil
	}
	b.seq++
	req.ID = fmt.Sprintf("appr-%d", b.seq)
	req.RequestedAt = time.Now()
	w := &approvalWaiter{
		req: req,
		ch:  make(chan ApprovalDecision, 1),
	}
	b.pendingBySess[req.SessionID] = w
	b.mu.Unlock()

	b.notify()

	defer func() {
		b.mu.Lock()
		if b.pendingBySess[req.SessionID] == w {
			delete(b.pendingBySess, req.SessionID)
		}
		b.mu.Unlock()
		b.notify()
	}()

	select {
	case dec := <-w.ch:
		switch dec {
		case DecisionAllowOnce:
			return DecisionAllowOnce, nil
		case DecisionAllowSession:
			b.mu.Lock()
			if b.sessionApproved[req.SessionID] == nil {
				b.sessionApproved[req.SessionID] = make(map[string]bool)
			}
			b.sessionApproved[req.SessionID][req.Category] = true
			b.mu.Unlock()
			return DecisionAllowSession, nil
		default:
			if req.ReasonEN != "" {
				return DecisionDeny, scheduleErrorf("user denied %s (%s)", "用户拒绝执行 %s（%s）", req.ToolName, req.Target)
			}
			return DecisionDeny, fmt.Errorf("用户拒绝执行 %s (%s)", req.Verb, req.Target)
		}
	case <-ctx.Done():
		if req.ReasonEN != "" {
			return DecisionDeny, ctx.Err()
		}
		return DecisionDeny, errors.New("操作已取消")
	}
}

// Resolve answers a pending approval request for sessionID (or matching approvalID).
func (b *ApprovalBroker) Resolve(sessionID string, dec ApprovalDecision) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	w := b.pendingBySess[sessionID]
	b.mu.Unlock()
	if w == nil {
		return false
	}
	select {
	case w.ch <- dec:
		return true
	default:
		return false
	}
}

// ClearSession removes any session-scoped approval grants and cancels pending
// approvals or interactive questions when a session is deleted.
func (b *ApprovalBroker) ClearSession(sessionID string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if w := b.pendingBySess[sessionID]; w != nil {
		select {
		case w.ch <- DecisionDeny:
		default:
		}
		delete(b.pendingBySess, sessionID)
	}
	if qw := b.questionsBySess[sessionID]; qw != nil {
		select {
		case qw.ch <- "":
		default:
		}
		delete(b.questionsBySess, sessionID)
	}
	delete(b.sessionApproved, sessionID)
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
