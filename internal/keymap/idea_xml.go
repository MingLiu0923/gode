package keymap

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type ideaKeymapXML struct {
	Name    string          `xml:"name,attr"`
	Parent  string          `xml:"parent,attr"`
	Actions []ideaActionXML `xml:"action"`
}

type ideaActionXML struct {
	ID        string            `xml:"id,attr"`
	Shortcuts []ideaShortcutXML `xml:"keyboard-shortcut"`
}

type ideaShortcutXML struct {
	FirstKeystroke string `xml:"first-keystroke,attr"`
}

// ImportResult summarizes a JetBrains IDEA/GoLand XML keymap import.
type ImportResult struct {
	KeymapName   string
	SourcePath   string
	TotalActions int
	MappedCount  int
	Overrides    map[string]string
}

// ideaActionAliases maps JetBrains action IDs that Gode has no action of its
// own for (or that vary across versions) to Gode actions. IDs Gode's actions
// already use (ToggleLineBreakpoint, ViewBreakpoints, Vcs.Push, ...) match
// directly and must not be listed: ParseIdeaXML checks them first.
var ideaActionAliases = map[string]ActionID{
	"GotoFile":                   ActionSearchEverywhere,
	"RecentFiles":                ActionSearchEverywhere,
	"GotoAction":                 ActionCommandPalette,
	"ShowUsages":                 ActionFindUsages,
	"GotoClass":                  ActionGotoSymbol,
	"QuickTypeDefinition":        ActionQuickDefinition,
	"SelectIn":                   ActionSelectInTree,
	"Vcs.Show.Log":               ActionGitLog,
	"Vcs.ShowTabbedFileHistory":  ActionGitLog,
	"ActivateProjectToolWindow":  ActionToggleSidebar,
	"ActivateTerminalToolWindow": ActionToggleTerminal,
	"Terminal.OpenInTerminal":    ActionToggleTerminal,
	"CompareTwoFiles":            ActionToggleDiff,
	"ChangesView.Diff":           ActionToggleDiff,
	"EditorDuplicateLines":       ActionDuplicateLine,
	"CollapseAll":                ActionCollapseAll,
	"ExpandAll":                  ActionExpandAll,
	"EditorCodeBlockStart":       ActionMoveToBracket,
}

// ParseIdeaXML parses a JetBrains IntelliJ IDEA / GoLand keymaps/*.xml payload
// and returns mapped Gode action overrides.
func ParseIdeaXML(data []byte, sourcePath string) (*ImportResult, error) {
	var doc ideaKeymapXML
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse JetBrains keymap XML: %w", err)
	}

	known := map[string]bool{}
	for _, b := range BaseBindings("idea") {
		known[string(b.ID)] = true
	}

	res := &ImportResult{
		KeymapName:   doc.Name,
		SourcePath:   sourcePath,
		TotalActions: len(doc.Actions),
		Overrides:    map[string]string{},
	}

	for _, act := range doc.Actions {
		if len(act.Shortcuts) == 0 {
			continue
		}
		targetID := act.ID
		if !known[targetID] {
			if mapped, ok := ideaActionAliases[targetID]; ok {
				targetID = string(mapped)
			} else {
				continue
			}
		}
		stroke := convertIdeaKeystroke(act.Shortcuts[0].FirstKeystroke)
		if stroke == "" {
			continue
		}
		if _, _, ok := ParseStroke(stroke); !ok {
			continue
		}
		res.Overrides[targetID] = stroke
	}
	res.MappedCount = len(res.Overrides)
	return res, nil
}

// ImportIdeaXMLFile reads and parses a JetBrains XML keymap file from disk.
func ImportIdeaXMLFile(path string) (*ImportResult, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseIdeaXML(data, path)
}

// DiscoverJetBrainsKeymaps scans macOS / Linux / Windows JetBrains config
// directories for GoLand and IntelliJ IDEA custom keymap XML files (newest first).
func DiscoverJetBrainsKeymaps() []string {
	home, _ := os.UserHomeDir()
	return discoverJetBrainsKeymapsIn(home, os.Getenv("APPDATA"), os.Getenv("XDG_CONFIG_HOME"))
}

func discoverJetBrainsKeymapsIn(home, appData, xdgConfig string) []string {
	var bases []string
	if home != "" {
		bases = append(bases,
			filepath.Join(home, "Library", "Application Support", "JetBrains"),
			filepath.Join(home, ".config", "JetBrains"),
			filepath.Join(home, "AppData", "Roaming", "JetBrains"),
		)
	}
	if strings.TrimSpace(xdgConfig) != "" {
		bases = append(bases, filepath.Join(strings.TrimSpace(xdgConfig), "JetBrains"))
	}
	if strings.TrimSpace(appData) != "" {
		bases = append(bases, filepath.Join(strings.TrimSpace(appData), "JetBrains"))
	}

	seen := map[string]bool{}
	var found []string
	for _, base := range bases {
		for _, product := range []string{"GoLand*", "IntelliJIdea*"} {
			pat := filepath.Join(base, product, "keymaps", "*.xml")
			matches, _ := filepath.Glob(pat)
			for _, m := range matches {
				clean := filepath.Clean(m)
				if !seen[clean] {
					seen[clean] = true
					found = append(found, clean)
				}
			}
		}
	}
	// Sort descending so GoLand2025 comes before GoLand2024.
	sort.Sort(sort.Reverse(sort.StringSlice(found)))
	return found
}

// convertIdeaKeystroke converts JetBrains first-keystroke syntax
// (e.g. "shift meta F", "meta alt OPEN_BRACKET", "control TAB") to Gode's
// normalized glyph stroke ("⇧⌘F", "⌥⌘[", "⌃Tab").
func convertIdeaKeystroke(raw string) string {
	tokens := strings.Fields(strings.TrimSpace(raw))
	if len(tokens) == 0 {
		return ""
	}
	var ctrl, alt, shift, meta bool
	var keyPart string
	for _, tok := range tokens {
		switch strings.ToLower(tok) {
		case "control", "ctrl":
			ctrl = true
		case "alt", "option":
			alt = true
		case "shift":
			shift = true
		case "meta", "cmd", "command":
			meta = true
		default:
			keyPart = tok
		}
	}
	if keyPart == "" {
		return ""
	}
	k := stringToKey(keyPart)
	if k == 0 {
		return ""
	}
	var b strings.Builder
	if ctrl {
		b.WriteString("⌃")
	}
	if alt {
		b.WriteString("⌥")
	}
	if shift {
		b.WriteString("⇧")
	}
	if meta {
		b.WriteString("⌘")
	}
	b.WriteString(keyToString(k))
	return b.String()
}
