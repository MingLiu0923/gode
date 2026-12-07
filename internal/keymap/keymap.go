package keymap

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// ActionID uses JetBrains IntelliJ/GoLand canonical action IDs so importing
// JetBrains keymaps/*.xml maps 1:1 without brittle translation tables.
type ActionID string

const (
	ActionGotoDeclaration    ActionID = "GotoDeclaration"
	ActionGotoImplementation ActionID = "GotoImplementation"
	ActionFindUsages         ActionID = "FindUsages"
	ActionBack               ActionID = "Back"
	ActionForward            ActionID = "Forward"
	ActionSearchEverywhere     ActionID = "SearchEverywhere"
	ActionCommandPalette       ActionID = "CommandPalette"
	ActionFindInPath           ActionID = "FindInPath"
	ActionFind                 ActionID = "Find"
	ActionReformatCode         ActionID = "ReformatCode"
	ActionRenameElement        ActionID = "RenameElement"
	ActionShowIntentionActions ActionID = "ShowIntentionActions"
	ActionToggleBreakpoint     ActionID = "ToggleLineBreakpoint"
	ActionResume             ActionID = "Resume"
	ActionStepOver           ActionID = "StepOver"
	ActionStepInto           ActionID = "StepInto"
	ActionSmartStepInto      ActionID = "SmartStepInto"
	ActionCheckinProject     ActionID = "CheckinProject"
	ActionGitLog             ActionID = "ActivateVersionControlToolWindow"
	ActionShowSettings       ActionID = "ShowSettings"
	ActionToggleSidebar      ActionID = "ToggleSidebar"
	ActionToggleBottomPanel  ActionID = "ToggleBottomPanel"
	ActionToggleTerminal     ActionID = "ToggleTerminal"
	ActionToggleDiff         ActionID = "Diff.ShowDiff"
	ActionTabSwitcher        ActionID = "Switcher"
)

// Binding describes a single shortcut entry shown in Settings → Keymap.
type Binding struct {
	ID       ActionID
	Label    string
	Category string
	Stroke   string // Normalized display stroke, e.g. "⌘B", "⇧⌘F", "⌥⌘["
}

// PresetInfo describes a built-in keymap preset.
type PresetInfo struct {
	ID   string
	Name string
}

// Presets returns all built-in keymap presets.
func Presets() []PresetInfo {
	return []PresetInfo{
		{ID: "idea", Name: "GoLand / IntelliJ IDEA (macOS)"},
		{ID: "winc", Name: "Winc 默认"},
		{ID: "vscode", Name: "VS Code (macOS)"},
	}
}

// PresetName returns the display name of preset id.
func PresetName(id string) string {
	for _, p := range Presets() {
		if p.ID == id {
			return p.Name
		}
	}
	return "GoLand / IntelliJ IDEA (macOS)"
}

