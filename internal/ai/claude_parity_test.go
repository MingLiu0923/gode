package ai

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClaudeChildActivityDoesNotMixWithAnswer(t *testing.T) {
	var runs []SubagentRun
	p := newClaudeStreamParser(func(e Event) {
		if e.Subagent == nil {
			t.Errorf("unexpected parent event: %v", e.Kind)
			return
		}
		runs = append(runs, *e.Subagent)
	})
	p.FeedLine(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"agent-a","name":"Agent","input":{"description":"Review"}}]}}`)
	p.FeedLine(`{"type":"assistant","parent_tool_use_id":"agent-a","message":{"content":[{"type":"thinking","thinking":"private"},{"type":"tool_use","name":"Read","input":{"file_path":"secret"}},{"type":"text","text":"private"}]}}`)
	if len(runs) != 2 || runs[1].Detail != "Read" || runs[1].Result != "" {
		t.Fatalf("unexpected subagent updates: %#v", runs)
	}
	if meta := ClassifyTool("Skill", `{"skill":"project-review","args":"private"}`); meta.Target != "project-review" || meta.ReadOnly {
		t.Fatalf("bad skill label or permission: %+v", meta)
	}
}

func TestClaudeNativeLinkedSkillsAndRules(t *testing.T) {
	workspace, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	agentFile(t, workspace, "CLAUDE.md", "Already loaded by Claude")
	agentFile(t, workspace, ".agents/skills/native/SKILL.md", "---\nname: native\ndescription: Native skill\n---\nDo $ARGUMENTS")
	agentFile(t, home, ".agents/skills/personal/SKILL.md", "---\nname: personal\n---\nHome skill")
	for _, dir := range []string{workspace, home} {
		if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../.agents/skills", filepath.Join(workspace, ".claude", "skills")); err != nil {
		t.Skip(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../.agents/skills/personal", filepath.Join(home, ".claude", "skills", "personal")); err != nil {
		t.Skip(err)
	}
	r := TurnRequest{PrimaryRoot: workspace, Prompt: "请核对这段输出。", Mode: ModeAgent, interactiveAt: time.Now()}
	if text := claudeChatPrompt(r); text != r.Prompt {
		t.Fatalf("ordinary prompt changed: %s", text)
	}
	r.CLISessionID = "resume"
	if text := claudeChatPrompt(r); text != r.Prompt {
		t.Fatalf("resumed prompt changed: %s", text)
	}
	agentFile(t, workspace, ".agent/rules/style.md", "Extra style")
	agentFile(t, workspace, ".agent/skills/extra/SKILL.md", "---\nname: extra\ndescription: Extra skill\n---\nExtra body")
	got := claudeChatPrompt(r)
	if strings.Count(got, "Extra style") != 1 || !strings.Contains(got, "Extra skill") || strings.Contains(got, "Extra body") || strings.Contains(got, "Already loaded") || strings.Contains(got, "personal") || strings.Contains(got, "Native skill") {
		t.Fatalf("missing or duplicated context: %s", got)
	}
	if other := nativeChatPrompt(r); !strings.Contains(other, "Already loaded") || !strings.Contains(other, "Native skill") {
		t.Fatal("changed ACP handling")
	}
	var msg struct {
		Message struct{ Content []struct{ Text string } }
	}
	if err := json.Unmarshal([]byte(buildClaudeStreamJSONUserInput(r)), &msg); err != nil || msg.Message.Content[0].Text != got {
		t.Fatal("image input changed the text")
	}
	for _, c := range DiscoverSlashCommands([]string{workspace}, nil) {
		if c.Source == "skill" && c.ClaudeNative() != (c.Name != "extra") {
			t.Fatalf("wrong native routing: %s", c.Name)
		}
	}
}
func TestClaudeDoesNotSteerUnrelatedAnswers(t *testing.T) {
	r := TurnRequest{Mode: ModeAgent, Approval: ApprovalReview, Prompt: "请解释这段代码", interactiveAt: time.Now()}
	prompt := func() string {
		args := BuildClaudeArgs(r, "mcp.json", "")
		idx := slices.Index(args, "--append-system-prompt")
		if idx < 0 {
			return ""
		}
		return args[idx+1]
	}
	for _, q := range []string{"gode-schedule", "first give a short overview", "Answer concisely"} {
		if strings.Contains(prompt(), q) {
			t.Fatalf("ordinary reply contains %s", q)
		}
	}
	r.Prompt = "每天九点检查构建"
	if !strings.Contains(prompt(), "gode-schedule") {
		t.Fatal("schedule unavailable")
	}
	r.Prompt = "改到下午"
	r.History = []Message{{Role: "assistant", ScheduleProposal: &ScheduleProposal{}}}
	if !strings.Contains(prompt(), "gode-schedule") {
		t.Fatal("schedule follow-up unavailable")
	}
}
