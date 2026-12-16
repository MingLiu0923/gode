package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
)

func editInChat(t *testing.T, app *App, session, file, content string) {
	t.Helper()
	path := filepath.Join(app.eng.RootDir(), file)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := os.WriteFile(path, []byte("original\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	turn := app.eng.BeginCheckpointTurn(session, "", "test edit")
	defer app.eng.EndCheckpointTurn(turn)
	if _, err := app.eng.EditFile(engine.WithCheckpointTurn(t.Context(), turn), engine.EditRequest{Path: file, NewText: content, FullFile: true, Save: true}); err != nil {
		t.Fatal(err)
	}
}

func TestChatReviewFollowsConversation(t *testing.T) {
	a := chatTestApp(t)
	first := a.ensureActiveAISession()
	first.Title = "订单对话"
	editInChat(t, a, first.ID, "orders.txt", "edited orders\n")
	tt := ui.NewTester(a.view, 1320, 830)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	chatClick(t, tt, "1 文件待审阅")
	if !tt.HasText("orders.txt") {
		t.Fatal("first review missing")
	}
	second := a.newAIDraftSession()
	second.Title = "报表对话"
	tt.Frame()
	if tt.HasText("1 文件待审阅") || tt.HasText("全部撤销") || tt.HasText("orders.txt") {
		t.Fatal("previous conversation's review is still displayed")
	}
	editInChat(t, a, second.ID, "report.txt", "edited report\n")
	tt.Frame()
	if !tt.HasText("1 文件待审阅") {
		t.Fatal("second conversation must have one review")
	}
	chatClick(t, tt, "全部接受")
	if !a.eng.IsAgentEdited(filepath.Join(a.eng.RootDir(), "orders.txt")) || a.eng.IsAgentEdited(filepath.Join(a.eng.RootDir(), "report.txt")) {
		t.Fatal("accept crossed conversation boundary")
	}
	a.selectAIConversation(first.ID)
	tt.Frame()
	if !tt.HasText("1 文件待审阅") {
		t.Fatal("first review was lost")
	}
	chatClick(t, tt, "全部撤销")
	for file, want := range map[string]string{"orders.txt": "original\n", "report.txt": "edited report\n"} {
		got, err := os.ReadFile(filepath.Join(a.eng.RootDir(), file))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q %v", file, got, err)
		}
	}
}

func TestChatReviewRevertDoesNotAffectOtherSession(t *testing.T) {
	a := chatTestApp(t)
	first := a.ensureActiveAISession()
	editInChat(t, a, first.ID, "first.txt", "first edit\n")
	second := a.newAIDraftSession()
	editInChat(t, a, second.ID, "second.txt", "second edit\n")
	tt := ui.NewTester(a.view, 1350, 840)
	tt.Frame()
	chatClick(t, tt, "全部撤销")
	got, err := os.ReadFile(filepath.Join(a.eng.RootDir(), "first.txt"))
	if err != nil || string(got) != "first edit\n" || !a.eng.IsAgentEdited(filepath.Join(a.eng.RootDir(), "first.txt")) {
		t.Fatalf("reverted another conversation: %q, %v", got, err)
	}
	if a.eng.IsAgentEdited(filepath.Join(a.eng.RootDir(), "second.txt")) {
		t.Fatal("current review not resolved")
	}
}

func TestChatReviewSharedAndWorkspaceQueue(t *testing.T) {
	a := chatTestApp(t)
	first := a.ensureActiveAISession()
	first.Title = "订单对话"
	editInChat(t, a, first.ID, "orders.txt", "edit A\n")
	editInChat(t, a, first.ID, "common.txt", "edit A\n")
	second := a.newAIDraftSession()
	second.Title = "报表对话"
	editInChat(t, a, second.ID, "report.txt", "edit B\n")
	editInChat(t, a, second.ID, "common.txt", "edit A and B\n")
	editInChat(t, a, "", "misc.txt", "external\n")
	tt := ui.NewTester(a.view, 1400, 900)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	chatClick(t, tt, "2 文件待审阅")
	if !tt.HasText("共同修改") || !tt.HasText("report.txt") || !tt.HasText("common.txt") || tt.HasText("orders.txt") || tt.HasText("misc.txt") {
		t.Fatalf("wrong review tray: %v", tt.Texts())
	}
	chatClick(t, tt, "全部撤销")
	got, err := os.ReadFile(filepath.Join(a.eng.RootDir(), "common.txt"))
	if err != nil || string(got) != "edit A and B\n" || len(a.eng.AgentEditedFiles()) != 3 {
		t.Fatalf("shared edit reverted: %q, %v", got, err)
	}
	if tt.HasText("全部撤销") || tt.HasText("全部接受") {
		t.Fatal("shared-only tray should not offer bulk actions")
	}
	a.selectAIConversation(first.ID)
	tt.Frame()
	chatClick(t, tt, "全部接受")
	if !a.eng.IsAgentEdited(filepath.Join(a.eng.RootDir(), "common.txt")) {
		t.Fatal("accepted a shared review")
	}
	editInChat(t, a, first.ID, "orders.txt", "new A\n")
	editInChat(t, a, second.ID, "report.txt", "new B\n")
	a.newAIDraftSession()
	tt.Frame()
	if tt.HasText("1 文件待审阅") || tt.HasText("全部撤销") {
		t.Fatal("empty chat exposed reviews")
	}
	chatClick(t, tt, "工作区审阅")
	for _, label := range []string{"订单对话", "报表对话", "多对话共同修改", "未关联对话", "orders.txt", "report.txt", "common.txt", "misc.txt"} {
		if !tt.HasText(label) {
			t.Fatalf("missing %q in global review: %v", label, tt.Texts())
		}
	}
	if tt.HasText("全部还原 (Revert All)") || tt.HasText("全部接受 (Accept All)") {
		t.Fatal("unsafe workspace-wide bulk controls in queue")
	}
	chatClick(t, tt, "撤销 common.txt")
	if !tt.HasText("确认撤销") || !a.eng.IsAgentEdited(filepath.Join(a.eng.RootDir(), "common.txt")) {
		t.Fatal("expected shared review confirmation")
	}
	chatClick(t, tt, "取消")
	chatClick(t, tt, "接受 common.txt")
	chatClick(t, tt, "确认接受")
	if a.eng.IsAgentEdited(filepath.Join(a.eng.RootDir(), "common.txt")) || len(a.eng.AgentEditedFiles()) != 3 {
		t.Fatal("wrong file resolved in workspace")
	}
}

func TestChatReviewManualApplyCapturesSource(t *testing.T) {
	a := chatTestApp(t)
	s := a.ensureActiveAISession()
	f := filepath.Join(a.eng.RootDir(), "a.txt")
	if err := os.WriteFile(f, []byte("orig"), 0600); err != nil {
		t.Fatal(err)
	}
	a.openFileTab(f)
	other := a.eng.BeginCheckpointTurn("other", "", "active in background")
	a.applyMarkdownCodeToActiveEditor("new")
	tt := ui.NewTester(a.view, 1200, 780)
	tt.Frame()
	chatClick(t, tt, "确认插入")
	a.eng.EndCheckpointTurn(other)
	if len(a.eng.AgentEditedReviewsForSession(s.ID)) != 1 || a.eng.HasCheckpoint(other) {
		t.Fatal("manual apply attributed to unrelated running turn")
	}
}

func TestChatReviewEditorNavigationStaysInConversation(t *testing.T) {
	a := chatTestApp(t)
	s := a.ensureActiveAISession()
	editInChat(t, a, s.ID, "a.txt", "first\n")
	editInChat(t, a, s.ID, "c.txt", "third\n")
	other := a.newAIDraftSession()
	editInChat(t, a, other.ID, "b.txt", "second\n")
	editInChat(t, a, s.ID, "shared.txt", "one\n")
	editInChat(t, a, other.ID, "shared.txt", "two\n")
	a.selectAIConversation(s.ID)
	a.openFileTab(filepath.Join(a.eng.RootDir(), "a.txt"))
	tt := ui.NewTester(a.view, 1500, 880)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("本对话独立修改 (1/2)") || !tt.HasText("3 文件待审阅") {
		t.Fatal("the editor must distinguish exclusive edits from all pending files")
	}
	chatClick(t, tt, "下一文件")
	if filepath.Base(a.activeAbs) != "c.txt" {
		t.Fatal("editor navigated into an unrelated chat")
	}
	a.selectAIConversation(other.ID)
	tt.Frame()
	if !tt.HasText("来自其他对话") || tt.HasText("✓ 接受") || tt.HasText("下一文件") {
		t.Fatal("other chat has controls over prior review")
	}
	editInChat(t, a, other.ID, "c.txt", "both\n")
	tt.Frame()
	if !tt.HasText("多对话共同修改") || tt.HasText("✓ 接受") {
		t.Fatal("editor must identify shared review")
	}
}
