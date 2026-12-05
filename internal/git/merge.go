package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// MergeSideState tracks the independent resolution state of Left (Yours) or Right (Theirs),
// matching IntelliJ IDEA's sequential combine model (» / « / ×).
type MergeSideState string

const (
	SideNone     MergeSideState = "none"
	SidePending  MergeSideState = "pending"
	SideAccepted MergeSideState = "accepted"
	SideIgnored  MergeSideState = "ignored"
)

// MergeHunk represents one block in IntelliJ IDEA's 3-Way Merge Revisions dialog.
type MergeHunk struct {
	ID           int
	Kind         string // "conflict", "left_add", "left_mod", "right_add", "right_mod"
	CtxBefore    []string
	Base         []string
	Left         []string
	Right        []string
	BaseSpans    [][]WordSpan
	LeftSpans    [][]WordSpan
	RightSpans   [][]WordSpan
	LeftState    MergeSideState
	RightState   MergeSideState
	ResultLines  []string // Starts as a copy of Base; directly editable in center Result pane!
	AppliedOrder []string // ["left"], ["right"], ["left","right"], etc.
}

// MergeFile holds the complete 3-way merge session for one conflicted file.
type MergeFile struct {
	RelPath     string
	OursLabel   string
	TheirsLabel string
	Hunks       []MergeHunk
	CtxAfter    []string
}

// IsConflict reports whether BOTH sides still have unresolved conflicting changes.
func (h MergeHunk) IsConflict() bool {
	return h.LeftState == SidePending && h.RightState == SidePending
}

// IsSimplePending reports whether only ONE side has a pending non-conflicting change
// (eligible for IDEA's Magic Wand "Resolve Simple Conflicts").
func (h MergeHunk) IsSimplePending() bool {
	return (h.LeftState == SidePending && h.RightState != SidePending) ||
		(h.RightState == SidePending && h.LeftState != SidePending)
}

// LoadMergeFile extracts Base (:1:), Local/Yours (:2:), and Remote/Theirs (:3:)
// from the Git index (falling back to parsing conflict markers in the working file)
// and builds synchronized 3-way hunks with inline word-level diff spans.
func (r *Repo) LoadMergeFile(ctx context.Context, relPath string) (*MergeFile, error) {
	baseText, errBase := r.run(ctx, "show", ":1:"+relPath)
	oursText, errOurs := r.run(ctx, "show", ":2:"+relPath)
	theirsText, errTheirs := r.run(ctx, "show", ":3:"+relPath)

	branch := "HEAD"
	if b, err := r.run(ctx, "rev-parse", "--abbrev-ref", "HEAD"); err == nil && strings.TrimSpace(b) != "" {
		branch = strings.TrimSpace(b)
	}
	theirsLabel := "MERGE_HEAD"
	if raw, err := os.ReadFile(filepath.Join(r.root, ".git", "MERGE_MSG")); err == nil {
		first := strings.SplitN(string(raw), "\n", 2)[0]
		if idx := strings.Index(first, "'"); idx >= 0 {
			rest := first[idx+1:]
			if end := strings.Index(rest, "'"); end > 0 {
				theirsLabel = rest[:end]
			}
		}
	}

	if errBase == nil && errOurs == nil && errTheirs == nil {
		return BuildThreeWayMerge(relPath, branch, theirsLabel, baseText, oursText, theirsText), nil
	}

	// Fallback: parse raw conflict markers directly from working file.
	abs := filepath.Join(r.root, filepath.FromSlash(relPath))
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	return parseConflictMarkers(relPath, branch, theirsLabel, string(data)), nil
}

