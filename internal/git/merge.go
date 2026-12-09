package git

import (
	"context"
	"fmt"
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
	gd := filepath.Join(r.root, ".git")
	if resolved, err := r.gitDir(ctx); err == nil && resolved != "" {
		gd = resolved
	}
	if raw, err := os.ReadFile(filepath.Join(gd, "MERGE_MSG")); err == nil {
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
		lSpans       []editSpan
		rSpans       []editSpan
	}
	var regions []region
	li, ri := 0, 0
	for li < len(lSpans) || ri < len(rSpans) {
		var reg region
		if ri >= len(rSpans) || (li < len(lSpans) && lSpans[li].bStart < rSpans[ri].bStart) {
			s := lSpans[li]
			reg = region{bStart: s.bStart, bEnd: s.bEnd, lSpans: []editSpan{s}}
			li++
		} else {
			s := rSpans[ri]
			reg = region{bStart: s.bStart, bEnd: s.bEnd, rSpans: []editSpan{s}}
			ri++
		}
		// Absorb any overlapping spans from either side.
		for {
			absorbed := false
			if li < len(lSpans) && spansOverlap(reg.bStart, reg.bEnd, lSpans[li].bStart, lSpans[li].bEnd) {
				s := lSpans[li]
				reg.lSpans = append(reg.lSpans, s)
				if s.bEnd > reg.bEnd {
					reg.bEnd = s.bEnd
				}
				li++
				absorbed = true
			}
			if ri < len(rSpans) && spansOverlap(reg.bStart, reg.bEnd, rSpans[ri].bStart, rSpans[ri].bEnd) {
				s := rSpans[ri]
				reg.rSpans = append(reg.rSpans, s)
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

	applySpansToRange := func(bStart, bEnd int, spans []editSpan) []string {
		var out []string
		pos := bStart
		for _, s := range spans {
			if s.bStart > pos {
				out = append(out, baseLines[pos:s.bStart]...)
			}
			out = append(out, s.newLines...)
			pos = s.bEnd
		}
		if pos < bEnd {
			out = append(out, baseLines[pos:bEnd]...)
		}
		return out
	}

	mf := &MergeFile{
		RelPath:     relPath,
		OursLabel:   oursLabel,
		TheirsLabel: theirsLabel,
	}

	curBase := 0
	var pendingCtx []string
	for _, reg := range regions {
		if reg.bStart > curBase {
			pendingCtx = append(pendingCtx, baseLines[curBase:reg.bStart]...)
		}
		baseChunk := append([]string(nil), baseLines[reg.bStart:reg.bEnd]...)
		lChanged := len(reg.lSpans) > 0
		rChanged := len(reg.rSpans) > 0
		lChunk := baseChunk
		if lChanged {
			lChunk = applySpansToRange(reg.bStart, reg.bEnd, reg.lSpans)
		}
		rChunk := baseChunk
		if rChanged {
			rChunk = applySpansToRange(reg.bStart, reg.bEnd, reg.rSpans)
		}

		// If both sides made the exact same change, preserve the identical edit
		// as already-resolved context (merged into the next hunk's CtxBefore or
		// trailing CtxAfter if no further hunks follow).
		if lChanged && rChanged && slicesEqualStr(lChunk, rChunk) {
			pendingCtx = append(pendingCtx, lChunk...)
			curBase = reg.bEnd
			continue
		}

		var ctxBefore []string
		if len(pendingCtx) > 0 {
			ctxBefore = append([]string(nil), pendingCtx...)
			pendingCtx = nil
		}

		h := MergeHunk{
			ID:          len(mf.Hunks),
			CtxBefore:   ctxBefore,
			Base:        baseChunk,
			Left:        append([]string(nil), lChunk...),
			Right:       append([]string(nil), rChunk...),
			ResultLines: append([]string(nil), baseChunk...),
		}
		switch {
		case lChanged && rChanged:
			h.Kind = "conflict"
			h.LeftState = SidePending
			h.RightState = SidePending
		case lChanged:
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
		pendingCtx = append(pendingCtx, baseLines[curBase:]...)
	}
	if len(pendingCtx) > 0 {
		mf.CtxAfter = pendingCtx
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
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

// SaveResolved writes mergedContent to relPath and stages it via `git add`.
func (r *Repo) SaveResolved(ctx context.Context, relPath, mergedContent string) error {
	abs, err := safeRepoFilePath(r.root, relPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(abs, []byte(mergedContent), 0o644); err != nil {
		return err
	}
	return r.Stage(ctx, relPath)
}

// ResolveSideQuickly resolves a conflicted file directly with "ours" or "theirs"
// (matching IDEA Conflicts dialog's Accept Yours / Accept Theirs buttons).
func (r *Repo) ResolveSideQuickly(ctx context.Context, relPath, side string) error {
	var flag string
	switch side {
	case "ours":
		flag = "--ours"
	case "theirs":
		flag = "--theirs"
	default:
		return fmt.Errorf("invalid conflict resolution side %q (must be ours or theirs)", side)
	}
	if _, err := r.run(ctx, "checkout", flag, "--", literalPathspec(filepath.ToSlash(relPath))); err != nil {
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

const (
	maxDiffDPMatrix = 4_000_000
	maxDiffMyersD   = 1024
)

type lineOp struct {
	equal        bool
	bStart, bEnd int
	newLines     []string
}

// diffLineOps computes line edits transforming base -> target while bounding memory:
//  1. Trims common prefix and suffix in O(N+M) time and O(1) space.
//  2. Uses exact flat-array LCS DP when len(midBase)*len(midTarget) <= 4,000,000.
//  3. For larger diffs, recursively splits on Patience unique-line LIS anchors.
//  4. If a sub-region still exceeds the DP cap with no unique anchors, falls back
//     to bounded-D Myers diff, and finally a single replacement block if hugely divergent.
func diffLineOps(base, target []string) []lineOp {
	ops := diffLineOpsRange(base, target, 0)
	return coalesceLineOps(ops)
}

func diffLineOpsRange(a, b []string, bOff int) []lineOp {
	n, m := len(a), len(b)
	pref := 0
	for pref < n && pref < m && a[pref] == b[pref] {
		pref++
	}
	suf := 0
	for suf < n-pref && suf < m-pref && a[n-1-suf] == b[m-1-suf] {
		suf++
	}

	var ops []lineOp
	if pref > 0 {
		ops = append(ops, lineOp{equal: true, bStart: bOff, bEnd: bOff + pref})
	}

	midA := a[pref : n-suf]
	midB := b[pref : m-suf]
	midOff := bOff + pref

	switch {
	case len(midA) == 0 && len(midB) == 0:
		// Identical slice.
	case len(midA) == 0 || len(midB) == 0:
		ops = append(ops, lineOp{
			equal:    false,
			bStart:   midOff,
			bEnd:     midOff + len(midA),
			newLines: append([]string(nil), midB...),
		})
	case int64(len(midA))*int64(len(midB)) <= maxDiffDPMatrix:
		ops = append(ops, diffLineOpsDP(midA, midB, midOff)...)
	default:
		anchors := findPatienceAnchors(midA, midB)
		if len(anchors) > 0 {
			prevA, prevB := 0, 0
			for _, anc := range anchors {
				if anc.a > prevA || anc.b > prevB {
					ops = append(ops, diffLineOpsRange(midA[prevA:anc.a], midB[prevB:anc.b], midOff+prevA)...)
				}
				ops = append(ops, lineOp{equal: true, bStart: midOff + anc.a, bEnd: midOff + anc.a + 1})
				prevA = anc.a + 1
				prevB = anc.b + 1
			}
			if prevA < len(midA) || prevB < len(midB) {
				ops = append(ops, diffLineOpsRange(midA[prevA:], midB[prevB:], midOff+prevA)...)
			}
		} else if myersOps, ok := diffLineOpsMyers(midA, midB, midOff, maxDiffMyersD); ok {
			ops = append(ops, myersOps...)
		} else {
			// Extremely large, massively divergent region with no unique anchors:
			// emit a single replacement block rather than OOMing or stalling.
			ops = append(ops, lineOp{
				equal:    false,
				bStart:   midOff,
				bEnd:     midOff + len(midA),
				newLines: append([]string(nil), midB...),
			})
		}
	}

	if suf > 0 {
		ops = append(ops, lineOp{equal: true, bStart: bOff + n - suf, bEnd: bOff + n})
	}
	return ops
}

// diffLineOpsDP computes exact LCS line edits using a single flat int32 table.
func diffLineOpsDP(a, b []string, bOff int) []lineOp {
	n, m := len(a), len(b)
	stride := m + 1
	dp := make([]int32, (n+1)*stride)
	for i := n - 1; i >= 0; i-- {
		row := i * stride
		nextRow := (i + 1) * stride
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[row+j] = dp[nextRow+j+1] + 1
			} else if dp[nextRow+j] >= dp[row+j+1] {
				dp[row+j] = dp[nextRow+j]
			} else {
				dp[row+j] = dp[row+j+1]
			}
		}
	}

	var ops []lineOp
	i, j := 0, 0
	for i < n || j < m {
		if i < n && j < m && a[i] == b[j] {
			eqStart := i
			for i < n && j < m && a[i] == b[j] {
				i++
				j++
			}
			ops = append(ops, lineOp{equal: true, bStart: bOff + eqStart, bEnd: bOff + i})
			continue
		}
		bStart := i
		var added []string
		for i < n || j < m {
			if i < n && j < m && a[i] == b[j] {
				break
			}
			if i < n && (j == m || dp[(i+1)*stride+j] >= dp[i*stride+j+1]) {
				i++
			} else {
				added = append(added, b[j])
				j++
			}
		}
		ops = append(ops, lineOp{equal: false, bStart: bOff + bStart, bEnd: bOff + i, newLines: added})
	}
	return ops
}

type anchorPair struct {
	a, b int
}

// findPatienceAnchors returns the Longest Increasing Subsequence (by target index)
// of lines that appear exactly once in a and exactly once in b.
func findPatienceAnchors(a, b []string) []anchorPair {
	aCount := make(map[string]int, len(a))
	for _, s := range a {
		aCount[s]++
	}
	bCount := make(map[string]int, len(b))
	bPos := make(map[string]int, len(b))
	for j, s := range b {
		bCount[s]++
		if bCount[s] == 1 {
			bPos[s] = j
		}
	}

	var matches []anchorPair
	for i, s := range a {
		if aCount[s] == 1 && bCount[s] == 1 {
			matches = append(matches, anchorPair{a: i, b: bPos[s]})
		}
	}
	if len(matches) <= 1 {
		return matches
	}

	// O(K log K) Patience LIS on matches[k].b.
	tails := make([]int, 0, len(matches))
	prev := make([]int, len(matches))
	for i := range matches {
		prev[i] = -1
		targetB := matches[i].b
		lo, hi := 0, len(tails)
		for lo < hi {
			mid := lo + (hi-lo)/2
			if matches[tails[mid]].b < targetB {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		if lo > 0 {
			prev[i] = tails[lo-1]
		}
		if lo == len(tails) {
			tails = append(tails, i)
		} else {
			tails[lo] = i
		}
	}

	lisLen := len(tails)
	out := make([]anchorPair, lisLen)
	cur := tails[lisLen-1]
	for k := lisLen - 1; k >= 0; k-- {
		out[k] = matches[cur]
		cur = prev[cur]
	}
	return out
}

// diffLineOpsMyers runs Myers O((N+M)D) diff bounded to edit distance <= limitD.
func diffLineOpsMyers(a, b []string, bOff int, limitD int) ([]lineOp, bool) {
	n, m := len(a), len(b)
	maxD := limitD
	if n+m < maxD {
		maxD = n + m
	}
	off := maxD
	v := make([]int32, 2*maxD+1)
	trace := make([][]int32, 0, min(maxD+1, 256))

	foundD := -1
	for d := 0; d <= maxD; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if d == 0 {
				x = 0
			} else if k == -d || (k != d && v[k-1+off] < v[k+1+off]) {
				x = int(v[k+1+off])
			} else {
				x = int(v[k-1+off]) + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[k+off] = int32(x)
			if x >= n && y >= m {
				foundD = d
			}
		}
		band := make([]int32, 2*d+1)
		copy(band, v[off-d:off+d+1])
		trace = append(trace, band)
		if foundD >= 0 {
			break
		}
	}
	if foundD < 0 {
		return nil, false
	}

	const (
		stepEq  = 0
		stepDel = 1
		stepIns = 2
	)
	type editStep struct {
		kind uint8
		aIdx int
		bIdx int
	}
	var revSteps []editStep
	x, y := n, m
	for d := foundD; d > 0; d-- {
		prev := trace[d-1]
		prevOff := d - 1
		k := x - y
		var prevK int
		if k == -d || (k != d && prev[(k-1)+prevOff] < prev[(k+1)+prevOff]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := int(prev[prevK+prevOff])
		prevY := prevX - prevK

		for x > prevX && y > prevY {
			x--
			y--
			revSteps = append(revSteps, editStep{kind: stepEq, aIdx: x, bIdx: y})
		}
		if x > prevX {
			x--
			revSteps = append(revSteps, editStep{kind: stepDel, aIdx: x})
		} else if y > prevY {
			y--
			revSteps = append(revSteps, editStep{kind: stepIns, bIdx: y})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		revSteps = append(revSteps, editStep{kind: stepEq, aIdx: x, bIdx: y})
	}

	var ops []lineOp
	for idx := len(revSteps) - 1; idx >= 0; {
		st := revSteps[idx]
		if st.kind == stepEq {
			eqStart := st.aIdx
			eqEnd := st.aIdx + 1
			idx--
			for idx >= 0 && revSteps[idx].kind == stepEq {
				eqEnd = revSteps[idx].aIdx + 1
				idx--
			}
			ops = append(ops, lineOp{equal: true, bStart: bOff + eqStart, bEnd: bOff + eqEnd})
			continue
		}
		var bStart, bEnd int
		hasBase := false
		var added []string
		for idx >= 0 && revSteps[idx].kind != stepEq {
			cur := revSteps[idx]
			if cur.kind == stepDel {
				if !hasBase {
					bStart = cur.aIdx
					hasBase = true
				}
				bEnd = cur.aIdx + 1
			} else {
				added = append(added, b[cur.bIdx])
			}
			idx--
		}
		if !hasBase {
			// Pure insertion: find base offset from previous op or 0.
			if len(ops) > 0 {
				bStart = ops[len(ops)-1].bEnd - bOff
			} else {
				bStart = 0
			}
			bEnd = bStart
		}
		ops = append(ops, lineOp{equal: false, bStart: bOff + bStart, bEnd: bOff + bEnd, newLines: added})
	}
	return ops, true
}

func coalesceLineOps(ops []lineOp) []lineOp {
	if len(ops) <= 1 {
		return ops
	}
	out := make([]lineOp, 0, len(ops))
	for _, op := range ops {
		if len(out) == 0 {
			out = append(out, op)
			continue
		}
		last := &out[len(out)-1]
		if last.equal && op.equal && last.bEnd == op.bStart {
			last.bEnd = op.bEnd
			continue
		}
		if !last.equal && !op.equal && last.bEnd == op.bStart {
			last.bEnd = op.bEnd
			last.newLines = append(last.newLines, op.newLines...)
			continue
		}
		out = append(out, op)
	}
	return out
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
