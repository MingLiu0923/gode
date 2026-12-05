package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// WordSpan marks a sub-range within a line that changed (word/char level diff).
type WordSpan struct {
	Text    string
	Changed bool
}

// DiffLine is one line on either the left (old) or right (new) side of a hunk.
type DiffLine struct {
	Num     int
	Text    string
	Spans   []WordSpan
	Checked bool
}

// DiffHunk is a semantic hunk in Winc's Side-by-Side Bezier Ribbon Diff.
type DiffHunk struct {
	ID         int
	Kind       string // "mod" (Blue), "add" (Green), "del" (Gray)
	OldStart   int
	OldCount   int
	NewStart   int
	NewCount   int
	Header     string
	CtxBefore  []DiffLine
	LeftLines  []DiffLine
	RightLines []DiffLine
	CtxAfter   []DiffLine
	Checked    bool
	Reverted   bool
}

// FileDiffResult holds parsed hunks and +/- summary for one file.
type FileDiffResult struct {
	RelPath string
	Staged  bool
	Added   int
	Deleted int
	Hunks   []DiffHunk
}

// FileDiff runs `git diff -U3` (against HEAD/index) and parses structured hunks
// with inline word-level diff spans for Winc's Bezier Ribbon Diff view.
func (r *Repo) FileDiff(ctx context.Context, relPath string, staged bool) (*FileDiffResult, error) {
	args := []string{"diff", "-U3", "--no-color"}
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--", relPath)
	out, err := r.run(ctx, args...)
	if err != nil {
		return nil, err
	}

	res := &FileDiffResult{RelPath: relPath, Staged: staged}
	// If untracked file has no git diff output, synthesize an all-added hunk.
	if strings.TrimSpace(out) == "" && !staged {
		abs := filepath.Join(r.root, filepath.FromSlash(relPath))
		if data, rErr := os.ReadFile(abs); rErr == nil && len(data) > 0 {
			// Check if file is untracked via ls-files.
			if ls, _ := r.run(ctx, "ls-files", "--", relPath); strings.TrimSpace(ls) == "" {
				lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
				h := DiffHunk{ID: 0, Kind: "add", NewStart: 1, NewCount: len(lines), Checked: true}
				for i, l := range lines {
					h.RightLines = append(h.RightLines, DiffLine{
						Num: i + 1, Text: l, Spans: []WordSpan{{Text: l, Changed: true}}, Checked: true,
					})
				}
				res.Added = len(lines)
				res.Hunks = []DiffHunk{h}
				return res, nil
			}
		}
		return res, nil
	}

	hunks := parseUnifiedDiff(out)
	for i := range hunks {
		res.Added += len(hunks[i].RightLines)
		res.Deleted += len(hunks[i].LeftLines)
	}
	res.Hunks = hunks
	return res, nil
}

// ShowHEADFile returns the raw content of relPath at Git HEAD (used as persistent
// editor gutter diff baseline even after saving to disk).
func (r *Repo) ShowHEADFile(ctx context.Context, relPath string) (string, error) {
	rel := filepath.ToSlash(strings.TrimPrefix(filepath.Clean(relPath), "./"))
	return r.run(ctx, "show", "HEAD:"+rel)
}

// RevertHunk restores a single DiffHunk in the working tree by reverse-applying a unified patch.
func (r *Repo) RevertHunk(ctx context.Context, relPath string, h DiffHunk) error {
	patch := buildSingleHunkPatch(relPath, h, false)
	_, err := r.runWithStdin(ctx, patch, "apply", "-R", "--unidiff-zero", "-")
	return err
}

// StageHunk stages the checked lines of a DiffHunk into the Git index.
func (r *Repo) StageHunk(ctx context.Context, relPath string, h DiffHunk) error {
	patch := buildSingleHunkPatch(relPath, h, true)
	_, err := r.runWithStdin(ctx, patch, "apply", "--cached", "--unidiff-zero", "-")
	return err
}

func buildSingleHunkPatch(relPath string, h DiffHunk, onlyChecked bool) string {
	var body strings.Builder
	oldCount := len(h.LeftLines)
	newCount := 0
	for _, l := range h.LeftLines {
		body.WriteString("-" + l.Text + "\n")
	}
	for _, l := range h.RightLines {
		if onlyChecked && !l.Checked {
			continue
		}
		body.WriteString("+" + l.Text + "\n")
		newCount++
	}
	oldStart := h.OldStart
	if oldStart == 0 && oldCount == 0 {
		oldStart = h.NewStart
	}
	newStart := h.NewStart
	if newStart == 0 && newCount == 0 {
		newStart = h.OldStart
	}
	return fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -%d,%d +%d,%d @@\n%s",
		relPath, relPath, oldStart, oldCount, newStart, newCount, body.String())
}

