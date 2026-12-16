package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/ui"

	"gode/internal/dap"
	"gode/internal/theme"
)

type debugVarModalState struct {
	open     bool
	name     string
	evalExpr string
	typ      string
	rawValue string
	loading  bool
	loadErr  string
	seq      uint64
	mode     string // "auto" | "raw" | "unquote" | "json"
	wrap     bool
}

// looksTruncatedDebugValue reports whether a Delve DAP variable preview looks
// truncated (e.g. "...+128 more" or trailing "...") and should be re-fetched
// via the DAP "clipboard" evaluate context for full viewing/copying.
func looksTruncatedDebugValue(val string) bool {
	t := strings.TrimSpace(val)
	return strings.HasSuffix(t, "more") ||
		strings.HasSuffix(t, "more)") ||
		strings.HasSuffix(t, "...") ||
		strings.HasSuffix(t, "…") ||
		strings.Contains(t, "...+")
}

// formatDebugVarValue formats raw for the Value Inspector modal and reports
// whether Go-string unquoting and JSON pretty-printing are available.
func formatDebugVarValue(raw, mode string) (displayText string, canUnquote bool, canJSON bool, effectiveMode string) {
	unquoted, uErr := strconv.Unquote(raw)
	if uErr == nil {
		canUnquote = true
	}

	var prettyJSON string
	tryPretty := func(src string) bool {
		trimmed := strings.TrimSpace(src)
		if len(trimmed) < 2 || (trimmed[0] != '{' && trimmed[0] != '[') {
			return false
		}
		if !json.Valid([]byte(trimmed)) {
			return false
		}
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(trimmed), "", "  "); err != nil {
			return false
		}
		prettyJSON = buf.String()
		return true
	}
	if canUnquote && tryPretty(unquoted) {
		canJSON = true
	} else if tryPretty(raw) {
		canJSON = true
	}

	switch mode {
	case "json":
		if canJSON {
			return prettyJSON, canUnquote, canJSON, "json"
		}
	case "unquote":
		if canUnquote {
			return unquoted, canUnquote, canJSON, "unquote"
		}
	case "raw":
		return raw, canUnquote, canJSON, "raw"
	default: // "auto"
		if canJSON {
			return prettyJSON, canUnquote, canJSON, "json"
		}
		if canUnquote && (strings.ContainsAny(unquoted, "\n\r\t\"") || len(unquoted) != len(raw)-2) {
			return unquoted, canUnquote, canJSON, "unquote"
		}
	}
	return raw, canUnquote, canJSON, "raw"
}

func (a *App) openDebugVarInspector(v dap.Variable) {
	expr := strings.TrimSpace(v.EvaluateName)
	if expr == "" && !strings.HasPrefix(v.Name, "~") && !strings.HasPrefix(v.Name, "[") {
		expr = strings.TrimSpace(v.Name)
	}
	a.debugVarModal.seq++
	seq := a.debugVarModal.seq
	a.debugVarModal = debugVarModalState{
		open:     true,
		name:     v.Name,
		evalExpr: expr,
		typ:      v.Type,
		rawValue: v.Value,
		loading:  a.eng != nil && expr != "",
		seq:      seq,
		mode:     "auto",
		wrap:     true,
	}
	eng := a.eng
	if eng == nil || expr == "" || a.winClosed.Load() {
		a.debugVarModal.loading = false
		return
	}
	frameID := a.selectedFrameID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		res, err := eng.DebugEvaluateFull(ctx, expr, frameID)
		a.postUI(func() {
			if a.eng != eng || a.debugVarModal.seq != seq {
				return
			}
			a.debugVarModal.loading = false
			if err != nil {
				a.debugVarModal.loadErr = err.Error()
				return
			}
			if res != nil && res.Result != "" {
				a.debugVarModal.rawValue = res.Result
				if res.Type != "" && a.debugVarModal.typ == "" {
					a.debugVarModal.typ = res.Type
				}
			}
		})
	}()
}

func (a *App) openDebugEvalInspector(expr, output string) {
	a.debugVarModal.seq++
	a.debugVarModal = debugVarModalState{
		open:     true,
		name:     expr,
		evalExpr: expr,
		rawValue: output,
		seq:      a.debugVarModal.seq,
		mode:     "auto",
		wrap:     true,
	}
}

// copyDebugVarValue copies a variable's value to the clipboard. When the preview
// looks truncated by Delve and an evaluate expression is available, it fetches
// the full untruncated value via DAP "clipboard" context before copying.
func (a *App) copyDebugVarValue(c *ui.Context, v dap.Variable, unquote bool) {
	finishCopy := func(val string, syncCtx *ui.Context) {
		out := val
		if unquote {
			if u, err := strconv.Unquote(val); err == nil {
				out = u
			}
		}
		if syncCtx != nil {
			syncCtx.WriteClipboard(out)
		} else {
			a.pendingClipboard = out
		}
		a.notifyToast(
			a.tr("已复制变量值", "Copied Variable Value"),
			fmt.Sprintf("%s (%d chars)", v.Name, utf8.RuneCountInString(out)),
			"info",
		)
	}

	expr := strings.TrimSpace(v.EvaluateName)
	if eng := a.eng; eng != nil && expr != "" && looksTruncatedDebugValue(v.Value) && !a.winClosed.Load() {
		frameID := a.selectedFrameID
		fallback := v.Value
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			val := fallback
			if res, err := eng.DebugEvaluateFull(ctx, expr, frameID); err == nil && res != nil && res.Result != "" {
				val = res.Result
			}
			a.postUI(func() {
				if a.eng != eng {
					return
				}
				finishCopy(val, nil)
			})
		}()
		return
	}
	finishCopy(v.Value, c)
}

