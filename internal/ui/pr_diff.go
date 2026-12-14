package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"gode/internal/git"
	"gode/internal/keymap"
	"gode/internal/pr"
	"gode/internal/theme"
)

// Persistent heap-allocated reply draft buffers keyed by (*prTab, threadID)
// so MyGo ui.TextInput ALWAYS binds to a stable heap *string rather than a
// stack local or non-addressable map value, while staying synchronized with
// pt.ReplyDrafts (including automatic clearing when replyPRThread deletes the
// map entry after a successful reply).
type prReplyDraftBuf struct {
	text        string
	lastSynced  string
	hadMapEntry bool
}

var (
	prReplyBufMu sync.Mutex
	prReplyBufs  = make(map[*prTab]map[string]*prReplyDraftBuf)
)

func (a *App) prReplyDraftPtr(pt *prTab, threadID string) *string {
	prReplyBufMu.Lock()
	defer prReplyBufMu.Unlock()

	if pt.ReplyDrafts == nil {
		pt.ReplyDrafts = make(map[string]string)
	}
	// Periodically prune buffers belonging to closed PR tabs.
	if len(prReplyBufs) > len(a.pr.tabs)+4 {
		alive := make(map[*prTab]struct{}, len(a.pr.tabs)+1)
		for _, t := range a.pr.tabs {
			alive[t] = struct{}{}
		}
		alive[pt] = struct{}{}
		for k := range prReplyBufs {
			if _, ok := alive[k]; !ok {
				delete(prReplyBufs, k)
			}
		}
	}

	m := prReplyBufs[pt]
	if m == nil {
		m = make(map[string]*prReplyDraftBuf)
		prReplyBufs[pt] = m
	}
	mapVal, inMap := pt.ReplyDrafts[threadID]
	buf, ok := m[threadID]
	if !ok {
		buf = &prReplyDraftBuf{
			text:        mapVal,
			lastSynced:  mapVal,
			hadMapEntry: inMap,
		}
		m[threadID] = buf
		return &buf.text
	}

	switch {
	case buf.text != buf.lastSynced:
		// User edited the bound TextInput since last frame -> push to pt.ReplyDrafts.
		pt.ReplyDrafts[threadID] = buf.text
		buf.lastSynced = buf.text
		buf.hadMapEntry = true
	case buf.hadMapEntry && !inMap:
		// replyPRThread cleared pt.ReplyDrafts[threadID] after successful submit -> clear input.
		buf.text = ""
		buf.lastSynced = ""
		buf.hadMapEntry = false
	case inMap && mapVal != buf.lastSynced:
		// External update to pt.ReplyDrafts (e.g. from tests) -> pull into input.
		buf.text = mapVal
		buf.lastSynced = mapVal
		buf.hadMapEntry = true
	}
	return &buf.text
}

func (a *App) syncPRReplyDraftToTab(pt *prTab, threadID string) {
	prReplyBufMu.Lock()
	defer prReplyBufMu.Unlock()
	if pt == nil {
		return
	}
	if pt.ReplyDrafts == nil {
		pt.ReplyDrafts = make(map[string]string)
	}
	if m := prReplyBufs[pt]; m != nil {
		if buf := m[threadID]; buf != nil {
			pt.ReplyDrafts[threadID] = buf.text
			buf.lastSynced = buf.text
			buf.hadMapEntry = true
		}
	}
}

func (a *App) reconcilePRReplyDraftAfterSubmit(pt *prTab, threadID string) {
	prReplyBufMu.Lock()
	defer prReplyBufMu.Unlock()
	if pt == nil {
		return
	}
	if _, stillExists := pt.ReplyDrafts[threadID]; !stillExists {
		if m := prReplyBufs[pt]; m != nil {
			if buf := m[threadID]; buf != nil {
				buf.text = ""
				buf.lastSynced = ""
				buf.hadMapEntry = false
			}
		}
	}
}

// ==================== PR FILES DIFF VIEW ====================

type prThreadAnchor struct {
	side string // "LEFT" or "RIGHT"
	line int
}

type prSplitDiffRow struct {
	leftNum     int
	leftLine    *git.DiffLine
	leftKind    string // "", "del", "mod"
	rightNum    int
	rightLine   *git.DiffLine
	rightKind   string // "", "add", "mod"
	ribbonKind  string // "", "add", "del", "mod"
	ribbonFirst bool
	ribbonLast  bool
	pairedMod   bool // true when both left & right exist in a modified hunk (enables word-diff highlight)
}

type prUnifiedDiffRow struct {
	oldNum      int
	newNum      int
	line        git.DiffLine
	kind        string // "", "add", "del"
	side        string // "LEFT" or "RIGHT"
	commentLine int
	pairedMod   bool
}

