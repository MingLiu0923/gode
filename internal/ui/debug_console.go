package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/dap"
	"gode/internal/theme"
)

type debugConsoleFilterCache struct {
	outputSeq uint64
	firstPtr  *string
	count     int
	lastLine  string
	query     string
	indices   []int
	maxCols   int
}

type ansiTextSeg struct {
	text  string
	color ui.Color
	hasFg bool
	bold  bool
	dim   bool
}

// syncDebugSubTabState implements IDEA/GoLand-style smart sub-tab switching:
//   - New launch (starting / running) defaults to full-width Console for logs
//   - Hitting a breakpoint / new stop location (paused) auto-switches to Debugger
//   - Process exit or launch error returns to Console unless the user manually pinned Debugger
//   - Once the user explicitly clicks a sub-tab, their choice is respected until the next
//     breakpoint stop or fresh launch.
func (a *App) syncDebugSubTabState(dbg *dap.Snapshot, state string) {
	if a.debugSubTab == "" {
		if state == "paused" {
			a.debugSubTab = "debugger"
		} else {
			a.debugSubTab = "console"
		}
	}

	switch state {
	case "starting":
		if a.debugLastState != "starting" {
			a.debugSubTabManual = false
			a.debugSubTab = "console"
			a.debugConsoleFollow = true
			a.debugConsoleLastCount = 0
			a.debugConsoleSeenCount = 0
			a.debugSubTabStopPath = ""
			a.debugSubTabStopLine = 0
		}
	case "running":
		if a.debugLastState == "" || a.debugLastState == "idle" || a.debugLastState == "starting" || a.debugLastState == "exited" || a.debugLastState == "error" {
			a.debugSubTabManual = false
			a.debugSubTab = "console"
			a.debugConsoleFollow = true
			if a.debugLastState != "starting" {
				a.debugConsoleLastCount = 0
				a.debugConsoleSeenCount = 0
			}
		}
	case "paused":
		curPath, curLine := "", 0
		if dbg != nil {
			curPath = dbg.CurrentPath
			curLine = dbg.CurrentLine
		}
		isNewStop := a.debugLastState != "paused" ||
			(curPath != "" && (curPath != a.debugSubTabStopPath || curLine != a.debugSubTabStopLine))
		if isNewStop {
			a.debugSubTabStopPath = curPath
			a.debugSubTabStopLine = curLine
			a.debugSubTabManual = false
			if !a.debugSubTabSplit {
				a.debugSubTab = "debugger"
			}
		}
	case "exited", "error":
		if a.debugLastState != state && !a.debugSubTabManual {
			a.debugSubTab = "console"
		}
	case "idle":
		a.debugSubTabManual = false
		a.debugSubTabStopPath = ""
		a.debugSubTabStopLine = 0
	}
	a.debugLastState = state

	outLen := 0
	if dbg != nil {
		outLen = len(dbg.Output)
	}
	if a.debugSubTab == "console" || a.debugSubTabSplit || state == "starting" || state == "error" {
		a.debugConsoleSeenCount = outLen
	} else if a.debugConsoleSeenCount > outLen {
		a.debugConsoleSeenCount = outLen
	}
}

func (a *App) debugConsoleUnreadCount(dbg *dap.Snapshot) int {
	if dbg == nil || a.debugSubTab == "console" || a.debugSubTabSplit {
		return 0
	}
	if n := len(dbg.Output) - a.debugConsoleSeenCount; n > 0 {
		return n
	}
	return 0
}

func displayColumnWidth(s string) int {
	cols := 0
	for _, r := range s {
		if r == '\t' {
			cols += 4
		} else if r > 0x7f {
			cols += 2
		} else {
			cols++
		}
	}
	return cols
}

