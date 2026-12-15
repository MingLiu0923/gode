package ui

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"gode/internal/theme"
	"gode/pkg/godeplugin"
)

func TestPluginTimeActionIsOptIn(t *testing.T) {
	for _, tc := range []struct {
		name, details string
		actionable    bool
	}{
		{"legacy", `{"estimate":"2h","progress":0.5}`, false},
		{"undeclared", `{"estimate":"2h","progressActionId":"other"}`, false},
		{"no estimate", `{"progressActionId":"add-time"}`, true},
		{"zero progress", `{"progressActionId":"add-time","estimate":"2h","spent":"0m","remaining":"2h"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var details godeplugin.DocumentDetails
			if err := json.Unmarshal([]byte(tc.details), &details); err != nil {
				t.Fatal(err)
			}
			doc := &godeplugin.DocumentView{
				Actions: []godeplugin.ActionButton{{ID: "refresh"}, {ID: "add-time", Label: "登记工时", Payload: "DEMO-1"}},
				Details: &details,
			}
			app := &App{}
			var clicks []godeplugin.ActionButton
			tt := ui.NewTester(func(c *ui.Context) {
				if act := app.pluginTimeDetails(c, theme.Resolve(theme.Dark, true), doc); act != nil {
					clicks = append(clicks, *act)
				}
			}, 214, 340)
			if got := tt.HasText("登记工时"); got != tc.actionable {
				t.Fatalf("unexpected worklog action: %v", tt.Texts())
			}
			if tc.actionable {
				box, ok := tt.Find(tr("工时", "Time") + " · 登记工时")
				if !ok || box.W < 165 || box.H < 28 {
					t.Fatalf("time section is not an accessible target: %+v", box)
				}
				tt.ClickAt(box.X+12, box.Y+box.H*0.55)
				if len(clicks) != 1 || clicks[0].ID != "add-time" || clicks[0].Payload != "DEMO-1" {
					t.Fatalf("expected one declared action, got %v", clicks)
				}
			} else {
				tt.ClickAt(20, 20)
				if len(clicks) != 0 {
					t.Fatalf("read-only details triggered an action: %v", clicks)
				}
			}
		})
	}
}
