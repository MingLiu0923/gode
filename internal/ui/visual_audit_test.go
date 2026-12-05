package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/engine"
	"gode/internal/theme"
)

// TestVisualAuditCapture renders real 2x HiDPI screenshots of Gode running on
// a real workspace (defaulting to /Users/zhangchuan/GolandProjects/harbor when
// GODE_VISUAL_AUDIT_DIR is set) and exercises interactive keyboard/mouse flows.
func TestVisualAuditCapture(t *testing.T) {
	outDir := os.Getenv("GODE_VISUAL_AUDIT_OUT")
	if outDir == "" {
		t.Skip("set GODE_VISUAL_AUDIT_OUT to capture visual audit screenshots")
	}
	ws := os.Getenv("GODE_VISUAL_AUDIT_DIR")
	if ws == "" {
		ws = "/Users/zhangchuan/GolandProjects/harbor"
	}
	if _, err := os.Stat(ws); err != nil {
		t.Skipf("workspace %s not available: %v", ws, err)
	}
	_ = os.MkdirAll(outDir, 0o755)

	eng, err := engine.New(ws, "gui")
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer eng.Close()

	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	app := NewApp(eng, "MCP", cfgPath)
	app.sidebarWidth = 276

	tt := ui.NewTester(app.view, 1400, 880)
	tt.SetScale(2)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 76})

	savePNG := func(name string) {
		t.Helper()
		tt.Frame()
		tt.Advance(260 * time.Millisecond)
		tt.Frame()
		img := tt.Image()
		path := filepath.Join(outDir, name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatalf("create %s: %v", path, err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatalf("encode %s: %v", path, err)
		}
		_ = f.Close()
	}

	// 1. Main view with `app` expanded so we can compare directly against Winc's harbor screenshot!
	app.expandedDirs["app"] = true
	savePNG("01_main_harbor.png")

	// 2. Interactive test: collapse all -> press Cmd+P -> type a deep file -> Enter -> verify Auto-Follow!
	app.collapseAllTreeDirs()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyP)
	tt.Frame()
	if !app.quickOpen {
		t.Fatalf("expected Cmd+P to open Quick Open")
	}
	tt.Type("time_card.go")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if app.quickOpen {
		t.Fatalf("expected Enter to close Quick Open and jump")
	}
	// Open In-File Find & Replace (Cmd+F) + show AI Edit Review Banner
	if tab := app.currentTab(); tab != nil {
		eng.MarkAgentEdited(tab.doc.AbsPath)
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Type("handler")
	tt.Frame()
	savePNG("02_autofollow_find_ai_banner.png")
	app.findBarOpen = false
	if tab := app.currentTab(); tab != nil {
		eng.ClearAgentEdited(tab.doc.AbsPath)
	}

	// 3. Command Palette (Shift+Cmd+P)
	tt.Key(ui.Cmd|ui.Shift, ui.KeyP)
	tt.Frame()
	if !app.cmdPaletteOpen {
		t.Fatalf("expected Shift+Cmd+P to open Command Palette")
	}
	savePNG("03_command_palette.png")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// 4. Go-to-Symbol in File (Cmd+F12)
	tt.Key(ui.Cmd, ui.KeyF12)
	tt.Frame()
	if !app.symbolPickerOpen {
		t.Fatalf("expected Cmd+F12 to open Go-to-Symbol")
	}
	savePNG("04_symbol_picker.png")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// 5. Bottom MCP Control Center + Passenger 120s Permission Modal
	app.showBottom = true
	app.bottomTab = bottomMCP
	_ = eng.RecordMCPCall(t.Context(), engine.MCPCallRecord{
		Tool: "workspace_search", Args: `{"query":"GetCurrentUserID","file_mask":"*.go"}`, DurationMs: 6, Status: "ok",
	})
	_ = eng.RecordMCPCall(t.Context(), engine.MCPCallRecord{
		Tool: "lsp_implementations", Args: `{"path":"app/controller/v1/time_card.go","line":59}`, DurationMs: 18, Status: "ok",
	})
	_ = eng.RecordMCPCall(t.Context(), engine.MCPCallRecord{
		Tool: "git_status", Args: "", DurationMs: 11, Status: "ok",
	})
	savePNG("05_mcp_panel.png")

	// Trigger live blocking Passenger permission dialog and capture it
	permDone := make(chan error, 1)
	go func() {
		permDone <- eng.RequestMCPPermission(t.Context(), "editor_edit", "write",
			`{"path":"app/controller/v1/time_card.go","old_text":"ValidateTimePunch","new_text":"ValidateTimePunchV2"}`)
	}()
	deadline := time.Now().Add(2 * time.Second)
	var permID string
	for time.Now().Before(deadline) {
		if p := eng.PendingPermission(); p != nil {
			permID = p.ID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	savePNG("06_permission_modal.png")
	eng.ResolvePermission(permID, "allow_once")
	<-permDone
	_ = eng.RecordMCPCall(t.Context(), engine.MCPCallRecord{
		Tool: "editor_edit", Args: `{"path":"app/controller/v1/time_card.go"}`, DurationMs: 14, Status: "ok",
	})

	// 6. Light Theme (晴空 Light) check!
	app.cfg.Theme = theme.Light
	app.showBottom = false
	savePNG("07_light_theme.png")
}
