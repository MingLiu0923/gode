package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/theme"
)

type mediaAsset struct {
	src     ui.ImageSource
	width   float32
	height  float32
	sizeB   int64
	isSVG   bool
	loadErr string
}

func isMediaPreviewFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".svg":
		return true
	default:
		return false
	}
}

func isMarkdownFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".md" || ext == ".markdown"
}

func (a *App) loadMediaAsset(absPath string) *mediaAsset {
	if a.mediaCache == nil {
		a.mediaCache = make(map[string]*mediaAsset)
	}
	if cached, ok := a.mediaCache[absPath]; ok {
		return cached
	}
	asset := &mediaAsset{}
	data, err := os.ReadFile(absPath)
	if err != nil {
		asset.loadErr = err.Error()
		a.mediaCache[absPath] = asset
		return asset
	}
	asset.sizeB = int64(len(data))
	if strings.EqualFold(filepath.Ext(absPath), ".svg") {
		asset.isSVG = true
		svg, sErr := ui.ParseSVG(data)
		if sErr != nil {
			asset.loadErr = sErr.Error()
		} else {
			asset.src = svg
			asset.width, asset.height = svg.Size()
		}
	} else {
		bm, bErr := ui.DecodeBitmap(data)
		if bErr != nil {
			asset.loadErr = bErr.Error()
		} else {
			asset.src = bm
			w, h := bm.Size()
			asset.width, asset.height = float32(w), float32(h)
		}
	}
	a.mediaCache[absPath] = asset
	return asset
}

func formatBytes(b int64) string {
	switch {
	case b >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(b)/(1024*1024))
	case b >= 1024:
		return fmt.Sprintf("%.1f KB", float64(b)/1024)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// mediaPreviewPane renders GPU-accelerated PNG/JPG/GIF/SVG previews in Winc style.
func (a *App) mediaPreviewPane(c *ui.Context, p theme.Palette, tab *editorTab) {
	asset := a.loadMediaAsset(tab.doc.AbsPath)

	ui.Column(c).Grow(1).FillWidth().Children(func() {
		ui.Row(c).Height(32).Padding(0, 12).Gap(10).AlignItems(ui.Center).
			Background(p.GroupBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Text(c, filepath.Base(tab.doc.RelPath)).FontSize(12).Bold().TextColor(p.Text)
			if asset.width > 0 && asset.height > 0 {
				ui.Textf(c, "%.0f × %.0f px", asset.width, asset.height).FontSize(11).TextColor(p.TextMuted)
			}
			ui.Text(c, formatBytes(asset.sizeB)).FontSize(11).TextColor(p.TextDim)
			ui.Box(c).Grow(1)
			if asset.isSVG {
				if wincPillBtn(c, p, "svg-toggle-src", "切换 SVG 源码", a.svgSourceMode) {
					a.svgSourceMode = !a.svgSourceMode
				}
			}
		})

		if asset.isSVG && a.svgSourceMode {
			a.editorPane(c, p, tab)
			return
		}

		if asset.loadErr != "" || asset.src == nil {
			ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
				ui.Text(c, "无法预览此媒体文件").FontSize(13).Bold().TextColor(p.Text)
				ui.Text(c, asset.loadErr).FontSize(11.5).TextColor(p.Error)
			})
			return
		}

		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(28).Center().Children(func() {
				dispW, dispH := asset.width, asset.height
				if dispW <= 0 || dispH <= 0 {
					dispW, dispH = 320, 320
				}
				const maxSide float32 = 640
				if dispW > maxSide || dispH > maxSide {
					scale := maxSide / max(dispW, dispH)
					dispW *= scale
					dispH *= scale
				}
				ui.Box(c).Padding(14).Radius(theme.RadiusIsland).Background(p.GroupBg).
					BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Image(c, asset.src).Width(dispW).Height(dispH)
				})
			})
		})
	})
}

// markdownPreviewScroll renders clean, readable Markdown typography for .md files.
func (a *App) markdownPreviewScroll(c *ui.Context, p theme.Palette, text string) {
	lines := strings.Split(text, "\n")
	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(20, 28).Gap(6).Children(func() {
			inCode := false
			var codeBuf []string
			flushCode := func(idx int) {
				if len(codeBuf) == 0 {
					return
				}
				block := strings.Join(codeBuf, "\n")
				ui.Box(c.Key(fmt.Sprintf("md-code-%d", idx))).FillWidth().Padding(10, 12).
					Radius(theme.RadiusTab).Background(p.GroupBg).BorderWidth(1).BorderColor(p.Border).Children(func() {
					ui.Text(c, block).FontSize(12).TextColor(p.SynText)
				})
				codeBuf = nil
			}

			for i, raw := range lines {
				trim := strings.TrimSpace(raw)
				if strings.HasPrefix(trim, "```") {
					if inCode {
						flushCode(i)
						inCode = false
					} else {
						inCode = true
					}
					continue
				}
				if inCode {
					codeBuf = append(codeBuf, raw)
					continue
				}
				switch {
				case trim == "":
					ui.Box(c).Height(4)
				case trim == "---" || trim == "***":
					ui.Box(c).FillWidth().Height(1).Background(p.Border).Margin(6, 0)
				case strings.HasPrefix(trim, "### "):
					ui.Text(c, strings.TrimPrefix(trim, "### ")).FontSize(14).Bold().TextColor(p.Text).Padding(6, 0, 2, 0)
				case strings.HasPrefix(trim, "## "):
					ui.Text(c, strings.TrimPrefix(trim, "## ")).FontSize(16.5).Bold().TextColor(p.Text).Padding(10, 0, 2, 0)
				case strings.HasPrefix(trim, "# "):
					ui.Text(c, strings.TrimPrefix(trim, "# ")).FontSize(21).Bold().TextColor(p.Text).Padding(4, 0, 4, 0)
				case strings.HasPrefix(trim, "> "):
					ui.Row(c).FillWidth().Padding(4, 10).BorderWidth(0, 0, 0, 3).BorderColor(p.Accent).Background(p.Hover).Children(func() {
						ui.Text(c, strings.TrimPrefix(trim, "> ")).FontSize(12.5).TextColor(p.TextMuted).Grow(1)
					})
				case strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* "):
					ui.Row(c).FillWidth().Gap(8).Padding(0, 0, 0, 10).Children(func() {
						ui.Text(c, "•").FontSize(12.5).Bold().TextColor(p.Accent)
						ui.Text(c, trim[2:]).FontSize(12.5).TextColor(p.Text).Grow(1)
					})
				default:
					ui.Text(c, trim).FontSize(12.5).TextColor(p.Text)
				}
			}
			if inCode {
				flushCode(len(lines))
			}
		})
	})
}
