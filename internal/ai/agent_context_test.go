package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gode/internal/engine"
)

func testAgentContext(t *testing.T) TurnRequest {
	t.Helper()
	home, first, second := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	agentFile(t, first, ".agents/rules/separate.md", "WRONG_ROOT")
	agentFile(t, first, ".agent/skills/other-scope-private/SKILL.md", "WRONG_SKILL")
	agentFile(t, second, ".agent/rule/domain.md", "SCOPE_RULE")
	agentFile(t, second, ".agents/skills/check-build/SKILL.md", "---\nname: check-build\ndescription: Validate a build.\n---\nBUILD_BODY $ARGUMENTS")
	agentFile(t, second, ".agent/skills/manual-review/SKILL.md", "---\nname: manual-review\ndisable-model-invocation: true\n---\nPRIVATE_MANUAL")
	agentFile(t, home, ".agents/rules.md", "HOME_RULE")
	agentFile(t, home, ".agent/skills/compare/SKILL.md", "---\nname: compare\ndescription: Compare changes.\n---\nHOME_BODY")
	return TurnRequest{interactiveAt: time.Now(), PrimaryRoot: first, WorkspaceRoots: []engine.WorkspaceRoot{{Name: "first", Dir: first}, {Name: "second", Dir: second}}, ScopeRoot: "second", Mode: ModeAgent, SessionID: "chat", Prompt: "Check the build"}
}
func verifyAutoInstructions(t *testing.T, prompt string) {
	t.Helper()
	for _, want := range []string{"SCOPE_RULE", "HOME_RULE", "check-build", "Validate a build.", "~/.agent/skills/compare/SKILL.md"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q in %q", want, prompt)
		}
	}
	for _, skip := range []string{"BUILD_BODY", "HOME_BODY", "PRIVATE_MANUAL", "manual-review", "WRONG_ROOT", "other-scope-private"} {
		if strings.Contains(prompt, skip) {
			t.Errorf("included %q unexpectedly", skip)
		}
	}
}
func TestAgentNativeInstructions(t *testing.T) {
	r := testAgentContext(t)
	for _, resume := range []string{"", "resumed"} {
		r.CLISessionID = resume
		verifyAutoInstructions(t, nativeChatPrompt(r))
		if got := stripPromptWrappers(nativeChatPrompt(r)); got != r.Prompt {
			t.Fatalf("context in imported title: %s", got)
		}
		var payload struct {
			Message struct{ Content []struct{ Text string } }
		}
		if err := json.Unmarshal([]byte(buildClaudeStreamJSONUserInput(r)), &payload); err != nil {
			t.Fatal(err)
		}
		verifyAutoInstructions(t, payload.Message.Content[0].Text)
	}
	agentFile(t, r.WorkspaceRoots[1].Dir, ".agent/rule/domain.md", "NEW_RULE")
	if p := nativeChatPrompt(r); strings.Contains(p, "SCOPE_RULE") || !strings.Contains(p, "NEW_RULE") {
		t.Fatal("resumed turn did not refresh rules")
	}
	r.Prompt = "/compact"
	if got := nativeChatPrompt(r); got != r.Prompt {
		t.Fatalf("unexpected native command: %q", got)
	}
	r.Prompt = "utility"
	r.DisableTools = true
	if nativeChatPrompt(r) != "utility" || strings.Contains(buildDirectSystemPrompt(r), "HOME_RULE") {
		t.Fatal("leaked into utility prompt")
	}
}
func TestImportedHistoryOmitsInjectedRules(t *testing.T) {
	req := testAgentContext(t)
	req.Attachments = []ContextAttachment{{Kind: "file", Label: "notes.txt", Content: "KEEP_ATTACHMENT"}}
	want := buildPromptWithAttachments(req)
	for _, source := range []string{ExternalSourceClaude, ExternalSourceCodex} {
		t.Run(source, func(t *testing.T) {
			prompt := claudeChatPrompt(req)
			line := `{"type":"user","message":{"role":"user","content":%s}}`
			if source == ExternalSourceCodex {
				prompt = "<ide_instructions>\n" + buildGodeSystemPrompt(req) + "\n</ide_instructions>\n\n" + nativeChatPrompt(req)
				line = `{"type":"event_msg","payload":{"type":"user_message","message":%s}}`
			}
			if !strings.Contains(prompt, "SCOPE_RULE") {
				t.Fatal("missing local rules in request")
			}
			payload, err := json.Marshal(prompt)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "history.jsonl")
			if err := os.WriteFile(path, []byte(fmt.Sprintf(line, payload)+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			ext := ExternalSession{Source: source, FilePath: path, WorkspaceRoot: req.PrimaryRoot}
			s, err := LoadExternalSession(ext)
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Messages) != 1 || s.Messages[0].Text != want {
				t.Fatal("history retained IDE instructions or lost the attachment or question")
			}
		})
	}
}

func TestAgentSkillDirectSelection(t *testing.T) {
	req := testAgentContext(t)
	calls := 0
	b := delegateTestBackend(func(_ *http.Request, p delegateTestPayload) (*http.Response, error) {
		calls++
		verifyAutoInstructions(t, fmt.Sprint(p.Messages[0].Content))
		if !p.offers("load_skill") {
			t.Fatal("missing load_skill tool")
		}
		if calls == 1 {
			return sseResponse(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"skill1","type":"function","function":{"name":"load_skill","arguments":"{\"name\":\"check-build\",\"arguments\":\"server\"}"}}]},"finish_reason":"tool_calls"}]}`), nil
		}
		last := p.Messages[len(p.Messages)-1]
		if calls != 2 || last.Role != "tool" || last.ToolCallID != "skill1" || !strings.Contains(fmt.Sprint(last.Content), "BUILD_BODY server") {
			t.Fatalf("unexpected tool message %+v", last)
		}
		return sseResponse(`{"choices":[{"delta":{"content":"Finished"}}]}`), nil
	})
	var events []Event
	if err := b.RunTurn(context.Background(), req, func(e Event) { events = append(events, e) }); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(events) < 2 || events[0].Kind != EventToolStart || events[0].ToolName != "load_skill" || events[0].Target != "check-build" {
		t.Fatalf("expected on-demand loading: %d %#v", calls, events)
	}
}
func TestSkillToolOnlyUsesCatalog(t *testing.T) {
	r := testAgentContext(t)
	r.discoverSkills()
	for _, name := range []string{"manual-review", "other-scope-private", "../../secret", "test", "check-build/extra"} {
		_, bad := r.loadSkill(fmt.Sprintf(`{"name":%q}`, name))
		if !bad {
			t.Fatalf("accepted %s", name)
		}
	}
	r.ScopeRoot = "missing"
	if got := nativeChatPrompt(r); strings.Contains(got, "HOME_RULE") || strings.Contains(got, "check-build") {
		t.Fatal("unknown scope inherited data")
	}
}

func TestChatCommitMessageFenceInstructions(t *testing.T) {
	r := TurnRequest{interactiveAt: time.Now(), Mode: ModeAgent, Approval: ApprovalReview, Prompt: "拟一条提交说明"}
	check := func(want bool) {
		t.Helper()
		for name, instructions := range map[string]string{"ACP": buildGodeSystemPrompt(r), "Claude": claudeInstructions(r), "Direct": buildDirectSystemPrompt(r)} {
			if strings.Contains(instructions, "gitcommit") != want {
				t.Errorf("unexpected commit draft instructions for %s", name)
			}
		}
	}
	check(true)
	r.DisableTools = true
	check(false)
	r.DisableTools = false
	r.schedulePermission = ScheduleRequireApproval
	check(false)
}
