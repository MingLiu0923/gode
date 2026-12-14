package ui

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestLocalMermaidPreview(t *testing.T) {
	diagram := "gantt\n    title 版本排期\n    设计评审 :done, design, 2026-12-11, 1d\n    实现 :active, after design, 2d\n"
	flow := "flowchart LR\nA --> B"
	doc := "# Roadmap\n\n" + "```mermaid\n" + diagram + "```\n\n" + "```mermaid\n" + flow + "\n```\n\n```go\nvar unchanged = true\n```\n"
	app, dir := newMediaTestApp(t, map[string][]byte{"plan.md": []byte(doc), "plan.mmd": []byte(diagram), "other.MERMAID": []byte(flow)})
	tt := ui.NewTester(app.view, 1410, 870)
	for _, name := range []string{"plan.md", "plan.mmd", "other.MERMAID"} {
		app.openFileTab(filepath.Join(dir, name))
		for _, mode := range []int{1, 2} {
			app.mdPreviewMode = mode
			tt.Frame()
			tt.Frame()
			// Headless UI has no system web view. The source must stay readable.
			if !tt.HasText("Mermaid") || !tt.HasText(tr("预览", "Preview")) {
				t.Fatalf("missing preview for %s", name)
			}
			if name == "plan.md" && (!tt.HasText("Roadmap") || !tt.HasText("var unchanged") || !tt.HasText("设计评审") || !tt.HasText("flowchart LR")) {
				t.Fatal("lost Markdown or fallback source")
			}
		}
	}
}

func TestMermaidAssetsAreLocal(t *testing.T) {
	for _, tc := range []struct {
		path, content string
		status        int
	}{
		{"/index.html", "default-src 'none'", 200}, {"/mermaid.min.js", "globalThis", 200}, {"/render.js", "mermaid.render", 200}, {"/LICENSE", "MIT License", 200}, {"/other", "", 404},
	} {
		w := httptest.NewRecorder()
		serveMermaid(w, httptest.NewRequest("GET", "gode-mermaid://localhost"+tc.path, nil))
		if w.Code != tc.status || !bytes.Contains(w.Body.Bytes(), []byte(tc.content)) {
			t.Errorf("missing %s (%d)", tc.path, w.Code)
		}
	}
}

func TestMermaidPreservesRawFile(t *testing.T) {
	src := "sequenceDiagram\nA->>B: hello\n```\n![image](https://example.org)\n"
	fenced := mermaidMarkdown(src)
	if !strings.HasPrefix(fenced, "````mermaid\n") || !strings.Contains(fenced, src) || !strings.HasSuffix(strings.TrimSpace(fenced), "````") {
		t.Fatalf("file content escaped the fence: %q", fenced)
	}
	data := mermaidRenderRequest(src+"</script>\u2028", true, 4)
	var parsed struct {
		Source   string
		Dark     bool
		Revision int
	}
	if strings.Contains(data, "</script>") || json.Unmarshal([]byte(data), &parsed) != nil || parsed.Source != src+"</script>\u2028" || !parsed.Dark || parsed.Revision != 4 {
		t.Fatal("unsafe or changed source")
	}
}
