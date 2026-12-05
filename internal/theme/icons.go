package theme

import (
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

// IconSpec pairs a native macOS SF Symbol name with a crisp 16x16 Winc-weight
// (1.35px stroke) SVG fallback for Linux/Windows or older macOS.
type IconSpec struct {
	SFName   string
	Weight   sfsymbols.Weight
	Fallback *ui.SVG
}

var (
	IconSidebar = IconSpec{
		SFName:   "sidebar.left",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="2" y="2.5" width="12" height="11" rx="2"/><line x1="6" y1="2.5" x2="6" y2="13.5"/>`),
	}
	IconFolder = IconSpec{
		SFName:   "folder",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h3l1.3 1.5h4.7A1.5 1.5 0 0 1 14 6v5.5A1.5 1.5 0 0 1 12.5 13h-9A1.5 1.5 0 0 1 2 11.5v-7Z"/>`),
	}
	IconFolderFill = IconSpec{
		SFName:   "folder.fill",
		Weight:   sfsymbols.Regular,
		Fallback: svg16Fill(`<path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h3l1.3 1.5h4.7A1.5 1.5 0 0 1 14 6v5.5A1.5 1.5 0 0 1 12.5 13h-9A1.5 1.5 0 0 1 2 11.5v-7Z"/>`),
	}
	IconSearch = IconSpec{
		SFName:   "magnifyingglass",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<circle cx="7.2" cy="7.2" r="4.5"/><line x1="10.6" y1="10.6" x2="13.8" y2="13.8"/>`),
	}
	IconGit = IconSpec{
		SFName:   "arrow.triangle.branch",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<circle cx="4.5" cy="4" r="1.6"/><circle cx="11.5" cy="4" r="1.6"/><circle cx="4.5" cy="12" r="1.6"/><path d="M4.5 5.6v4.8M11.5 5.6c0 2.6-7 1.8-7 4.8"/>`),
	}
	IconClock = IconSpec{
		SFName:   "arrow.clockwise",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M13 8a5 5 0 1 1-1.4-3.5L13 6"/><polyline points="13 2.8 13 6 9.8 6"/>`),
	}
	IconBack = IconSpec{
		SFName:   "chevron.left",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<polyline points="10 3.5 5.5 8 10 12.5"/>`),
	}
	IconForward = IconSpec{
		SFName:   "chevron.right",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<polyline points="6 3.5 10.5 8 6 12.5"/>`),
	}
	IconPlay = IconSpec{
		SFName:   "play.fill",
		Weight:   sfsymbols.Regular,
		Fallback: svg16Fill(`<polygon points="4.5 3 13 8 4.5 13 4.5 3"/>`),
	}
	IconStop = IconSpec{
		SFName:   "stop.fill",
		Weight:   sfsymbols.Regular,
		Fallback: svg16Fill(`<rect x="4" y="4" width="8" height="8" rx="1.5"/>`),
	}
	IconStepOvr = IconSpec{
		SFName:   "arrow.uturn.right",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<path d="M3 8a5 5 0 0 1 9-3l1.5 1.5"/><polyline points="13.5 3.5 13.5 6.5 10.5 6.5"/><circle cx="8" cy="11.5" r="1.4"/>`),
	}
	IconStepIn = IconSpec{
		SFName:   "arrow.down.to.line",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<line x1="8" y1="2.5" x2="8" y2="10"/><polyline points="5.2 7.4 8 10.2 10.8 7.4"/><circle cx="8" cy="12.8" r="1.2"/>`),
	}
	IconPanel = IconSpec{
		SFName:   "rectangle.bottomthird.inset.filled",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="2" y="2.5" width="12" height="11" rx="2"/><line x1="2" y1="10" x2="14" y2="10"/>`),
	}
	IconDockR = IconSpec{
		SFName:   "rectangle.rightthird.inset.filled",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="2" y="2.5" width="12" height="11" rx="2"/><line x1="10" y1="2.5" x2="10" y2="13.5"/>`),
	}
	IconMax = IconSpec{
		SFName:   "arrow.up.left.and.arrow.down.right",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<polyline points="9.5 2.5 13.5 2.5 13.5 6.5"/><polyline points="6.5 13.5 2.5 13.5 2.5 9.5"/><line x1="13.5" y1="2.5" x2="9" y2="7"/><line x1="2.5" y1="13.5" x2="7" y2="9"/>`),
	}
	IconGear = IconSpec{
		SFName:   "gearshape",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<circle cx="8" cy="8" r="2.2"/><circle cx="8" cy="8" r="5.5" stroke-dasharray="2.4 2.1"/>`),
	}
	IconClose = IconSpec{
		SFName:   "xmark",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<line x1="4" y1="4" x2="12" y2="12"/><line x1="12" y1="4" x2="4" y2="12"/>`),
	}
	IconPlus = IconSpec{
		SFName:   "plus",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<line x1="8" y1="3.5" x2="8" y2="12.5"/><line x1="3.5" y1="8" x2="12.5" y2="8"/>`),
	}
	IconFile = IconSpec{
		SFName:   "doc.text",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M9.5 2H4.2A1.2 1.2 0 0 0 3 3.2v9.6A1.2 1.2 0 0 0 4.2 14h7.6a1.2 1.2 0 0 0 1.2-1.2V5.5L9.5 2Z"/><polyline points="9.5 2 9.5 5.5 13 5.5"/>`),
	}
	IconChevR = IconSpec{
		SFName:   "chevron.right",
		Weight:   sfsymbols.Light,
		Fallback: svg16(`<polyline points="6.2 4 10.2 8 6.2 12"/>`),
	}
	IconChevD = IconSpec{
		SFName:   "chevron.down",
		Weight:   sfsymbols.Light,
		Fallback: svg16(`<polyline points="4 6.2 8 10.2 12 6.2"/>`),
	}
	IconStash = IconSpec{
		SFName:   "archivebox",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="2" y="3" width="12" height="3" rx="1"/><path d="M3 6v6.5A1.5 1.5 0 0 0 4.5 14h7a1.5 1.5 0 0 0 1.5-1.5V6"/><line x1="6.5" y1="9" x2="9.5" y2="9"/>`),
	}
	IconCode = IconSpec{
		SFName:   "chevron.left.forwardslash.chevron.right",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<polyline points="5.5 4.5 2.5 8 5.5 11.5"/><polyline points="10.5 4.5 13.5 8 10.5 11.5"/><line x1="9" y1="3.5" x2="7" y2="12.5"/>`),
	}
	IconTest = IconSpec{
		SFName:   "checkmark.seal",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<circle cx="8" cy="8" r="5.5"/><polyline points="5.5 8 7.2 9.8 10.8 6.2"/>`),
	}
	IconCube = IconSpec{
		SFName:   "shippingbox",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<polygon points="8 2 13.5 5 13.5 11 8 14 2.5 11 2.5 5 8 2"/><line x1="8" y1="8" x2="8" y2="14"/><line x1="8" y1="8" x2="13.5" y2="5"/><line x1="8" y1="8" x2="2.5" y2="5"/>`),
	}
	IconBraces = IconSpec{
		SFName:   "curlybraces",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M5.5 3C4.2 3 4 3.8 4 5v1.6c0 .8-.5 1.4-1.3 1.4.8 0 1.3.6 1.3 1.4V11c0 1.2.2 2 1.5 2M10.5 3c1.3 0 1.5.8 1.5 2v1.6c0 .8.5 1.4 1.3 1.4-.8 0-1.3.6-1.3 1.4V11c0 1.2-.2 2-1.5 2"/>`),
	}
	IconSliders = IconSpec{
		SFName:   "slider.horizontal.3",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<line x1="2.5" y1="4.5" x2="13.5" y2="4.5"/><line x1="2.5" y1="8" x2="13.5" y2="8"/><line x1="2.5" y1="11.5" x2="13.5" y2="11.5"/>`),
	}
	IconTerm = IconSpec{
		SFName:   "terminal",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="2" y="3" width="12" height="10" rx="2"/><polyline points="4.8 6.5 7 8.5 4.8 10.5"/><line x1="8.2" y1="10.5" x2="11.2" y2="10.5"/>`),
	}
	IconAI = IconSpec{
		SFName:   "sparkles",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M8 2.2l1.2 3.8L13 7.2 9.2 8.4 8 12.2 6.8 8.4 3 7.2l3.8-1.2L8 2.2Z"/>`),
	}
	IconDebug = IconSpec{
		SFName:   "ladybug",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<ellipse cx="8" cy="8.5" rx="3.5" ry="4.2"/><line x1="8" y1="4.3" x2="8" y2="12.7"/><line x1="3" y1="7" x2="4.6" y2="7.5"/><line x1="11.4" y1="7.5" x2="13" y2="7"/><line x1="3" y1="10.2" x2="4.6" y2="9.7"/><line x1="11.4" y1="9.7" x2="13" y2="10.2"/>`),
	}
	IconProfiler = IconSpec{
		SFName:   "flame",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M8.4 2.2C9.8 4.4 12 5.8 12 9a4 4 0 1 1-8 0c0-1.6.7-3 1.7-4.1.2 1.1.8 1.8 1.5 2-.1-1.8.4-3.3 1.2-4.7Z"/>`),
	}
	IconSmartStep = IconSpec{
		SFName:   "arrow.turn.down.right",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<path d="M3.5 3.5v5h8.5"/><polyline points="9.2 5.8 12 8.5 9.2 11.2"/>`),
	}
	IconFolderOpen = IconSpec{
		SFName:   "folder.fill",
		Weight:   sfsymbols.Regular,
		Fallback: svg16Fill(`<path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h3l1.3 1.5h4.7A1.5 1.5 0 0 1 14 6v5.5A1.5 1.5 0 0 1 12.5 13h-9A1.5 1.5 0 0 1 2 11.5v-7Z"/>`),
	}
	IconNewFile = IconSpec{
		SFName:   "doc.badge.plus",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M9 2H4.2A1.2 1.2 0 0 0 3 3.2v9.6A1.2 1.2 0 0 0 4.2 14h7.6a1.2 1.2 0 0 0 1.2-1.2V6L9 2Z"/><line x1="8" y1="7" x2="8" y2="11.4"/><line x1="5.8" y1="9.2" x2="10.2" y2="9.2"/>`),
	}
	IconNewFolder = IconSpec{
		SFName:   "folder.badge.plus",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h3l1.3 1.5h4.7A1.5 1.5 0 0 1 14 6v5.5A1.5 1.5 0 0 1 12.5 13h-9A1.5 1.5 0 0 1 2 11.5v-7Z"/><line x1="8" y1="6.8" x2="8" y2="10.8"/><line x1="6" y1="8.8" x2="10" y2="8.8"/>`),
	}
	IconCollapseAll = IconSpec{
		SFName:   "rectangle.compress.vertical",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="2.5" y="6.2" width="11" height="3.6" rx="1"/><polyline points="6 3 8 4.8 10 3"/><polyline points="6 13 8 11.2 10 13"/>`),
	}
	IconLocate = IconSpec{
		SFName:   "scope",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<circle cx="8" cy="8" r="4.5"/><line x1="8" y1="1.8" x2="8" y2="4.2"/><line x1="8" y1="11.8" x2="8" y2="14.2"/><line x1="1.8" y1="8" x2="4.2" y2="8"/><line x1="11.8" y1="8" x2="14.2" y2="8"/>`),
	}
	IconCommand = IconSpec{
		SFName:   "command",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="5.5" y="5.5" width="5" height="5"/><circle cx="4.2" cy="4.2" r="1.4"/><circle cx="11.8" cy="4.2" r="1.4"/><circle cx="4.2" cy="11.8" r="1.4"/><circle cx="11.8" cy="11.8" r="1.4"/>`),
	}
	IconSymbol = IconSpec{
		SFName:   "list.bullet.indent",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<line x1="3" y1="4.5" x2="13" y2="4.5"/><line x1="5.5" y1="8" x2="13" y2="8"/><line x1="5.5" y1="11.5" x2="13" y2="11.5"/>`),
	}
)