// BaseBindings returns a fresh copy of the bindings for preset ("idea", "winc", "vscode").
func BaseBindings(preset string) []Binding {
	switch preset {
	case "winc":
		return []Binding{
			{ID: ActionGotoDeclaration, Label: "智能跳转到实现 / 定义", Category: "导航", Stroke: "⌘B"},
			{ID: ActionGotoImplementation, Label: "列出全部接口实现", Category: "导航", Stroke: "⇧⌘B"},
			{ID: ActionFindUsages, Label: "查找所有用法 (Find Usages)", Category: "导航", Stroke: "⇧⌘U"},
			{ID: ActionBack, Label: "导航后退", Category: "导航", Stroke: "⌥⌘←"},
			{ID: ActionForward, Label: "导航前进", Category: "导航", Stroke: "⌥⌘→"},
			{ID: ActionSearchEverywhere, Label: "快速打开文件", Category: "导航", Stroke: "⌘P"},
			{ID: ActionCommandPalette, Label: "命令面板 (Command Palette)", Category: "导航", Stroke: "⌘K"},
			{ID: ActionFindInPath, Label: "悬浮全局搜索", Category: "搜索", Stroke: "⇧⌘F"},
			{ID: ActionFind, Label: "文件内查找", Category: "搜索", Stroke: "⌘F"},
			{ID: ActionReformatCode, Label: "格式化并整理导入", Category: "编辑", Stroke: "⇧⌘I"},
			{ID: ActionRenameElement, Label: "跨文件重命名符号 (Rename)", Category: "重构", Stroke: "⌃⌘R"},
			{ID: ActionShowIntentionActions, Label: "快速修复 / 自动导包 (Quick Fix)", Category: "重构", Stroke: "⌘."},
			{ID: ActionToggleBreakpoint, Label: "打/消断点", Category: "调试", Stroke: "⌘F8"},
			{ID: ActionResume, Label: "继续运行 (Continue)", Category: "调试", Stroke: "⌘R"},
			{ID: ActionStepOver, Label: "单步跳过 (Step Over)", Category: "调试", Stroke: "F6"},
			{ID: ActionStepInto, Label: "步入函数 (Step Into)", Category: "调试", Stroke: "F7"},
			{ID: ActionSmartStepInto, Label: "智能步入 (Smart Step Into)", Category: "调试", Stroke: "⇧F7"},
			{ID: ActionCheckinProject, Label: "Git 提交面板", Category: "Git", Stroke: "⇧⌘K"},
			{ID: ActionGitLog, Label: "打开 Git Log 历史图", Category: "Git", Stroke: "⇧⌘G"},
			{ID: ActionToggleDiff, Label: "切换代码 / Diff 视图", Category: "Git", Stroke: "⌘D"},
			{ID: ActionShowSettings, Label: "打开设置", Category: "窗口", Stroke: "⌘,"},
			{ID: ActionToggleSidebar, Label: "展开/收起侧边栏", Category: "窗口", Stroke: "⌥⌘S"},
			{ID: ActionToggleBottomPanel, Label: "展开/收起底部面板", Category: "窗口", Stroke: "⇧⌘J"},
			{ID: ActionToggleTerminal, Label: "展开/收起内置终端", Category: "窗口", Stroke: "⌥⌘T"},
			{ID: ActionTabSwitcher, Label: "切换最近标签页", Category: "窗口", Stroke: "⌃Tab"},
		}
	case "vscode":
		return []Binding{
			{ID: ActionGotoDeclaration, Label: "跳转到定义 (Go to Definition)", Category: "导航", Stroke: "F12"},
			{ID: ActionGotoImplementation, Label: "列出全部接口实现", Category: "导航", Stroke: "⌘F12"},
			{ID: ActionFindUsages, Label: "查找所有引用 (Find References)", Category: "导航", Stroke: "⇧F12"},
			{ID: ActionBack, Label: "导航后退", Category: "导航", Stroke: "⌃-"},
			{ID: ActionForward, Label: "导航前进", Category: "导航", Stroke: "⌃⇧-"},
			{ID: ActionSearchEverywhere, Label: "快速打开文件 (Quick Open)", Category: "导航", Stroke: "⌘P"},
			{ID: ActionCommandPalette, Label: "命令面板 (Command Palette)", Category: "导航", Stroke: "⇧⌘P"},
			{ID: ActionFindInPath, Label: "全局搜索 (Search in Files)", Category: "搜索", Stroke: "⇧⌘F"},
			{ID: ActionFind, Label: "文件内查找", Category: "搜索", Stroke: "⌘F"},
			{ID: ActionReformatCode, Label: "格式化文档 (Format Document)", Category: "编辑", Stroke: "⇧⌥F"},
			{ID: ActionRenameElement, Label: "重命名符号 (Rename Symbol)", Category: "重构", Stroke: "F2"},
			{ID: ActionShowIntentionActions, Label: "快速修复 (Quick Fix)", Category: "重构", Stroke: "⌘."},
			{ID: ActionToggleBreakpoint, Label: "打/消断点", Category: "调试", Stroke: "F9"},
			{ID: ActionResume, Label: "继续运行 (Continue)", Category: "调试", Stroke: "F5"},
			{ID: ActionStepOver, Label: "单步跳过 (Step Over)", Category: "调试", Stroke: "F10"},
			{ID: ActionStepInto, Label: "步入函数 (Step Into)", Category: "调试", Stroke: "F11"},
			{ID: ActionSmartStepInto, Label: "智能步入 (Smart Step Into)", Category: "调试", Stroke: "⇧F11"},
			{ID: ActionCheckinProject, Label: "源代码管理 / Git 面板", Category: "Git", Stroke: "⇧⌘G"},
			{ID: ActionGitLog, Label: "打开 Git Log 历史图", Category: "Git", Stroke: "⌃⇧G"},
			{ID: ActionToggleDiff, Label: "切换代码 / Diff 视图", Category: "Git", Stroke: "⌥⌘D"},
			{ID: ActionShowSettings, Label: "打开设置", Category: "窗口", Stroke: "⌘,"},
			{ID: ActionToggleSidebar, Label: "展开/收起侧边栏", Category: "窗口", Stroke: "⌘B"},
			{ID: ActionToggleBottomPanel, Label: "展开/收起底部面板", Category: "窗口", Stroke: "⌘J"},
			{ID: ActionToggleTerminal, Label: "展开/收起内置终端", Category: "窗口", Stroke: "⌃`"},
			{ID: ActionTabSwitcher, Label: "切换最近标签页", Category: "窗口", Stroke: "⌃Tab"},
		}
	default: // "idea" (GoLand / IntelliJ IDEA macOS)
		return []Binding{
			{ID: ActionGotoDeclaration, Label: "智能跳转到实现 / 定义", Category: "导航", Stroke: "⌘B"},
			{ID: ActionGotoImplementation, Label: "列出全部接口实现", Category: "导航", Stroke: "⌥⌘B"},
			{ID: ActionFindUsages, Label: "查找所有用法 (Find Usages)", Category: "导航", Stroke: "⌥F7"},
			{ID: ActionBack, Label: "导航后退", Category: "导航", Stroke: "⌘["},
			{ID: ActionForward, Label: "导航前进", Category: "导航", Stroke: "⌘]"},
			{ID: ActionSearchEverywhere, Label: "快速打开文件 / 命令", Category: "导航", Stroke: "⇧⌘O"},
			{ID: ActionCommandPalette, Label: "查找操作 (Find Action)", Category: "导航", Stroke: "⇧⌘A"},
			{ID: ActionFindInPath, Label: "悬浮全局搜索", Category: "搜索", Stroke: "⇧⌘F"},
			{ID: ActionFind, Label: "文件内查找", Category: "搜索", Stroke: "⌘F"},
			{ID: ActionReformatCode, Label: "格式化并整理导入 (gopls)", Category: "编辑", Stroke: "⌥⌘L"},
			{ID: ActionRenameElement, Label: "跨文件重命名符号 (Rename)", Category: "重构", Stroke: "⇧F6"},
			{ID: ActionShowIntentionActions, Label: "快速修复 / 自动导包 (Quick Fix)", Category: "重构", Stroke: "⌥Enter"},
			{ID: ActionToggleBreakpoint, Label: "打/消断点", Category: "调试", Stroke: "⌘F8"},
			{ID: ActionResume, Label: "继续运行 (Continue)", Category: "调试", Stroke: "⌥⌘R"},
			{ID: ActionStepOver, Label: "单步跳过 (Step Over)", Category: "调试", Stroke: "F8"},
			{ID: ActionStepInto, Label: "步入函数 (Step Into)", Category: "调试", Stroke: "F7"},
			{ID: ActionSmartStepInto, Label: "智能步入 (Smart Step Into)", Category: "调试", Stroke: "⇧F7"},
			{ID: ActionCheckinProject, Label: "Git 提交面板", Category: "Git", Stroke: "⌘K"},
			{ID: ActionGitLog, Label: "打开 Git Log 历史图", Category: "Git", Stroke: "⌘9"},
			{ID: ActionToggleDiff, Label: "切换代码 / Diff 视图", Category: "Git", Stroke: "⌘D"},
			{ID: ActionShowSettings, Label: "打开设置", Category: "窗口", Stroke: "⌘,"},
			{ID: ActionToggleSidebar, Label: "展开/收起侧边栏", Category: "窗口", Stroke: "⌘1"},
			{ID: ActionToggleBottomPanel, Label: "展开/收起底部面板", Category: "窗口", Stroke: "⌘J"},
			{ID: ActionToggleTerminal, Label: "展开/收起内置终端", Category: "窗口", Stroke: "⌥F12"},
			{ID: ActionTabSwitcher, Label: "切换最近标签页", Category: "窗口", Stroke: "⌃Tab"},
		}
	}
}

