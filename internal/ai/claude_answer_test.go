package ai

import (
	"context"
	"strings"
	"testing"
)

func parseClaudeAnswer(t *testing.T, lines ...string) Message {
	t.Helper()
	manager := NewManager(nil, NewSessionStore(t.TempDir()), nil)
	defer manager.Close()
	session := NewDraftSession(t.TempDir(), "claude_cli", BackendClaudeCLI, "", ModeAgent, ApprovalReview)
	session.Messages = []Message{{Role: "assistant"}}
	rt := manager.PutSession(session)
	parser := newClaudeStreamParser(func(ev Event) { manager.applyEvent(rt, 0, ev, nil) })
	for _, line := range lines {
		parser.FeedLine(line)
	}
	snap, _, _, _ := manager.SnapshotSession(session.ID)
	return snap.Messages[0]
}

func TestClaudeAnswerFinalOnlyAndErrors(t *testing.T) {
	got := parseClaudeAnswer(t, `{"type":"result","subtype":"success","result":"## 标题\n\n    indented\n"}`)
	if !got.Done || got.PlainText() != "## 标题\n\n    indented\n" || got.Error != "" {
		t.Fatalf("missing result-only answer: %+v", got)
	}
	for _, tc := range []struct{ line, want string }{
		{`{"type":"result","subtype":"error_during_execution","errors":["network unavailable","request failed"]}`, "network unavailable\nrequest failed"},
		{`{"type":"result","subtype":"success","is_error":true,"result":"denied"}`, "denied"},
	} {
		got = parseClaudeAnswer(t, tc.line)
		if !got.Done || got.PlainText() != "" || got.Error != tc.want {
			t.Fatalf("error rendered as text: %+v", got)
		}
	}
}

func TestClaudeAnswerReconcileAndMarkdown(t *testing.T) {
	got := parseClaudeAnswer(t,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"结"}}}`,
		`{"type":"assistant","uuid":"first","message":{"id":"m","content":[{"type":"text","text":"结果如下。"}]}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"## 次"}}}`,
		`{"type":"assistant","uuid":"second","message":{"id":"m","content":[{"type":"text","text":"## 次序\n\n1. 读取\n2. 汇总"}]}}`,
		`{"type":"assistant","uuid":"second","message":{"id":"m","content":[{"type":"text","text":"## 次序\n\n1. 读取\n2. 汇总"}]}}`,
		`{"type":"result","subtype":"success","result":"## 次序\n\n1. 读取\n2. 汇总"}`,
	)
	if len(got.Blocks) != 2 || got.Blocks[0].Text != "结果如下。" || got.Blocks[1].Text != "## 次序\n\n1. 读取\n2. 汇总" {
		t.Fatalf("lost content or block boundaries: %+v", got)
	}
}

func TestClaudeAnswerPartialAndOmittedBlocks(t *testing.T) {
	got := parseClaudeAnswer(t,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"First"}}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"First paragraph"},{"type":"text","text":"Second paragraph"}]}}`,
		`{"type":"result","subtype":"success","result":"Second paragraph completed."}`,
	)
	if got.PlainText() != "First paragraph\nSecond paragraph completed." {
		t.Fatalf("incomplete response: %q", got.PlainText())
	}
}

func TestClaudeAnswerCleanupAndToolBoundary(t *testing.T) {
	got := parseClaudeAnswer(t,
		`{"type":"assistant","uuid":"old","message":{"content":[{"type":"text","text":"stale"}]}}`,
		`{"type":"assistant","uuid":"new","supersedes":["old"],"message":{"content":[{"type":"text","text":"Investigating."}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call","name":"Read","input":{"file_path":"code.go"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call","name":"Read","input":{"file_path":"code.go"}}]}}`,
		`{"type":"assistant","parent_tool_use_id":"child","message":{"content":[{"type":"text","text":"private notes"}]}}`,
		`{"type":"stream_event","agent_id":"child","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"private reasoning"}}}`,
		`{"type":"result","subtype":"success","result":"Final answer."}`,
	)
	if len(got.Blocks) != 3 || got.Blocks[1].Tool == nil || got.PlainText() != "Investigating.\nFinal answer." {
		t.Fatalf("bad fallback: %+v", got)
	}
}

func TestClaudeAnswerCorrectionAfterTools(t *testing.T) {
	got := parseClaudeAnswer(t,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Checking."}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tool","name":"Read","input":{}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tool","content":"data"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Draft."}]}}`,
		`{"type":"result","subtype":"success","result":"Corrected answer."}`,
	)
	if len(got.Blocks) != 3 || got.Blocks[1].Tool == nil || got.PlainText() != "Checking.\nCorrected answer." {
		t.Fatalf("final answer after tool: %q", got.PlainText())
	}
	// When a provider returns the whole multi-block message in result,
	// the first block should not be duplicated inside the last block.
	got = parseClaudeAnswer(t,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"One."},{"type":"text","text":"Two."}]}}`,
		`{"type":"result","subtype":"success","result":"One.\nTwo."}`,
	)
	if got.PlainText() != "One.\nTwo." {
		t.Fatalf("duplicated combined result: %q", got.PlainText())
	}
}

func TestClaudeAnswerFinalAndRepeatedBlocks(t *testing.T) {
	revised := parseClaudeAnswer(t,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Draft"}]}}`,
		`{"type":"result","subtype":"success","result":"Corrected answer."}`,
	)
	if revised.PlainText() != "Corrected answer." {
		t.Fatalf("lost final correction: %q", revised.PlainText())
	}
	got := parseClaudeAnswer(t,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"A"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"B"}}}`,
		`{"type":"result","subtype":"success","result":"ABC"}`,
		`{"type":"result","subtype":"success","result":"ABC"}`,
	)
	if got.PlainText() != "ABC" {
		t.Fatalf("expected streaming prefix and missing suffix: %q", got.PlainText())
	}
	got = parseClaudeAnswer(t,
		`{"type":"assistant","uuid":"a","message":{"id":"same","content":[{"type":"text","text":"same"}]}}`,
		`{"type":"assistant","uuid":"b","message":{"id":"same","content":[{"type":"text","text":"same"}]}}`,
		`{"type":"result","subtype":"success","result":"same"}`,
	)
	if got.PlainText() != "same\nsame" {
		t.Fatalf("independent paragraphs collapsed: %q", got.PlainText())
	}
}

type claudeAnswerProbe struct{ staticTextBackend }

func (b *claudeAnswerProbe) RunTurn(_ context.Context, _ TurnRequest, emit func(Event)) error {
	parser := newClaudeStreamParser(emit)
	for _, line := range []string{
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial response"}}}`,
		`{"type":"assistant","uuid":"x","message":{"content":[{"type":"text","text":"correct response"}]}}`,
		`{"type":"result","subtype":"success","result":"correct response"}`,
	} {
		parser.FeedLine(line)
	}
	return nil
}

func TestClaudeAnswerSingleShotCorrection(t *testing.T) {
	got, err := runSingleShotBackend(context.Background(), &claudeAnswerProbe{}, TurnRequest{})
	if err != nil || strings.TrimSpace(got) != "correct response" {
		t.Fatalf("got %q, err %v", got, err)
	}
}
