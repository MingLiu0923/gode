package ai

import (
	"context"
	"fmt"
	"slices"
)

// Run read-only repository inspection on the request goroutine without
// holding the broker lock. A cancellation or revocation can still win.
func (b *ApprovalBroker) prepareCommand(w *approvalWaiter) (bool, error) {
	req := w.req
	grant := verifiedCommandGrant(w.ctx, req)
	if grant != nil && b.grantAllowed != nil && !b.grantAllowed(req) {
		grant = nil
	}
	b.mu.Lock()
	q := b.pendingBySess[req.SessionID]
	if len(q) == 0 || q[0] != w {
		b.mu.Unlock()
		return false, context.Canceled
	}
	if err := w.ctx.Err(); err != nil {
		b.removeLocked(req.SessionID, q, 0)
		b.mu.Unlock()
		b.notify()
		return false, err
	}
	if grant != nil && b.matchLocked(req.SessionID, *grant) {
		b.removeLocked(req.SessionID, q, 0)
		b.mu.Unlock()
		b.notify()
		return true, nil
	}
	w.req.Grant = grant
	w.prepare = nil
	b.mu.Unlock()
	return false, nil
}

func (b *ApprovalBroker) matchLocked(session string, g CommandGrant) bool {
	return slices.ContainsFunc(b.grants[session], func(current CommandGrant) bool { return current.same(g) })
}

func (b *ApprovalBroker) rememberLocked(session string, g CommandGrant) {
	if b.matchLocked(session, g) {
		return
	}
	b.seq++
	g.ID = fmt.Sprintf("grant-%d", b.seq)
	b.grants[session] = append(b.grants[session], g)
}

// RememberCommand handles only the displayed request. Revalidate the branch,
// paths and staged files before granting. The provider always receives a
// one-shot reply, even when the user remembers two Git operations locally.
func (b *ApprovalBroker) RememberCommand(session, id string, includePair bool) bool {
	return b.confirmCommand(session, id, DecisionAllowSession, includePair)
}

// A one-time Git approval displays a file list, too. If that list changed
// while the user was reading it, replace the card and require a fresh click.
func (b *ApprovalBroker) confirmCommand(session, id string, dec ApprovalDecision, includePair bool) bool {
	if b == nil || session == "" || id == "" {
		return false
	}
	b.mu.Lock()
	q := b.pendingBySess[session]
	if len(q) == 0 || q[0].req.ID != id || q[0].req.Grant == nil || q[0].ctx.Err() != nil {
		b.mu.Unlock()
		return false
	}
	w, epoch := q[0], b.grantEpoch[session]
	req := w.req.clone()
	b.mu.Unlock()
	if includePair && !req.Grant.IsGitWrite() {
		return false
	}
	fresh := verifiedCommandGrant(w.ctx, req)
	if fresh != nil && b.grantAllowed != nil && !b.grantAllowed(req) {
		fresh = nil
	}
	b.mu.Lock()
	q = b.pendingBySess[session]
	if len(q) == 0 || q[0] != w || w.req.ID != id || w.ctx.Err() != nil || epoch != b.grantEpoch[session] {
		b.mu.Unlock()
		return false
	}
	if fresh == nil || !fresh.same(*req.Grant) {
		b.seq++
		w.req.ID = fmt.Sprintf("appr-%d", b.seq)
		w.req.Grant = fresh
		b.mu.Unlock()
		b.notify()
		return false
	}
	if dec == DecisionAllowSession {
		b.rememberLocked(session, *fresh)
	}
	if dec == DecisionAllowSession && includePair {
		other := *fresh
		if other.Kind == GrantGitAdd {
			other.Kind = GrantGitCommit
		} else {
			other.Kind = GrantGitAdd
		}
		b.rememberLocked(session, other)
	}
	b.removeLocked(session, q, 0)
	w.ch <- DecisionAllowOnce
	b.mu.Unlock()
	b.notify()
	return true
}

// CommandGrantSummary is used on every composer frame. Only the management
// dialog needs copies of the potentially long file lists.
func (b *ApprovalBroker) CommandGrantSummary(session string) (count int, project, command string) {
	if b == nil {
		return 0, "", ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	rules := b.grants[session]
	if len(rules) == 0 {
		return 0, "", ""
	}
	first := rules[0]
	command = first.Command
	if first.IsGitWrite() {
		command = first.Kind
	}
	return len(rules), first.Project, command
}

func (b *ApprovalBroker) CommandGrants(session string) []CommandGrant {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []CommandGrant
	for _, g := range b.grants[session] {
		out = append(out, g.clone())
	}
	return out
}

func (b *ApprovalBroker) RevokeCommandGrant(session, id string) bool {
	if b == nil || id == "" {
		return false
	}
	b.mu.Lock()
	rules := b.grants[session]
	i := slices.IndexFunc(rules, func(g CommandGrant) bool { return g.ID == id })
	if i < 0 {
		b.mu.Unlock()
		return false
	}
	b.grants[session] = slices.Delete(rules, i, i+1)
	b.grantEpoch[session]++
	b.mu.Unlock()
	b.notify()
	return true
}

func (b *ApprovalBroker) RevokeCommandGrants(session string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	had := len(b.grants[session]) > 0
	delete(b.grants, session)
	b.grantEpoch[session]++
	b.mu.Unlock()
	if had {
		b.notify()
	}
}

// A command from a previous provider or a detached root must never inherit
// permissions just because its display name or directory alias was reused.
func (m *Manager) commandGrantAllowed(p PendingApproval) bool {
	m.mu.RLock()
	rt := m.sessions[p.SessionID]
	valid := rt != nil && rt.Session != nil && !rt.scheduled && rt.Session.Mode != ModeAsk && rt.Session.Mode != ModePlan &&
		rt.Session.Approval != ApprovalReadOnly && (p.backendID == "" || rt.Session.BackendID == p.backendID)
	m.mu.RUnlock()
	if !valid || m.eng == nil || p.Command == nil {
		return false
	}
	var targetMounted, launchMounted bool
	for _, root := range m.eng.WorkspaceRoots() {
		dir := realCommandPath(root.Dir)
		if root.Name == p.Command.Project && dir == p.Command.workspaceRoot {
			targetMounted = true
		}
		if localTo(dir, p.Command.launchPath) {
			launchMounted = true
		}
	}
	return targetMounted && launchMounted
}
