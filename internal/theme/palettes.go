package theme

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// ID identifies a Winc-aligned palette preset.
type ID string

const (
	Dark     ID = "dark"     // Winc 夜航 (Default)
	Light    ID = "light"    // Winc 晴昼
	Ember    ID = "ember"    // 炭火 Ember
	Midnight ID = "midnight" // 深夜 Midnight
	System   ID = "system"   // 跟随系统
)

// Preset describes a selectable palette in Settings.
type Preset struct {
	ID      ID
	Name    string
	Sub     string
	Dark    bool
	SwatchA ui.Color // FrameBg preview
	SwatchB ui.Color // CardBg preview
	SwatchC ui.Color // Accent preview
}

// AllPresets returns the selectable Winc palettes in display order.
func AllPresets() []Preset {
	return []Preset{
		{ID: Dark, Name: "夜航 Night", Sub: "Winc 默认深色 · OKLCH 护眼蓝灰炭", Dark: true, SwatchA: ui.Hex("#15171C"), SwatchB: ui.Hex("#1B1E24"), SwatchC: ui.Hex("#78AEF2")},
		{ID: Light, Name: "晴昼 Day", Sub: "Winc 浅色岛式 · 低眩光柔白", Dark: false, SwatchA: ui.Hex("#E9EBEF"), SwatchB: ui.Hex("#FBFBFC"), SwatchC: ui.Hex("#2B66D2")},
		{ID: Ember, Name: "炭火 Ember", Sub: "Darcula 暖炭灰", Dark: true, SwatchA: ui.Hex("#313335"), SwatchB: ui.Hex("#2B2B2B"), SwatchC: ui.Hex("#589DF6")},
		{ID: Midnight, Name: "深夜 Midnight", Sub: "极夜深墨黑", Dark: true, SwatchA: ui.Hex("#101114"), SwatchB: ui.Hex("#181A1E"), SwatchC: ui.Hex("#548AF7")},
		{ID: System, Name: "跟随系统", Sub: "自动切换 夜航 / 晴昼", Dark: true, SwatchA: ui.Hex("#15171C"), SwatchB: ui.Hex("#FBFBFC"), SwatchC: ui.Hex("#78AEF2")},
	}
}

// Palette holds every semantic color token used across Gode's Winc Island UI.
type Palette struct {
	ID   ID
	Dark bool

	FrameBg     ui.Color
	CardBg      ui.Color
	GroupBg     ui.Color
	PopupBg     ui.Color
	PopupBorder ui.Color
	Border      ui.Color
	Hover       ui.Color
	CurrentFile ui.Color // Winc neutral translucent active-file row in sidebar (no loud blue!)
	Selected    ui.Color
	CurrentLine ui.Color
	IndentGuide ui.Color
	TabDivider  ui.Color

	TabFill   ui.Color
	TabEdge   ui.Color
	TabIdleBg ui.Color

	Text      ui.Color
	TextMuted ui.Color
	TextDim   ui.Color
	Gutter    ui.Color
	GutterCur ui.Color

	Accent     ui.Color
	AccentFill ui.Color
	OnAccent   ui.Color

	GitAdd      ui.Color
	GitMod      ui.Color
	GitDel      ui.Color
	GitConflict ui.Color

	DiffModBg   ui.Color
	DiffModEdge ui.Color
	DiffModWord ui.Color
	DiffAddBg   ui.Color
	DiffAddEdge ui.Color
	DiffAddWord ui.Color
	DiffDelBg   ui.Color
	DiffDelEdge ui.Color
	DiffDelWord ui.Color

	ConflictBg   ui.Color
	ConflictEdge ui.Color
	ConflictWord ui.Color

	Error    ui.Color
	Warning  ui.Color
	Success  ui.Color
	AIViolet ui.Color

	// Syntax colors (Winc OKLCH equal-lightness harmony)
	SynKeyword ui.Color
	SynType    ui.Color
	SynFunc    ui.Color
	SynString  ui.Color
	SynNumber  ui.Color
	SynComment ui.Color
	SynText    ui.Color
}

type wincTokens struct {
	id         ID
	dark       bool
	frame      ui.Color
	card       ui.Color
	popup      ui.Color
	text       ui.Color
	textMuted  ui.Color
	textDim    ui.Color
	accent     ui.Color
	accentFill ui.Color
	selection  ui.Color
	gutter     ui.Color
	gutterCur  ui.Color
	errCol     ui.Color
	warnCol    ui.Color
	gitMod     ui.Color
	gitAdd     ui.Color
	gitDel     ui.Color
	gitConf    ui.Color
	aiViolet   ui.Color
	synText    ui.Color
	synKey     ui.Color
	synType    ui.Color
	synFunc    ui.Color
	synStr     ui.Color
	synNum     ui.Color
	synCom     ui.Color
}