// DrawIcon draws a native macOS SF Symbol (HiDPI, optically balanced via Natural)
// with an automatic crisp 16x16 SVG fallback on Linux/Windows.
func DrawIcon(c *ui.Context, ic IconSpec, size float32, color ui.Color) {
	sfsymbols.Symbol(c, ic.SFName).
		Size(size).
		Weight(ic.Weight).
		Color(color).
		Natural().
		Fallback(ic.Fallback)
}

// DrawFileIcon renders a Winc-inspired crisp language-specific file icon.
func DrawFileIcon(c *ui.Context, name string, p Palette) {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, "_test.go"):
		DrawIcon(c, IconTest, 13, p.GitAdd)
	case strings.HasSuffix(lower, ".go"):
		DrawIcon(c, IconCode, 13, p.SynType)
	case lower == "go.mod" || lower == "go.sum":
		DrawIcon(c, IconCube, 13.5, p.Warning)
	case strings.HasSuffix(lower, ".json"):
		DrawIcon(c, IconBraces, 13.5, p.Warning)
	case strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".toml") || strings.HasSuffix(lower, ".env"):
		DrawIcon(c, IconSliders, 13.5, p.Error.Alpha(0.85))
	case strings.HasSuffix(lower, ".sh") || strings.HasSuffix(lower, ".zsh"):
		DrawIcon(c, IconTerm, 13.5, p.GitAdd)
	case strings.HasSuffix(lower, ".md"):
		DrawIcon(c, IconFile, 13.5, p.Accent)
	default:
		DrawIcon(c, IconFile, 13.5, p.TextMuted)
	}
}

func svg16(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

func svg16Fill(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" fill="currentColor" stroke="none">` + body + `</svg>`))
}
