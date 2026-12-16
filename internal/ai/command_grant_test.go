package ai

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gode/internal/engine"
)

func grantGit(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func grantFixture(t *testing.T) TurnRequest {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	root := filepath.Join(base, "repo one")
	if err := os.MkdirAll(filepath.Join(root, "app"), 0755); err != nil {
		t.Fatal(err)
	}
	grantGit(t, root, "init", "-b", "main")
	grantGit(t, root, "config", "user.name", "Gode Test")
	grantGit(t, root, "config", "user.email", "gode@example.invalid")
	for _, file := range []string{"app/a.go", "app/b.go", "app/with space.txt", "extra.go"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("old\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	grantGit(t, root, "add", "--", ".")
	grantGit(t, root, "commit", "-m", "initial")
	for _, file := range []string{"app/a.go", "app/b.go", "app/with space.txt", "extra.go"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("new\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return TurnRequest{SessionID: "s", Mode: ModeAgent, Approval: ApprovalReview, PrimaryRoot: root, WorkspaceRoots: []engine.WorkspaceRoot{{Dir: root, Name: "repo"}}}
}
func grantRequest(r TurnRequest, cmd string) PendingApproval {
	data, _ := json.Marshal(map[string]string{"command": cmd})
	return r.nativeApproval("Claude Code", "Bash", "", string(data), "")
}

type grantOutcome struct {
	dec ApprovalDecision
	err error
}

func askGrant(t *testing.T, b *ApprovalBroker, p PendingApproval) (*PendingApproval, <-chan grantOutcome) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
	t.Cleanup(cancel)
	done := make(chan grantOutcome, 1)
	go func() { dec, err := b.RequestDecision(ctx, p); done <- grantOutcome{dec, err} }()
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		if got := b.Pending(p.SessionID); got != nil {
			return got, done
		}
		select {
		case result := <-done:
			t.Fatalf("expected a prompt for %s, got %+v", p.InputJSON, result)
		default:
		}
		time.Sleep(time.Millisecond * 2)
	}
	t.Fatal("missing approval")
	return nil, nil
}
func autoGrant(t *testing.T, b *ApprovalBroker, p PendingApproval) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if d, err := b.RequestDecision(ctx, p); err != nil || d != DecisionAllowOnce {
		t.Fatalf("expected local one-time allow for %s: %v %v", p.InputJSON, d, err)
	}
}
func denyGrant(t *testing.T, b *ApprovalBroker, r PendingApproval) {
	t.Helper()
	p, done := askGrant(t, b, r)
	if !b.ResolveRequest(p.SessionID, p.ID, DecisionDeny) || (<-done).dec != DecisionDeny {
		t.Fatal("unresolved prompt")
	}
}
func rememberGrant(t *testing.T, b *ApprovalBroker, r PendingApproval, pair bool) {
	t.Helper()
	p, done := askGrant(t, b, r)
	if p.Grant == nil || !b.RememberCommand(p.SessionID, p.ID, pair) {
		t.Fatalf("missing scope for %s", p.InputJSON)
	}
	if result := <-done; result.err != nil || result.dec != DecisionAllowOnce {
		t.Fatalf("granted beyond this provider call: %+v", result)
	}
}

func TestCommandGrantGitFileAndBranchScope(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	add := "git -C '" + filepath.ToSlash(r.PrimaryRoot) + "' add -- app/a.go app/b.go"
	rememberGrant(t, b, grantRequest(r, add), true)
	rules := b.CommandGrants("s")
	if len(rules) != 2 || rules[0].Branch != "main" || rules[0].Project != "repo" || !slices.Equal(rules[0].Files, []string{"app/a.go", "app/b.go"}) {
		t.Fatalf("bad Git scope: %+v", rules)
	}
	autoGrant(t, b, grantRequest(r, "git add app/b.go app/a.go"))
	for _, cmd := range []string{"git add app/a.go", "git add app/a.go app/b.go extra.go", "git add .", "git add -A", "git commit -m 'no staged changes'"} {
		denyGrant(t, b, grantRequest(r, cmd))
	}
	grantGit(t, r.PrimaryRoot, "add", "--", "app/a.go", "app/b.go")
	autoGrant(t, b, grantRequest(r, "git commit -m 'handle disconnected records'"))
	autoGrant(t, b, grantRequest(r, `git commit --message "another message"`))
	for _, cmd := range []string{"git push origin main", "git push --force", "git commit --amend -m 'write'", "git commit -am 'all'", "git commit --no-verify -m 'x'", "git commit -m 'x' && git push"} {
		denyGrant(t, b, grantRequest(r, cmd))
	}
	grantGit(t, r.PrimaryRoot, "add", "extra.go")
	denyGrant(t, b, grantRequest(r, "git commit -m 'extra'"))
	grantGit(t, r.PrimaryRoot, "restore", "--staged", "extra.go")
	grantGit(t, r.PrimaryRoot, "switch", "-c", "other")
	denyGrant(t, b, grantRequest(r, add))
	denyGrant(t, b, grantRequest(r, "git commit -m 'changed branch'"))
	grantGit(t, r.PrimaryRoot, "switch", "main")
	autoGrant(t, b, grantRequest(r, "git add -- app/a.go app/b.go"))
}

func TestCommandGrantRevokeAndSessionIsolation(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	const cmd = "git add -- 'app/with space.txt'"
	p, done := askGrant(t, b, grantRequest(r, cmd))
	if b.RememberCommand("wrong", p.ID, true) || b.RememberCommand("s", "stale", false) {
		t.Fatal("stale ID succeeded")
	}
	p.Grant.Files[0] = "extra.go"
	if !b.RememberCommand("s", p.ID, false) || (<-done).dec != DecisionAllowOnce {
		t.Fatal("could not remember")
	}
	autoGrant(t, b, grantRequest(r, cmd))
	denyGrant(t, b, grantRequest(r, "git add extra.go"))
	grantGit(t, r.PrimaryRoot, "add", "--", "app/with space.txt")
	denyGrant(t, b, grantRequest(r, "git commit -m 'not granted'"))
	other := r
	other.SessionID = "B"
	denyGrant(t, b, grantRequest(other, cmd))
	other = r
	other.approvalBackendID = "other"
	denyGrant(t, b, grantRequest(other, cmd))
	pending := grantRequest(r, cmd)
	pending.Provider = "ACP · Other"
	denyGrant(t, b, pending)
	second := grantFixture(t)
	denyGrant(t, b, grantRequest(second, cmd))
	rules := b.CommandGrants("s")
	if len(rules) != 1 || b.RevokeCommandGrant("B", rules[0].ID) || !b.RevokeCommandGrant("s", rules[0].ID) || b.RevokeCommandGrant("s", rules[0].ID) {
		t.Fatal("failed scoped revocation")
	}
	denyGrant(t, b, grantRequest(r, cmd))
	rememberGrant(t, b, grantRequest(r, cmd), true)
	b.RevokeCommandGrants("s")
	if len(b.CommandGrants("s")) != 0 {
		t.Fatal("rules remain")
	}
	denyGrant(t, b, grantRequest(r, cmd))
	denyGrant(t, b, grantRequest(r, "git commit -m 'revoked'"))
}

func TestCommandGrantGitRejectAmbiguousAndStale(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	link := filepath.Join(r.PrimaryRoot, "alias.go")
	_ = os.Symlink(filepath.Join(r.PrimaryRoot, "app/a.go"), link)
	for _, cmd := range []string{"git -c alias.add=foo add app/a.go", "git add -u app/a.go", "git add -A", "git add app", "git add .", "git add 'app/*'", "git add '../outside'", "git add ':!extra.go'", "git add -- alias.go", "git add -- missing.go", "git add app/a.go && whoami", "git add app/a.go\npwd", "git add app/a.go > file", "git add $(pwd)", "git add \"$F\"", "git -C .. add app/a.go", "git commit --amend", "git push", "rm -f x", "go test ./... -exec bash", "go build -o ../output .", "bash -c 'git add app/a.go'"} {
		p, done := askGrant(t, b, grantRequest(r, cmd))
		if p.Grant != nil || b.RememberCommand("s", p.ID, false) || b.ResolveRequest("s", p.ID, DecisionAllowSession) {
			t.Fatalf("unsafe rule: %s", cmd)
		}
		b.ResolveRequest("s", p.ID, DecisionDeny)
		<-done
	}
	p, done := askGrant(t, b, grantRequest(r, "git add app/a.go"))
	grantGit(t, r.PrimaryRoot, "switch", "-c", "new")
	if b.RememberCommand("s", p.ID, true) || len(b.CommandGrants("s")) != 0 {
		t.Fatal("branch changed during grant")
	}
	current := b.Pending("s")
	if current == nil || current.ID == p.ID || current.Grant == nil || current.Grant.Branch != "new" {
		t.Fatal("approval did not show the new branch")
	}
	b.ResolveRequest("s", current.ID, DecisionDeny)
	<-done
	grantGit(t, r.PrimaryRoot, "add", "app/a.go")
	p, done = askGrant(t, b, grantRequest(r, "git commit -m 'msg'"))
	grantGit(t, r.PrimaryRoot, "add", "extra.go")
	if b.RememberCommand("s", p.ID, true) {
		t.Fatal("staged set changed during grant")
	}
	current = b.Pending("s")
	if current == nil || current.ID == p.ID || current.Grant == nil || len(current.Grant.Files) != 2 {
		t.Fatal("approval did not show the updated index")
	}
	b.ResolveRequest("s", current.ID, DecisionDeny)
	<-done
}

func TestCommandGrantExactTestsBuildAndDanger(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	for _, cmd := range []string{"go test ./...", "go build ./...", "git status --short", "pwd"} {
		rememberGrant(t, b, grantRequest(r, cmd), false)
		autoGrant(t, b, grantRequest(r, cmd))
	}
	for _, cmd := range []string{"go test ./app/...", "go test ./... && echo hi", "go build .", "git status", "pwd; rm -rf q"} {
		denyGrant(t, b, grantRequest(r, cmd))
	}
	for _, raw := range []string{`{"command":"pwd","cwd":"app"}`, `{"command":"pwd","env":{"X":"y"}}`, `{"command":"pwd","command_line":"other"}`, `{"command":"pwd","cwd":".."}`} {
		denyGrant(t, b, r.nativeApproval("Claude Code", "Bash", "", raw, ""))
	}
	for _, mode := range []AgentMode{ModePlan, ModeAsk} {
		x := r
		x.Mode = mode
		denyGrant(t, b, grantRequest(x, "go test ./..."))
	}
	for _, c := range b.CommandGrants("s") {
		if c.ID == "" || strings.Contains(c.Command, "&&") {
			t.Fatalf("bad rule %v", c)
		}
	}
	b.ClearSession("s")
	if len(b.CommandGrants("s")) != 0 {
		t.Fatal("session grant survived close")
	}
	denyGrant(t, b, grantRequest(r, "pwd"))
}

func TestCommandGrantManagerLifetime(t *testing.T) {
	r := grantFixture(t)
	e, err := engine.New(r.PrimaryRoot, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	r.WorkspaceRoots = e.WorkspaceRoots()
	r.approvalBackendID = "acp:one"
	m := NewManager(e, NewSessionStore(t.TempDir()), nil)
	s := NewDraftSession(r.PrimaryRoot, r.approvalBackendID, BackendACP, "", ModeAgent, ApprovalReview)
	r.SessionID = s.ID
	m.PutSession(s)
	const cmd = "git add app/a.go"
	grant := func() {
		t.Helper()
		rememberGrant(t, m.Broker(), grantRequest(r, cmd), false)
		autoGrant(t, m.Broker(), grantRequest(r, cmd))
	}
	check := func() {
		t.Helper()
		if len(m.Broker().CommandGrants(s.ID)) != 0 {
			t.Fatal("grants survived lifecycle change")
		}
	}
	grant()
	m.UpdateSession(s.ID, func(s *Session) { s.Mode = ModePlan })
	check()
	m.UpdateSession(s.ID, func(s *Session) { s.Mode = ModeAgent })
	grant()
	m.UpdateSession(s.ID, func(s *Session) { s.Approval = ApprovalReadOnly })
	check()
	m.UpdateSession(s.ID, func(s *Session) { s.Approval = ApprovalReview })
	grant()
	m.UpdateSession(s.ID, func(s *Session) { s.BackendID = "acp:two" })
	check()
	m.UpdateSession(s.ID, func(s *Session) { s.BackendID = r.approvalBackendID })
	grant()
	if err := m.DeleteSession(e.RootDir(), s.ID); err != nil {
		t.Fatal(err)
	}
	check()
	m.PutSession(s)
	grant()
	m.Close()
	check()
}

func TestCommandGrantDirectGitToolsAndUnsafeCategories(t *testing.T) {
	r := grantFixture(t)
	e, err := engine.New(r.PrimaryRoot, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	r.WorkspaceRoots = e.WorkspaceRoots()
	b := NewApprovalBroker(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	done := make(chan bool, 1)
	go func() {
		_, failed, _, _ := executeDirectTool(ctx, e, b, r, "git_stage", `{"paths":["app/a.go"]}`)
		done <- failed
	}()
	prompt := pendingCommand(t, b, "s")
	if prompt.Grant == nil || prompt.Grant.Kind != GrantGitAdd || !slices.Equal(prompt.Grant.Files, []string{"app/a.go"}) {
		b.Resolve("s", DecisionDeny)
		<-done
		t.Fatal("built-in Git tool lacks file scope")
	}
	if !b.RememberCommand("s", prompt.ID, true) || <-done {
		t.Fatal("unable to authorize stage")
	}
	_, failed, _, _ := executeDirectTool(ctx, e, b, r, "git_commit", `{"message":"test scoped commit"}`)
	if failed {
		t.Fatal("scoped commit did not match")
	}
	go func() {
		_, failed, _, _ := executeDirectTool(ctx, e, b, r, "git_stage", `{"paths":["extra.go"]}`)
		done <- failed
	}()
	q := pendingCommand(t, b, "s")
	b.ResolveRequest("s", q.ID, DecisionDeny)
	if !<-done {
		t.Fatal("allowed a different path")
	}
	for _, p := range []PendingApproval{
		{SessionID: "s", ToolName: "git_commit", Category: "git_write"},
		{SessionID: "s", ToolName: "workspace_delete_path", Category: "edit"},
	} {
		prompt, reply := askGrant(t, b, p)
		if b.ResolveRequest("s", prompt.ID, DecisionAllowSession) {
			t.Fatalf("blanket session approval for %s", p.ToolName)
		}
		b.ResolveRequest("s", prompt.ID, DecisionDeny)
		<-reply
	}
}

func TestCommandGrantGitCommitRejectsDeletionsAndRenames(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	grantGit(t, r.PrimaryRoot, "rm", "-f", "--", "app/a.go")
	p, resp := askGrant(t, b, grantRequest(r, "git commit -m 'removal'"))
	if p.Grant != nil || b.RememberCommand("s", p.ID, false) {
		t.Fatal("deletion granted")
	}
	b.ResolveRequest("s", p.ID, DecisionDeny)
	<-resp
	grantGit(t, r.PrimaryRoot, "mv", "app/b.go", "app/new.go")
	p, resp = askGrant(t, b, grantRequest(r, "git commit -m 'rename'"))
	if p.Grant != nil {
		t.Fatal("rename granted")
	}
	b.ResolveRequest("s", p.ID, DecisionDeny)
	<-resp
}

func TestCommandGrantQueuedRequestsUseCurrentScope(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	add := grantRequest(r, "git add -- app/a.go")
	first, done := askGrant(t, b, add)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	next := make(chan grantOutcome, 1)
	go func() { d, err := b.RequestDecision(ctx, add); next <- grantOutcome{d, err} }()
	for {
		b.mu.Lock()
		n := len(b.pendingBySess["s"])
		b.mu.Unlock()
		if n == 2 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("second request did not queue")
		}
		time.Sleep(time.Millisecond)
	}
	if !b.RememberCommand("s", first.ID, false) || (<-done).dec != DecisionAllowOnce {
		t.Fatal("missing first decision")
	}
	select {
	case result := <-next:
		if result.dec != DecisionAllowOnce || result.err != nil {
			t.Fatalf("queued grant = %+v", result)
		}
	case <-time.After(time.Second * 2):
		t.Fatal("queued duplicate did not use session grant")
	}
	if b.Pending("s") != nil {
		t.Fatal("stale approval remained")
	}
	denyGrant(t, b, grantRequest(r, "git add extra.go"))
}

func TestCommandGrantClaudeNeverPersistsProviderPermissions(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p := &claudePermissions{ctx: ctx, req: r, broker: b, requests: make(map[string]context.CancelFunc), seen: make(map[string]bool), answers: make(chan claudePermissionAnswer, 1)}
	defer p.cancelAll()
	for _, id := range []string{"first", "same", "revoked"} {
		msg := map[string]any{"type": "control_request", "request_id": id, "request": map[string]any{"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "t-" + id, "input": map[string]string{"command": "git add app/a.go"}}}
		data, _ := json.Marshal(msg)
		p.control(string(data))
		if id == "first" {
			q := pendingCommand(t, b, "s")
			if !b.RememberCommand("s", q.ID, false) {
				t.Fatal("failed to grant Claude request")
			}
		}
		if id == "revoked" {
			q := pendingCommand(t, b, "s")
			b.ResolveRequest("s", q.ID, DecisionDeny)
		}
		select {
		case ans := <-p.answers:
			expect := "allow"
			if id == "revoked" {
				expect = "deny"
			}
			if ans.id != id || !strings.Contains(ans.line, `"behavior":"`+expect+`"`) || strings.Contains(ans.line, "updatedPermissions") {
				t.Fatal(ans.line)
			}
		case <-ctx.Done():
			t.Fatalf("no response for %s", id)
		}
		if id == "same" {
			b.RevokeCommandGrants("s")
		}
	}
}

func TestCommandGrantCancellationDuringVerification(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	p, done := askGrant(t, b, grantRequest(r, "git add app/a.go"))
	verifying, release := make(chan struct{}), make(chan struct{})
	b.grantAllowed = func(PendingApproval) bool { close(verifying); <-release; return true }
	confirmed := make(chan bool, 1)
	go func() { confirmed <- b.RememberCommand("s", p.ID, true) }()
	select {
	case <-verifying:
	case <-time.After(4 * time.Second):
		close(release)
		t.Fatal("missing verification")
	}
	b.ClearSession("s")
	close(release)
	if <-confirmed || (<-done).dec != DecisionDeny || len(b.CommandGrants("s")) != 0 {
		t.Fatal("cancelled session regained permission")
	}
}

func TestCommandGrantLiteralArgvScope(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	argv := func(args ...string) PendingApproval {
		data, _ := json.Marshal(map[string]any{"command": args})
		return r.nativeApproval("ACP · Fixture", "run_command", "execute", string(data), "")
	}
	add := argv("git", "-C", r.PrimaryRoot, "add", "--", "app/with space.txt")
	rememberGrant(t, b, add, true)
	autoGrant(t, b, add)
	grantGit(t, r.PrimaryRoot, "add", "--", "app/with space.txt")
	autoGrant(t, b, argv("git", "-C", r.PrimaryRoot, "commit", "-m", "message"))
	for _, p := range []PendingApproval{
		argv("git", "add", "app/a.go"), argv("git", "commit", "--amend", "-m", "x"),
		argv("git", "push"), argv("sh", "-c", "git add app/a.go"), argv("git", "-C", "..", "add", "app/a.go"),
	} {
		denyGrant(t, b, p)
	}
}

func TestCommandGrantFirstClassDecisionAndRevokeDuringValidation(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	const cmd = "git add app/a.go"
	p, done := askGrant(t, b, grantRequest(r, cmd))
	if !b.ResolveRequest("s", p.ID, DecisionAllowSession) || (<-done).dec != DecisionAllowOnce {
		t.Fatal("session decision must give provider a single-use reply")
	}
	autoGrant(t, b, grantRequest(r, cmd))
	p, done = askGrant(t, b, grantRequest(r, "git add app/b.go"))
	checking, release := make(chan struct{}), make(chan struct{})
	b.grantAllowed = func(PendingApproval) bool { close(checking); <-release; return true }
	result := make(chan bool, 1)
	go func() { result <- b.RememberCommand("s", p.ID, false) }()
	select {
	case <-checking:
	case <-time.After(4 * time.Second):
		close(release)
		t.Fatal("did not start verification")
	}
	b.RevokeCommandGrants("s")
	close(release)
	if <-result || len(b.CommandGrants("s")) != 0 {
		t.Fatal("pending validation restored a revoked grant")
	}
	if !b.ResolveRequest("s", p.ID, DecisionDeny) || (<-done).dec != DecisionDeny {
		t.Fatal("request should still be answerable")
	}
}

func TestCommandGrantOutsideAndMismatchedScope(t *testing.T) {
	r := grantFixture(t)
	other := grantFixture(t)
	other.WorkspaceRoots[0].Name = "other"
	r.WorkspaceRoots = append(r.WorkspaceRoots, other.WorkspaceRoots...)
	b := NewApprovalBroker(nil)
	cmd := "git -C '" + filepath.ToSlash(other.PrimaryRoot) + "' add app/a.go"
	r.ScopeRoot = "repo"
	p, resp := askGrant(t, b, grantRequest(r, cmd))
	if p.Command.Project != "other" || p.Grant != nil {
		t.Fatalf("allowed out-of-scope repository: %+v", p)
	}
	b.ResolveRequest("s", p.ID, DecisionDeny)
	<-resp
	r.ScopeRoot = "other"
	rememberGrant(t, b, grantRequest(r, cmd), false)
	autoGrant(t, b, grantRequest(r, cmd))
	r.ScopeRoot = "repo"
	denyGrant(t, b, grantRequest(r, cmd))
	r.ScopeRoot = ""
	for _, s := range []string{"git add app/a.go | cat", "git add 'app/a.go' && git push", "git -C 'app/..' add app/a.go", "git -C '" + filepath.ToSlash(t.TempDir()) + "' add app/a.go", "go test ./../outside", "git commit -m 'msg & git push'"} {
		p, resp := askGrant(t, b, grantRequest(r, s))
		if p.Grant != nil {
			t.Errorf("grant for ambiguous or external command: %q", s)
		}
		b.ResolveRequest("s", p.ID, DecisionDeny)
		<-resp
	}
}

func TestCommandGrantNeverIncludesDeletesThroughEdit(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	edit := r.nativeApproval("ACP", "Edit", "edit", `{"file_path":"a.go"}`, "")
	p, done := askGrant(t, b, edit)
	if !b.ResolveRequest("s", p.ID, DecisionAllowSession) || (<-done).dec != DecisionAllowSession {
		t.Fatal("missing legacy edit choice")
	}
	for _, req := range []PendingApproval{
		r.nativeApproval("ACP", "Delete file", "delete", `{"path":"a.go"}`, ""),
		r.nativeApproval("ACP", "mcp__gode__workspace_delete_path", "edit", `{"path":"a.go"}`, ""),
		r.nativeApproval("ACP", "mcp__gode__workspace_rename_path", "edit", `{"path":"a.go"}`, ""),
		r.nativeApproval("ACP", "mcp__gode__pr_submit_review", "edit", `{"event":"approve"}`, ""),
	} {
		if req.AllowsCategoryGrant() {
			t.Errorf("%s can inherit broad edit approval", req.ToolName)
			continue
		}
		denyGrant(t, b, req)
	}
}

func TestCommandGrantAddCannotRemoveIndexEntries(t *testing.T) {
	r := grantFixture(t)
	// A regular file replacing a tracked directory makes git add silently
	// stage the deletion of its children. The inverse replaces a tracked file.
	for _, name := range []string{"app/a.go", "app/b.go", "app/with space.txt", "app", "extra.go"} {
		if err := os.Remove(filepath.Join(r.PrimaryRoot, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(r.PrimaryRoot, "extra.go"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app", "extra.go/new.txt"} {
		if err := os.WriteFile(filepath.Join(r.PrimaryRoot, name), []byte("replacement"), 0600); err != nil {
			t.Fatal(err)
		}
		if g := verifiedCommandGrant(t.Context(), grantRequest(r, "git add -- "+name)); g != nil {
			t.Errorf("a single named path can delete other tracked paths: %+v", g)
		}
	}
}

func TestCommandGrantUntrackedFileAndRepositoryState(t *testing.T) {
	r := grantFixture(t)
	if err := os.WriteFile(filepath.Join(r.PrimaryRoot, "new.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	b := NewApprovalBroker(nil)
	const add = "git add -- new.go"
	rememberGrant(t, b, grantRequest(r, add), true)
	autoGrant(t, b, grantRequest(r, add))
	grantGit(t, r.PrimaryRoot, "add", "new.go")
	autoGrant(t, b, grantRequest(r, "git commit -m 'new file'"))
	grantGit(t, r.PrimaryRoot, "switch", "--detach", "HEAD")
	for _, cmd := range []string{add, "git commit -m 'detached'"} {
		if g := verifiedCommandGrant(t.Context(), grantRequest(r, cmd)); g != nil {
			t.Errorf("detached grant: %+v", g)
		}
	}
	grantGit(t, r.PrimaryRoot, "switch", "main")
	t.Setenv("GIT_INDEX_FILE", filepath.Join(r.PrimaryRoot, ".git", "index"))
	denyGrant(t, b, grantRequest(r, add))
}

func TestCommandGrantRevokeOnlyOneOfPairedGitOperations(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	grantGit(t, r.PrimaryRoot, "add", "app/a.go", "app/b.go")
	const add = "git add -- app/a.go app/b.go"
	const commit = "git commit -m 'reviewed changes'"
	// The commit can be approved first. Its complete index delta determines
	// the scope of both operations, including the optional add.
	rememberGrant(t, b, grantRequest(r, commit), true)
	rules := b.CommandGrants("s")
	if len(rules) != 2 || rules[0].Kind != GrantGitCommit || rules[1].Kind != GrantGitAdd {
		t.Fatalf("missing commit-first pair: %+v", rules)
	}
	autoGrant(t, b, grantRequest(r, add))
	autoGrant(t, b, grantRequest(r, commit))
	// Same number of files but a different set must prompt for both.
	grantGit(t, r.PrimaryRoot, "restore", "--staged", "app/b.go")
	grantGit(t, r.PrimaryRoot, "add", "extra.go")
	denyGrant(t, b, grantRequest(r, commit))
	denyGrant(t, b, grantRequest(r, "git add -- app/a.go extra.go"))
	grantGit(t, r.PrimaryRoot, "restore", "--staged", "extra.go")
	grantGit(t, r.PrimaryRoot, "add", "app/b.go")
	if !b.RevokeCommandGrant("s", rules[0].ID) {
		t.Fatal("could not revoke only commit")
	}
	denyGrant(t, b, grantRequest(r, commit))
	autoGrant(t, b, grantRequest(r, add))
	if n, project, op := b.CommandGrantSummary("s"); n != 1 || project != "repo" || op != GrantGitAdd {
		t.Fatalf("wrong grant summary %d %s %s", n, project, op)
	}
	if !b.RevokeCommandGrant("s", rules[1].ID) {
		t.Fatal("could not revoke add")
	}
	denyGrant(t, b, grantRequest(r, add))
	if n, _, _ := b.CommandGrantSummary("s"); n != 0 {
		t.Fatal("summary for revoked grants")
	}
}

func TestCommandGrantSameFilesDifferentLaunchDirectory(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	rememberGrant(t, b, grantRequest(r, "git add -- app/a.go"), false)
	// git -C reaches the same repository and relative file from another
	// launch directory. A change of cwd must not silently reuse a rule.
	data, _ := json.Marshal(map[string]string{"cwd": filepath.Join(r.PrimaryRoot, "app"), "command": "git -C '" + filepath.ToSlash(r.PrimaryRoot) + "' add app/a.go"})
	p := r.nativeApproval("Claude Code", "Bash", "", string(data), "")
	if g := verifiedCommandGrant(t.Context(), p); g == nil || !slices.Equal(g.Files, []string{"app/a.go"}) {
		t.Fatalf("expected a valid scope with different launch directory: %+v", g)
	}
	denyGrant(t, b, p)
}

func TestCommandGrantRepositoryReplacedAtSamePath(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	const cmd = "git add -- app/a.go"
	rememberGrant(t, b, grantRequest(r, cmd), false)
	root := r.PrimaryRoot
	if err := os.Rename(filepath.Join(root, ".git"), filepath.Join(filepath.Dir(root), "old-git-dir")); err != nil {
		t.Fatal(err)
	}
	grantGit(t, root, "init", "-b", "main")
	denyGrant(t, b, grantRequest(r, cmd))
}

func TestCommandGrantAllowOnceRechecksDisplayedIndex(t *testing.T) {
	r := grantFixture(t)
	b := NewApprovalBroker(nil)
	grantGit(t, r.PrimaryRoot, "add", "app/a.go", "app/b.go")
	p, done := askGrant(t, b, grantRequest(r, "git commit -m 'two files'"))
	if p.Grant == nil || len(p.Grant.Files) != 2 {
		t.Fatal("expected 2 files in the approval")
	}
	grantGit(t, r.PrimaryRoot, "add", "extra.go")
	if b.ResolveRequest("s", p.ID, DecisionAllowOnce) {
		t.Fatal("approved three staged files from a two-file card")
	}
	current := b.Pending("s")
	if current == nil || current.ID == p.ID || current.Grant == nil || !slices.Equal(current.Grant.Files, []string{"app/a.go", "app/b.go", "extra.go"}) {
		t.Fatalf("fresh approval did not reflect the added file: %+v", current)
	}
	if b.ResolveRequest("s", p.ID, DecisionAllowOnce) || b.RememberCommand("s", p.ID, true) {
		t.Fatal("stale card can still authorize execution")
	}
	if !b.ResolveRequest("s", current.ID, DecisionAllowOnce) || (<-done).dec != DecisionAllowOnce || len(b.CommandGrants("s")) != 0 {
		t.Fatal("fresh one-time approval failed or left a grant")
	}
	denyGrant(t, b, grantRequest(r, "git commit -m 'ask again'"))
}