// prFilesDiffView renders the syntax-highlighted Split/Unified PR diff with
// subtle Bezier connectors, inline anchored review threads, GitHub suggestion
// blocks with one-click local apply, and the inline new-comment composer.
func (a *App) prFilesDiffView(c *ui.Context, p theme.Palette, pt *prTab) {
	if pt == nil {
		return
	}
	ensurePRTabMaps(pt)

	if len(pt.Files) == 0 {
		ui.Column(c.Key("pr-diff-empty:" + pt.Key)).Grow(1).FillWidth().Center().Gap(8).Padding(24).Children(func() {
			theme.DrawIcon(c, theme.IconDiff, 22, p.TextDim)
			ui.Text(c, a.tr("此 PR 没有文本文件变更", "No text file changes in this Pull Request")).
				FontSize(13).TextColor(p.TextMuted)
		})
		return
	}

	if pt.ActiveFileIdx < 0 {
		pt.ActiveFileIdx = 0
	}
	if pt.ActiveFileIdx >= len(pt.Files) {
		pt.ActiveFileIdx = len(pt.Files) - 1
	}

	f := pt.Files[pt.ActiveFileIdx]
	normPath := filepath.ToSlash(f.RelPath)
	viewed := pt.ViewedFiles[f.RelPath]
	monoFam := a.prMonoFamily()

	// Allow Escape to dismiss inline comment composer cleanly.
	if pt.Composer != nil && !a.hasPRModalOpen() && c.Shortcut(0, ui.KeyEscape) {
		pt.Composer = nil
	}

	ui.Column(c.Key("pr-diff-root:" + pt.Key)).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
		// 1. Sticky File Header Bar (34px)
		ui.Row(c.Key("pr-diff-hdr:"+pt.Key)).FillWidth().Height(34).Shrink(0).
			Padding(0, 14).Gap(8).AlignItems(ui.Center).
			Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			theme.DrawIcon(c, theme.IconFile, 13, p.Accent)

			dispPath := f.RelPath
			if f.OldPath != "" && f.OldPath != f.RelPath {
				dispPath = f.OldPath + " → " + f.RelPath
			}
			ui.Text(c, dispPath).Font(monoFam).FontSize(11.5).Bold().TextColor(p.Text).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(dispPath)

			// +add -del stats
			ui.Row(c).Shrink(0).Gap(5).AlignItems(ui.Center).Children(func() {
				if f.Added > 0 {
					ui.Textf(c, "+%d", f.Added).Font(monoFam).FontSize(11).Bold().TextColor(p.GitAdd).SingleLine()
				}
				if f.Deleted > 0 {
					ui.Textf(c, "-%d", f.Deleted).Font(monoFam).FontSize(11).Bold().TextColor(p.GitDel).SingleLine()
				}
			})

			// Diff source badge
			switch {
			case pt.LocalDiffLoading:
				ui.Row(c.Key("pr-diff-src-load:"+pt.Key)).Height(20).Padding(0, 7).Gap(5).Shrink(0).
					AlignItems(ui.Center).Radius(4).Background(p.Hover).Children(func() {
					wincSpinner(c, 10, p.Accent)
					ui.Text(c, a.tr("同步本地 Diff…", "Syncing local diff…")).FontSize(10).TextColor(p.TextMuted).SingleLine()
				})
			case pt.LocalDiffReady:
				ui.Row(c.Key("pr-diff-src-local:"+pt.Key)).Height(20).Padding(0, 7).Shrink(0).Center().
					Radius(4).Background(p.GitAdd.Alpha(0.13)).BorderWidth(1).BorderColor(p.GitAdd.Alpha(0.32)).Children(func() {
					ui.Text(c, a.tr("本地三点 Diff", "Local 3-dot Diff")).FontSize(10).Bold().TextColor(p.GitAdd).SingleLine()
				})
			default:
				ui.Row(c.Key("pr-diff-src-api:"+pt.Key)).Height(20).Padding(0, 7).Shrink(0).Center().
					Radius(4).Background(p.Hover).BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Text(c, "API Patch").FontSize(10).TextColor(p.TextDim).SingleLine()
				})
			}

			// Split | Unified 2-pill toggle
			wincModeSeg(c, p, "pr-diff-mode:"+pt.Key, &pt.DiffMode, a.tr("分栏", "Split"), a.tr("统一", "Unified"))

			// Viewed ✓ / Mark viewed (v) toggle button
			vBtn := ui.Row(c.Key("pr-diff-viewed:"+pt.Key+":"+normPath)).Height(24).Padding(0, 9).Shrink(0).
				Center().Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
				BorderWidth(1).Transition(theme.HoverTransition()).
				Tooltip(a.tr("标记此文件已审阅 (快捷键 v)", "Mark file as viewed (shortcut v)"))
			if viewed {
				vBtn.Background(p.GitAdd.Alpha(0.16)).BorderColor(p.GitAdd.Alpha(0.45))
				if vBtn.Hovered() {
					vBtn.Background(p.GitAdd.Alpha(0.24))
				}
			} else {
				vBtn.Background(p.Hover).BorderColor(p.Border)
				if vBtn.Hovered() {
					vBtn.Background(p.CurrentFile)
				}
			}
			vBtn.Children(func() {
				if viewed {
					ui.Text(c, a.tr("已审阅 ✓", "Viewed ✓")).FontSize(11).Bold().TextColor(p.GitAdd).SingleLine()
				} else {
					ui.Text(c, a.tr("标记已审阅 (v)", "Mark viewed (v)")).FontSize(11).TextColor(p.TextMuted).SingleLine()
				}
			})
			if vBtn.Clicked() {
				pt.ViewedFiles[f.RelPath] = !viewed
			}

			// Quick prev/next file arrows (↑ / ↓)
			ui.Row(c.Key("pr-diff-nav:" + pt.Key)).Shrink(0).Gap(3).AlignItems(ui.Center).Children(func() {
				ui.Textf(c, "%d/%d", pt.ActiveFileIdx+1, len(pt.Files)).
					Font(monoFam).FontSize(10.5).TextColor(p.TextDim).SingleLine()
				canPrev := pt.ActiveFileIdx > 0
				prevBtn := ui.Row(c.Key("pr-diff-prev:" + pt.Key)).Width(22).Height(22).Center().
					Radius(theme.RadiusRow).BorderWidth(1).BorderColor(p.Border).
					Transition(theme.HoverTransition()).Tooltip(a.tr("上一个文件 (k)", "Previous file (k)"))
				if canPrev {
					prevBtn.Cursor(ui.CursorPointer)
					if prevBtn.Hovered() {
						prevBtn.Background(p.Hover)
					}
				}
				prevBtn.Children(func() {
					col := p.TextDim
					if canPrev {
						col = p.Text
					}
					ui.Text(c, "↑").FontSize(11.5).Bold().TextColor(col)
				})
				if canPrev && prevBtn.Clicked() {
					pt.ActiveFileIdx--
					pt.FocusLine = 0
					pt.DiffScroll = ui.ScrollState{}
				}

				canNext := pt.ActiveFileIdx+1 < len(pt.Files)
				nextBtn := ui.Row(c.Key("pr-diff-next:" + pt.Key)).Width(22).Height(22).Center().
					Radius(theme.RadiusRow).BorderWidth(1).BorderColor(p.Border).
					Transition(theme.HoverTransition()).Tooltip(a.tr("下一个文件 (j)", "Next file (j)"))
				if canNext {
					nextBtn.Cursor(ui.CursorPointer)
					if nextBtn.Hovered() {
						nextBtn.Background(p.Hover)
					}
				}
				nextBtn.Children(func() {
					col := p.TextDim
					if canNext {
						col = p.Text
					}
					ui.Text(c, "↓").FontSize(11.5).Bold().TextColor(col)
				})
				if canNext && nextBtn.Clicked() {
					pt.ActiveFileIdx++
					pt.FocusLine = 0
					pt.DiffScroll = ui.ScrollState{}
				}
			})
		})

		// 2. Scrollable Syntax-Highlighted Diff Body
		ui.Scroll(c.Key("pr-diff-scroll:" + pt.Key)).Grow(1).MinHeight(0).FillWidth().Clip().
			TrackScroll(&pt.DiffScroll).Background(p.CardBg).Children(func() {
			if f.Binary {
				ui.Column(c).FillWidth().Center().Padding(40, 24).Gap(6).Children(func() {
					theme.DrawIcon(c, theme.IconFile, 22, p.TextDim)
					ui.Text(c, a.tr("此文件为二进制文件，暂不显示文本 Diff。", "Binary file — text diff is not displayed.")).
						FontSize(12.5).TextColor(p.TextMuted)
				})
				return
			}

			// Index review threads for this file by (side, line).
			threadByAnchor := make(map[prThreadAnchor][]pr.ReviewThread)
			var fileThreads []pr.ReviewThread
			if pt.Detail != nil {
				for _, th := range pt.Detail.Threads {
					if filepath.ToSlash(th.Path) != normPath {
						continue
					}
					fileThreads = append(fileThreads, th)
					ln := prThreadAnchorLine(th)
					if ln > 0 {
						anc := prThreadAnchor{side: normalizePRSide(th.Side), line: ln}
						threadByAnchor[anc] = append(threadByAnchor[anc], th)
					}
				}
			}
			renderedThreadIDs := make(map[string]bool, len(fileThreads))
			composerRendered := false

			if len(f.Hunks) == 0 {
				ui.Column(c).FillWidth().Padding(24).Gap(12).Children(func() {
					ui.Text(c, a.tr("此文件无文本行改动（如纯重命名或文件权限变更）。", "No line-level changes (e.g. pure rename or file mode change).")).
						FontSize(12.5).TextColor(p.TextMuted)
					for ti, th := range fileThreads {
						a.renderPRInlineThread(c, p, pt, th, "", "", nil, fmt.Sprintf("pr-df-nof-th:%s:%d:%s", pt.Key, ti, th.ID))
					}
				})
				return
			}

			langName, tok := tokenizerForPath(f.RelPath)
			codeFont := a.diffCodeFont()

			openComposer := func(side string, line int, orig string) {
				if line <= 0 {
					return
				}
				pt.Composer = &prInlineComposer{
					FilePath: normPath,
					Line:     line,
					Side:     side,
					OrigLine: orig,
				}
			}

			renderAnchorWidgets := func(side string, line int, origLine, keyPrefix string) {
				if line <= 0 {
					return
				}
				anc := prThreadAnchor{side: side, line: line}
				if ths := threadByAnchor[anc]; len(ths) > 0 {
					for ti, th := range ths {
						if renderedThreadIDs[th.ID] {
							continue
						}
						renderedThreadIDs[th.ID] = true
						a.renderPRInlineThread(c, p, pt, th, origLine, langName, tok, fmt.Sprintf("%s:th:%s:%d", keyPrefix, th.ID, ti))
					}
				}
				if !composerRendered && pt.Composer != nil &&
					filepath.ToSlash(pt.Composer.FilePath) == normPath &&
					normalizePRSide(pt.Composer.Side) == side &&
					pt.Composer.Line == line {
					composerRendered = true
					a.renderPRInlineComposer(c, p, pt, keyPrefix+":comp")
				}
			}

			ui.Column(c.Key("pr-diff-hunks:"+pt.Key+":"+normPath)).FillWidth().Padding(0, 0, 28, 0).Children(func() {
				for hi, h := range f.Hunks {
					hunkHeader := strings.TrimSpace(h.Header)
					if hunkHeader == "" {
						hunkHeader = fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldCount, h.NewStart, h.NewCount)
					}

					// Compact hunk header strip
					ui.Row(c.Key(fmt.Sprintf("pr-hunk-hdr:%s:%s:%d", pt.Key, normPath, hi))).
						FillWidth().Height(24).Padding(0, 12).AlignItems(ui.Center).
						Background(p.GroupBg).BorderWidth(1, 0, 1, 0).BorderColor(p.Border).Children(func() {
						ui.Text(c, hunkHeader).Font(monoFam).FontSize(10.5).TextColor(p.TextDim).
							SingleLine().Ellipsis("…")
					})

					if pt.DiffMode == 0 {
						// SPLIT MODE
						rows := buildPRSplitRows(h)
						for ri, row := range rows {
							rowKey := fmt.Sprintf("pr-sr:%s:%s:%d:%d", pt.Key, normPath, hi, ri)
							a.renderPRSplitDiffRow(c, p, pt, row, normPath, langName, tok, codeFont, rowKey, openComposer)

							leftOrig := ""
							if row.leftLine != nil {
								leftOrig = row.leftLine.Text
							}
							rightOrig := ""
							if row.rightLine != nil {
								rightOrig = row.rightLine.Text
							}
							renderAnchorWidgets("LEFT", row.leftNum, leftOrig, rowKey+":L")
							renderAnchorWidgets("RIGHT", row.rightNum, rightOrig, rowKey+":R")
						}
					} else {
						// UNIFIED MODE
						rows := buildPRUnifiedRows(h)
						for ri, row := range rows {
							rowKey := fmt.Sprintf("pr-ur:%s:%s:%d:%d", pt.Key, normPath, hi, ri)
							a.renderPRUnifiedDiffRow(c, p, pt, row, normPath, langName, tok, codeFont, rowKey, openComposer)

							if row.kind == "" {
								// Context line: check both LEFT (oldNum) and RIGHT (newNum) anchors.
								renderAnchorWidgets("LEFT", row.oldNum, row.line.Text, rowKey+":L")
								renderAnchorWidgets("RIGHT", row.newNum, row.line.Text, rowKey+":R")
							} else {
								renderAnchorWidgets(row.side, row.commentLine, row.line.Text, rowKey+":A")
							}
						}
					}
				}

				// Fallback: render any unmatched/outdated file threads so no comment is ever hidden.
				var unmatched []pr.ReviewThread
				for _, th := range fileThreads {
					if !renderedThreadIDs[th.ID] {
						unmatched = append(unmatched, th)
					}
				}
				if len(unmatched) > 0 {
					ui.Column(c.Key("pr-diff-unmatched:"+pt.Key+":"+normPath)).FillWidth().Padding(12, 16).Gap(8).
						BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
						ui.Textf(c, a.tr("其他文件级 / 过期行评论 (%d)", "Other / Outdated File Comments (%d)"), len(unmatched)).
							FontSize(11.5).Bold().TextColor(p.TextMuted)
						for uiIdx, th := range unmatched {
							a.renderPRInlineThread(c, p, pt, th, "", langName, tok, fmt.Sprintf("pr-df-unm:%s:%s:%d", pt.Key, th.ID, uiIdx))
						}
					})
				}
			})
		})
	})
}