// Resolve merges preset defaults with user/imported overrides.
func Resolve(preset string, overrides map[string]string) []Binding {
	list := BaseBindings(preset)
	for i := range list {
		if ov, ok := overrides[string(list[i].ID)]; ok && strings.TrimSpace(ov) != "" {
			list[i].Stroke = ov
		}
	}
	return list
}

// FindConflicts returns a map of normalized strokes that appear more than once.
func FindConflicts(bindings []Binding) map[string][]ActionID {
	byStroke := map[string][]ActionID{}
	for _, b := range bindings {
		if b.Stroke == "" {
			continue
		}
		byStroke[b.Stroke] = append(byStroke[b.Stroke], b.ID)
	}
	conflicts := map[string][]ActionID{}
	for s, ids := range byStroke {
		if len(ids) > 1 {
			conflicts[s] = ids
		}
	}
	return conflicts
}

// FormatStroke formats a MyGo (Modifiers, Key) pair into compact macOS glyph form (e.g. "⇧⌘F").
func FormatStroke(mods ui.Modifiers, key ui.Key) string {
	var b strings.Builder
	if mods&ui.Ctrl != 0 {
		b.WriteString("⌃")
	}
	if mods&ui.Alt != 0 {
		b.WriteString("⌥")
	}
	if mods&ui.Shift != 0 {
		b.WriteString("⇧")
	}
	if mods&ui.Super != 0 {
		b.WriteString("⌘")
	}
	name := keyToString(key)
	if name == "" {
		return ""
	}
	b.WriteString(name)
	return b.String()
}