// mixColor blends fg over opaque bg by factor t in [0, 1] (exact Winc theme.rs::mix).
func mixColor(fg, bg ui.Color, t float32) ui.Color {
	mix := func(f, b uint8) uint8 {
		v := float32(b) + (float32(f)-float32(b))*t + 0.5
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}
	return ui.Color{
		R: mix(fg.R, bg.R),
		G: mix(fg.G, bg.G),
		B: mix(fg.B, bg.B),
		A: 255,
	}
}

func buildPalette(t wincTokens) Palette {
	ink := ui.Hex("#FFFFFF")
	if !t.dark {
		ink = ui.Hex("#000000")
	}

	// Winc theme.rs exact surface & chrome derivation:
	var groupT, borderT, popupBorderA, hoverA, curFileA, curLineA, indentA, tabDivA float32
	var tabFillT, tabEdgeT, selT float32
	var diffLineT, diffWordT, diffEdgeT float32
	if t.dark {
		groupT, borderT, popupBorderA = 0.035, 0.07, 0.09
		hoverA, curFileA, curLineA, indentA, tabDivA = 0.05, 0.08, 0.03, 0.07, 0.08
		tabFillT, tabEdgeT, selT = 0.24, 0.56, 0.30
		diffLineT, diffWordT, diffEdgeT = 0.16, 0.34, 0.48
	} else {
		groupT, borderT, popupBorderA = 0.03, 0.08, 0.09
		hoverA, curFileA, curLineA, indentA, tabDivA = 0.045, 0.07, 0.028, 0.08, 0.10
		tabFillT, tabEdgeT, selT = 0.10, 0.42, 0.16
		diffLineT, diffWordT, diffEdgeT = 0.13, 0.26, 0.44
	}

	delGray := ui.Hex("#9DA1A8")
	if !t.dark {
		delGray = ui.Hex("#70737D")
	}

	return Palette{
		ID:          t.id,
		Dark:        t.dark,
		FrameBg:     t.frame,
		CardBg:      t.card,
		GroupBg:     mixColor(ink, t.card, groupT),
		PopupBg:     t.popup,
		PopupBorder: ink.Alpha(popupBorderA),
		Border:      mixColor(ink, t.card, borderT),
		Hover:       ink.Alpha(hoverA),
		CurrentFile: ink.Alpha(curFileA),
		Selected:    mixColor(t.accentFill, t.card, selT),
		CurrentLine: ink.Alpha(curLineA),
		IndentGuide: ink.Alpha(indentA),
		TabDivider:  ink.Alpha(tabDivA),
		TabFill:     mixColor(t.accentFill, t.card, tabFillT),
		TabEdge:     mixColor(t.accentFill, t.card, tabEdgeT),
		TabIdleBg:   ui.Transparent,
		Text:        t.text,
		TextMuted:   t.textMuted,
		TextDim:     t.textDim,
		Gutter:      t.gutter,
		GutterCur:   t.gutterCur,
		Accent:      t.accent,
		AccentFill:  t.accentFill,
		OnAccent:    ui.Hex("#FFFFFF"),
		GitAdd:      t.gitAdd,
		GitMod:      t.gitMod,
		GitDel:      t.gitDel,
		GitConflict: t.gitConf,
		DiffModBg:   mixColor(t.gitMod, t.card, diffLineT),
		DiffModEdge: mixColor(t.gitMod, t.card, diffEdgeT),
		DiffModWord: mixColor(t.gitMod, t.card, diffWordT),
		DiffAddBg:   mixColor(t.gitAdd, t.card, diffLineT),
		DiffAddEdge: mixColor(t.gitAdd, t.card, diffEdgeT),
		DiffAddWord: mixColor(t.gitAdd, t.card, diffWordT),
		DiffDelBg:   mixColor(delGray, t.card, diffLineT),
		DiffDelEdge: mixColor(delGray, t.card, diffEdgeT),
		DiffDelWord: mixColor(delGray, t.card, diffWordT),
		ConflictBg:  mixColor(t.errCol, t.card, diffLineT),
		ConflictEdge: mixColor(t.errCol, t.card, diffEdgeT+0.10),
		ConflictWord: mixColor(t.errCol, t.card, diffWordT),
		Error:       t.errCol,
		Warning:     t.warnCol,
		Success:     t.gitAdd,
		AIViolet:    t.aiViolet,
		SynKeyword:  t.synKey,
		SynType:     t.synType,
		SynFunc:     t.synFunc,
		SynString:   t.synStr,
		SynNumber:   t.synNum,
		SynComment:  t.synCom,
		SynText:     t.synText,
	}
}

