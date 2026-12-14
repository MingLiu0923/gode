package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gode/internal/git"
)

const (
	defaultPermissionTimeout = 120 * time.Second
	maxMCPActivityRecords    = 100
)

// MCPCallRecord stores one recorded MCP tool invocation for the live MCP Control Center.
type MCPCallRecord struct {
	Time       string `json:"time"`
	Tool       string `json:"tool"`
	Args       string `json:"args,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	Status     string `json:"status"`           // "ok", "denied", "error"
	Source     string `json:"source,omitempty"` // "external", "builtin", "builtin-claude", "builtin-acp", "builtin-direct"
	Error      string `json:"error,omitempty"`
}

// PermissionRequest describes a pending Passenger-style tool approval prompt
// waiting for a human decision in the GUI.
type PermissionRequest struct {
	ID         string    `json:"id"`
	Tool       string    `json:"tool"`
	Risk       string    `json:"risk"` // "write", "debug", "exec"
	ArgsJSON   string    `json:"args_json"`
	CreatedAt  time.Time `json:"created_at"`
	TimeoutSec int       `json:"timeout_sec"`
}

type pendingPermission struct {
	req  PermissionRequest
	resp chan string // "allow_once", "allow_session", "deny"
}

// SetGUIAttached marks whether a live GUI window is attached to handle interactive
// Passenger MCP permission prompts. Headless engines leave this false and auto-allow.
func (e *Engine) SetGUIAttached(attached bool) {
	e.mcpMu.Lock()
	e.guiAttached = attached
	e.mcpMu.Unlock()
}

// SetMCPPolicy updates the active MCP permission mode ("Ask", "Auto", or "Deny") and
// whether "Allow for This Session" has been granted.
func (e *Engine) SetMCPPolicy(mode string, sessionAllowed bool) {
	if mode == "" {
		mode = "Ask"
	}
	e.mcpMu.Lock()
	e.mcpMode = mode
	if strings.EqualFold(mode, "Deny") {
		e.mcpSessionAllowed = false
		e.mcpAllowedTools = nil
	} else {
		e.mcpSessionAllowed = sessionAllowed
	}
	e.mcpMu.Unlock()
	e.notifyChange()
}

// MCPSessionAllowed reports whether the user has granted "Allow for This Session".
func (e *Engine) MCPSessionAllowed() bool {
	e.mcpMu.Lock()
	defer e.mcpMu.Unlock()
	return e.mcpSessionAllowed
}

// MCPMode returns the configured MCP permission mode ("Ask" or "Auto").
func (e *Engine) MCPMode() string {
	e.mcpMu.Lock()
	defer e.mcpMu.Unlock()
	if e.mcpMode == "" {
		return "Ask"
	}
	return e.mcpMode
}

// MCPActivity returns a copy of the most recent MCP tool invocations (newest first).
func (e *Engine) MCPActivity() []MCPCallRecord {
	e.mcpMu.Lock()
	defer e.mcpMu.Unlock()
	out := make([]MCPCallRecord, len(e.mcpLogs))
	copy(out, e.mcpLogs)
	return out
}

// CurrentAgentTool returns the MCP tool name currently executing (or "" if idle).
func (e *Engine) CurrentAgentTool() string {
	e.mcpMu.Lock()
	defer e.mcpMu.Unlock()
	return e.agentActiveTool
}

// PendingPermission returns a copy of the currently awaiting GUI permission request, if any.
func (e *Engine) PendingPermission() *PermissionRequest {
	e.mcpMu.Lock()
	defer e.mcpMu.Unlock()
	if e.pendingPerm == nil {
		return nil
	}
	cp := e.pendingPerm.req
	return &cp
}

// RecordMCPCall appends an MCP tool invocation record to the ring buffer and updates
// live activity state. Called both directly (headless) and via IPC (GUI-attached).
func (e *Engine) RecordMCPCall(_ context.Context, rec MCPCallRecord) error {
	if rec.Time == "" {
		rec.Time = time.Now().Format("15:04:05")
	}
	if strings.TrimSpace(rec.Source) == "" {
		rec.Source = "external"
	}
	rec.Args = truncateRunes(rec.Args, 160)
	e.mcpMu.Lock()
	e.agentActiveTool = ""
	e.mcpLogs = append([]MCPCallRecord{rec}, e.mcpLogs...)
	if len(e.mcpLogs) > maxMCPActivityRecords {
		e.mcpLogs = e.mcpLogs[:maxMCPActivityRecords]
	}
	e.mcpMu.Unlock()
	e.notifyChange()
	return nil
}

// RequestMCPPermission implements Passenger's session-scoped approval broker.
// Read-only tools don't call this; mutating/execution tools call this before acting.
// When GUI is not attached, or mode is "Auto", or the session was already approved,
// it returns nil immediately. Otherwise it publishes a PermissionRequest for the GUI
// and blocks up to 120 seconds (or context cancellation) for the user's decision.
func (e *Engine) RequestMCPPermission(ctx context.Context, tool, risk, argsJSON string) error {
	timeout := e.permTimeout
	if timeout <= 0 {
		timeout = defaultPermissionTimeout
	}

	e.mcpMu.Lock()
	if strings.EqualFold(e.mcpMode, "Deny") {
		e.mcpMu.Unlock()
		return fmt.Errorf("MCP tool %q denied by policy (Deny)", tool)
	}
	e.agentActiveTool = tool
	alwaysConfirm := risk == "pr_review"
	if !e.guiAttached || (!alwaysConfirm && (strings.EqualFold(e.mcpMode, "Auto") || e.mcpSessionAllowed || e.mcpAllowedTools[tool])) {
		e.mcpMu.Unlock()
		e.notifyChange()
		return nil
	}
	// Serialize concurrent permission prompts cleanly.
	for e.pendingPerm != nil {
		e.mcpMu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		e.mcpMu.Lock()
		if strings.EqualFold(e.mcpMode, "Deny") {
			e.mcpMu.Unlock()
			return fmt.Errorf("MCP tool %q denied by policy (Deny)", tool)
		}
		if !e.guiAttached || (!alwaysConfirm && (strings.EqualFold(e.mcpMode, "Auto") || e.mcpSessionAllowed || e.mcpAllowedTools[tool])) {
			e.mcpMu.Unlock()
			return nil
		}
	}

	e.permSeq++
	id := fmt.Sprintf("perm-%d", e.permSeq)
	ch := make(chan string, 1)
	e.pendingPerm = &pendingPermission{
		req: PermissionRequest{
			ID:         id,
			Tool:       tool,
			Risk:       risk,
			ArgsJSON:   argsJSON,
			CreatedAt:  time.Now(),
			TimeoutSec: int(timeout.Seconds()),
		},
		resp: ch,
	}
	e.mcpMu.Unlock()
	e.notifyChange()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	clearPending := func(clearTool bool) {
		e.mcpMu.Lock()
		if e.pendingPerm != nil && e.pendingPerm.req.ID == id {
			e.pendingPerm = nil
		}
		if clearTool && e.agentActiveTool == tool {
			e.agentActiveTool = ""
		}
		e.mcpMu.Unlock()
		e.notifyChange()
	}

	select {
	case decision := <-ch:
		switch decision {
		case "allow_session":
			clearPending(false)
			if !alwaysConfirm {
				e.mcpMu.Lock()
				e.mcpSessionAllowed = true
				e.mcpMu.Unlock()
				e.notifyChange()
			}
			return nil
		case "allow_tool":
			clearPending(false)
			if !alwaysConfirm {
				e.mcpMu.Lock()
				if e.mcpAllowedTools == nil {
					e.mcpAllowedTools = make(map[string]bool)
				}
				e.mcpAllowedTools[tool] = true
				e.mcpMu.Unlock()
				e.notifyChange()
			}
			return nil
		case "allow_once":
			clearPending(false)
			return nil
		default:
			clearPending(true)
			return fmt.Errorf("permission denied by user for MCP tool %q", tool)
		}
	case <-timer.C:
		clearPending(true)
		return fmt.Errorf("permission request timed out after %ds for MCP tool %q", int(timeout.Seconds()), tool)
	case <-ctx.Done():
		clearPending(true)
		return ctx.Err()
	}
}

// ResolvePermission delivers the GUI user's decision ("allow_once", "allow_session", "deny")
// to the waiting RequestMCPPermission goroutine.
func (e *Engine) ResolvePermission(id, decision string) {
	e.mcpMu.Lock()
	p := e.pendingPerm
	if p == nil || (id != "" && p.req.ID != id) {
		e.mcpMu.Unlock()
		return
	}
	if p.req.Risk != "pr_review" {
		if decision == "allow_session" {
			e.mcpSessionAllowed = true
		} else if decision == "allow_tool" {
			if e.mcpAllowedTools == nil {
				e.mcpAllowedTools = make(map[string]bool)
			}
			e.mcpAllowedTools[p.req.Tool] = true
		}
	}
	ch := p.resp
	e.pendingPerm = nil
	e.mcpMu.Unlock()

	select {
	case ch <- decision:
	default:
	}
	e.notifyChange()
}

// TriggerDemoPermission opens a sample Passenger permission request asynchronously
// so developers can preview and test the 120s permission dialog right from the GUI.
func (e *Engine) TriggerDemoPermission(tool, risk, argsJSON string) {
	go func() {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), defaultPermissionTimeout+2*time.Second)
		defer cancel()
		err := e.RequestMCPPermission(ctx, tool, risk, argsJSON)
		status := "ok"
		errStr := ""
		if err != nil {
			if strings.Contains(err.Error(), "denied") {
				status = "denied"
			} else {
				status = "error"
			}
			errStr = err.Error()
		}
		_ = e.RecordMCPCall(context.Background(), MCPCallRecord{
			Tool:       tool,
			Args:       argsJSON,
			DurationMs: time.Since(start).Milliseconds(),
			Status:     status,
			Error:      errStr,
		})
	}()
}

// truncateRunes safely trims s to at most maxRunes Unicode code points without splitting UTF-8 bytes.
func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-3]) + "..."
}

// GitStatus returns the workspace Git status snapshot for the selected root
// (or primary root when root is empty).
func (e *Engine) GitStatus(ctx context.Context, root string) (*git.StatusSnapshot, error) {
	target, err := e.ResolveWorkspaceRoot(root)
	if err != nil {
		return nil, err
	}
	repo := git.NewRepo(target.Dir)
	snap := repo.Status(ctx)
	return &snap, nil
}

// GitStatusAll returns the Git status snapshot for every attached workspace root.
func (e *Engine) GitStatusAll(ctx context.Context) ([]GitRootStatus, error) {
	roots := e.WorkspaceRoots()
	out := make([]GitRootStatus, 0, len(roots))
	for i, r := range roots {
		snap := git.NewRepo(r.Dir).Status(ctx)
		out = append(out, GitRootStatus{
			Name:    r.Name,
			Dir:     r.Dir,
			Primary: i == 0,
			Status:  snap,
		})
	}
	return out, nil
}

// GitDiff returns structured hunks & word-level diff spans for a workspace file.
// In multi-root workspaces, relPath may be a virtual path ("<root>/<file>"), an
// absolute path, or a root-local path paired with root.
func (e *Engine) GitDiff(ctx context.Context, relPath string, staged bool, root string) (*git.FileDiffResult, error) {
	relPath = strings.TrimSpace(relPath)
	if relPath == "" {
		return nil, errors.New("path is required for git_diff")
	}
	target, localRel, err := e.ResolveGitTarget(root, relPath)
	if err != nil {
		return nil, err
	}
	repo := git.NewRepo(target.Dir)
	return repo.FileDiff(ctx, localRel, staged)
}