// ParseStroke parses a display stroke (e.g. "⇧⌘F", "⌘,", "⌥⌘[", "F8") into MyGo (Modifiers, Key).
func ParseStroke(stroke string) (ui.Modifiers, ui.Key, bool) {
	s := strings.TrimSpace(stroke)
	if s == "" {
		return 0, ui.KeyUnknown, false
	}
	var mods ui.Modifiers
	for len(s) > 0 {
		switch {
		case strings.HasPrefix(s, "⌃"):
			mods |= ui.Ctrl
			s = strings.TrimPrefix(s, "⌃")
		case strings.HasPrefix(s, "⌥"):
			mods |= ui.Alt
			s = strings.TrimPrefix(s, "⌥")
		case strings.HasPrefix(s, "⇧"):
			mods |= ui.Shift
			s = strings.TrimPrefix(s, "⇧")
		case strings.HasPrefix(s, "⌘"):
			mods |= ui.Cmd
			s = strings.TrimPrefix(s, "⌘")
		default:
			key := stringToKey(s)
			if key == ui.KeyUnknown {
				return 0, ui.KeyUnknown, false
			}
			return mods, key, true
		}
	}
	return 0, ui.KeyUnknown, false
}

func keyToString(k ui.Key) string {
	switch k {
	case ui.KeyEnter:
		return "Enter"
	case ui.KeyEscape:
		return "Esc"
	case ui.KeyTab:
		return "Tab"
	case ui.KeySpace:
		return "Space"
	case ui.KeyBackspace:
		return "⌫"
	case ui.KeyDelete:
		return "Del"
	case ui.KeyUp:
		return "↑"
	case ui.KeyDown:
		return "↓"
	case ui.KeyLeft:
		return "←"
	case ui.KeyRight:
		return "→"
	case ui.KeyMinus:
		return "-"
	case ui.KeyEqual:
		return "="
	case ui.KeyComma:
		return ","
	case ui.KeyPeriod:
		return "."
	case ui.KeySlash:
		return "/"
	case ui.KeySemicolon:
		return ";"
	case ui.KeyBracketLeft:
		return "["
	case ui.KeyBracketRight:
		return "]"
	case ui.KeyBackslash:
		return "\\"
	case ui.KeyBackquote:
		return "`"
	}
	if k >= ui.KeyF1 && k <= ui.KeyF12 {
		return fmt.Sprintf("F%d", int(k-ui.KeyF1)+1)
	}
	if k >= ui.Key0 && k <= ui.Key9 {
		return string(rune('0' + int(k-ui.Key0)))
	}
	if k >= ui.KeyA && k <= ui.KeyZ {
		return string(rune('A' + int(k-ui.KeyA)))
	}
	return ""
}

