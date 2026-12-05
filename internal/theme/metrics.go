package theme

import (
	"time"

	"github.com/egoist/mygo/ui"
)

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
	StatusBarHeight  float32 = 26
	TrafficLightPad  float32 = 114
	SidebarDefaultW  float32 = 248
	SidebarMinW      float32 = 180
	SidebarMaxW      float32 = 440
	PanelDefaultH    float32 = 244
	PanelRightDockW  float32 = 420
	CodeLineHeight   float32 = 22
	MergeLineHeight  float32 = 23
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

// SidebarTransition returns Winc's smooth 200ms slide/width transition.
func SidebarTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Duration: DurSidebar,
		Ease:     ui.EaseOut,
		Width:    true,
		Position: true,
		Enter:    &ui.Motion{Collapse: true},
		Exit:     &ui.Motion{Collapse: true},
	}
}

// SlideTransition returns Winc's crisp 150ms tab/switch/pill transition.
func SlideTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Duration: DurSlide,
		Ease:     ui.EaseOut,
		Position: true,
		Colors:   true,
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