// Resolve returns the concrete Palette for id, falling back to Dark/Light when
// id is System based on systemDark.
func Resolve(id ID, systemDark bool) Palette {
	if id == System {
		if systemDark {
			id = Dark
		} else {
			id = Light
		}
	}
	switch id {
	case Light:
		return lightPalette()
	case Ember:
		return emberPalette()
	case Midnight:
		return midnightPalette()
	default:
		return darkPalette()
	}
}

// darkPalette implements Winc's exact flagship "Winc 夜航" (WINC_NIGHT) palette.
func darkPalette() Palette {
	return buildPalette(wincTokens{
		id:         Dark,
		dark:       true,
		frame:      ui.Hex("#15171C"),
		card:       ui.Hex("#1B1E24"),
		popup:      ui.Hex("#23272E"),
		text:       ui.Hex("#D4D8DF"),
		textMuted:  ui.Hex("#959CA8"),
		textDim:    ui.Hex("#656C78"),
		accent:     ui.Hex("#78AEF2"),
		accentFill: ui.Hex("#3D6FC4"),
		selection:  ui.Hex("#2C4468"),
		gutter:     ui.Hex("#4E5562"),
		gutterCur:  ui.Hex("#A9B0BC"),
		errCol:     ui.Hex("#F07F7F"),
		warnCol:    ui.Hex("#E2BA6A"),
		gitMod:     ui.Hex("#72A7EC"),
		gitAdd:     ui.Hex("#5FBFA0"),
		gitDel:     ui.Hex("#EB7F6C"),
		gitConf:    ui.Hex("#D898E0"),
		aiViolet:   ui.Hex("#B39DFA"),
		synText:    ui.Hex("#D4D8DF"),
		synKey:     ui.Hex("#D7915C"),
		synType:    ui.Hex("#6DDAD6"),
		synFunc:    ui.Hex("#6FB7F0"),
		synStr:     ui.Hex("#75B18B"),
		synNum:     ui.Hex("#C28EC4"),
		synCom:     ui.Hex("#7F8796"),
	})
}

// lightPalette implements Winc's exact flagship "Winc 晴昼" (WINC_DAY) palette.
func lightPalette() Palette {
	return buildPalette(wincTokens{
		id:         Light,
		dark:       false,
		frame:      ui.Hex("#E9EBEF"),
		card:       ui.Hex("#FBFBFC"),
		popup:      ui.Hex("#FFFFFF"),
		text:       ui.Hex("#24272E"),
		textMuted:  ui.Hex("#5C6370"),
		textDim:    ui.Hex("#9AA0AB"),
		accent:     ui.Hex("#2B66D2"),
		accentFill: ui.Hex("#2B66D2"),
		selection:  ui.Hex("#C9DCFA"),
		gutter:     ui.Hex("#A4AAB5"),
		gutterCur:  ui.Hex("#5A606B"),
		errCol:     ui.Hex("#C2373A"),
		warnCol:    ui.Hex("#9A6200"),
		gitMod:     ui.Hex("#2B66D2"),
		gitAdd:     ui.Hex("#16805F"),
		gitDel:     ui.Hex("#C4432F"),
		gitConf:    ui.Hex("#A43F98"),
		aiViolet:   ui.Hex("#7C3AED"),
		synText:    ui.Hex("#24272E"),
		synKey:     ui.Hex("#A43E3A"),
		synType:    ui.Hex("#156686"),
		synFunc:    ui.Hex("#0A59CA"),
		synStr:     ui.Hex("#1D691A"),
		synNum:     ui.Hex("#58309D"),
		synCom:     ui.Hex("#6B717D"),
	})
}

// emberPalette implements Winc's warm Darcula-inspired "炭火" (EMBER) palette.
func emberPalette() Palette {
	return buildPalette(wincTokens{
		id:         Ember,
		dark:       true,
		frame:      ui.Hex("#313335"),
		card:       ui.Hex("#2B2B2B"),
		popup:      ui.Hex("#3C3F41"),
		text:       ui.Hex("#BBBBBB"),
		textMuted:  ui.Hex("#8C8C8C"),
		textDim:    ui.Hex("#666666"),
		accent:     ui.Hex("#589DF6"),
		accentFill: ui.Hex("#365880"),
		selection:  ui.Hex("#214283"),
		gutter:     ui.Hex("#606366"),
		gutterCur:  ui.Hex("#A4A3A3"),
		errCol:     ui.Hex("#FF6B68"),
		warnCol:    ui.Hex("#D4B84A"),
		gitMod:     ui.Hex("#6897BB"),
		gitAdd:     ui.Hex("#629755"),
		gitDel:     ui.Hex("#8C8C8C"),
		gitConf:    ui.Hex("#D5756C"),
		aiViolet:   ui.Hex("#B794F4"),
		synText:    ui.Hex("#A9B7C6"),
		synKey:     ui.Hex("#CC7832"),
		synType:    ui.Hex("#9876AA"),
		synFunc:    ui.Hex("#FFC66D"),
		synStr:     ui.Hex("#6A8759"),
		synNum:     ui.Hex("#6897BB"),
		synCom:     ui.Hex("#808080"),
	})
}

