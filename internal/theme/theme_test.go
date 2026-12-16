package theme

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func srgbToLinear(v uint8) float64 {
	c := float64(v) / 255.0
	if c <= 0.03928 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func wcagLuminance(c ui.Color) float64 {
	return 0.2126*srgbToLinear(c.R) + 0.7152*srgbToLinear(c.G) + 0.0722*srgbToLinear(c.B)
}

func contrastRatio(a, b ui.Color) float64 {
	la := wcagLuminance(a)
	lb := wcagLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func assertOpaqueColor(t *testing.T, themeID, field string, c ui.Color) {
	t.Helper()
	if c.A == 0 {
		t.Errorf("theme %q: %s has zero alpha", themeID, field)
	}
}

func TestAll16BuiltinThemesValidAndAccessible(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ReloadCustomThemes()

	all := AllThemes()
	if len(all) != 16 {
		t.Fatalf("AllThemes() count = %d, want 16", len(all))
	}
	lights := LightThemes()
	darks := DarkThemes()
	if len(lights) != 8 {
		t.Fatalf("LightThemes() count = %d, want 8", len(lights))
	}
	if len(darks) != 8 {
		t.Fatalf("DarkThemes() count = %d, want 8", len(darks))
	}

	wantLight := []string{"light", "paper", "sky", "alabaster", "cinnabar", "mist", "snow", "gauze"}
	for i, id := range wantLight {
		if lights[i].ID != id || lights[i].Dark {
			t.Errorf("LightThemes()[%d] = (%q, dark=%v), want (%q, dark=false)", i, lights[i].ID, lights[i].Dark, id)
		}
	}
	wantDark := []string{"dark", "ember", "midnight", "dusk", "nord", "obsidian", "mocha", "tokyo"}
	for i, id := range wantDark {
		if darks[i].ID != id || !darks[i].Dark {
			t.Errorf("DarkThemes()[%d] = (%q, dark=%v), want (%q, dark=true)", i, darks[i].ID, darks[i].Dark, id)
		}
	}

	for _, tm := range all {
		if tm.Name == "" || tm.EnglishName == "" {
			t.Errorf("theme %q missing localized/English name: %+v", tm.ID, tm)
		}
		if tm.Custom {
			t.Errorf("built-in theme %q marked Custom=true", tm.ID)
		}
		p := tm.Palette
		if p.Dark != tm.Dark {
			t.Errorf("theme %q Dark mismatch: meta=%v palette=%v", tm.ID, tm.Dark, p.Dark)
		}

		// Verify all core semantic & syntax tokens are populated.
		assertOpaqueColor(t, tm.ID, "FrameBg", p.FrameBg)
		assertOpaqueColor(t, tm.ID, "CardBg", p.CardBg)
		assertOpaqueColor(t, tm.ID, "PopupBg", p.PopupBg)
		assertOpaqueColor(t, tm.ID, "Border", p.Border)
		assertOpaqueColor(t, tm.ID, "Selected", p.Selected)
		assertOpaqueColor(t, tm.ID, "Text", p.Text)
		assertOpaqueColor(t, tm.ID, "TextMuted", p.TextMuted)
		assertOpaqueColor(t, tm.ID, "TextDim", p.TextDim)
		assertOpaqueColor(t, tm.ID, "Gutter", p.Gutter)
		assertOpaqueColor(t, tm.ID, "GutterCur", p.GutterCur)
		assertOpaqueColor(t, tm.ID, "Accent", p.Accent)
		assertOpaqueColor(t, tm.ID, "AccentFill", p.AccentFill)
		assertOpaqueColor(t, tm.ID, "OnAccent", p.OnAccent)
		assertOpaqueColor(t, tm.ID, "Error", p.Error)
		assertOpaqueColor(t, tm.ID, "Warning", p.Warning)
		assertOpaqueColor(t, tm.ID, "Success", p.Success)
		assertOpaqueColor(t, tm.ID, "SynKeyword", p.SynKeyword)
		assertOpaqueColor(t, tm.ID, "SynType", p.SynType)
		assertOpaqueColor(t, tm.ID, "SynFunc", p.SynFunc)
		assertOpaqueColor(t, tm.ID, "SynString", p.SynString)
		assertOpaqueColor(t, tm.ID, "SynNumber", p.SynNumber)
		assertOpaqueColor(t, tm.ID, "SynComment", p.SynComment)
		assertOpaqueColor(t, tm.ID, "SynText", p.SynText)

		// Contrast sanity checks.
		if cr := contrastRatio(p.Text, p.CardBg); cr < 7.0 {
			t.Errorf("theme %q: Text/CardBg contrast %.2f < 7.0", tm.ID, cr)
		}
		if cr := contrastRatio(p.TextMuted, p.CardBg); cr < 3.5 {
			t.Errorf("theme %q: TextMuted/CardBg contrast %.2f < 3.5", tm.ID, cr)
		}
		if cr := contrastRatio(p.OnAccent, p.AccentFill); cr < 3.0 {
			t.Errorf("theme %q: OnAccent/AccentFill contrast %.2f < 3.0", tm.ID, cr)
		}

		// Verify theme builders run cleanly.
		if ut := p.BuildUITheme(); ut == nil || ut.Dark != p.Dark {
			t.Errorf("theme %q: BuildUITheme invalid", tm.ID)
		}
		if et := p.BuildEditorTheme(); et == nil || et.Background != p.CardBg {
			t.Errorf("theme %q: BuildEditorTheme invalid", tm.ID)
		}
		if tt := p.BuildTerminalTheme(); tt == nil || tt.Background != p.CardBg {
			t.Errorf("theme %q: BuildTerminalTheme invalid", tm.ID)
		} else if cr := contrastRatio(tt.Palette[15], tt.Palette[0]); cr < 7.0 {
			t.Errorf("theme %q: Terminal ANSI 15/0 contrast %.2f < 7.0 (WCAG AAA)", tm.ID, cr)
		}
	}
}

func TestThemeLookupAndLegacyAliases(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ReloadCustomThemes()

	cases := map[string]string{
		"winc-light":  "light",
		"winc-dark":   "dark",
		"day":         "light",
		"night":       "dark",
		"warm-paper":  "paper",
		"tokyo-night": "tokyo",
		"PAPER":       "paper",
	}
	for alias, wantID := range cases {
		tm, ok := LookupTheme(alias)
		if !ok || tm.ID != wantID {
			t.Fatalf("LookupTheme(%q) = (%q, %v), want (%q, true)", alias, tm.ID, ok, wantID)
		}
		p := Resolve(ID(alias), true)
		if string(p.ID) != wantID {
			t.Fatalf("Resolve(%q) ID = %q, want %q", alias, p.ID, wantID)
		}
	}

	if p := Resolve(System, false); p.ID != Light || p.Dark {
		t.Fatalf("Resolve(System, false) = (%q, dark=%v), want (light, false)", p.ID, p.Dark)
	}
	if p := Resolve(System, true); p.ID != Dark || !p.Dark {
		t.Fatalf("Resolve(System, true) = (%q, dark=%v), want (dark, true)", p.ID, p.Dark)
	}
}

func TestImportVSCodeJSONCThemeAndTerminalANSI(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	ReloadCustomThemes()

	vscodeJSONC := `{
		// VS Code theme with comments, URLs inside strings, and trailing commas!
		"$schema": "vscode://schemas/color-theme",
		"name": "Solarized Dusk Test",
		"type": "dark",
		/* block comment */
		"colors": {
			"editor.background": "#101820",
			"sideBar.background": "#0B1117",
			"editor.foreground": "#E0ECF8",
			"focusBorder": "#33A1FD",
			"button.background": "#2176FF",
			"editor.selectionBackground": "#2176FF66",
			"editorGutter.addedBackground": "#2EC4B6",
			"editorGutter.modifiedBackground": "#33A1FD",
			"editorGutter.deletedBackground": "#E71D36",
			"terminal.ansiRed": "#FF5555",
			"terminal.ansiGreen": "#50FA7B",
		},
		"tokenColors": [
			{
				"scope": "comment, punctuation.definition.comment",
				"settings": { "foreground": "#6C7D8C", },
			},
			{
				"scope": ["keyword", "storage.type"],
				"settings": { "foreground": "#FF9F1C" }
			},
			{
				"scope": ["entity.name.function"],
				"settings": { "foreground": "#33A1FD" }
			},
			{
				"scope": "string.quoted",
				"settings": { "foreground": "#2EC4B6" }
			},
		],
	}`

	srcPath := filepath.Join(t.TempDir(), "solarized-dusk-color-theme.json")
	if err := os.WriteFile(srcPath, []byte(vscodeJSONC), 0o644); err != nil {
		t.Fatalf("write vscode theme: %v", err)
	}

	imported, err := ImportVSCodeTheme(srcPath)
	if err != nil {
		t.Fatalf("ImportVSCodeTheme: %v", err)
	}
	if imported.ID != "solarized-dusk-test" || !imported.Dark || !imported.Custom {
		t.Fatalf("unexpected imported meta: %+v", imported)
	}
	if imported.Palette.CardBg != ui.Hex("#101820") {
		t.Fatalf("CardBg = %v, want #101820", imported.Palette.CardBg)
	}
	if imported.Palette.FrameBg != ui.Hex("#0B1117") {
		t.Fatalf("FrameBg = %v, want #0B1117", imported.Palette.FrameBg)
	}
	if imported.Palette.SynKeyword != ui.Hex("#FF9F1C") {
		t.Fatalf("SynKeyword = %v, want #FF9F1C", imported.Palette.SynKeyword)
	}
	if imported.Palette.SynString != ui.Hex("#2EC4B6") {
		t.Fatalf("SynString = %v, want #2EC4B6", imported.Palette.SynString)
	}
	if _, err := os.Stat(imported.SourcePath); err != nil {
		t.Fatalf("expected saved theme at %q: %v", imported.SourcePath, err)
	}

	// Verify reload discovers it from ~/.config/gode/themes and preserves terminal ANSI colors.
	ReloadCustomThemes()
	found, ok := LookupTheme("solarized-dusk-test")
	if !ok || !found.Custom {
		t.Fatalf("LookupTheme(solarized-dusk-test) failed after reload")
	}
	tt := found.Palette.BuildTerminalTheme()
	if tt.Palette[1] != ui.Hex("#FF5555") || tt.Palette[2] != ui.Hex("#50FA7B") {
		t.Fatalf("terminal ANSI colors not preserved: red=%v green=%v", tt.Palette[1], tt.Palette[2])
	}
	if len(AllThemes()) != 17 {
		t.Fatalf("AllThemes() after import = %d, want 17", len(AllThemes()))
	}
}

func TestCreateAndDeleteCustomThemeTemplate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ReloadCustomThemes()

	meta, path, err := CreateCustomThemeTemplate("Bamboo Mist", false)
	if err != nil {
		t.Fatalf("CreateCustomThemeTemplate: %v", err)
	}
	if meta.ID != "bamboo-mist" || meta.Dark || !meta.Custom {
		t.Fatalf("unexpected template meta: %+v", meta)
	}
	if path != meta.SourcePath {
		t.Fatalf("path mismatch: %q vs %q", path, meta.SourcePath)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("template file missing: %v", err)
	}

	// Must appear in LightThemes and Resolve.
	if p := Resolve(ID("bamboo-mist"), true); p.ID != ID("bamboo-mist") || p.Dark {
		t.Fatalf("Resolve custom light theme failed: %+v", p.ID)
	}
	if len(LightThemes()) != 9 {
		t.Fatalf("LightThemes() = %d, want 9", len(LightThemes()))
	}

	// Delete and confirm cleanup.
	if err := DeleteCustomTheme("bamboo-mist"); err != nil {
		t.Fatalf("DeleteCustomTheme: %v", err)
	}
	if _, ok := LookupTheme("bamboo-mist"); ok {
		t.Fatalf("expected bamboo-mist to be removed after DeleteCustomTheme")
	}
}

func TestBuiltinThemeLookupDuringFrames(t *testing.T) {
	// Looking up the active palette is on the redraw path. It must not
	// rebuild the picker or leak changes from a caller's list of themes.
	all := AllThemes()
	original := all[0]
	all[0].Name = "mutated"
	all[0].Palette.Accent.A = 0
	if got, ok := LookupTheme(original.ID); !ok || got != original || AllThemes()[0] != original {
		t.Fatal("picker changes affected a built-in theme")
	}
	if n := testing.AllocsPerRun(100, func() {
		if got := Resolve(Tokyo, false); got.ID != Tokyo || !got.Dark {
			t.Fatal("wrong active palette")
		}
	}); n != 0 {
		t.Fatalf("resolving a built-in palette allocated %.0f objects per frame", n)
	}
}