func (a *App) filteredDebugOutput(lines []string, outputSeq uint64) (indices []int, maxCols int) {
	if len(lines) == 0 {
		return nil, 0
	}
	firstPtr := &lines[0]
	lastLine := lines[len(lines)-1]
	q := strings.TrimSpace(a.debugConsoleQuery)
	if a.debugConsoleFilterCache.outputSeq == outputSeq &&
		a.debugConsoleFilterCache.firstPtr == firstPtr &&
		a.debugConsoleFilterCache.count == len(lines) &&
		a.debugConsoleFilterCache.lastLine == lastLine &&
		a.debugConsoleFilterCache.query == q &&
		a.debugConsoleFilterCache.indices != nil {
		return a.debugConsoleFilterCache.indices, a.debugConsoleFilterCache.maxCols
	}

	tokens := strings.Fields(strings.ToLower(q))
	out := make([]int, 0, len(lines))
	maxC := 0
	for i, raw := range lines {
		plain := stripANSI(raw)
		if len(tokens) > 0 {
			lower := strings.ToLower(plain)
			matched := true
			for _, tok := range tokens {
				if !strings.Contains(lower, tok) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, i)
		if cols := displayColumnWidth(plain); cols > maxC {
			maxC = cols
		}
	}
	a.debugConsoleFilterCache = debugConsoleFilterCache{
		outputSeq: outputSeq,
		firstPtr:  firstPtr,
		count:     len(lines),
		lastLine:  lastLine,
		query:     q,
		indices:   out,
		maxCols:   maxC,
	}
	return out, maxC
}

// debugSubTabPill renders an IDEA-style segmented sub-tab pill inside the Debug toolbar.
func (a *App) debugSubTabPill(c *ui.Context, p theme.Palette, key, label string, active bool, unread int, tip string) bool {
	pill := ui.Row(c.Key(key)).Height(22).Padding(0, 8).Gap(5).AlignItems(ui.Center).
		Radius(theme.RadiusRow).Cursor(ui.CursorPointer).Tooltip(tip)
	if active {
		pill.Background(p.Accent.Alpha(0.16)).BorderWidth(1).BorderColor(p.Accent.Alpha(0.45))
	} else if pill.Hovered() {
		pill.Background(p.Hover)
	}
	pill.Children(func() {
		col := p.TextMuted
		if active {
			col = p.Accent
		}
		txt := ui.Text(c, label).FontSize(11).TextColor(col).SingleLine()
		if active {
			txt.Bold()
		}
		if unread > 0 {
			badge := fmt.Sprintf("+%d", unread)
			if unread > 99 {
				badge = "99+"
			}
			ui.Row(c).Height(14).Padding(0, 4).Radius(7).AlignItems(ui.Center).
				Background(p.Accent.Alpha(0.20)).Children(func() {
				ui.Text(c, badge).FontSize(9.5).Bold().TextColor(p.Accent).SingleLine().FontFeatures("tnum")
			})
		}
	})
	return pill.Clicked()
}

// debugConsoleView renders the full-width IDEA-style Debug Console with
// search/filter, sticky-bottom follow, soft-wrap / horizontal scroll toggle,
// ANSI color support, virtualization (up to 5,000 lines), and clickable Go
// stack trace links.
func (a *App) debugConsoleView(c *ui.Context, p theme.Palette, dbg *dap.Snapshot) {
	var rawLines []string
	var outSeq uint64
	if dbg != nil {
		rawLines = dbg.Output
		outSeq = dbg.OutputSeq
	}
	indices, maxCols := a.filteredDebugOutput(rawLines, outSeq)
	totalRaw := len(rawLines)
	totalFiltered := len(indices)

	justMounted := !a.debugConsoleMounted
	a.debugConsoleMounted = true

	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		// Compact 30px Console toolbar
		ui.Row(c.Key("dbg-console-bar")).Height(30).FillWidth().Padding(0, 8).Gap(6).AlignItems(ui.Center).
			Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			theme.DrawIcon(c, theme.IconSearch, 11.5, p.TextDim)
			ui.TextInput(c.Key("dbg-console-filter"), &a.debugConsoleQuery).Width(220).MinWidth(120).
				Background(p.CardBg).BorderWidth(1).BorderColor(p.Border).Radius(theme.RadiusRow).
				Placeholder(a.tr("过滤输出日志…", "Filter console output…"))
			if a.debugConsoleQuery != "" {
				if wincIconBtn(c, p, "dbg-con-clear-q", theme.IconClose, 18, false, false, a.tr("清除筛选", "Clear filter")) {
					a.debugConsoleQuery = ""
				}
				ui.Textf(c, "%d/%d", totalFiltered, totalRaw).FontSize(10.5).TextColor(p.Accent).SingleLine().FontFeatures("tnum")
			} else if totalRaw > 0 {
				ui.Textf(c, a.tr("%d 行", "%d lines"), totalRaw).FontSize(10.5).TextColor(p.TextDim).SingleLine().FontFeatures("tnum")
			}

			ui.Box(c).Grow(1)

			if searchOptChip(c, p, "dbg-con-follow", a.tr("跟随底部", "Follow"), a.debugConsoleFollow, a.tr("有新日志时自动滚到底部", "Auto-scroll to bottom on new output")) {
				a.debugConsoleFollow = !a.debugConsoleFollow
				if a.debugConsoleFollow {
					a.debugConsolePinBottom = true
				}
			}
			if searchOptChip(c, p, "dbg-con-wrap", a.tr("自动换行", "Wrap"), a.debugConsoleWrap, a.tr("切换软换行 / 横向滚动", "Toggle soft-wrap vs horizontal scroll")) {
				a.debugConsoleWrap = !a.debugConsoleWrap
				a.debugConsoleMounted = false // switching scroll widget key remounts scroll state
				if a.debugConsoleFollow {
					a.debugConsolePinBottom = true
				}
			}
			if wincPillBtn(c, p, "dbg-con-clear", a.tr("清空", "Clear"), false) {
				if a.eng != nil {
					a.eng.DebugClearOutput()
				}
				a.debugConsoleScroll = ui.ScrollState{}
				a.debugConsoleHScroll = ui.ScrollState{}
				a.debugConsolePrevY = 0
				a.debugConsoleLastCount = 0
				a.debugConsoleSeenCount = 0
				a.debugConsoleMounted = false
				a.debugConsolePinBottom = a.debugConsoleFollow
				a.debugConsoleFilterCache = debugConsoleFilterCache{}
			}
			if wincPillBtn(c, p, "dbg-con-copy", a.tr("复制", "Copy"), false) {
				if totalFiltered > 0 {
					var sb strings.Builder
					for idxPos, rawIdx := range indices {
						if idxPos > 0 {
							sb.WriteByte('\n')
						}
						sb.WriteString(stripANSI(rawLines[rawIdx]))
					}
					c.WriteClipboard(sb.String())
					a.notifyToast(a.tr("已复制调试日志", "Debug Log Copied"), fmt.Sprintf("%d lines", totalFiltered), "info")
				}
			}
		})

		if totalFiltered == 0 {
			ui.Column(c).Grow(1).FillWidth().Center().Children(func() {
				empty := a.tr("等待程序输出日志…", "Waiting for program output…")
				if strings.TrimSpace(a.debugConsoleQuery) != "" && totalRaw > 0 {
					empty = a.tr("当前筛选条件下无匹配日志", "No log lines match current filter")
				}
				ui.Text(c, empty).FontSize(12).TextColor(p.TextDim)
			})
			a.debugConsoleScroll = ui.ScrollState{}
			a.debugConsoleHScroll = ui.ScrollState{}
			a.debugConsolePrevY = 0
			a.debugConsoleLastCount = 0
			a.debugConsoleMounted = false
			a.debugConsolePinBottom = a.debugConsoleFollow
			return
		}

		const (
			conRowH      float32 = 20
			conRowGap    float32 = 1
			conRowStride float32 = conRowH + conRowGap
			conPadTop    float32 = 6
		)
		viewH := a.debugConsoleHandle.Bounds(c).H
		if viewH < 60 {
			viewH = 260
		}

		// Sticky-bottom follow logic:
		//   - Only pause follow when the user genuinely scrolled upward relative to prevY
		//     (never on a fresh remount where MyGo initializes a new Scroll container at Y=0).
		//   - Keep pinning to bottom across the remount frame so the newly mounted Scroll
		//     picks up the real bottom offset once layout computes MaxY.
		grew := totalFiltered != a.debugConsoleLastCount
		if !justMounted && !grew && !a.debugConsolePinBottom && a.debugConsoleScroll.MaxY > 8 {
			distFromBottom := a.debugConsoleScroll.MaxY - a.debugConsoleScroll.Y
			if a.debugConsoleFollow && a.debugConsoleScroll.Y < a.debugConsolePrevY-4 && distFromBottom > 16 {
				a.debugConsoleFollow = false
			} else if !a.debugConsoleFollow && distFromBottom <= 8 {
				a.debugConsoleFollow = true
			}
		}
		if a.debugConsoleFollow && (justMounted || grew || a.debugConsolePinBottom) {
			contentH := conPadTop*2 + float32(totalFiltered)*conRowStride
			targetY := contentH - viewH
			if targetY < 0 {
				targetY = 0
			}
			// Only trust the layout-reported MaxY when the scroll container has stayed
			// mounted and the line count did not shrink; otherwise a stale MaxY from
			// before Clear/filter would scroll past the new lines.
			if !justMounted && totalFiltered >= a.debugConsoleLastCount && a.debugConsoleScroll.MaxY > targetY {
				targetY = a.debugConsoleScroll.MaxY
			}
			a.debugConsoleScroll.Y = targetY
			// Keep pinning through the next frame if this Scroll just mounted (initial mount resets Y).
			a.debugConsolePinBottom = justMounted
		} else if !a.debugConsoleFollow {
			a.debugConsolePinBottom = false
		}
		a.debugConsoleLastCount = totalFiltered
		a.debugConsolePrevY = a.debugConsoleScroll.Y

		scrollY := a.debugConsoleScroll.Y

		if a.debugConsoleWrap {
			// Soft-wrap mode: render the trailing window (up to 800 lines) with wrapped text.
			start := 0
			if totalFiltered > 800 {
				start = totalFiltered - 800
			}
			ui.Scroll(c.Key("dbg-console-vscroll-wrap")).Bind(&a.debugConsoleHandle).TrackScroll(&a.debugConsoleScroll).
				Grow(1).FillWidth().Children(func() {
				ui.Column(c).Padding(conPadTop, 10).Gap(2).FillWidth().Children(func() {
					if start > 0 {
						ui.Textf(c, a.tr("… 已折叠更早的 %d 行（关闭「自动换行」可完整虚拟滚动全部 %d 行）", "… %d earlier lines folded (disable Wrap to scroll all %d lines)"), start, totalFiltered).
							FontSize(10.5).TextColor(p.TextDim).Padding(0, 0, 4, 0)
					}
					for i := start; i < totalFiltered; i++ {
						rawIdx := indices[i]
						a.debugOutputLineRow(c, p, fmt.Sprintf("dconw-%d", rawIdx), rawLines[rawIdx], true, 0)
					}
				})
			})
			return
		}

		// Default single-line mode: virtualized fixed-stride rows + horizontal scrolling.
		viewW := a.debugConsoleHandle.Bounds(c).W
		if viewW < 200 {
			viewW = 800
		}
		estContentW := float32(maxCols)*7.4 + 48
		if estContentW < viewW {
			estContentW = viewW
		}

		ui.Scroll(c.Key("dbg-console-vscroll")).Bind(&a.debugConsoleHandle).TrackScroll(&a.debugConsoleScroll).
			Grow(1).FillWidth().Children(func() {
			ui.ScrollHorizontal(c.Key("dbg-console-hscroll")).TrackScroll(&a.debugConsoleHScroll).FillWidth().Children(func() {
				ui.Column(c).MinWidth(estContentW).Padding(conPadTop, 10).Gap(conRowGap).Children(func() {
					first, last := windowedRowRange(scrollY, viewH, conPadTop, conRowStride, totalFiltered, 6)
					if first > 0 {
						ui.Box(c.Key("dcon-top-spacer")).Height(float32(first)*conRowStride - conRowGap).Shrink(0).FillWidth()
					}
					for i := first; i < last; i++ {
						rawIdx := indices[i]
						a.debugOutputLineRow(c, p, fmt.Sprintf("dcon-%d", rawIdx), rawLines[rawIdx], false, conRowH)
					}
					if last < totalFiltered {
						ui.Box(c.Key("dcon-bot-spacer")).Height(float32(totalFiltered-last)*conRowStride - conRowGap).Shrink(0).FillWidth()
					}
				})
			})
		})
	})
}