// midnightPalette implements Winc's deep obsidian "墨蓝 / 深夜" palette.
func midnightPalette() Palette {
	return buildPalette(wincTokens{
		id:         Midnight,
		dark:       true,
		frame:      ui.Hex("#101114"),
		card:       ui.Hex("#181A1E"),
		popup:      ui.Hex("#212328"),
		text:       ui.Hex("#DFE1E5"),
		textMuted:  ui.Hex("#8C9098"),
		textDim:    ui.Hex("#5F636B"),
		accent:     ui.Hex("#548AF7"),
		accentFill: ui.Hex("#3574F0"),
		selection:  ui.Hex("#214283"),
		gutter:     ui.Hex("#4B5059"),
		gutterCur:  ui.Hex("#A1A3AB"),
		errCol:     ui.Hex("#F75464"),
		warnCol:    ui.Hex("#F2C55C"),
		gitMod:     ui.Hex("#6C9FE8"),
		gitAdd:     ui.Hex("#73BD79"),
		gitDel:     ui.Hex("#868A91"),
		gitConf:    ui.Hex("#E06C75"),
		aiViolet:   ui.Hex("#A78BFA"),
		synText:    ui.Hex("#BCBEC4"),
		synKey:     ui.Hex("#CF8E6D"),
		synType:    ui.Hex("#C77DBB"),
		synFunc:    ui.Hex("#56A8F5"),
		synStr:     ui.Hex("#6AAB73"),
		synNum:     ui.Hex("#2AACB8"),
		synCom:     ui.Hex("#7A7E85"),
	})
}

// BuildUITheme converts a Palette into a MyGo ui.Theme so native widgets and
// in-window PopoverMenus match Winc's Island aesthetic seamlessly.
func (p Palette) BuildUITheme() *ui.Theme {
	var base ui.Theme
	if p.Dark {
		base = *ui.DarkTheme()
	} else {
		base = *ui.LightTheme()
	}
	base.Dark = p.Dark
	base.Background = p.FrameBg
	base.Surface = p.PopupBg
	base.SurfaceHover = p.Hover
	base.SurfacePressed = p.CurrentFile
	base.Border = p.Border
	base.Text = p.Text
	base.TextMuted = p.TextMuted
	base.Accent = p.AccentFill
	base.AccentHover = p.Accent
	base.AccentPressed = p.AccentFill
	base.AccentText = p.OnAccent
	base.InactiveAccent = p.Border
	base.Danger = p.Error
	base.Warning = p.Warning
	base.Success = p.Success
	base.Selection = p.Selected
	base.Focus = p.Accent
	base.Radius = RadiusRow
	base.Spacing = 4
	base.FontSize = 12.5
	return &base
}

// BuildEditorTheme builds an editor.Theme aligned with Winc's syntax & diff colors.
func (p Palette) BuildEditorTheme() *editor.Theme {
	uiT := p.BuildUITheme()
	et := editor.DefaultTheme(uiT)
	et.Background = p.CardBg
	et.Text = p.SynText
	et.LineNumber = p.Gutter
	et.ActiveLineNumber = p.GutterCur
	et.ActiveLine = p.CurrentLine
	et.Selection = p.Selected
	et.InactiveSelection = p.Selected.Alpha(0.55)
	et.Cursor = p.Text
	et.Error = p.Error
	et.Warning = p.Warning
	et.Info = p.Accent
	et.Hint = p.TextMuted
	et.Added = p.GitAdd
	et.Modified = p.GitMod
	et.Deleted = p.GitDel
	et.Tokens[editor.TokenKeyword] = editor.TokenStyle{Color: p.SynKeyword}
	et.Tokens[editor.TokenOperator] = editor.TokenStyle{Color: p.SynText}
	et.Tokens[editor.TokenType] = editor.TokenStyle{Color: p.SynType}
	et.Tokens[editor.TokenFunction] = editor.TokenStyle{Color: p.SynFunc}
	et.Tokens[editor.TokenString] = editor.TokenStyle{Color: p.SynString}
	et.Tokens[editor.TokenNumber] = editor.TokenStyle{Color: p.SynNumber}
	et.Tokens[editor.TokenComment] = editor.TokenStyle{Color: p.SynComment, Italic: true}
	return et
}
