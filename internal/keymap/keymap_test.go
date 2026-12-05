package keymap

import (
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