func (a *App) debugOutputLineRow(c *ui.Context, p theme.Palette, key, rawLine string, wrap bool, fixedH float32) {
	plain, segs := parseANSILine(rawLine, p)
	srcPath, srcLine, hasLink := a.resolveDebugSourceLink(plain)

	row := ui.Row(c.Key(key)).AlignItems(ui.Center).Radius(3)
	if fixedH > 0 {
		row.Height(fixedH).Shrink(0)
	} else {
		row.FillWidth()
	}
	if hasLink {
		row.Cursor(ui.CursorPointer).Tooltip(fmt.Sprintf(a.tr("点击跳转到 %s:%d", "Click to jump to %s:%d"), filepath.Base(srcPath), srcLine))
		if row.Hovered() {
			row.Background(p.Hover)
		}
	}

	fontSize := float32(11.5)
	if a.cfg.FontSize > 0 {
		fontSize = max(float32(10.5), min(float32(13), a.cfg.FontSize-1))
	}

	row.Children(func() {
		if wrap || len(segs) <= 1 {
			col := semanticDebugLineColor(plain, p)
			bold := false
			if len(segs) == 1 {
				if segs[0].hasFg {
					col = segs[0].color
				} else if segs[0].dim {
					col = p.TextDim
				}
				bold = segs[0].bold
			}
			txt := ui.Text(c, plain).FontSize(fontSize).TextColor(col)
			if a.cfg.FontFamily != "" {
				txt.Font(a.cfg.FontFamily)
			}
			if bold {
				txt.Bold()
			}
			if !wrap {
				txt.SingleLine()
			} else {
				txt.Grow(1).MinWidth(0)
			}
		} else {
			baseCol := semanticDebugLineColor(plain, p)
			for si, seg := range segs {
				if seg.text == "" {
					continue
				}
				col := baseCol
				if seg.hasFg {
					col = seg.color
				} else if seg.dim {
					col = p.TextDim
				}
				txt := ui.Text(c.Key(fmt.Sprintf("%s-s%d", key, si)), seg.text).FontSize(fontSize).TextColor(col).SingleLine()
				if a.cfg.FontFamily != "" {
					txt.Font(a.cfg.FontFamily)
				}
				if seg.bold {
					txt.Bold()
				}
			}
		}
	})

	if hasLink && row.Clicked() {
		a.pushHistory()
		a.navigateTo(srcPath, srcLine, 1)
	}
}

