package theme

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// ActivityRailWidth is independent of the resizable sidebar drawer.
const ActivityRailWidth float32 = 42

// Winc Island layout geometry constants (DIPs).
const (
	IslandMargin     float32 = 6
	IslandGap        float32 = 6
	RadiusIsland     float32 = 10
	RadiusPopup      float32 = 10
	RadiusBar        float32 = 8
	RadiusTab        float32 = 7
	RadiusRow        float32 = 5
	TopBarHeight     float32 = 38
	TabHeight        float32 = 26
	TabDividerHeight float32 = 14
	StatusBarHeight  float32 = 36
	TrafficLightPad  float32 = 114
	SidebarDefaultW  float32 = 248
	SidebarMinW      float32 = 180
	SidebarMaxW      float32 = 440
	PanelDefaultH    float32 = 244
	PanelMinH        float32 = 140
	PanelMaxH        float32 = 560
	PanelRightDockW  float32 = 420
	CodeLineHeight   float32 = 22
	MergeLineHeight  float32 = 23

	// Settings & Theme preview grid metrics
	ThemeGridCols    int     = 4
	ThemeCardHeight  float32 = 88
	RadiusCard       float32 = 8
	SettingsSidebarW float32 = 188
	SettingsDialogW  float32 = 780
	SettingsDialogH  float32 = 560
)

// Winc animation timings.
const (
	DurSidebar     = 200 * time.Millisecond
	DurTree        = 160 * time.Millisecond
	DurSlide       = 150 * time.Millisecond
	DurDialogIn    = 220 * time.Millisecond
	DurDialogOut   = 150 * time.Millisecond
	DurPopupIn     = 150 * time.Millisecond
	DurDetailsFade = 120 * time.Millisecond
	DurDiffPulse   = 600 * time.Millisecond
)

// SidebarTransition returns Winc's smooth 200ms horizontal slide/width collapse transition.
func SidebarTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Duration: DurSidebar,
		Ease:     ui.EaseOut,
		Width:    true,
		Position: true,
		Enter:    &ui.Motion{Collapse: true, Opacity: 0},
		Exit:     &ui.Motion{Collapse: true, Opacity: 0},
	}
}

// PanelTransition returns Winc's smooth 200ms vertical slide-in/out drawer transition
// for the bottom-docked Island panel (Terminal, Git Log, Debug, etc.).
func PanelTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurSidebar,
		ExitDuration: 150 * time.Millisecond,
		Ease:         ui.EaseOut,
		Height:       true,
		Position:     true,
		Enter:        &ui.Motion{YPercent: 100, Opacity: 0},
		Exit:         &ui.Motion{YPercent: 100, Opacity: 0},
	}
}

// NoTransition disables layout animation while the user is actively dragging a resize sash.
func NoTransition() ui.ElementTransition {
	return ui.ElementTransition{Duration: -1}
}

// SlideTransition returns Winc's crisp 150ms tab/switch/pill transition.
func SlideTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Duration: DurSlide,
		Ease:     ui.EaseOut,
		Position: true,
		Size:     true,
		Colors:   true,
	}
}

// PillMatchTransition returns a matched-geometry sliding indicator transition
// for segmented controls, sidebar tabs, and panel tab pills.
func PillMatchTransition(match any) ui.ElementTransition {
	return ui.ElementTransition{
		Animation: &ui.Animation{
			Duration: 175 * time.Millisecond,
			Ease:     ui.EaseOut,
			Oklab:    true,
		},
		Position: true,
		Size:     true,
		Colors:   true,
		Match:    match,
	}
}

// HoverTransition returns a subtle 115ms color fade for buttons and interactive rows.
func HoverTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation: &ui.Animation{
			Duration:  115 * time.Millisecond,
			Ease:      ui.EaseOut,
			Oklab:     true,
			NonMotion: true,
		},
		Colors: true,
	}
}

// TreeRevealTransition returns Winc's 160ms collapse transition for expandable sections.
func TreeRevealTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Duration: DurTree,
		Ease:     ui.EaseOut,
		Height:   true,
		Enter:    &ui.Motion{Collapse: true, Opacity: 0},
		Exit:     &ui.Motion{Collapse: true, Opacity: 0},
	}
}

// DetailFadeTransition returns Winc's 120ms crossfade for detail cards and tab bodies.
func DetailFadeTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation: &ui.Animation{
			Duration:  DurDetailsFade,
			Ease:      ui.EaseOut,
			NonMotion: true,
		},
		Enter: &ui.Motion{Opacity: 0},
		Exit:  &ui.Motion{Opacity: 0},
	}
}

// DialogTransition returns Winc's 220ms enter / 150ms exit dialog transition.
func DialogTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurDialogIn,
		ExitDuration: DurDialogOut,
		Ease:         ui.EaseOut,
		Enter:        &ui.Motion{Opacity: 0, Scale: 0.96},
		Exit:         &ui.Motion{Opacity: 0, Scale: 0.96},
	}
}

// PopupTransition returns Winc's 150ms popover entrance transition.
func PopupTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Duration:     DurPopupIn,
		ExitDuration: 110 * time.Millisecond,
		Ease:         ui.EaseOut,
		Enter:        &ui.Motion{Opacity: 0, Scale: 0.96, Y: -4},
		Exit:         &ui.Motion{Opacity: 0, Scale: 0.96, Y: -4},
	}
}