func buildPRSplitRows(h git.DiffHunk) []prSplitDiffRow {
	total := len(h.CtxBefore) + max(len(h.LeftLines), len(h.RightLines)) + len(h.CtxAfter)
	rows := make([]prSplitDiffRow, 0, total)

	oldBeforeStart := max(1, h.OldStart-len(h.CtxBefore))
	newBeforeStart := max(1, h.NewStart-len(h.CtxBefore))
	for ci := range h.CtxBefore {
		cl := &h.CtxBefore[ci]
		newNum := cl.Num
		if newNum <= 0 {
			newNum = newBeforeStart + ci
		}
		rows = append(rows, prSplitDiffRow{
			leftNum:   oldBeforeStart + ci,
			leftLine:  cl,
			rightNum:  newNum,
			rightLine: cl,
		})
	}

	nPairs := max(len(h.LeftLines), len(h.RightLines))
	for pi := 0; pi < nPairs; pi++ {
		var r prSplitDiffRow
		r.ribbonKind = h.Kind
		r.ribbonFirst = pi == 0
		r.ribbonLast = pi == nPairs-1
		if pi < len(h.LeftLines) {
			ll := &h.LeftLines[pi]
			r.leftNum = ll.Num
			r.leftLine = ll
			if h.Kind == "mod" {
				r.leftKind = "mod"
			} else {
				r.leftKind = "del"
			}
		}
		if pi < len(h.RightLines) {
			rl := &h.RightLines[pi]
			r.rightNum = rl.Num
			r.rightLine = rl
			if h.Kind == "mod" {
				r.rightKind = "mod"
			} else {
				r.rightKind = "add"
			}
		}
		r.pairedMod = r.leftLine != nil && r.rightLine != nil
		rows = append(rows, r)
	}

	oldAfterStart := h.OldStart + len(h.LeftLines)
	newAfterStart := h.NewStart + len(h.RightLines)
	for ci := range h.CtxAfter {
		cl := &h.CtxAfter[ci]
		newNum := cl.Num
		if newNum <= 0 {
			newNum = newAfterStart + ci
		}
		rows = append(rows, prSplitDiffRow{
			leftNum:   oldAfterStart + ci,
			leftLine:  cl,
			rightNum:  newNum,
			rightLine: cl,
		})
	}
	return rows
}

