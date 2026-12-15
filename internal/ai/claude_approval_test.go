package ai

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestClaudeCommandPermissionStdio(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix test CLI")
	}
	for _, choice := range []string{"allow", "deny", "cancel", "interrupt"} {
		t.Run(choice, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "claude")
			script := `#!/bin/sh
printf "%s\n" "$@" > args
IFS= read -r prompt
echo '{"type":"system","subtype":"init","session_id":"cli-test"}'
echo '{"type":"control_request","request_id":"r-7","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"t-1","input":{"command":"printf hello","description":"show greeting"}}}'
if [ "$TEST_CHOICE" = cancel ]; then
  while [ ! -f cancel ]; do sleep 0.01; done
  echo '{"type":"control_cancel_request","request_id":"r-7"}'
else
  IFS= read -r response
  printf "%s\n" "$response" > response
fi
echo '{"type":"result","session_id":"cli-test","is_error":false,"stop_reason":"end_turn"}'
`
			if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TEST_CHOICE", choice)
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			broker := NewApprovalBroker(nil)
			b := &ClaudeCLIBackend{BinaryPath: bin, Broker: broker, PersistentStream: true}
			defer b.CloseSession("s")
			done := make(chan error, 1)
			go func() {
				done <- b.RunTurn(ctx, TurnRequest{PrimaryRoot: dir, SessionID: "s", Prompt: "test", Mode: ModeAgent, Approval: ApprovalReview}, func(Event) {})
			}()
			p := pendingCommand(t, broker, "s")
			if p.Provider != "Claude Code" || p.Command == nil || p.Command.Text != "printf hello" || p.Command.Directory != dir || p.Reason != "show greeting" {
				t.Fatalf("wrong request: %+v", p)
			}
			args, _ := os.ReadFile(filepath.Join(dir, "args"))
			if !strings.Contains(string(args), "--permission-prompt-tool\nstdio\n") {
				t.Fatal("missing stdio permission tool")
			}
			switch choice {
			case "allow":
				broker.ResolveRequest("s", p.ID, DecisionAllowOnce)
			case "deny":
				broker.ResolveRequest("s", p.ID, DecisionDeny)
			case "cancel":
				if err := os.WriteFile(filepath.Join(dir, "cancel"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			case "interrupt":
				cancel()
			}
			if err := <-done; err != nil && choice != "interrupt" {
				t.Fatal(err)
			}
			end := time.Now().Add(time.Second)
			for broker.AnyPending() != nil && time.Now().Before(end) {
				time.Sleep(time.Millisecond)
			}
			if broker.AnyPending() != nil || broker.ResolveRequest("s", p.ID, DecisionAllowOnce) {
				t.Fatal("stale request after turn")
			}
			raw, _ := os.ReadFile(filepath.Join(dir, "response"))
			if choice == "interrupt" || choice == "cancel" {
				if strings.Contains(string(raw), "control_response") {
					t.Fatalf("replied after cancellation: %s", raw)
				}
				return
			}
			var resp struct {
				Type     string
				Response struct {
					Subtype  string
					ID       string `json:"request_id"`
					Response struct {
						Behavior, ToolUseID string
						UpdatedInput        map[string]string
					}
				}
			}
			if json.Unmarshal(raw, &resp) != nil || resp.Type != "control_response" || resp.Response.ID != "r-7" || resp.Response.Subtype != "success" || resp.Response.Response.Behavior != choice || resp.Response.Response.ToolUseID != "t-1" || strings.Contains(string(raw), "updatedPermissions") {
				t.Fatalf("unexpected control response: %s", raw)
			}
			if choice == "allow" && resp.Response.Response.UpdatedInput["command"] != "printf hello" {
				t.Fatal("approved command was not preserved")
			}
			if choice == "deny" && resp.Response.Response.UpdatedInput != nil {
				t.Fatal("denied input was returned")
			}
		})
	}
}

func TestClaudePermissionControlRestrictions(t *testing.T) {
	for _, r := range []TurnRequest{
		{Mode: ModePlan}, {Mode: ModeAsk}, {Approval: ApprovalReadOnly}, {DisableTools: true}, {schedulePermission: ScheduleAutomatic}, {Approval: ApprovalBypass},
	} {
		if r.claudeInteractivePermissions() {
			t.Fatalf("unexpected interactive permissions %+v", r)
		}
	}
}