// BuildThreeWayMerge aligns Base, Left (Yours), and Right (Theirs) into clean
// IntelliJ IDEA 3-Way Merge hunks (separating non-conflicting single-side changes
// from true red conflicts) with inline word-level diff highlights.
func BuildThreeWayMerge(relPath, oursLabel, theirsLabel, baseText, oursText, theirsText string) *MergeFile {
	baseLines := splitLinesClean(baseText)
	leftLines := splitLinesClean(oursText)
	rightLines := splitLinesClean(theirsText)

	leftOps := diffLineOps(baseLines, leftLines)
	rightOps := diffLineOps(baseLines, rightLines)

	// Map each base index [0..len(baseLines)] to edits from left and right.
	type editSpan struct {
		bStart, bEnd int
		newLines     []string
	}
	toSpans := func(ops []lineOp) []editSpan {
		var spans []editSpan
		for _, op := range ops {
			if op.equal {
				continue
			}
			spans = append(spans, editSpan{bStart: op.bStart, bEnd: op.bEnd, newLines: op.newLines})
		}
		return spans
	}
	lSpans := toSpans(leftOps)
	rSpans := toSpans(rightOps)

	// Merge overlapping base intervals from left and right into unified 3-way regions.
	type region struct {
		bStart, bEnd int
		lChanged     bool
		rChanged     bool
		lNew         []string
		rNew         []string
	}
	var regions []region
	li, ri := 0, 0
	for li < len(lSpans) || ri < len(rSpans) {
		var reg region
		if ri >= len(rSpans) || (li < len(lSpans) && lSpans[li].bStart < rSpans[ri].bStart) {
			s := lSpans[li]
			reg = region{bStart: s.bStart, bEnd: s.bEnd, lChanged: true, lNew: append([]string(nil), s.newLines...)}
			li++
		} else {
			s := rSpans[ri]
			reg = region{bStart: s.bStart, bEnd: s.bEnd, rChanged: true, rNew: append([]string(nil), s.newLines...)}
			ri++
		}
		// Absorb any overlapping spans from either side.
		for {
			absorbed := false
			if li < len(lSpans) && spansOverlap(reg.bStart, reg.bEnd, lSpans[li].bStart, lSpans[li].bEnd) {
				s := lSpans[li]
				if !reg.lChanged {
					reg.lNew = nil
				}
				// Include any gap base lines if extending reg.bEnd.
				if s.bStart > reg.bEnd {
					reg.lNew = append(reg.lNew, baseLines[reg.bEnd:s.bStart]...)
				}
				reg.lNew = append(reg.lNew, s.newLines...)
				reg.lChanged = true
				if s.bEnd > reg.bEnd {
					reg.bEnd = s.bEnd
				}
				li++
				absorbed = true
			}
			if ri < len(rSpans) && spansOverlap(reg.bStart, reg.bEnd, rSpans[ri].bStart, rSpans[ri].bEnd) {
				s := rSpans[ri]
				if !reg.rChanged {
					reg.rNew = nil
				}
				if s.bStart > reg.bEnd {
					reg.rNew = append(reg.rNew, baseLines[reg.bEnd:s.bStart]...)
				}
				reg.rNew = append(reg.rNew, s.newLines...)
				reg.rChanged = true
				if s.bEnd > reg.bEnd {
					reg.bEnd = s.bEnd
				}
				ri++
				absorbed = true
			}
			if !absorbed {
				break
			}
		}
		regions = append(regions, reg)
	}

	mf := &MergeFile{
		RelPath:     relPath,
		OursLabel:   oursLabel,
		TheirsLabel: theirsLabel,
	}

	curBase := 0
	for idx, reg := range regions {
		var ctxBefore []string
		if reg.bStart > curBase {
			ctxBefore = append([]string(nil), baseLines[curBase:reg.bStart]...)
		}
		baseChunk := append([]string(nil), baseLines[reg.bStart:reg.bEnd]...)
		lChunk := baseChunk
		if reg.lChanged {
			lChunk = reg.lNew
		}
		rChunk := baseChunk
		if reg.rChanged {
			rChunk = reg.rNew
		}

		// If both sides made the exact same change, treat as already resolved context!
		if reg.lChanged && reg.rChanged && slicesEqualStr(lChunk, rChunk) {
			if len(mf.Hunks) == 0 {
				// Prepend into next hunk's ctxBefore or trailing ctxAfter.
			}
			curBase = reg.bEnd
			continue
		}

		h := MergeHunk{
			ID:          idx,
			CtxBefore:   ctxBefore,
			Base:        baseChunk,
			Left:        append([]string(nil), lChunk...),
			Right:       append([]string(nil), rChunk...),
			ResultLines: append([]string(nil), baseChunk...),
		}
		switch {
		case reg.lChanged && reg.rChanged:
			h.Kind = "conflict"
			h.LeftState = SidePending
			h.RightState = SidePending
		case reg.lChanged:
			if len(baseChunk) == 0 {
				h.Kind = "left_add"
			} else {
				h.Kind = "left_mod"
			}
			h.LeftState = SidePending
			h.RightState = SideNone
		default:
			if len(baseChunk) == 0 {
				h.Kind = "right_add"
			} else {
				h.Kind = "right_mod"
			}
			h.LeftState = SideNone
			h.RightState = SidePending
		}

		populateMergeWordSpans(&h)
		mf.Hunks = append(mf.Hunks, h)
		curBase = reg.bEnd
	}

	if curBase < len(baseLines) {
		mf.CtxAfter = append([]string(nil), baseLines[curBase:]...)
	}
	return mf
}

// RenderResult compiles the current center Result pane lines into the final merged file string.
func (mf *MergeFile) RenderResult() string {
	var out []string
	for _, h := range mf.Hunks {
		out = append(out, h.CtxBefore...)
		out = append(out, h.ResultLines...)
	}
	out = append(out, mf.CtxAfter...)
	return strings.Join(out, "\n") + "\n"
}