func stringToKey(s string) ui.Key {
	u := strings.ToUpper(strings.TrimSpace(s))
	switch u {
	case "ENTER", "RETURN":
		return ui.KeyEnter
	case "ESC", "ESCAPE":
		return ui.KeyEscape
	case "TAB":
		return ui.KeyTab
	case "SPACE":
		return ui.KeySpace
	case "BACKSPACE", "⌫":
		return ui.KeyBackspace
	case "DEL", "DELETE":
		return ui.KeyDelete
	case "UP", "↑":
		return ui.KeyUp
	case "DOWN", "↓":
		return ui.KeyDown
	case "LEFT", "←":
		return ui.KeyLeft
	case "RIGHT", "→":
		return ui.KeyRight
	case "-", "MINUS":
		return ui.KeyMinus
	case "=", "EQUALS":
		return ui.KeyEqual
	case ",", "COMMA":
		return ui.KeyComma
	case ".", "PERIOD":
		return ui.KeyPeriod
	case "/", "SLASH":
		return ui.KeySlash
	case ";", "SEMICOLON":
		return ui.KeySemicolon
	case "[", "OPEN_BRACKET":
		return ui.KeyBracketLeft
	case "]", "CLOSE_BRACKET":
		return ui.KeyBracketRight
	case "\\", "BACK_SLASH":
		return ui.KeyBackslash
	case "`", "BACK_QUOTE":
		return ui.KeyBackquote
	case "F1":
		return ui.KeyF1
	case "F2":
		return ui.KeyF2
	case "F3":
		return ui.KeyF3
	case "F4":
		return ui.KeyF4
	case "F5":
		return ui.KeyF5
	case "F6":
		return ui.KeyF6
	case "F7":
		return ui.KeyF7
	case "F8":
		return ui.KeyF8
	case "F9":
		return ui.KeyF9
	case "F10":
		return ui.KeyF10
	case "F11":
		return ui.KeyF11
	case "F12":
		return ui.KeyF12
	}
	if len(u) == 1 {
		ch := u[0]
		if ch >= 'A' && ch <= 'Z' {
			return ui.KeyA + ui.Key(ch-'A')
		}
		if ch >= '0' && ch <= '9' {
			return ui.Key0 + ui.Key(ch-'0')
		}
	}
	return ui.KeyUnknown
}