func buildPRUnifiedRows(h git.DiffHunk) []prUnifiedDiffRow {
	total := len(h.CtxBefore) + len(h.LeftLines) + len(h.RightLines) + len(h.CtxAfter)
	rows := make([]prUnifiedDiffRow, 0, total)

	oldBeforeStart := max(1, h.OldStart-len(h.CtxBefore))
	newBeforeStart := max(1, h.NewStart-len(h.CtxBefore))
	for ci, cl := range h.CtxBefore {
		newNum := cl.Num
		if newNum <= 0 {
			newNum = newBeforeStart + ci
		}
		rows = append(rows, prUnifiedDiffRow{
			oldNum:      oldBeforeStart + ci,
			newNum:      newNum,
			line:        cl,
			side:        "RIGHT",
			commentLine: newNum,
		})
	}
	hasBothSides := len(h.LeftLines) > 0 && len(h.RightLines) > 0
	for _, ll := range h.LeftLines {
		rows = append(rows, prUnifiedDiffRow{
			oldNum:      ll.Num,
			line:        ll,
			kind:        "del",
			side:        "LEFT",
			commentLine: ll.Num,
			pairedMod:   hasBothSides,
		})
	}
	for _, rl := range h.RightLines {
		rows = append(rows, prUnifiedDiffRow{
			newNum:      rl.Num,
			line:        rl,
			kind:        "add",
			side:        "RIGHT",
			commentLine: rl.Num,
			pairedMod:   hasBothSides,
		})
	}
	oldAfterStart := h.OldStart + len(h.LeftLines)
	newAfterStart := h.NewStart + len(h.RightLines)
	for ci, cl := range h.CtxAfter {
		newNum := cl.Num
		if newNum <= 0 {
			newNum = newAfterStart + ci
		}
		rows = append(rows, prUnifiedDiffRow{
			oldNum:      oldAfterStart + ci,
			newNum:      newNum,
			line:        cl,
			side:        "RIGHT",
			commentLine: newNum,
		})
	}
	return rows
}

