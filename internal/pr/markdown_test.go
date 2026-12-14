package pr

import (
	"strings"
	"testing"
)

func TestSanitizeMarkdownStripsHTMLCommentsAndPreservesCode(t *testing.T) {
	raw := "<!-- codex-ocr-finding:harbor-939-assignment-fail-reason -->\n" +
		"<!-- codex-ocr-rules:G-15,HBR-13 -->\n" +
		"[Medium] 新的分配失败原因丢失了 `7shifts` 原文\n\n" +
		"影响：`assignment_sync_fail_reason` 见 `app/service/diff.go:260`。<br/>\n" +
		"- 非 JSON 体 `<!-- keep inline code -->` 与 `{\"status\":\"error\"}`\n" +
		"```html\n<!-- keep inside fenced code -->\n<div>ok</div>\n```\n" +
		"<details><summary>展开详情</summary>\n正文内容\n</details>\n"

	got := SanitizeMarkdown(raw)
	if strings.Contains(got, "codex-ocr-finding") || strings.Contains(got, "codex-ocr-rules") {
		t.Fatalf("expected HTML metadata comments stripped, got:\n%s", got)
	}
	if !strings.Contains(got, "`<!-- keep inline code -->`") {
		t.Fatalf("expected inline code comment preserved, got:\n%s", got)
	}
	if !strings.Contains(got, "<!-- keep inside fenced code -->") {
		t.Fatalf("expected fenced code comment preserved, got:\n%s", got)
	}
	if strings.Contains(got, "<details>") || strings.Contains(got, "<summary>") || strings.Contains(got, "<br") {
		t.Fatalf("expected details/summary/br tags normalized, got:\n%s", got)
	}
	if !strings.Contains(got, "**展开详情**") || !strings.Contains(got, "[Medium]") {
		t.Fatalf("expected readable summary and body preserved, got:\n%s", got)
	}
}
