package ai

import (
	"context"
	"strings"
	"testing"
)

func TestGeneratePRDraftJSONAndFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("fenced JSON response", func(t *testing.T) {
		mgr := NewManager(nil, NewSessionStore(t.TempDir()), nil)
		mgr.RegisterBackend(&staticTextBackend{
			id:   "mock",
			resp: "```json\n{\"title\": \"feat(pr): add GitHub PR client\", \"body\": \"## Summary\\n- Added auth resolver\\n\\n## Test Plan\\n- go test -race ./internal/pr/...\"}\n```",
		})

		draft, err := GeneratePRDraft(
			ctx, mgr, "mock", t.TempDir(),
			"feat/pr-client", "main",
			[]string{"feat(pr): add types and provider", "test(pr): add unit tests"},
			"diff --git a/internal/pr/github.go b/internal/pr/github.go\n+package pr\n",
		)
		if err != nil {
			t.Fatalf("GeneratePRDraft: %v", err)
		}
		if draft.Title != "feat(pr): add GitHub PR client" {
			t.Fatalf("Title = %q", draft.Title)
		}
		if !strings.Contains(draft.Body, "## Summary") || !strings.Contains(draft.Body, "## Test Plan") {
			t.Fatalf("unexpected Body: %q", draft.Body)
		}
	})

	t.Run("JSON wrapped in prose", func(t *testing.T) {
		mgr := NewManager(nil, NewSessionStore(t.TempDir()), nil)
		mgr.RegisterBackend(&staticTextBackend{
			id:   "mock",
			resp: "Here is the draft:\n{\"title\": \"fix: handle empty diff\", \"body\": \"- Avoid panic on nil slice\"}\nHope that helps!",
		})

		draft, err := GeneratePRDraft(ctx, mgr, "mock", "", "fix/diff", "main", nil, "diff --git a/a.go b/a.go\n+if len(s) == 0 { return }\n")
		if err != nil {
			t.Fatalf("GeneratePRDraft: %v", err)
		}
		if draft.Title != "fix: handle empty diff" || draft.Body != "- Avoid panic on nil slice" {
			t.Fatalf("unexpected draft: %+v", draft)
		}
	})

	t.Run("plain markdown fallback when non-JSON", func(t *testing.T) {
		mgr := NewManager(nil, NewSessionStore(t.TempDir()), nil)
		mgr.RegisterBackend(&staticTextBackend{
			id:   "mock",
			resp: "# feat: support GHE tokens\n\n## Summary\n- Add GH_ENTERPRISE_TOKEN fallback",
		})

		draft, err := GeneratePRDraft(ctx, mgr, "mock", "", "feat/ghe", "main", []string{"add ghe support"}, "")
		if err != nil {
			t.Fatalf("GeneratePRDraft fallback: %v", err)
		}
		if draft.Title != "feat: support GHE tokens" || !strings.Contains(draft.Body, "GH_ENTERPRISE_TOKEN") {
			t.Fatalf("unexpected markdown fallback draft: %+v", draft)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		if _, err := GeneratePRDraft(ctx, nil, "mock", "", "a", "b", []string{"c"}, "diff"); err == nil {
			t.Fatal("expected error for nil manager")
		}
		mgr := NewManager(nil, NewSessionStore(t.TempDir()), nil)
		mgr.RegisterBackend(&staticTextBackend{id: "mock", resp: "{}"})
		if _, err := GeneratePRDraft(ctx, mgr, "mock", "", "a", "b", nil, "   "); err == nil {
			t.Fatal("expected error for empty commits and diff")
		}
	})
}

func TestReviewPRJSONAndFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("structured JSON with hotspots and severity normalization", func(t *testing.T) {
		mgr := NewManager(nil, NewSessionStore(t.TempDir()), nil)
		mgr.RegisterBackend(&staticTextBackend{
			id: "mock",
			resp: "```json\n" + `{
				"summary": "Overall clean implementation with one redirect security issue.",
				"bullets": [
					"Adds thread-safe auth caching",
					"Parallelizes GraphQL detail and REST file fetches"
				],
				"hotspots": [
					{"file_path": "internal/pr/github.go", "line": 420, "severity": "HIGH", "note": "Strip Authorization on cross-host redirects"},
					{"filePath": "internal/pr/auth.go", "line": 88, "severity": "minor", "message": "Avoid holding write lock during network call"},
					{"path": "internal/pr/types.go", "line": 12, "severity": "unknown", "note": "Document state transitions"}
				]
			}` + "\n```",
		})

		report, err := ReviewPullRequest(ctx, mgr, "mock", t.TempDir(), "Add PR support", "Implements GitHub PRs", "diff --git a/x.go b/x.go\n+func f() {}\n")
		if err != nil {
			t.Fatalf("ReviewPullRequest: %v", err)
		}
		if !strings.Contains(report.Summary, "Overall clean") {
			t.Fatalf("unexpected Summary: %q", report.Summary)
		}
		if len(report.Bullets) != 2 {
			t.Fatalf("expected 2 bullets, got %+v", report.Bullets)
		}
		if len(report.Hotspots) != 3 {
			t.Fatalf("expected 3 hotspots, got %+v", report.Hotspots)
		}
		if report.Hotspots[0].FilePath != "internal/pr/github.go" || report.Hotspots[0].Line != 420 || report.Hotspots[0].Severity != "high" {
			t.Fatalf("unexpected hotspot[0]: %+v", report.Hotspots[0])
		}
		if report.Hotspots[1].FilePath != "internal/pr/auth.go" || report.Hotspots[1].Severity != "low" || !strings.Contains(report.Hotspots[1].Note, "write lock") {
			t.Fatalf("unexpected hotspot[1]: %+v", report.Hotspots[1])
		}
		if report.Hotspots[2].FilePath != "internal/pr/types.go" || report.Hotspots[2].Severity != "medium" {
			t.Fatalf("unexpected hotspot[2]: %+v", report.Hotspots[2])
		}
		if report.RawText == "" {
			t.Fatal("expected RawText preserved")
		}
	})

	t.Run("plain markdown fallback", func(t *testing.T) {
		mgr := NewManager(nil, NewSessionStore(t.TempDir()), nil)
		mgr.RegisterBackend(&staticTextBackend{
			id:   "mock",
			resp: "Looks mostly solid, watch out for error wrapping.\n\n- Check nil pointer on repo\n- Add timeout on HTTP client",
		})

		report, err := ReviewPullRequest(ctx, mgr, "mock", "", "PR title", "", "diff --git a/a.go b/a.go\n+x := 1\n")
		if err != nil {
			t.Fatalf("ReviewPullRequest markdown fallback: %v", err)
		}
		if !strings.Contains(report.Summary, "Looks mostly solid") {
			t.Fatalf("unexpected fallback Summary: %q", report.Summary)
		}
		if len(report.Bullets) != 2 || report.Bullets[0] != "Check nil pointer on repo" {
			t.Fatalf("unexpected fallback Bullets: %+v", report.Bullets)
		}
		if !strings.Contains(report.RawText, "Add timeout on HTTP client") {
			t.Fatalf("expected RawText preserved, got %q", report.RawText)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		if _, err := ReviewPullRequest(ctx, nil, "mock", "", "t", "b", "diff"); err == nil {
			t.Fatal("expected error for nil manager")
		}
		mgr := NewManager(nil, NewSessionStore(t.TempDir()), nil)
		mgr.RegisterBackend(&staticTextBackend{id: "mock", resp: "ok"})
		if _, err := ReviewPullRequest(ctx, mgr, "mock", "", "t", "b", "   "); err == nil {
			t.Fatal("expected error for empty diff")
		}
	})
}

func TestBuildPRReviewChatPromptAndMarkdownHotspotParsing(t *testing.T) {
	prompt, att := BuildPRReviewChatPrompt(
		1905,
		"Add legacy gift card summary",
		"feat/rg-summary",
		"develop",
		"Adds read-only endpoint.",
		[]string{"internal/controller/context/auth.go", "internal/service/gift_card.go"},
		"--- a/internal/controller/context/auth.go\n+++ b/internal/controller/context/auth.go\n@@ -1 +1 @@\n+kid := header\n",
	)
	if !strings.Contains(prompt, "PR #1905") || !strings.Contains(prompt, "只读") || !strings.Contains(prompt, "不要自动") {
		t.Fatalf("expected read-only non-posting instructions in prompt, got: %q", prompt)
	}
	if att.Kind != "pr" || att.Label != "PR #1905" || !strings.Contains(att.Content, "auth.go") {
		t.Fatalf("unexpected PR attachment: %+v", att)
	}

	reply := strings.Join([]string{
		"整体改动清晰，但有两处边界风险需要关注。",
		"",
		"- [HIGH] `auth.go:151` 当 kid 缺失时可能触发空指针或绕过校验",
		"- [LOW] `internal/service/gift_card.go:846` 建议补充错误日志上下文",
	}, "\n")
	rep, ok := ParsePRReviewReport(reply, []string{"internal/controller/context/auth.go", "internal/service/gift_card.go"})
	if !ok {
		t.Fatalf("expected ParsePRReviewReport to succeed")
	}
	if len(rep.Hotspots) != 2 {
		t.Fatalf("expected 2 extracted hotspots, got %+v", rep.Hotspots)
	}
	if rep.Hotspots[0].FilePath != "internal/controller/context/auth.go" || rep.Hotspots[0].Line != 151 || rep.Hotspots[0].Severity != "high" {
		t.Fatalf("unexpected hotspot[0]: %+v", rep.Hotspots[0])
	}
	if rep.Hotspots[1].FilePath != "internal/service/gift_card.go" || rep.Hotspots[1].Line != 846 || rep.Hotspots[1].Severity != "low" {
		t.Fatalf("unexpected hotspot[1]: %+v", rep.Hotspots[1])
	}
}