func (a *App) renderPRSplitDiffRow(
	c *ui.Context,
	p theme.Palette,
	pt *prTab,
	row prSplitDiffRow,
	normPath string,
	langName string,
	tok editor.Tokenizer,
	codeFont ui.Font,
	rowKey string,
	openComposer func(side string, line int, orig string),
) {
	monoFam := a.prMonoFamily()
	focused := pt.FocusLine > 0 && row.rightNum == pt.FocusLine

	ui.Row(c.Key(rowKey)).FillWidth().Height(theme.CodeLineHeight).AlignItems(ui.Stretch).Children(func() {
		// LEFT PANE (Old)
		leftBg := ui.Transparent
		leftWordBg := ui.Transparent
		if row.leftLine == nil {
			leftBg = p.GroupBg.Alpha(0.55)
		} else if row.leftKind != "" {
			leftBg = p.GitDel.Alpha(0.13)
			if row.pairedMod {
				leftWordBg = p.GitDel.Alpha(0.24)
			}
		}
		leftPane := ui.Row(c.Key(rowKey + ":L")).Grow(1).MinWidth(0).FillHeight().
			AlignItems(ui.Center).Background(leftBg).ClipX()
		leftHovered := leftPane.Hovered()
		leftComposerOpen := pt.Composer != nil &&
			filepath.ToSlash(pt.Composer.FilePath) == normPath &&
			normalizePRSide(pt.Composer.Side) == "LEFT" &&
			pt.Composer.Line == row.leftNum && row.leftNum > 0
		leftPane.Children(func() {
			// Hover + comment trigger slot (always mounted for zero layout churn & testability,
			// transparent at rest and vivid accent blue on row/button hover or active composer).
			ui.Row(c).Width(20).Shrink(0).Center().Children(func() {
				if row.leftLine != nil && row.leftNum > 0 {
					tip := fmt.Sprintf(a.tr("在旧版本第 %d 行添加评论", "Comment on old line %d"), row.leftNum)
					addBtn := ui.Row(c.Key(rowKey + ":L+")).Width(16).Height(16).Center().Radius(3).
						Cursor(ui.CursorPointer).Label(tip).Tooltip(tip).
						Transition(theme.HoverTransition())
					vis := leftHovered || leftComposerOpen || addBtn.Hovered()
					fg := ui.Transparent
					if vis {
						fg = p.OnAccent
						if addBtn.Hovered() {
							addBtn.Background(p.Accent)
						} else {
							addBtn.Background(p.AccentFill)
						}
					}
					addBtn.Children(func() {
						ui.Text(c, "+").FontSize(11).Bold().TextColor(fg).SingleLine()
					})
					if addBtn.Clicked() {
						openComposer("LEFT", row.leftNum, row.leftLine.Text)
					}
				}
			})

			// Line number
			ui.Row(c).Width(42).Shrink(0).Padding(0, 6, 0, 0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if row.leftNum > 0 {
					ui.Textf(c, "%d", row.leftNum).Font(monoFam).FontSize(10.5).TextColor(p.Gutter).SingleLine()
				}
			})

			// Sign column
			ui.Row(c).Width(14).Shrink(0).Center().Children(func() {
				if row.leftKind != "" {
					ui.Text(c, "-").Font(monoFam).FontSize(11.5).Bold().TextColor(p.GitDel).SingleLine()
				}
			})

			// Syntax-highlighted code
			ui.Row(c).Grow(1).MinWidth(0).Padding(0, 8, 0, 2).AlignItems(ui.Center).ClipX().Children(func() {
				if row.leftLine != nil {
					var spans []git.WordSpan
					if row.pairedMod {
						spans = row.leftLine.Spans
					}
					renderSyntaxDiffLineNamed(c, p, langName, tok, row.leftLine.Text, spans, leftWordBg, codeFont)
				}
			})
		})

		// CENTER BEZIER RIBBON (18px)
		ui.Box(c.Key(rowKey+":rib")).Width(18).Shrink(0).FillHeight().Background(p.CardBg).
			BorderWidth(0, 1, 0, 1).BorderColor(p.Border.Alpha(0.55)).Children(func() {
			if row.ribbonKind != "" {
				kind := row.ribbonKind
				hasL := row.leftLine != nil
				hasR := row.rightLine != nil
				isFirst := row.ribbonFirst
				isLast := row.ribbonLast
				ui.Box(c.Key(rowKey + ":ribc")).Fill().Draw(func(painter *ui.Painter, r ui.Rect) {
					paintPRRowBezierRibbon(painter, r, kind, hasL, hasR, isFirst, isLast, p)
				})
			}
		})

		// RIGHT PANE (New)
		rightBg := ui.Transparent
		rightWordBg := ui.Transparent
		if row.rightLine == nil {
			rightBg = p.GroupBg.Alpha(0.55)
		} else if row.rightKind != "" {
			rightBg = p.GitAdd.Alpha(0.13)
			if row.pairedMod {
				rightWordBg = p.GitAdd.Alpha(0.24)
			}
		} else if focused {
			rightBg = p.Accent.Alpha(0.13)
		}
		rightPane := ui.Row(c.Key(rowKey + ":R")).Grow(1).MinWidth(0).FillHeight().
			AlignItems(ui.Center).Background(rightBg).ClipX()
		rightHovered := rightPane.Hovered()
		rightComposerOpen := pt.Composer != nil &&
			filepath.ToSlash(pt.Composer.FilePath) == normPath &&
			normalizePRSide(pt.Composer.Side) == "RIGHT" &&
			pt.Composer.Line == row.rightNum && row.rightNum > 0
		rightPane.Children(func() {
			// Hover + accent button for RIGHT side comments
			ui.Row(c).Width(20).Shrink(0).Center().Children(func() {
				if row.rightLine != nil && row.rightNum > 0 {
					tip := fmt.Sprintf(a.tr("在第 %d 行发表行内评论", "Add inline comment on line %d"), row.rightNum)
					addBtn := ui.Row(c.Key(rowKey + ":R+")).Width(16).Height(16).Center().Radius(3).
						Cursor(ui.CursorPointer).Label(tip).Tooltip(tip).
						Transition(theme.HoverTransition())
					vis := rightHovered || rightComposerOpen || addBtn.Hovered()
					fg := ui.Transparent
					if vis {
						fg = p.OnAccent
						if addBtn.Hovered() {
							addBtn.Background(p.Accent)
						} else {
							addBtn.Background(p.AccentFill)
						}
					}
					addBtn.Children(func() {
						ui.Text(c, "+").FontSize(11).Bold().TextColor(fg).SingleLine()
					})
					if addBtn.Clicked() {
						openComposer("RIGHT", row.rightNum, row.rightLine.Text)
					}
				}
			})

			// Line number
			ui.Row(c).Width(42).Shrink(0).Padding(0, 6, 0, 0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if row.rightNum > 0 {
					numCol := p.Gutter
					if focused {
						numCol = p.Accent
					}
					ui.Textf(c, "%d", row.rightNum).Font(monoFam).FontSize(10.5).TextColor(numCol).SingleLine()
				}
			})

			// Sign column
			ui.Row(c).Width(14).Shrink(0).Center().Children(func() {
				if row.rightKind != "" {
					ui.Text(c, "+").Font(monoFam).FontSize(11.5).Bold().TextColor(p.GitAdd).SingleLine()
				}
			})

			// Syntax-highlighted code
			ui.Row(c).Grow(1).MinWidth(0).Padding(0, 8, 0, 2).AlignItems(ui.Center).ClipX().Children(func() {
				if row.rightLine != nil {
					var spans []git.WordSpan
					if row.pairedMod {
						spans = row.rightLine.Spans
					}
					renderSyntaxDiffLineNamed(c, p, langName, tok, row.rightLine.Text, spans, rightWordBg, codeFont)
				}
			})
		})
	})
}

func paintPRRowBezierRibbon(painter *ui.Painter, r ui.Rect, kind string, hasL, hasR, isFirst, isLast bool, p theme.Palette) {
	fill, edge := diffKindColors(kind, p)
	switch kind {
	case "add":
		fill = p.GitAdd.Alpha(0.22)
		edge = p.GitAdd.Alpha(0.52)
	case "del":
		fill = p.GitDel.Alpha(0.22)
		edge = p.GitDel.Alpha(0.52)
	}

	// Single-row pure insertion or deletion: draw one crisp Bezier fan connector.
	if isFirst && isLast && hasL != hasR {
		ly0, ly1 := r.Y, r.Y+r.H
		ry0, ry1 := r.Y, r.Y+r.H
		midY := r.Y + r.H*0.5
		if !hasL && hasR {
			ly0 = midY - 1.5
			ly1 = midY + 1.5
		} else {
			ry0 = midY - 1.5
			ry1 = midY + 1.5
		}
		path := &ui.Path{}
		path.MoveTo(r.X, ly0)
		path.CubeTo(r.X+r.W*0.55, ly0, r.X+r.W*0.45, ry0, r.X+r.W, ry0)
		path.LineTo(r.X+r.W, ry1)
		path.CubeTo(r.X+r.W*0.45, ry1, r.X+r.W*0.55, ly1, r.X, ly1)
		path.Close()
		painter.FillPath(path, fill)
		painter.StrokePath(path, 0.85, edge)
		return
	}

	// Paired modified rows (both left & right exist): seamless full-width band
	// with subtle top/bottom edge hairlines only on hunk boundaries (no row seams).
	if hasL && hasR {
		painter.Fill(r, fill, 0)
		if isFirst {
			top := &ui.Path{}
			top.MoveTo(r.X, r.Y+0.5)
			top.LineTo(r.X+r.W, r.Y+0.5)
			painter.StrokePath(top, 0.85, edge)
		}
		if isLast {
			bot := &ui.Path{}
			bot.MoveTo(r.X, r.Y+r.H-0.5)
			bot.LineTo(r.X+r.W, r.Y+r.H-0.5)
			painter.StrokePath(bot, 0.85, edge)
		}
		return
	}

	// Multi-row pure addition or deletion: smooth continuous side band flush with
	// the changed pane (zero jagged per-row sawtooth triangles!).
	bandW := float32(4.5)
	if !hasL && hasR {
		band := ui.Rect{X: r.X + r.W - bandW, Y: r.Y, W: bandW, H: r.H}
		painter.Fill(band, fill, 0)
		side := &ui.Path{}
		side.MoveTo(band.X+0.5, r.Y)
		side.LineTo(band.X+0.5, r.Y+r.H)
		painter.StrokePath(side, 0.85, edge)
	} else if hasL && !hasR {
		band := ui.Rect{X: r.X, Y: r.Y, W: bandW, H: r.H}
		painter.Fill(band, fill, 0)
		side := &ui.Path{}
		side.MoveTo(band.X+band.W-0.5, r.Y)
		side.LineTo(band.X+band.W-0.5, r.Y+r.H)
		painter.StrokePath(side, 0.85, edge)
	}
}

