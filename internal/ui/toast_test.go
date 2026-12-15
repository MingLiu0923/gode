package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestToastDetailsKeepFullTextAfterTimeout(t *testing.T) {
	app := chatTestApp(t)
	title := "已应用到缓冲区待审阅"
	detail := strings.Repeat("docs/very-long-path/", 24) + "technical-spec.md\n" + strings.Repeat("more output\n", 80) + "final detail"
	app.notifyToast("Earlier notification", "Unrelated", "info")
	app.notifyToast(title, detail, "info")
	tt := ui.NewTester(app.view, 820, 510)
	tt.Frame()
	chatClick(t, tt, title)
	tt.Advance(10 * time.Second)
	tt.Frame()
	if !app.hasBlockingModal() || !tt.HasText(title) || !tt.HasText("final detail") {
		t.Fatal("full notification did not remain open")
	}
	body, ok := tt.Find(detail)
	if !ok {
		t.Fatal("notification body not found")
	}
	tt.Scroll(body.X+20, body.Y+20, 0, 2000)
	tt.Frame()
	if heading, ok := tt.Find(title); ok && heading.H > 0 {
		t.Fatal("long message did not scroll")
	}
	chatClick(t, tt, "复制全部")
	if got := tt.Clipboard(); got != title+"\n"+detail {
		t.Fatalf("wrong notification, truncated or reformatted clipboard: %q", got)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if app.hasBlockingModal() || tt.HasText("final detail") {
		t.Fatal("Escape did not dismiss the details")
	}
}

func TestToastMessageActionAndCloseAreIndependent(t *testing.T) {
	app := chatTestApp(t)
	tt := ui.NewTester(app.view, 1200, 720)
	for _, target := range []string{"Body", "Example", "Undo change", "关闭通知"} {
		calls := 0
		app.pendingToasts = append(app.pendingToasts, ui.Toast{
			Title: "Example", Description: "Body", Action: "Undo change",
			OnAction: func() { calls++ },
		})
		tt.Frame()
		chatClick(t, tt, target)
		switch target {
		case "Body", "Example":
			if calls != 0 || !app.hasBlockingModal() || !tt.HasText("Body") {
				t.Fatal("message did not open details independently of the action")
			}
			if target == "Example" {
				chatClick(t, tt, "Undo change")
				if calls != 1 {
					t.Fatalf("action in details called %d times", calls)
				}
			} else {
				chatClick(t, tt, "关闭")
			}
		case "Undo change":
			if calls != 1 {
				t.Fatalf("explicit action called %d times", calls)
			}
		case "关闭通知":
			if calls != 0 {
				t.Fatal("closing a toast ran its action")
			}
		}
		if app.hasBlockingModal() || tt.HasText("Body") {
			t.Fatalf("notification still open after %s", target)
		}
	}
}
