package lsp

import (
	"encoding/json"
	"testing"
)

func TestHoverMarkdown(t *testing.T) {
	for _, tc := range []struct {
		name, raw, plain, markdown string
	}{
		{"markdown", `{"kind":"markdown","value":"**Title**"}`, "**Title**", "**Title**"},
		{"plaintext", `{"kind":"plaintext","value":"[not a link](file:///tmp/example)"}`,
			"[not a link](file:///tmp/example)", "```\n[not a link](file:///tmp/example)\n```"},
		{"code fence in text", `{"kind":"plaintext","value":"a\n` + "```" + `\nb"}`,
			"a\n```\nb", "````\na\n```\nb\n````"},
		{"marked string", `"**Description**"`, "**Description**", "**Description**"},
		{"language", `{"language":"go","value":"func Read()"}`, "func Read()", "```go\nfunc Read()\n```"},
		{"array", `[{"language":"go","value":"var a *int"},"**Info**"]`,
			"var a *int\n\n**Info**", "```go\nvar a *int\n```\n\n**Info**"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := Hover{Contents: json.RawMessage(tc.raw)}
			if got := h.PlainText(); got != tc.plain {
				t.Fatalf("plain hover = %q, want %q", got, tc.plain)
			}
			if got := h.Markdown(); got != tc.markdown {
				t.Fatalf("editor hover = %q, want %q", got, tc.markdown)
			}
		})
	}
}
