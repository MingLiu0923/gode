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
	IconPull = IconSpec{
		SFName:   "arrow.down",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<line x1="8" y1="3" x2="8" y2="12.5"/><polyline points="4.5 9 8 12.5 11.5 9"/>`),
	}
	IconPush = IconSpec{
		SFName:   "arrow.up",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<line x1="8" y1="13" x2="8" y2="3.5"/><polyline points="4.5 7 8 3.5 11.5 7"/>`),
	}
	IconUndo = IconSpec{
		SFName:   "arrow.uturn.backward",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<polyline points="5.5 4 2.5 7 5.5 10"/><path d="M3 7h6.5a3.5 3.5 0 0 1 0 7H7"/>`),
	}
	IconMinus = IconSpec{
		SFName:   "minus",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<line x1="3.5" y1="8" x2="12.5" y2="8"/>`),
	}
	IconClear = IconSpec{
		SFName:   "trash",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<polyline points="3 4.5 13 4.5"/><path d="M5 4.5V3.2A1 1 0 0 1 6 2.2h4a1 1 0 0 1 1 1v1.3"/><path d="M4.2 4.5l.7 8.5a1.2 1.2 0 0 0 1.2 1h3.8a1.2 1.2 0 0 0 1.2-1l.7-8.5"/>`),
	}
	IconAlert = IconSpec{
		SFName:   "exclamationmark.triangle",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M8 2.6L13.8 13H2.2L8 2.6Z"/><line x1="8" y1="6.4" x2="8" y2="9.4"/><circle cx="8" cy="11.2" r="0.6"/>`),
	}
	IconImage = IconSpec{
		SFName:   "photo",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="2" y="3" width="12" height="10" rx="1.8"/><circle cx="5.6" cy="6.4" r="1.1"/><path d="M2.6 11.4l3-3 2.4 2.2 1.8-1.8 3.6 2.6"/>`),
	}
	IconNewWindow = IconSpec{
		SFName:   "macwindow.badge.plus",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="2" y="3" width="12" height="10" rx="1.8"/><line x1="2" y1="6" x2="14" y2="6"/><line x1="10.5" y1="8.2" x2="10.5" y2="11.6"/><line x1="8.8" y1="9.9" x2="12.2" y2="9.9"/>`),
	}
	IconOpenExternal = IconSpec{
		SFName:   "arrow.up.right.square",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="2.5" y="3.5" width="10" height="10" rx="1.8"/><polyline points="8.5 3.5 13 3.5 13 8"/><line x1="7.5" y1="9" x2="13" y2="3.5"/>`),
	}
	IconPalette = IconSpec{
		SFName:   "paintpalette",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M8 2.2a5.8 5.8 0 1 0 0 11.6c1 0 1.6-.6 1.6-1.4 0-.5-.2-.9-.4-1.2-.2-.3-.1-.8.4-.8h1.5a2.7 2.7 0 0 0 2.7-2.7A5.6 5.6 0 0 0 8 2.2Z"/><circle cx="5.4" cy="6.6" r="0.8"/><circle cx="7.8" cy="5" r="0.8"/><circle cx="10.4" cy="6.2" r="0.8"/>`),
	}
	IconKeyboard = IconSpec{
		SFName:   "keyboard",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="1.8" y="4" width="12.4" height="8" rx="1.6"/><line x1="4.2" y1="6.8" x2="5.6" y2="6.8"/><line x1="7.3" y1="6.8" x2="8.7" y2="6.8"/><line x1="10.4" y1="6.8" x2="11.8" y2="6.8"/><line x1="5" y1="9.6" x2="11" y2="9.6"/>`),
	}
	IconGlobe = IconSpec{
		SFName:   "globe",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<circle cx="8" cy="8" r="5.6"/><ellipse cx="8" cy="8" rx="2.6" ry="5.6"/><line x1="2.4" y1="8" x2="13.6" y2="8"/>`),
	}
	IconInfo = IconSpec{
		SFName:   "info.circle",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<circle cx="8" cy="8" r="5.6"/><line x1="8" y1="7.2" x2="8" y2="11"/><circle cx="8" cy="5.2" r="0.5"/>`),
	}
	IconDownload = IconSpec{
		SFName:   "arrow.down.circle",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<circle cx="8" cy="8" r="5.6"/><line x1="8" y1="5" x2="8" y2="10.5"/><polyline points="5.6 8.2 8 10.6 10.4 8.2"/>`),
	}
	IconCopy = IconSpec{
		SFName:   "doc.on.doc",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="5.5" y="5" width="7.5" height="8.5" rx="1.3"/><path d="M10.5 5V3.6A1.3 1.3 0 0 0 9.2 2.3H4.3A1.3 1.3 0 0 0 3 3.6v6.2A1.3 1.3 0 0 0 4.3 11H5.5"/>`),
	}
	IconCheck = IconSpec{
		SFName:   "checkmark",
		Weight:   sfsymbols.Medium,
		Fallback: svg16(`<polyline points="3.5 8.5 6.6 11.5 12.6 4.8"/>`),
	}
	IconSplit = IconSpec{
		SFName:   "rectangle.split.2x1",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<rect x="2" y="2.8" width="12" height="10.4" rx="1.8"/><line x1="8" y1="2.8" x2="8" y2="13.2"/>`),
	}
	IconDiff = IconSpec{
		SFName:   "plus.forwardslash.minus",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<line x1="3" y1="5.2" x2="7.2" y2="5.2"/><line x1="5.1" y1="3.1" x2="5.1" y2="7.3"/><line x1="8.8" y1="10.8" x2="13" y2="10.8"/><line x1="11.8" y1="3.4" x2="4.2" y2="12.6"/>`),
	}
	IconRefresh = IconSpec{
		SFName:   "arrow.triangle.2.circlepath",
		Weight:   sfsymbols.Regular,
		Fallback: svg16(`<path d="M12.8 6.4A5 5 0 0 0 4 4.8"/><polyline points="13 3.4 13 6.5 9.9 6.5"/><path d="M3.2 9.6A5 5 0 0 0 12 11.2"/><polyline points="3 12.6 3 9.5 6.1 9.5"/>`),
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

// drawLangBadge renders a Winc-style borderless micro-monogram language icon
// (e.g. GO in cyan, JA in Java orange-red, TS in cobalt, PY in blue, RS in rust)
// with whisper-light translucent tint and zero heavy box borders so file trees
// and tabs stay airy, crisp, and immediately scannable on both Light and Dark themes.
func drawLangBadge(c *ui.Context, label string, darkCol, lightCol ui.Color, p Palette) {
	col := darkCol
	bgA := float32(0.105)
	if !p.Dark {
		col = lightCol
		bgA = 0.08
	}
	fontSize := float32(7.9)
	if len(label) == 1 {
		fontSize = 8.6
	}
	ui.Row(c).Width(17).Height(14).Shrink(0).Center().Radius(3).
		Background(col.Alpha(bgA)).Children(func() {
		ui.Text(c, label).FontSize(fontSize).Bold().TextColor(col).SingleLine()
	})
}

// DrawFileIcon renders a distinct, high-clarity Winc-style borderless file icon
// across Go, Java, TypeScript, JavaScript, Python, Rust, Kotlin, C/C++, Swift,
// Zig, Protobuf, SQL, Web, Config, Build manifests, Shell, Markdown, and Media.
func DrawFileIcon(c *ui.Context, name string, p Palette) {
	lower := strings.ToLower(name)
	switch {
	// Go
	case strings.HasSuffix(lower, "_test.go"):
		drawLangBadge(c, "GT", ui.Hex("#58DBA8"), ui.Hex("#0F7A54"), p)
	case strings.HasSuffix(lower, ".go"):
		drawLangBadge(c, "GO", ui.Hex("#4AD4F2"), ui.Hex("#00799A"), p)
	case lower == "go.mod" || lower == "go.sum" || lower == "go.work":
		DrawIcon(c, IconCube, 13.5, pickThemeColor(p, "#4AD4F2", "#00799A"))

	// Java & JVM (Maven / Gradle / Kotlin / Scala)
	case strings.HasSuffix(lower, "test.java") || strings.HasSuffix(lower, "tests.java"):
		drawLangBadge(c, "JT", ui.Hex("#5FD19F"), ui.Hex("#127A56"), p)
	case strings.HasSuffix(lower, ".java"):
		drawLangBadge(c, "JA", ui.Hex("#F58359"), ui.Hex("#C5431A"), p)
	case lower == "pom.xml":
		drawLangBadge(c, "MV", ui.Hex("#D48CF0"), ui.Hex("#8635A6"), p)
	case strings.HasPrefix(lower, "build.gradle") || strings.HasPrefix(lower, "settings.gradle") || strings.HasSuffix(lower, ".gradle"):
		drawLangBadge(c, "GR", ui.Hex("#50D1BD"), ui.Hex("#0F7B6C"), p)
	case strings.HasSuffix(lower, ".kt") || strings.HasSuffix(lower, ".kts"):
		drawLangBadge(c, "KT", ui.Hex("#B88FFF"), ui.Hex("#693B9E"), p)
	case strings.HasSuffix(lower, ".scala"):
		drawLangBadge(c, "SC", ui.Hex("#F06C6C"), ui.Hex("#BF2D2D"), p)

	// TypeScript, JavaScript & Web Frameworks
	case strings.HasSuffix(lower, ".tsx"):
		drawLangBadge(c, "TX", ui.Hex("#5BD7EC"), ui.Hex("#097B9E"), p)
	case strings.HasSuffix(lower, ".ts") || strings.HasSuffix(lower, ".mts") || strings.HasSuffix(lower, ".cts"):
		drawLangBadge(c, "TS", ui.Hex("#6AAEFF"), ui.Hex("#1E60B5"), p)
	case strings.HasSuffix(lower, ".jsx"):
		drawLangBadge(c, "JX", ui.Hex("#6AD4E6"), ui.Hex("#0C7793"), p)
	case strings.HasSuffix(lower, ".js") || strings.HasSuffix(lower, ".mjs") || strings.HasSuffix(lower, ".cjs"):
		drawLangBadge(c, "JS", ui.Hex("#F0CC59"), ui.Hex("#9D6E00"), p)
	case strings.HasSuffix(lower, ".vue"):
		drawLangBadge(c, "VU", ui.Hex("#5AD09A"), ui.Hex("#178054"), p)
	case strings.HasSuffix(lower, ".svelte"):
		drawLangBadge(c, "SV", ui.Hex("#F77E54"), ui.Hex("#C93E14"), p)
	case lower == "package.json" || lower == "tsconfig.json" || lower == "jsconfig.json":
		DrawIcon(c, IconCube, 13.5, pickThemeColor(p, "#5FBFA0", "#147D5B"))

	// Python
	case strings.HasSuffix(lower, ".py") || strings.HasSuffix(lower, ".pyi"):
		drawLangBadge(c, "PY", ui.Hex("#73ADFF"), ui.Hex("#265EA6"), p)
	case lower == "pyproject.toml" || lower == "requirements.txt" || lower == "setup.py":
		DrawIcon(c, IconCube, 13.5, pickThemeColor(p, "#73ADFF", "#265EA6"))

	// Rust
	case strings.HasSuffix(lower, ".rs"):
		drawLangBadge(c, "RS", ui.Hex("#EC8A62"), ui.Hex("#B53E0B"), p)
	case lower == "cargo.toml" || lower == "cargo.lock":
		DrawIcon(c, IconCube, 13.5, pickThemeColor(p, "#EC8A62", "#B53E0B"))

	// C / C++ / Swift / Zig / Lua / Ruby / PHP / Dart
	case strings.HasSuffix(lower, ".cpp") || strings.HasSuffix(lower, ".cc") || strings.HasSuffix(lower, ".cxx") || strings.HasSuffix(lower, ".hpp"):
		drawLangBadge(c, "C+", ui.Hex("#93A3FF"), ui.Hex("#3B4DB2"), p)
	case strings.HasSuffix(lower, ".c") || strings.HasSuffix(lower, ".h"):
		drawLangBadge(c, "C", ui.Hex("#82ACDC"), ui.Hex("#365C8C"), p)
	case strings.HasSuffix(lower, ".swift"):
		drawLangBadge(c, "SW", ui.Hex("#F87F5D"), ui.Hex("#CC3E1C"), p)
	case strings.HasSuffix(lower, ".zig"):
		drawLangBadge(c, "ZG", ui.Hex("#F5AF52"), ui.Hex("#AF6200"), p)
	case strings.HasSuffix(lower, ".lua"):
		drawLangBadge(c, "LU", ui.Hex("#82ABFA"), ui.Hex("#2758BF"), p)
	case strings.HasSuffix(lower, ".rb"):
		drawLangBadge(c, "RB", ui.Hex("#F06E7A"), ui.Hex("#BE2937"), p)
	case strings.HasSuffix(lower, ".php"):
		drawLangBadge(c, "PH", ui.Hex("#9B95F2"), ui.Hex("#4F48AD"), p)
	case strings.HasSuffix(lower, ".dart"):
		drawLangBadge(c, "DT", ui.Hex("#58C6F2"), ui.Hex("#0A72A8"), p)

	// IDL / Data / Web / Infra
	case strings.HasSuffix(lower, ".proto"):
		drawLangBadge(c, "PB", ui.Hex("#C79CF8"), ui.Hex("#753CC2"), p)
	case strings.HasSuffix(lower, ".graphql") || strings.HasSuffix(lower, ".gql"):
		drawLangBadge(c, "GQ", ui.Hex("#ED74B8"), ui.Hex("#B82679"), p)
	case strings.HasSuffix(lower, ".sql"):
		drawLangBadge(c, "SQ", ui.Hex("#5DCEC7"), ui.Hex("#107C75"), p)
	case strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm"):
		drawLangBadge(c, "HT", ui.Hex("#F0825F"), ui.Hex("#C24722"), p)
	case strings.HasSuffix(lower, ".css") || strings.HasSuffix(lower, ".scss") || strings.HasSuffix(lower, ".less"):
		drawLangBadge(c, "CS", ui.Hex("#69ADF5"), ui.Hex("#205FB0"), p)
	case strings.HasPrefix(lower, "dockerfile") || strings.HasPrefix(lower, "docker-compose"):
		drawLangBadge(c, "DK", ui.Hex("#56B4F8"), ui.Hex("#185EB2"), p)
	case strings.HasSuffix(lower, ".tf") || strings.HasSuffix(lower, ".tfvars"):
		drawLangBadge(c, "TF", ui.Hex("#A88BF5"), ui.Hex("#613DC2"), p)
	case strings.HasSuffix(lower, ".xml"):
		drawLangBadge(c, "XM", ui.Hex("#E7A860"), ui.Hex("#A25F13"), p)
	case strings.HasSuffix(lower, ".json") || strings.HasSuffix(lower, ".jsonc"):
		DrawIcon(c, IconBraces, 13.5, p.Warning)
	case strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".toml") || strings.HasSuffix(lower, ".env") || strings.HasSuffix(lower, ".properties") || strings.HasSuffix(lower, ".ini") || lower == ".gitignore" || lower == ".gitattributes":
		DrawIcon(c, IconSliders, 13.5, p.Error.Alpha(0.85))
	case strings.HasSuffix(lower, ".sh") || strings.HasSuffix(lower, ".zsh") || strings.HasSuffix(lower, ".bash") || lower == "makefile" || lower == "gnumakefile":
		DrawIcon(c, IconTerm, 13.5, p.GitAdd)
	case strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".mdx") || strings.HasSuffix(lower, ".markdown"):
		drawLangBadge(c, "MD", p.Accent, p.Accent, p)
	case strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg") || strings.HasSuffix(lower, ".gif") || strings.HasSuffix(lower, ".webp") || strings.HasSuffix(lower, ".svg") || strings.HasSuffix(lower, ".ico"):
		DrawIcon(c, IconImage, 13.5, p.AIViolet)
	default:
		DrawIcon(c, IconFile, 13.5, p.TextMuted)
	}
}

func pickThemeColor(p Palette, darkHex, lightHex string) ui.Color {
	if p.Dark {
		return ui.Hex(darkHex)
	}
	return ui.Hex(lightHex)
}

func svg16(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

func svg16Fill(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" fill="currentColor" stroke="none">` + body + `</svg>`))
}