func (a *App) renderPRUnifiedDiffRow(
	c *ui.Context,
	p theme.Palette,
	pt *prTab,
	row prUnifiedDiffRow,
	normPath string,
	langName string,
	tok editor.Tokenizer,
	codeFont ui.Font,
	rowKey string,
	openComposer func(side string, line int, orig string),
) {
	monoFam := a.prMonoFamily()
	focused := pt.FocusLine > 0 && row.newNum == pt.FocusLine

	bg := ui.Transparent
	wordBg := ui.Transparent
	sign := " "
	signCol := p.TextDim
	switch row.kind {
	case "del":
		bg = p.GitDel.Alpha(0.13)
		if row.pairedMod {
			wordBg = p.GitDel.Alpha(0.24)
		}
		sign = "-"
		signCol = p.GitDel
	case "add":
		bg = p.GitAdd.Alpha(0.13)
		if row.pairedMod {
			wordBg = p.GitAdd.Alpha(0.24)
		}
		sign = "+"
		signCol = p.GitAdd
	default:
		if focused {
			bg = p.Accent.Alpha(0.13)
		}
	}

	rEl := ui.Row(c.Key(rowKey)).FillWidth().Height(theme.CodeLineHeight).
		AlignItems(ui.Center).Background(bg).ClipX()
	hovered := rEl.Hovered()
	compOpen := pt.Composer != nil &&
		filepath.ToSlash(pt.Composer.FilePath) == normPath &&
		normalizePRSide(pt.Composer.Side) == row.side &&
		pt.Composer.Line == row.commentLine && row.commentLine > 0

	rEl.Children(func() {
		// Hover + accent button
		ui.Row(c).Width(22).Shrink(0).Center().Children(func() {
			if row.commentLine > 0 {
				tip := fmt.Sprintf(a.tr("在第 %d 行发表行内评论", "Add inline comment on line %d"), row.commentLine)
				addBtn := ui.Row(c.Key(rowKey + ":+")).Width(16).Height(16).Center().Radius(3).
					Cursor(ui.CursorPointer).Label(tip).Tooltip(tip).
					Transition(theme.HoverTransition())
				vis := hovered || compOpen || addBtn.Hovered()
				fg := ui.Transparent
				if vis {
					fg = p.OnAccent
					if addBtn.Hovered() {
						addBtn.Background(p.Accent)
					} else {
						addBtn.Background(p.AccentFill)
					}
				}
				addBtn.Children(func() {
					ui.Text(c, "+").FontSize(11).Bold().TextColor(fg).SingleLine()
				})
				if addBtn.Clicked() {
					openComposer(row.side, row.commentLine, row.line.Text)
				}
			}
		})

		// Old line num
		ui.Row(c).Width(44).Shrink(0).Padding(0, 6, 0, 0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			if row.oldNum > 0 {
				ui.Textf(c, "%d", row.oldNum).Font(monoFam).FontSize(10.5).TextColor(p.Gutter).SingleLine()
			}
		})

		// New line num
		ui.Row(c).Width(44).Shrink(0).Padding(0, 8, 0, 0).Justify(ui.End).AlignItems(ui.Center).
			BorderWidth(0, 1, 0, 0).BorderColor(p.Border.Alpha(0.45)).Children(func() {
			if row.newNum > 0 {
				col := p.Gutter
				if focused {
					col = p.Accent
				}
				ui.Textf(c, "%d", row.newNum).Font(monoFam).FontSize(10.5).TextColor(col).SingleLine()
			}
		})

		// Sign
		ui.Row(c).Width(18).Shrink(0).Center().Children(func() {
			if sign != " " {
				ui.Text(c, sign).Font(monoFam).FontSize(11.5).Bold().TextColor(signCol).SingleLine()
			}
		})

		// Syntax-highlighted code
		ui.Row(c).Grow(1).MinWidth(0).Padding(0, 12, 0, 2).AlignItems(ui.Center).ClipX().Children(func() {
			var spans []git.WordSpan
			if row.pairedMod {
				spans = row.line.Spans
			}
			renderSyntaxDiffLineNamed(c, p, langName, tok, row.line.Text, spans, wordBg, codeFont)
		})
	})
}

// ==================== INLINE THREADS, SUGGESTIONS & COMPOSER ====================