// SaveResolved writes mergedContent to relPath and stages it via `git add`.
func (r *Repo) SaveResolved(ctx context.Context, relPath, mergedContent string) error {
	abs := filepath.Join(r.root, filepath.FromSlash(relPath))
	if err := os.WriteFile(abs, []byte(mergedContent), 0o644); err != nil {
		return err
	}
	return r.Stage(ctx, relPath)
}

// ResolveSideQuickly resolves a conflicted file directly with "ours" or "theirs"
// (matching IDEA Conflicts dialog's Accept Yours / Accept Theirs buttons).
func (r *Repo) ResolveSideQuickly(ctx context.Context, relPath, side string) error {
	flag := "--ours"
	if side == "theirs" {
		flag = "--theirs"
	}
	if _, err := r.run(ctx, "checkout", flag, "--", relPath); err != nil {
		return err
	}
	return r.Stage(ctx, relPath)
}

func populateMergeWordSpans(h *MergeHunk) {
	h.BaseSpans = make([][]WordSpan, len(h.Base))
	h.LeftSpans = make([][]WordSpan, len(h.Left))
	h.RightSpans = make([][]WordSpan, len(h.Right))

	for i, s := range h.Base {
		h.BaseSpans[i] = []WordSpan{{Text: s, Changed: h.Kind == "conflict"}}
	}
	for i, l := range h.Left {
		if i < len(h.Base) && h.LeftState != SideNone {
			bs, ls := ComputeWordSpans(h.Base[i], l)
			h.BaseSpans[i] = bs
			h.LeftSpans[i] = ls
		} else {
			h.LeftSpans[i] = []WordSpan{{Text: l, Changed: h.LeftState != SideNone}}
		}
	}
	for i, r := range h.Right {
		if i < len(h.Base) && h.RightState != SideNone {
			_, rs := ComputeWordSpans(h.Base[i], r)
			h.RightSpans[i] = rs
		} else {
			h.RightSpans[i] = []WordSpan{{Text: r, Changed: h.RightState != SideNone}}
		}
	}
}

func parseConflictMarkers(relPath, oursLabel, theirsLabel, text string) *MergeFile {
	mf := &MergeFile{RelPath: relPath, OursLabel: oursLabel, TheirsLabel: theirsLabel}
	lines := splitLinesClean(text)
	var ctxBuf []string
	id := 0
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "<<<<<<<") {
			ctxBuf = append(ctxBuf, lines[i])
			continue
		}
		var ours, base, theirs []string
		state := "ours"
		i++
		for i < len(lines) && !strings.HasPrefix(lines[i], ">>>>>>>") {
			if strings.HasPrefix(lines[i], "|||||||") {
				state = "base"
			} else if strings.HasPrefix(lines[i], "=======") {
				state = "theirs"
			} else {
				switch state {
				case "ours":
					ours = append(ours, lines[i])
				case "base":
					base = append(base, lines[i])
				case "theirs":
					theirs = append(theirs, lines[i])
				}
			}
			i++
		}
		h := MergeHunk{
			ID:          id,
			Kind:        "conflict",
			CtxBefore:   ctxBuf,
			Base:        base,
			Left:        ours,
			Right:       theirs,
			LeftState:   SidePending,
			RightState:  SidePending,
			ResultLines: append([]string(nil), base...),
		}
		populateMergeWordSpans(&h)
		mf.Hunks = append(mf.Hunks, h)
		ctxBuf = nil
		id++
	}
	mf.CtxAfter = ctxBuf
	return mf
}

type lineOp struct {
	equal        bool
	bStart, bEnd int
	newLines     []string
}

// diffLineOps computes minimal LCS line edits transforming base -> target.
func diffLineOps(base, target []string) []lineOp {
	n, m := len(base), len(target)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if base[i] == target[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	var ops []lineOp
	i, j := 0, 0
	for i < n || j < m {
		if i < n && j < m && base[i] == target[j] {
			ops = append(ops, lineOp{equal: true, bStart: i, bEnd: i + 1})
			i++
			j++
			continue
		}
		bStart := i
		var added []string
		for i < n || j < m {
			if i < n && j < m && base[i] == target[j] {
				break
			}
			if i < n && (j == m || dp[i+1][j] >= dp[i][j+1]) {
				i++
			} else {
				added = append(added, target[j])
				j++
			}
		}
		ops = append(ops, lineOp{equal: false, bStart: bStart, bEnd: i, newLines: added})
	}
	return ops
}

func spansOverlap(a0, a1, b0, b1 int) bool {
	if a0 == a1 && b0 == b1 {
		return a0 == b0
	}
	return a0 <= b1 && b0 <= a1
}

func splitLinesClean(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func slicesEqualStr(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