func semanticDebugLineColor(plain string, p theme.Palette) ui.Color {
	lower := strings.ToLower(plain)
	switch {
	case strings.Contains(plain, "Build Error:") || strings.HasPrefix(plain, "错误:") ||
		strings.Contains(lower, "panic:") || strings.Contains(lower, "fatal:") ||
		strings.Contains(lower, "inconsistent vendoring") || strings.Contains(plain, "--- FAIL:") ||
		strings.HasPrefix(strings.TrimSpace(plain), "FAIL"):
		return p.Error
	case strings.HasPrefix(plain, "WARNING:") || strings.Contains(lower, "warning:"):
		return p.Warning
	case strings.Contains(plain, "--- PASS:") || strings.TrimSpace(plain) == "PASS":
		return p.Success
	case strings.HasPrefix(plain, "Type 'dlv help'") || strings.HasPrefix(plain, "Detaching") || strings.HasPrefix(plain, "Process "):
		return p.TextDim
	default:
		return p.Text
	}
}

// stripANSI removes CSI/OSC ANSI escape sequences from a console log line.
func stripANSI(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) {
			next := s[i+1]
			if next == '[' { // CSI sequence
				j := i + 2
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				if j < len(s) {
					i = j + 1
					continue
				}
				break
			}
			if next == ']' { // OSC sequence terminated by BEL or ST
				j := i + 2
				for j < len(s) {
					if s[j] == '\x07' {
						j++
						break
					}
					if s[j] == '\x1b' && j+1 < len(s) && s[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
				continue
			}
			i += 2
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// parseANSILine strips non-SGR escape codes and splits SGR-colored text into
// styled segments using the current theme's palette.
func parseANSILine(raw string, p theme.Palette) (plain string, segs []ansiTextSeg) {
	if !strings.ContainsRune(raw, '\x1b') {
		return raw, nil
	}
	var plainBuf strings.Builder
	plainBuf.Grow(len(raw))
	var curFg ui.Color
	hasFg := false
	bold := false
	dim := false

	flush := func(chunk string) {
		if chunk == "" {
			return
		}
		plainBuf.WriteString(chunk)
		if n := len(segs); n > 0 && segs[n-1].hasFg == hasFg && segs[n-1].color == curFg && segs[n-1].bold == bold && segs[n-1].dim == dim {
			segs[n-1].text += chunk
			return
		}
		segs = append(segs, ansiTextSeg{
			text:  chunk,
			color: curFg,
			hasFg: hasFg,
			bold:  bold,
			dim:   dim,
		})
	}

	segStart := 0
	for i := 0; i < len(raw); {
		if raw[i] != '\x1b' || i+1 >= len(raw) {
			i++
			continue
		}
		flush(raw[segStart:i])
		next := raw[i+1]
		if next == '[' {
			j := i + 2
			for j < len(raw) && (raw[j] < 0x40 || raw[j] > 0x7e) {
				j++
			}
			if j >= len(raw) {
				segStart = len(raw)
				break
			}
			if raw[j] == 'm' {
				applySGRParams(raw[i+2:j], p, &curFg, &hasFg, &bold, &dim)
			}
			i = j + 1
			segStart = i
			continue
		}
		if next == ']' {
			j := i + 2
			for j < len(raw) {
				if raw[j] == '\x07' {
					j++
					break
				}
				if raw[j] == '\x1b' && j+1 < len(raw) && raw[j+1] == '\\' {
					j += 2
					break
				}
				j++
			}
			i = j
			segStart = i
			continue
		}
		i += 2
		segStart = i
	}
	if segStart < len(raw) {
		flush(raw[segStart:])
	}
	return plainBuf.String(), segs
}

func applySGRParams(paramStr string, p theme.Palette, fg *ui.Color, hasFg, bold, dim *bool) {
	if paramStr == "" {
		*hasFg = false
		*bold = false
		*dim = false
		return
	}
	parts := strings.Split(paramStr, ";")
	for i := 0; i < len(parts); i++ {
		code, err := strconv.Atoi(parts[i])
		if err != nil {
			continue
		}
		switch {
		case code == 0:
			*hasFg = false
			*bold = false
			*dim = false
		case code == 1:
			*bold = true
		case code == 2:
			*dim = true
		case code == 22:
			*bold = false
			*dim = false
		case code == 39:
			*hasFg = false
		case code >= 30 && code <= 37:
			*fg = ansiPaletteColor(code-30, p)
			*hasFg = true
		case code >= 90 && code <= 97:
			*fg = ansiPaletteColor(8+(code-90), p)
			*hasFg = true
		case code == 38 && i+2 < len(parts) && parts[i+1] == "5":
			if n, err := strconv.Atoi(parts[i+2]); err == nil && n >= 0 && n <= 15 {
				*fg = ansiPaletteColor(n, p)
				*hasFg = true
			}
			i += 2
		case code == 38 && i+4 < len(parts) && parts[i+1] == "2":
			r, err1 := strconv.Atoi(parts[i+2])
			g, err2 := strconv.Atoi(parts[i+3])
			b, err3 := strconv.Atoi(parts[i+4])
			if err1 == nil && err2 == nil && err3 == nil {
				*fg = ui.RGBA(uint8(max(0, min(255, r))), uint8(max(0, min(255, g))), uint8(max(0, min(255, b))), 255)
				*hasFg = true
			}
			i += 4
		}
	}
}

func ansiPaletteColor(idx int, p theme.Palette) ui.Color {
	if idx >= 0 && idx < 16 && p.HasTerminalANSI {
		return p.TerminalANSI[idx]
	}
	switch idx {
	case 1, 9: // red
		return p.Error
	case 2, 10: // green
		return p.Success
	case 3, 11: // yellow
		return p.Warning
	case 4, 12, 6, 14: // blue / cyan
		return p.Accent
	case 5, 13: // magenta
		return p.AIViolet
	case 8: // bright black / gray
		return p.TextDim
	default:
		return p.Text
	}
}

// extractGoSourceLoc finds the first Go file:line reference inside a log or
// panic stack trace line (e.g. "app/svc/order.go:142" or "/abs/main.go:28:5").
func extractGoSourceLoc(plain string) (file string, line int, ok bool) {
	for _, field := range strings.Fields(plain) {
		tok := strings.Trim(field, "()[]{}<>\"'`,;")
		goIdx := strings.Index(tok, ".go:")
		if goIdx < 0 {
			continue
		}
		pathPart := tok[:goIdx+3]
		rest := tok[goIdx+4:]
		// Strip trailing column or punctuation (e.g. "142:5" or "142:")
		numEnd := 0
		for numEnd < len(rest) && rest[numEnd] >= '0' && rest[numEnd] <= '9' {
			numEnd++
		}
		if numEnd == 0 {
			continue
		}
		ln, err := strconv.Atoi(rest[:numEnd])
		if err != nil || ln <= 0 {
			continue
		}
		// Strip leading prefix like "file=" or "caller="
		if eq := strings.LastIndex(pathPart, "="); eq >= 0 && eq+1 < len(pathPart) {
			pathPart = pathPart[eq+1:]
		}
		if pathPart != "" {
			return pathPart, ln, true
		}
	}
	return "", 0, false
}

func (a *App) resolveDebugSourceLink(plain string) (absPath string, line int, ok bool) {
	if a.eng == nil {
		return "", 0, false
	}
	rawPath, ln, found := extractGoSourceLoc(plain)
	if !found {
		return "", 0, false
	}
	if a.debugPathCache == nil {
		a.debugPathCache = make(map[string]string)
	}
	if cached, hit := a.debugPathCache[rawPath]; hit {
		if cached == "" {
			return "", 0, false
		}
		return cached, ln, true
	}

	resolved := ""
	candidates := []string{rawPath}
	if !filepath.IsAbs(rawPath) {
		for _, root := range a.eng.WorkspaceRoots() {
			if root.Dir != "" {
				candidates = append(candidates, filepath.Join(root.Dir, filepath.FromSlash(rawPath)))
			}
		}
	}
	for _, cand := range candidates {
		clean := filepath.Clean(cand)
		if info, err := os.Stat(clean); err == nil && !info.IsDir() {
			resolved = clean
			break
		}
	}
	if len(a.debugPathCache) > 512 {
		clear(a.debugPathCache)
	}
	a.debugPathCache[rawPath] = resolved
	if resolved == "" {
		return "", 0, false
	}
	return resolved, ln, true
}