func parseUnifiedDiff(diffText string) []DiffHunk {
	rawLines := strings.Split(diffText, "\n")
	var hunks []DiffHunk
	id := 0
	i := 0
	for i < len(rawLines) {
		line := rawLines[i]
		if !strings.HasPrefix(line, "@@ ") {
			i++
			continue
		}
		oldStart, newStart := parseHunkHeader(line)
		i++
		oldNo, newNo := oldStart, newStart

		// Split each @@ block into contiguous change sub-hunks so Winc's Bezier
		// ribbons connect exact Blue/Green/Gray spans cleanly.
		var pendingCtx []DiffLine
		for i < len(rawLines) && !strings.HasPrefix(rawLines[i], "@@ ") && !strings.HasPrefix(rawLines[i], "diff --git ") {
			rl := rawLines[i]
			if rl == "" && i == len(rawLines)-1 {
				i++
				continue
			}
			if strings.HasPrefix(rl, `\ No newline`) {
				i++
				continue
			}
			if strings.HasPrefix(rl, " ") {
				text := rl[1:]
				ctxLine := DiffLine{Num: newNo, Text: text, Spans: []WordSpan{{Text: text}}}
				if len(hunks) > 0 && len(hunks[len(hunks)-1].CtxAfter) < 3 && len(pendingCtx) == 0 {
					hunks[len(hunks)-1].CtxAfter = append(hunks[len(hunks)-1].CtxAfter, ctxLine)
				} else {
					pendingCtx = append(pendingCtx, ctxLine)
				}
				oldNo++
				newNo++
				i++
				continue
			}
			if strings.HasPrefix(rl, "-") || strings.HasPrefix(rl, "+") {
				h := DiffHunk{
					ID:        id,
					OldStart:  oldNo,
					NewStart:  newNo,
					Header:    line,
					CtxBefore: pendingCtx,
					Checked:   true,
				}
				id++
				pendingCtx = nil
				for i < len(rawLines) && (strings.HasPrefix(rawLines[i], "-") || strings.HasPrefix(rawLines[i], "+")) {
					cl := rawLines[i]
					if strings.HasPrefix(cl, "-") {
						txt := cl[1:]
						h.LeftLines = append(h.LeftLines, DiffLine{Num: oldNo, Text: txt, Checked: true})
						oldNo++
					} else {
						txt := cl[1:]
						h.RightLines = append(h.RightLines, DiffLine{Num: newNo, Text: txt, Checked: true})
						newNo++
					}
					i++
				}
				h.OldCount = len(h.LeftLines)
				h.NewCount = len(h.RightLines)
				switch {
				case len(h.LeftLines) > 0 && len(h.RightLines) > 0:
					h.Kind = "mod"
				case len(h.RightLines) > 0:
					h.Kind = "add"
				default:
					h.Kind = "del"
				}
				computeHunkWordDiff(&h)
				hunks = append(hunks, h)
				continue
			}
			i++
		}
	}
	return hunks
}

func parseHunkHeader(h string) (oldStart, newStart int) {
	// Format: @@ -138,4 +138,6 @@ ...
	parts := strings.Fields(h)
	for _, p := range parts {
		if strings.HasPrefix(p, "-") {
			s := strings.Split(p[1:], ",")[0]
			oldStart, _ = strconv.Atoi(s)
		} else if strings.HasPrefix(p, "+") {
			s := strings.Split(p[1:], ",")[0]
			newStart, _ = strconv.Atoi(s)
		}
	}
	if oldStart <= 0 {
		oldStart = 1
	}
	if newStart <= 0 {
		newStart = 1
	}
	return oldStart, newStart
}

func computeHunkWordDiff(h *DiffHunk) {
	if h.Kind != "mod" {
		for i := range h.LeftLines {
			h.LeftLines[i].Spans = []WordSpan{{Text: h.LeftLines[i].Text, Changed: true}}
		}
		for i := range h.RightLines {
			h.RightLines[i].Spans = []WordSpan{{Text: h.RightLines[i].Text, Changed: true}}
		}
		return
	}
	pair := min(len(h.LeftLines), len(h.RightLines))
	for i := 0; i < pair; i++ {
		ls, rs := ComputeWordSpans(h.LeftLines[i].Text, h.RightLines[i].Text)
		h.LeftLines[i].Spans = ls
		h.RightLines[i].Spans = rs
	}
	for i := pair; i < len(h.LeftLines); i++ {
		h.LeftLines[i].Spans = []WordSpan{{Text: h.LeftLines[i].Text, Changed: true}}
	}
	for i := pair; i < len(h.RightLines); i++ {
		h.RightLines[i].Spans = []WordSpan{{Text: h.RightLines[i].Text, Changed: true}}
	}
}

// ComputeWordSpans computes inline character/word-level diff spans between a and b
// using common-prefix + common-suffix isolation (fast, zero-flicker, crisp on code).
func ComputeWordSpans(a, b string) (left []WordSpan, right []WordSpan) {
	if a == b {
		return []WordSpan{{Text: a}}, []WordSpan{{Text: b}}
	}
	ra, rb := []rune(a), []rune(b)
	pref := 0
	for pref < len(ra) && pref < len(rb) && ra[pref] == rb[pref] {
		pref++
	}
	suf := 0
	for suf < len(ra)-pref && suf < len(rb)-pref && ra[len(ra)-1-suf] == rb[len(rb)-1-suf] {
		suf++
	}

	build := func(r []rune) []WordSpan {
		var out []WordSpan
		if pref > 0 {
			out = append(out, WordSpan{Text: string(r[:pref]), Changed: false})
		}
		midEnd := len(r) - suf
		if midEnd > pref {
			out = append(out, WordSpan{Text: string(r[pref:midEnd]), Changed: true})
		}
		if suf > 0 {
			out = append(out, WordSpan{Text: string(r[midEnd:]), Changed: false})
		}
		if len(out) == 0 {
			out = []WordSpan{{Text: ""}}
		}
		return out
	}
	return build(ra), build(rb)
}
