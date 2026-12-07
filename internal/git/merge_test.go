package git

import (
	"fmt"
	"strings"
	"testing"
)

func TestBuildThreeWayMerge_IdenticalEditsNoDataLoss(t *testing.T) {
	t.Run("only identical edit preserves edit when Hunks is empty", func(t *testing.T) {
		base := "line1\nold2\nline3\n"
		ours := "line1\nnew2a\nnew2b\nline3\n"
		theirs := "line1\nnew2a\nnew2b\nline3\n"

		mf := BuildThreeWayMerge("f.go", "main", "feat", base, ours, theirs)
		if len(mf.Hunks) != 0 {
			t.Fatalf("expected 0 hunks for identical edits, got %d: %+v", len(mf.Hunks), mf.Hunks)
		}
		got := mf.RenderResult()
		if got != ours {
			t.Fatalf("data loss on identical edit!\nwant:\n%q\ngot:\n%q", ours, got)
		}
	})

	t.Run("identical edit before, between, and after real conflicts", func(t *testing.T) {
		base := strings.Join([]string{
			"hdr",
			"same_before_old",
			"mid1",
			"conflict1_base",
			"mid2",
			"same_mid_old",
			"mid3",
			"conflict2_base",
			"mid4",
			"same_after_old",
			"ftr",
		}, "\n") + "\n"
		ours := strings.Join([]string{
			"hdr",
			"same_before_new",
			"mid1",
			"conflict1_ours",
			"mid2",
			"same_mid_new",
			"mid3",
			"conflict2_ours",
			"mid4",
			"same_after_new",
			"ftr",
		}, "\n") + "\n"
		theirs := strings.Join([]string{
			"hdr",
			"same_before_new",
			"mid1",
			"conflict1_theirs",
			"mid2",
			"same_mid_new",
			"mid3",
			"conflict2_theirs",
			"mid4",
			"same_after_new",
			"ftr",
		}, "\n") + "\n"

		mf := BuildThreeWayMerge("f.go", "main", "feat", base, ours, theirs)
		if len(mf.Hunks) != 2 {
			t.Fatalf("expected 2 conflict hunks, got %d: %+v", len(mf.Hunks), mf.Hunks)
		}
		// Accept left for hunk 0 and right for hunk 1.
		mf.Hunks[0].ResultLines = append([]string(nil), mf.Hunks[0].Left...)
		mf.Hunks[1].ResultLines = append([]string(nil), mf.Hunks[1].Right...)

		got := mf.RenderResult()
		want := strings.Join([]string{
			"hdr",
			"same_before_new",
			"mid1",
			"conflict1_ours",
			"mid2",
			"same_mid_new",
			"mid3",
			"conflict2_theirs",
			"mid4",
			"same_after_new",
			"ftr",
		}, "\n") + "\n"
		if got != want {
			t.Fatalf("merged output mismatch!\nwant:\n%s\ngot:\n%s", want, got)
		}
	})

	t.Run("identical deletion of all lines yields empty result", func(t *testing.T) {
		base := "a\nb\n"
		mf := BuildThreeWayMerge("f.go", "main", "feat", base, "", "")
		if len(mf.Hunks) != 0 {
			t.Fatalf("expected 0 hunks, got %d", len(mf.Hunks))
		}
		if got := mf.RenderResult(); got != "" {
			t.Fatalf("expected empty result, got %q", got)
		}
	})
}

func TestBuildThreeWayMerge_NonOverlappingEdits(t *testing.T) {
	base := "a\nb\nc\nd\ne\nf\n"
	ours := "a\nB_OURS\nc\nd\ne\nf\n"
	theirs := "a\nb\nc\nd\nE_THEIRS\nf\n"

	mf := BuildThreeWayMerge("f.go", "main", "feat", base, ours, theirs)
	if len(mf.Hunks) != 2 {
		t.Fatalf("expected 2 non-overlapping hunks, got %d: %+v", len(mf.Hunks), mf.Hunks)
	}
	if mf.Hunks[0].IsConflict() || !mf.Hunks[0].IsSimplePending() || mf.Hunks[0].Kind != "left_mod" {
		t.Fatalf("unexpected hunk 0: %+v", mf.Hunks[0])
	}
	if mf.Hunks[1].IsConflict() || !mf.Hunks[1].IsSimplePending() || mf.Hunks[1].Kind != "right_mod" {
		t.Fatalf("unexpected hunk 1: %+v", mf.Hunks[1])
	}

	mf.Hunks[0].ResultLines = append([]string(nil), mf.Hunks[0].Left...)
	mf.Hunks[1].ResultLines = append([]string(nil), mf.Hunks[1].Right...)

	want := "a\nB_OURS\nc\nd\nE_THEIRS\nf\n"
	if got := mf.RenderResult(); got != want {
		t.Fatalf("want %q, got %q", want, got)
	}
}

func TestBuildThreeWayMerge_ConflictingAndAsymmetricOverlap(t *testing.T) {
	// Left replaces lines [1..4) with ["LEFT_ALL"], while Right only replaces line [2..3) with ["RIGHT_MID"].
	// Right chunk must preserve base[1] and base[3] around "RIGHT_MID"!
	base := "l0\nl1\nl2\nl3\nl4\n"
	ours := "l0\nLEFT_ALL\nl4\n"
	theirs := "l0\nl1\nRIGHT_MID\nl3\nl4\n"

	mf := BuildThreeWayMerge("f.go", "main", "feat", base, ours, theirs)
	if len(mf.Hunks) != 1 {
		t.Fatalf("expected 1 conflict hunk, got %d: %+v", len(mf.Hunks), mf.Hunks)
	}
	h := mf.Hunks[0]
	if !h.IsConflict() || h.Kind != "conflict" {
		t.Fatalf("expected conflict hunk, got %+v", h)
	}
	wantLeft := []string{"LEFT_ALL"}
	wantRight := []string{"l1", "RIGHT_MID", "l3"}
	if !slicesEqualStr(h.Left, wantLeft) {
		t.Fatalf("left mismatch: want %v, got %v", wantLeft, h.Left)
	}
	if !slicesEqualStr(h.Right, wantRight) {
		t.Fatalf("right mismatch (lost surrounding lines in asymmetric overlap): want %v, got %v", wantRight, h.Right)
	}
}

