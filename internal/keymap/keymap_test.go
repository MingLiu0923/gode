package keymap

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestParseIdeaXMLAndStrokeRoundTrip(t *testing.T) {
	xmlData := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<keymap version="1" name="macOS copy" parent="Mac OS X 10.5+">
  <action id="GotoDeclaration">
    <keyboard-shortcut first-keystroke="meta B" />
  </action>
  <action id="FindInPath">
    <keyboard-shortcut first-keystroke="shift meta F" />
  </action>
  <action id="Back">
    <keyboard-shortcut first-keystroke="meta OPEN_BRACKET" />
  </action>
  <action id="ReformatCode">
    <keyboard-shortcut first-keystroke="meta alt L" />
  </action>
  <action id="RecentFiles">
    <keyboard-shortcut first-keystroke="meta E" />
  </action>
  <action id="FindUsages">
    <keyboard-shortcut first-keystroke="alt F7" />
  </action>
  <action id="UnknownCustomAction">
    <keyboard-shortcut first-keystroke="meta K" />
  </action>
</keymap>`)

	res, err := ParseIdeaXML(xmlData, "macOS copy.xml")
	if err != nil {
		t.Fatalf("ParseIdeaXML failed: %v", err)
	}
	if res.KeymapName != "macOS copy" {
		t.Fatalf("KeymapName = %q, want macOS copy", res.KeymapName)
	}
	if res.MappedCount != 6 {
		t.Fatalf("MappedCount = %d, want 6 (overrides=%v)", res.MappedCount, res.Overrides)
	}
	want := map[string]string{
		string(ActionGotoDeclaration):  "⌘B",
		string(ActionFindInPath):       "⇧⌘F",
		string(ActionBack):             "⌘[",
		string(ActionReformatCode):     "⌥⌘L",
		string(ActionSearchEverywhere): "⌘E",
		string(ActionFindUsages):       "⌥F7",
	}
	for k, v := range want {
		if res.Overrides[k] != v {
			t.Errorf("override[%s] = %q, want %q", k, res.Overrides[k], v)
		}
	}

	mods, key, ok := ParseStroke("⇧⌘F")
	if !ok || mods != (ui.Shift|ui.Cmd) || key != ui.KeyF {
		t.Fatalf("ParseStroke(⇧⌘F) = (%v, %v, %v)", mods, key, ok)
	}
	mods, key, ok = ParseStroke("⌘[")
	if !ok || mods != ui.Cmd || key != ui.KeyBracketLeft {
		t.Fatalf("ParseStroke(⌘[) = (%v, %v, %v)", mods, key, ok)
	}
	mods, key, ok = ParseStroke("⌃`")
	if !ok || mods != ui.Ctrl || key != ui.KeyBackquote {
		t.Fatalf("ParseStroke(⌃`) = (%v, %v, %v)", mods, key, ok)
	}
}

func TestConflictDetection(t *testing.T) {
	resolved := Resolve("idea", map[string]string{
		string(ActionFind): "⌘B", // Conflicts with GotoDeclaration
	})
	conflicts := FindConflicts(resolved)
	if len(conflicts["⌘B"]) != 2 {
		t.Fatalf("expected 2 conflicting actions on ⌘B, got %v", conflicts)
	}
}

