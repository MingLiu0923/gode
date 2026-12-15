package ui

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/config"
)

func TestMarkdownToolbarIcons(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			previous := UILocale()
			t.Cleanup(func() { SetUILocale(previous) })
			const name = "a-long-document-title-with-several-extra-words.md"
			app, root := newMediaTestApp(t, map[string][]byte{
				name:        []byte("# First\n\n## Second\n"),
				"chart.mmd": []byte("flowchart LR\nA --> B"),
			})
			t.Cleanup(app.closePlugins)
			SetUILocale(locale)
			app.cfg.Locale, app.cfg.MarkdownMaxWidth = locale, true
			app.showSidebar, app.ai.show = false, false
			app.openFileTab(filepath.Join(root, name))
			app.mdPreviewMode = 1
			tt := ui.NewTester(app.view, 720, 650)
			tt.Frame()

			outline, hide := tr("显示目录", "Show outline"), tr("隐藏目录", "Hide outline")
			full, center := tr("切换到全宽", "Use full width"), tr("切换到居中", "Center content")
			preview, split, source := tr("预览", "Preview"), tr("分栏", "Split"), tr("源码", "Source")
			for _, label := range []string{outline, full, preview, split, source} {
				if r, ok := tt.Find(label); !ok || r.W < 22 || r.W > 30 || r.H < 22 || r.H > 30 || r.X+r.W > 720 {
					t.Fatalf("expected a compact icon button %q, got %+v", label, r)
				}
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
			}
			click(outline)
			if !app.mediaState().mdTOCOpen {
				t.Fatal("outline did not open")
			}
			click(hide)
			click(full)
			if app.mediaState().mdTOCOpen || config.Load(app.cfgPath).MarkdownMaxWidth {
				t.Fatal("outline or full-width toggle failed")
			}
			click(center)
			if !config.Load(app.cfgPath).MarkdownMaxWidth {
				t.Fatal("centered width did not persist")
			}
			click(split)
			if app.mdPreviewMode != 2 {
				t.Fatal("split mode not selected")
			}
			click(source)
			if app.mdPreviewMode != 0 || tt.HasText(outline) || tt.HasText(full) {
				t.Fatal("source mode should omit reading controls")
			}
			click(preview)
			if app.mdPreviewMode != 1 || !tt.HasText(outline) || !tt.HasText(full) {
				t.Fatal("preview did not restore reading controls")
			}
			app.openFileTab(filepath.Join(root, "chart.mmd"))
			tt.Frame()
			if tt.HasText(outline) || tt.HasText(full) || !tt.HasText(preview) {
				t.Fatal("standalone Mermaid should only have view modes")
			}
		})
	}
}