func TestBuildThreeWayMerge_LargeFilesNoOOM(t *testing.T) {
	t.Run("10k unique lines with spread edits (Patience fallback)", func(t *testing.T) {
		const n = 10000 // n*n = 100,000,000 >> 4,000,000
		baseLines := make([]string, n)
		for i := range baseLines {
			baseLines[i] = fmt.Sprintf("unique_line_%05d", i)
		}
		oursLines := append([]string(nil), baseLines...)
		theirsLines := append([]string(nil), baseLines...)

		// Spread edits across the whole file so prefix/suffix trim alone leaves ~9,980 x 9,980 > 4M.
		oursLines[10] = "ours_edit_top"
		theirsLines[10] = "theirs_edit_top"       // conflict at top
		oursLines[5000] = "identical_mid_edit"    // identical edit in middle
		theirsLines[5000] = "identical_mid_edit"  // must be preserved!
		oursLines[9990] = "ours_edit_bottom"      // left-only edit near bottom

		mf := BuildThreeWayMerge("big.go", "main", "feat",
			strings.Join(baseLines, "\n")+"\n",
			strings.Join(oursLines, "\n")+"\n",
			strings.Join(theirsLines, "\n")+"\n",
		)
		if len(mf.Hunks) != 2 {
			t.Fatalf("expected 2 hunks (1 conflict + 1 left_mod), got %d", len(mf.Hunks))
		}
		if !mf.Hunks[0].IsConflict() {
			t.Fatalf("expected hunk 0 to be conflict, got %+v", mf.Hunks[0])
		}
		if mf.Hunks[1].IsConflict() || mf.Hunks[1].Kind != "left_mod" {
			t.Fatalf("expected hunk 1 to be left_mod, got %+v", mf.Hunks[1])
		}
		mf.Hunks[0].ResultLines = append([]string(nil), mf.Hunks[0].Left...)
		mf.Hunks[1].ResultLines = append([]string(nil), mf.Hunks[1].Left...)
		merged := mf.RenderResult()
		if !strings.Contains(merged, "identical_mid_edit") {
			t.Fatalf("identical_mid_edit was lost in large file merge")
		}
		if !strings.Contains(merged, "ours_edit_top") || !strings.Contains(merged, "ours_edit_bottom") {
			t.Fatalf("expected accepted edits in large file merge")
		}
	})

	t.Run("3k repetitive lines with small edits (Myers fallback)", func(t *testing.T) {
		const n = 3000 // n*n = 9,000,000 > 4,000,000, zero unique lines
		baseLines := make([]string, n)
		for i := range baseLines {
			baseLines[i] = fmt.Sprintf("bucket_%d", i%10)
		}
		oursLines := append([]string(nil), baseLines...)
		theirsLines := append([]string(nil), baseLines...)

		oursLines[5] = "ours_change_1"
		oursLines[2995] = "ours_change_2"
		theirsLines[1500] = "theirs_change_mid"

		mf := BuildThreeWayMerge("rep.txt", "main", "feat",
			strings.Join(baseLines, "\n")+"\n",
			strings.Join(oursLines, "\n")+"\n",
			strings.Join(theirsLines, "\n")+"\n",
		)
		if len(mf.Hunks) != 3 {
			t.Fatalf("expected 3 non-overlapping hunks via Myers fallback, got %d", len(mf.Hunks))
		}
		for i := range mf.Hunks {
			if mf.Hunks[i].IsConflict() {
				t.Fatalf("expected no conflicts, hunk %d is conflict", i)
			}
			if mf.Hunks[i].LeftState == SidePending {
				mf.Hunks[i].ResultLines = append([]string(nil), mf.Hunks[i].Left...)
			} else {
				mf.Hunks[i].ResultLines = append([]string(nil), mf.Hunks[i].Right...)
			}
		}
		merged := mf.RenderResult()
		for _, want := range []string{"ours_change_1", "ours_change_2", "theirs_change_mid"} {
			if !strings.Contains(merged, want) {
				t.Fatalf("missing %q in merged repetitive file", want)
			}
		}
	})

	t.Run("2.5k completely rewritten repetitive lines (graceful coarse fallback)", func(t *testing.T) {
		const n = 2500 // n*n = 6,250,000 > 4,000,000, D > maxDiffMyersD
		baseLines := make([]string, n)
		oursLines := make([]string, n)
		theirsLines := make([]string, n)
		for i := range baseLines {
			baseLines[i] = "A"
			oursLines[i] = "B"
			theirsLines[i] = "C"
		}
		mf := BuildThreeWayMerge("rewritten.txt", "main", "feat",
			strings.Join(baseLines, "\n")+"\n",
			strings.Join(oursLines, "\n")+"\n",
			strings.Join(theirsLines, "\n")+"\n",
		)
		if len(mf.Hunks) != 1 || !mf.Hunks[0].IsConflict() {
			t.Fatalf("expected 1 fallback conflict hunk, got %d", len(mf.Hunks))
		}
		if len(mf.Hunks[0].Left) != n || len(mf.Hunks[0].Right) != n {
			t.Fatalf("unexpected chunk lengths: left=%d right=%d", len(mf.Hunks[0].Left), len(mf.Hunks[0].Right))
		}
	})
}