func (a *App) renderPRInlineThread(
	c *ui.Context,
	p theme.Palette,
	pt *prTab,
	th pr.ReviewThread,
	origLine string,
	langName string,
	tok editor.Tokenizer,
	key string,
) {
	firstAuthor := "reviewer"
	var firstTimeStr string
	if len(th.Comments) > 0 {
		firstAuthor = prUserLogin(th.Comments[0].Author)
		firstTimeStr = a.prRelTime(th.Comments[0].CreatedAt)
	}

	if th.IsResolved {
		ui.Row(c.Key(key+":reswrap")).FillWidth().Padding(4, 18, 4, 48).Children(func() {
			bar := ui.Row(c.Key(key+":resbar")).FillWidth().MaxWidth(1040).Height(28).Padding(0, 10).Gap(8).
				AlignItems(ui.Center).Radius(theme.RadiusRow).Background(p.GroupBg).
				BorderWidth(1).BorderColor(p.Border).Cursor(ui.CursorPointer).
				Transition(theme.HoverTransition())
			if bar.Hovered() {
				bar.Background(p.Hover)
			}
			bar.Children(func() {
				ui.Textf(c, a.tr("▸ @%s 的讨论已解决（点击展开 / Unresolve）", "▸ @%s's conversation resolved (click to unresolve)"), firstAuthor).
					FontSize(11).TextColor(p.TextDim).SingleLine().Ellipsis("…")
			})
			if bar.Clicked() {
				a.toggleResolvePRThread(pt, th)
			}
		})
		return
	}

	borderCol := p.Accent.Alpha(0.35)
	if th.IsPending {
		borderCol = p.Warning.Alpha(0.65)
	}

	ui.Row(c.Key(key+":wrap")).FillWidth().Padding(6, 18, 8, 48).Children(func() {
		ui.Column(c.Key(key + ":card")).FillWidth().MaxWidth(1040).Radius(theme.RadiusCard).
			Background(p.CardBg).BorderWidth(1).BorderColor(borderCol).Clip().Children(func() {
			// Card Header
			ui.Row(c.Key(key+":hdr")).FillWidth().Padding(8, 12).Gap(7).AlignItems(ui.Center).
				Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				prTabAvatarCircle(c, p, firstAuthor, 20)
				ui.Text(c, "@"+firstAuthor).FontSize(11.5).Bold().TextColor(p.Text).SingleLine()
				if firstTimeStr != "" {
					ui.Text(c, firstTimeStr).FontSize(10.5).TextColor(p.TextDim).SingleLine()
				}
				if th.IsPending {
					ui.Row(c).Height(18).Padding(0, 6).Shrink(0).Center().Radius(4).
						Background(p.Warning.Alpha(0.18)).Children(func() {
						ui.Text(c, "Pending").FontSize(10).Bold().TextColor(p.Warning).SingleLine()
					})
				}
				if th.IsOutdated {
					ui.Row(c).Height(18).Padding(0, 6).Shrink(0).Center().Radius(4).
						Background(p.Hover).Children(func() {
						ui.Text(c, a.tr("已过时", "Outdated")).FontSize(10).TextColor(p.TextDim).SingleLine()
					})
				}
				ui.Box(c).Grow(1)
				if copyTxt := formatPRThreadForCopy(th); copyTxt != "" {
					if diffMicroTextBtn(c, p, key+":copy", a.tr("复制", "Copy"), false, a.tr("复制评论内容", "Copy comment text")) {
						c.WriteClipboard(copyTxt)
						a.notifyToast(a.tr("已复制评论内容", "Comment Copied"), th.Path, "ok")
					}
					if prAIBadgeBtn(c, p, key+":ai", a.tr("✦ 带入 AI", "✦ To AI"), a.tr("将此评论及附近 Diff 上下文带入右侧 AI 对话框", "Attach this review comment and diff context to AI chat")) {
						a.attachPRThreadToAI(c, pt, th)
					}
				}
				if diffMicroTextBtn(c, p, key+":resolve", a.tr("解决", "Resolve"), false, "") {
					a.toggleResolvePRThread(pt, th)
				}
			})

			// Comments list
			ui.Column(c.Key(key+":comments")).FillWidth().Padding(10, 12).Gap(8).Children(func() {
				for ci, cm := range th.Comments {
					replyCM := cm
					if ci > 0 {
						ui.Box(c).FillWidth().Height(1).Background(p.Border.Alpha(0.6))
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							au := prUserLogin(replyCM.Author)
							prTabAvatarCircle(c, p, au, 16)
							ui.Text(c, "@"+au).FontSize(11).Bold().TextColor(p.Text).SingleLine()
							if rel := a.prRelTime(replyCM.CreatedAt); rel != "" {
								ui.Text(c, rel).FontSize(10).TextColor(p.TextDim).SingleLine()
							}
							ui.Box(c).Grow(1)
							if txt := pr.SanitizeMarkdown(replyCM.Body); txt != "" {
								if diffMicroTextBtn(c, p, fmt.Sprintf("%s:rcopy:%d", key, ci), a.tr("复制", "Copy"), false, a.tr("复制此条回复", "Copy this reply")) {
									c.WriteClipboard(txt)
									a.notifyToast(a.tr("已复制回复内容", "Reply Copied"), "@"+au, "ok")
								}
							}
						})
					}
					a.renderPRCommentBody(c, p, pt, th, replyCM, origLine, langName, tok, fmt.Sprintf("%s:c:%d", key, ci))
				}
			})

			// Inline Reply Bar
			a.renderPRThreadReplyBar(c, p, pt, th, key+":reply")
		})
	})
}

func (a *App) renderPRCommentBody(
	c *ui.Context,
	p theme.Palette,
	pt *prTab,
	th pr.ReviewThread,
	cm pr.Comment,
	origLine string,
	langName string,
	tok editor.Tokenizer,
	key string,
) {
	_, cmOpts := ensurePRMarkdownOptions(a, c.Services(), p, pt)
	if sug, ok := pr.ParseSuggestion(cm.Body); ok {
		monoFam := a.prMonoFamily()
		codeFont := a.diffCodeFont()
		ui.Column(c.Key(key + ":sugwrap")).FillWidth().Gap(8).Children(func() {
			if before := pr.SanitizeMarkdown(sug.BeforeText); before != "" {
				markdown.View(c.Key(key+":sug-before"), before, cmOpts).FillWidth()
			}

			// Sleek Suggested Change Diff Box
			ui.Column(c.Key(key + ":sugbox")).FillWidth().Radius(theme.RadiusRow).
				BorderWidth(1).BorderColor(p.Border).Background(p.CardBg).Clip().Children(func() {
				ui.Row(c.Key(key+":sughdr")).FillWidth().Height(28).Padding(0, 10).Gap(8).
					AlignItems(ui.Center).Background(p.GroupBg).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Text(c, a.tr("代码建议", "Suggested change")).FontSize(11).Bold().TextColor(p.TextMuted).SingleLine()
					ui.Box(c).Grow(1)
					if pt.AppliedSuggestions[th.ID] {
						ui.Text(c, a.tr("✓ 已应用", "✓ Applied")).FontSize(11).Bold().TextColor(p.GitAdd).SingleLine()
					} else {
						appBtn := ui.Row(c.Key(key+":apply")).Height(20).Padding(0, 8).Center().
							Radius(4).Background(p.GitAdd.Alpha(0.16)).
							BorderWidth(1).BorderColor(p.GitAdd.Alpha(0.42)).
							Cursor(ui.CursorPointer).Transition(theme.HoverTransition())
						if appBtn.Hovered() {
							appBtn.Background(p.GitAdd.Alpha(0.26))
						}
						appBtn.Children(func() {
							ui.Text(c, a.tr("应用建议", "Apply suggestion")).FontSize(10.5).Bold().TextColor(p.GitAdd).SingleLine()
						})
						if appBtn.Clicked() {
							a.applyPRSuggestionLocally(pt, th, sug)
						}
					}
				})

				ui.Column(c).FillWidth().Padding(4, 0).Children(func() {
					if origLine != "" {
						ui.Row(c).FillWidth().MinHeight(20).Padding(1, 10).Gap(6).
							AlignItems(ui.Center).Background(p.GitDel.Alpha(0.13)).ClipX().Children(func() {
							ui.Text(c, "-").Font(monoFam).FontSize(11).Bold().TextColor(p.GitDel).Shrink(0)
							renderSyntaxDiffLineNamed(c, p, langName, tok, origLine, nil, ui.Transparent, codeFont)
						})
					}
					sugLines := strings.Split(strings.ReplaceAll(sug.Code, "\r\n", "\n"), "\n")
					for sli, sl := range sugLines {
						ui.Row(c.Key(fmt.Sprintf("%s:sl:%d", key, sli))).FillWidth().MinHeight(20).Padding(1, 10).Gap(6).
							AlignItems(ui.Center).Background(p.GitAdd.Alpha(0.13)).ClipX().Children(func() {
							ui.Text(c, "+").Font(monoFam).FontSize(11).Bold().TextColor(p.GitAdd).Shrink(0)
							renderSyntaxDiffLineNamed(c, p, langName, tok, sl, nil, ui.Transparent, codeFont)
						})
					}
				})
			})

			if after := pr.SanitizeMarkdown(sug.AfterText); after != "" {
				markdown.View(c.Key(key+":sug-after"), after, cmOpts).FillWidth()
			}
		})
		return
	}

	body := pr.SanitizeMarkdown(cm.Body)
	if body == "" {
		ui.Text(c, a.tr("（空评论）", "(empty comment)")).FontSize(12).TextColor(p.TextDim)
		return
	}
	markdown.View(c.Key(key+":md"), body, cmOpts).FillWidth()
}