// debugVarInspectorModal renders a scrollable, selectable full-value viewer for
// long debugger variables, strings, and JSON payloads with 1-click copy.
func (a *App) debugVarInspectorModal(c *ui.Context, p theme.Palette) {
	if !a.debugVarModal.open {
		return
	}
	st := &a.debugVarModal
	displayText, canUnquote, canJSON, effMode := formatDebugVarValue(st.rawValue, st.mode)
	charCount := utf8.RuneCountInString(displayText)
	byteCount := len(displayText)

	wincDialog(c, p, &st.open, 720, 480, true, func() {
		ui.Column(c).Fill().Children(func() {
			// Header: variable name / expression + type badge + close
			ui.Row(c).Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				theme.DrawIcon(c, theme.IconCode, 13, p.Accent)
				title := st.name
				if st.evalExpr != "" && st.evalExpr != st.name {
					title = st.evalExpr
				}
				ui.Text(c, title).FontSize(13).Bold().TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if st.typ != "" {
					ui.Row(c).Height(20).Padding(0, 7).Center().Radius(5).Background(p.GroupBg).
						BorderWidth(1).BorderColor(p.Border).Shrink(0).Children(func() {
						ui.Text(c, st.typ).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
					})
				}
				if wincIconBtn(c, p, "dbg-var-close", theme.IconClose, 22, false, false, a.tr("关闭", "Close")) {
					st.open = false
				}
			})

			// Toolbar: view format switches + wrap + char/byte count + copy buttons
			ui.Row(c).Height(34).Padding(0, 12).Gap(6).AlignItems(ui.Center).Background(p.GroupBg).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				if searchOptChip(c, p, "dbg-var-mode-raw", a.tr("原始值", "Raw"), effMode == "raw", a.tr("显示原始 Go 字面量", "Show raw Go literal")) {
					st.mode = "raw"
				}
				if canUnquote {
					if searchOptChip(c, p, "dbg-var-mode-unquote", a.tr("文本", "Text"), effMode == "unquote", a.tr("反转义并显示纯文本", "Unquote Go string escapes")) {
						st.mode = "unquote"
					}
				}
				if canJSON {
					if searchOptChip(c, p, "dbg-var-mode-json", "JSON", effMode == "json", a.tr("格式化 JSON 内容", "Pretty-print JSON payload")) {
						st.mode = "json"
					}
				}
				if searchOptChip(c, p, "dbg-var-wrap", a.tr("自动换行", "Wrap"), st.wrap, a.tr("切换软换行 / 横向滚动", "Toggle soft wrap")) {
					st.wrap = !st.wrap
				}
				if st.loading {
					loading.Arc(c, loading.Options{Size: 11, Color: p.Accent})
					ui.Text(c, a.tr("正在获取完整值…", "Loading full value…")).FontSize(10.5).TextColor(p.Accent).SingleLine()
				} else {
					ui.Textf(c, a.tr("%d 字符 · %d B", "%d chars · %d B"), charCount, byteCount).
						FontSize(10.5).TextColor(p.TextDim).FontFeatures("tnum").SingleLine()
				}
				ui.Box(c).Grow(1)
				if effMode != "raw" {
					if wincPillBtn(c, p, "dbg-var-copy-raw", a.tr("复制原始值", "Copy Raw"), false) {
						c.WriteClipboard(st.rawValue)
						a.notifyToast(a.tr("已复制原始值", "Copied Raw Value"), fmt.Sprintf("%d chars", utf8.RuneCountInString(st.rawValue)), "info")
					}
				}
				if wincPillBtn(c, p, "dbg-var-copy", a.tr("复制", "Copy"), true) {
					c.WriteClipboard(displayText)
					a.notifyToast(a.tr("已复制完整值", "Copied Full Value"), fmt.Sprintf("%d chars", charCount), "info")
				}
			})

			// Body: scrollable selectable full text
			fontSize := float32(12)
			if a.cfg.FontSize > 0 {
				fontSize = max(float32(11), min(float32(14), a.cfg.FontSize-0.5))
			}
			renderContent := func() {
				txt := ui.Text(c.Key("dbg-var-body-text"), displayText).
					FontSize(fontSize).TextColor(p.Text).Selectable()
				if a.cfg.FontFamily != "" {
					txt.Font(a.cfg.FontFamily)
				}
				if st.wrap {
					txt.FillWidth()
				} else {
					txt.SingleLine()
				}
			}
			if st.wrap {
				ui.Scroll(c.Key("dbg-var-vscroll")).Grow(1).FillWidth().Background(p.CardBg).Children(func() {
					ui.Column(c).FillWidth().Padding(12, 14).Children(renderContent)
				})
			} else {
				ui.Scroll(c.Key("dbg-var-vscroll-nw")).Grow(1).FillWidth().Background(p.CardBg).Children(func() {
					ui.ScrollHorizontal(c.Key("dbg-var-hscroll-nw")).FillWidth().Children(func() {
						ui.Column(c).Padding(12, 14).Children(func() {
							lines := strings.Split(displayText, "\n")
							ui.Column(c).Gap(2).Selectable().Children(func() {
								for i, ln := range lines {
									t := ui.Text(c.Key(fmt.Sprintf("dbg-var-ln-%d", i)), ln).FontSize(fontSize).TextColor(p.Text).SingleLine()
									if a.cfg.FontFamily != "" {
										t.Font(a.cfg.FontFamily)
									}
								}
							})
						})
					})
				})
			}
		})
	})
}