func TestPresetsDifferentiatedAndConflictFree(t *testing.T) {
	byPreset := map[string]map[ActionID]string{}
	for _, p := range Presets() {
		bindings := BaseBindings(p.ID)
		if conflicts := FindConflicts(bindings); len(conflicts) > 0 {
			t.Errorf("preset %q has built-in conflicts: %v", p.ID, conflicts)
		}
		m := make(map[ActionID]string, len(bindings))
		for _, b := range bindings {
			if _, _, ok := ParseStroke(b.Stroke); !ok {
				t.Errorf("preset %q action %q has unparseable stroke %q", p.ID, b.ID, b.Stroke)
			}
			m[b.ID] = b.Stroke
		}
		byPreset[p.ID] = m
	}

	// Verify VS Code preset uses authentic VS Code shortcuts.
	vs := byPreset["vscode"]
	wantVS := map[ActionID]string{
		ActionSearchEverywhere: "⌘P",
		ActionCommandPalette:   "⇧⌘P",
		ActionToggleSidebar:    "⌘B",
		ActionToggleTerminal:   "⌃`",
		ActionGotoDeclaration:  "F12",
		ActionFindUsages:       "⇧F12",
		ActionRenameElement:    "F2",
		ActionFindInPath:       "⇧⌘F",
		ActionCheckinProject:   "⇧⌘G",
	}
	for id, want := range wantVS {
		if vs[id] != want {
			t.Errorf("vscode[%s] = %q, want %q", id, vs[id], want)
		}
	}

	// Verify VS Code and Winc are genuinely differentiated across multiple actions.
	winc := byPreset["winc"]
	diffs := 0
	for id, vsStroke := range vs {
		if winc[id] != vsStroke {
			diffs++
		}
	}
	if diffs < 10 {
		t.Fatalf("expected vscode and winc presets to differ significantly, only %d differences", diffs)
	}

	// Verify IDEA retains GoLand defaults.
	idea := byPreset["idea"]
	if idea[ActionGotoDeclaration] != "⌘B" || idea[ActionToggleSidebar] != "⌘1" || idea[ActionRenameElement] != "⇧F6" {
		t.Fatalf("idea preset lost GoLand defaults: %+v", idea)
	}

	// Verify parsed (Modifiers, Key) tuples are 100% collision-free on BOTH
	// macOS (ui.Cmd == ui.Super) and Linux/Windows (ui.Cmd == ui.Ctrl).
	type parsedKey struct {
		mods ui.Modifiers
		key  ui.Key
	}
	parseWithCmd := func(stroke string, cmdMod ui.Modifiers) (parsedKey, bool) {
		origCmd := ui.Cmd
		ui.Cmd = cmdMod
		defer func() { ui.Cmd = origCmd }()
		m, k, ok := ParseStroke(stroke)
		return parsedKey{mods: m, key: k}, ok
	}
	for _, tc := range []struct {
		name      string
		ctrlIsCmd bool
		cmdMod    ui.Modifiers
	}{
		{"macOS", false, ui.Super},
		{"Linux/Windows", true, ui.Ctrl},
	} {
		for _, p := range Presets() {
			bindings := baseBindingsForPlatform(p.ID, tc.ctrlIsCmd)
			seen := map[parsedKey]ActionID{}
			for _, b := range bindings {
				pk, ok := parseWithCmd(b.Stroke, tc.cmdMod)
				if !ok {
					t.Errorf("[%s] preset %q action %q has unparseable stroke %q", tc.name, p.ID, b.ID, b.Stroke)
					continue
				}
				if prev, dup := seen[pk]; dup {
					t.Errorf("[%s] preset %q collision on %+v (%q): %s vs %s", tc.name, p.ID, pk, b.Stroke, prev, b.ID)
				}
				seen[pk] = b.ID
			}
		}
	}
}

func TestDiscoverJetBrainsKeymapsCrossPlatform(t *testing.T) {
	home := t.TempDir()
	appData := filepath.Join(t.TempDir(), "Roaming")
	xdg := filepath.Join(t.TempDir(), "xdg")

	paths := []string{
		filepath.Join(home, "Library", "Application Support", "JetBrains", "GoLand2025.1", "keymaps", "mac.xml"),
		filepath.Join(home, ".config", "JetBrains", "IntelliJIdea2024.3", "keymaps", "linux.xml"),
		filepath.Join(appData, "JetBrains", "GoLand2025.2", "keymaps", "win.xml"),
		filepath.Join(xdg, "JetBrains", "GoLand2024.2", "keymaps", "xdg.xml"),
	}
	for _, p := range paths {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("<keymap name=\"test\"/>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	found := discoverJetBrainsKeymapsIn(home, appData, xdg)
	for _, want := range paths {
		if !slices.Contains(found, filepath.Clean(want)) {
			t.Errorf("expected discovered keymaps to include %q, got %v", want, found)
		}
	}
}