func (a *App) renderPRThreadReplyBar(c *ui.Context, p theme.Palette, pt *prTab, th pr.ReviewThread, key string) {
	draftPtr := a.prReplyDraftPtr(pt, th.ID)
	busy := pt.ActionBusy == "reply:"+th.ID
	canSend := strings.TrimSpace(*draftPtr) != "" && pt.ActionBusy == ""

	doReply := func() {
		if strings.TrimSpace(*draftPtr) == "" || pt.ActionBusy != "" {
			return
		}
		a.syncPRReplyDraftToTab(pt, th.ID)
		a.replyPRThread(pt, th)
		a.reconcilePRReplyDraftAfterSubmit(pt, th.ID)
	}

	ui.Row(c.Key(key)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
		Background(p.GroupBg.Alpha(0.65)).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		inp := ui.TextInput(c.Key(key+":in"), draftPtr).Grow(1).
			Placeholder(a.tr("回复此讨论 (Enter 发送)…", "Reply to thread (Enter to send)…"))
		if inp.Focused() && c.Shortcut(0, ui.KeyEnter) {
			doReply()
		}

		btn := ui.Row(c.Key(key+":send")).Height(24).Padding(0, 10).Gap(5).Shrink(0).
			Center().Radius(theme.RadiusRow).Transition(theme.HoverTransition())
		if canSend {
			btn.Cursor(ui.CursorPointer)
			if btn.Hovered() {
				btn.Background(p.Accent)
			} else {
				btn.Background(p.AccentFill)
			}
		} else {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			if busy {
				wincSpinner(c, 10, p.TextMuted)
			}
			fg := p.TextDim
			if canSend {
				fg = p.OnAccent
			}
			t := ui.Text(c, a.tr("回复", "Reply")).FontSize(11).TextColor(fg).SingleLine()
			if canSend {
				t.Bold()
			}
		})
		if canSend && btn.Clicked() {
			doReply()
		}
	})
}

func (a *App) renderPRInlineComposer(c *ui.Context, p theme.Palette, pt *prTab, key string) {
	comp := pt.Composer
	if comp == nil {
		return
	}
	monoFam := a.prMonoFamily()

	ui.Row(c.Key(key+":wrap")).FillWidth().Padding(6, 18, 10, 48).Children(func() {
		ui.Column(c.Key(key+":card")).FillWidth().MaxWidth(760).Padding(10, 12).Gap(8).
			Radius(theme.RadiusCard).Background(p.CardBg).
			BorderWidth(1.5).BorderColor(p.Accent.Alpha(0.65)).Children(func() {
			// Header
			ui.Row(c.Key(key + ":hdr")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Textf(c, a.tr("在第 %d 行发表行内评论", "Add inline comment on line %d"), comp.Line).
					FontSize(12).Bold().TextColor(p.Text).SingleLine()
				if comp.Side != "" {
					ui.Row(c).Height(17).Padding(0, 5).Center().Radius(4).Background(p.Hover).Children(func() {
						ui.Text(c, normalizePRSide(comp.Side)).Font(monoFam).FontSize(9.5).TextColor(p.TextDim).SingleLine()
					})
				}
				ui.Box(c).Grow(1)

				// ± Insert Suggestion toggle
				sugBtn := ui.Row(c.Key(key+":sugtog")).Height(22).Padding(0, 8).Center().
					Radius(theme.RadiusRow).Cursor(ui.CursorPointer).
					BorderWidth(1).Transition(theme.HoverTransition())
				if comp.WithSuggestion {
					sugBtn.Background(p.GitAdd.Alpha(0.16)).BorderColor(p.GitAdd.Alpha(0.45))
				} else {
					sugBtn.Background(p.Hover).BorderColor(p.Border)
					if sugBtn.Hovered() {
						sugBtn.Background(p.CurrentFile)
					}
				}
				sugBtn.Children(func() {
					fg := p.TextMuted
					if comp.WithSuggestion {
						fg = p.GitAdd
					}
					t := ui.Text(c, a.tr("± 插入代码建议", "± Insert suggestion")).FontSize(11).TextColor(fg).SingleLine()
					if comp.WithSuggestion {
						t.Bold()
					}
				})
				if sugBtn.Clicked() {
					comp.WithSuggestion = !comp.WithSuggestion
					if comp.WithSuggestion {
						comp.SuggestionCode = comp.OrigLine
					}
				}

				if wincIconBtn(c, p, key+":close", theme.IconClose, 20, false, false, a.tr("关闭 (Esc)", "Close (Esc)")) {
					pt.Composer = nil
				}
			})

			// Main Comment TextArea
			ta := ui.TextArea(c.Key(key+":ta"), &comp.Text).FillWidth().Height(62).
				Placeholder(a.tr("输入行内评审意见（支持 Markdown）…", "Write an inline review comment (Markdown supported)…"))
			if ta.Focused() && c.Shortcut(ui.Cmd, ui.KeyEnter) {
				a.submitPRInlineComment(pt, true)
			}

			// Optional Suggestion Code TextArea
			if comp.WithSuggestion {
				ui.Column(c.Key(key + ":sugarea")).FillWidth().Gap(4).Children(func() {
					ui.Text(c, a.tr("建议替换代码：", "Suggested replacement code:")).
						FontSize(10.5).Bold().TextColor(p.GitAdd)
					ui.TextArea(c.Key(key+":sugta"), &comp.SuggestionCode).FillWidth().Height(52).
						Font(monoFam).FontSize(12).
						Placeholder(a.tr("输入建议替换的代码…", "Enter suggested replacement code…"))
				})
			}

			if comp.Err != "" {
				ui.Text(c, comp.Err).FontSize(11).TextColor(p.Error).Wrap()
			}

			// Footer Actions
			ui.Row(c.Key(key + ":foot")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Textf(c, a.tr("%s 加入待提交 Review", "%s to add to Pending Review"), keymap.DisplayStroke("⌘↵")).
					FontSize(10.5).TextColor(p.TextDim)
				ui.Box(c).Grow(1)
				if comp.Submitting {
					wincSpinner(c, 12, p.Accent)
				}
				if wincPillBtn(c, p, key+":single", a.tr("立即评论", "Add Single Comment"), false) && !comp.Submitting {
					a.submitPRInlineComment(pt, false)
				}
				if wincPillBtn(c, p, key+":pending", a.tr("加入待提交 Review", "Add to Pending Review"), true) && !comp.Submitting {
					a.submitPRInlineComment(pt, true)
				}
			})
		})
	})
}
