package ui

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/theme"
)

// The context meter is separate from task completion. Exact counts live
// in its tooltip, accessible label and context details popover.
func agentContextRing(c *ui.Context, p theme.Palette, color ui.Color, pct int) {
	ui.Box(c).Width(16).Height(16).Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Stroke(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: 14, H: 14}, p.TextMuted.Alpha(.36), 7, 2)
		if pct <= 0 {
			return
		}
		var points [41][2]float32
		n := (pct*40 + 99) / 100
		for i := 0; i <= n; i++ {
			angle := float64(i)*2*math.Pi*float64(pct)/(float64(n)*100) - math.Pi/2
			points[i] = [2]float32{r.X + 8 + 7*float32(math.Cos(angle)), r.Y + 8 + 7*float32(math.Sin(angle))}
		}
		pt.StrokePolyline(points[:n+1], 2, color)
	})
}

// Avoid interleaving raw checklist updates with the structured card. Keep
// failures visible, and leave the original transcript intact for export.
func visibleProgressBlocks(blocks []ai.ContentBlock) []ai.ContentBlock {
	var out []ai.ContentBlock
	for i, b := range blocks {
		if t := b.Tool; t != nil && !t.IsError {
			switch strings.ToLower(t.Name) {
			case "taskcreate", "taskupdate", "tasklist", "taskget", "todowrite", "update_plan", "update_steps":
				if out == nil {
					out = make([]ai.ContentBlock, 0, len(blocks))
					out = append(out, blocks[:i]...)
				}
				continue
			}
		}
		if out != nil {
			out = append(out, b)
		}
	}
	if out != nil {
		return out
	}
	return blocks
}

func (a *App) progressIcon(c *ui.Context, p theme.Palette, status string, live bool) {
	if !live && status == "in_progress" {
		status = "interrupted"
	}
	ui.Box(c).Width(16).Height(16).Center().Shrink(0).Children(func() {
		switch status {
		case "in_progress":
			loading.Arc(c, loading.Options{Size: 13, Color: p.AIViolet}).Label(a.tr("进行中", "In progress"))
		case "done":
			theme.DrawIcon(c, theme.IconCheck, 13, p.Success)
		case "failed":
			theme.DrawIcon(c, theme.IconErrorCircle, 13, p.Error)
		case "cancelled", "interrupted":
			theme.DrawIcon(c, theme.IconStop, 12, p.TextDim)
		default:
			ui.Box(c).Width(12).Height(12).Draw(func(pt *ui.Painter, r ui.Rect) {
				pt.StrokeDashed(r, p.TextMuted.Alpha(.85), 6, 1.25)
			})
		}
	})
}

func (a *App) progressStatus(status string, live bool) string {
	switch status {
	case "failed":
		return a.tr("失败", "Failed")
	case "cancelled":
		return a.tr("已取消", "Cancelled")
	case "interrupted":
		return a.tr("未完成", "Incomplete")
	case "done":
		return a.tr("已完成", "Done")
	case "in_progress":
		if live {
			return a.tr("进行中", "Running")
		}
		return a.tr("未完成", "Incomplete")
	default:
		return a.tr("待处理", "Pending")
	}
}

func (a *App) agentProgressCard(c *ui.Context, p theme.Palette, msg ai.Message, live bool) {
	key := msg.ID
	if a.ai.progressExpanded == nil {
		a.ai.progressExpanded = make(map[string]bool)
	}
	expanded, custom := a.ai.progressExpanded[key]
	if !custom {
		expanded = live
	}
	steps := msg.PlanSteps
	done := 0
	current := ""
	for _, s := range steps {
		if s.Status == "done" {
			done++
		}
		if s.Status == "in_progress" && current == "" {
			current = s.Title
		}
	}
	total := len(steps)
	title := a.tr("计划", "Plan")
	if total == 0 {
		title = a.tr("子代理", "Subagents")
		total = len(msg.Subagents)
		for _, r := range msg.Subagents {
			if r.Status == "done" {
				done++
			} else if r.Status == "in_progress" && current == "" {
				current = r.Title
			}
		}
	}
	if current == "" && done < total {
		for _, s := range steps {
			if s.Status != "done" {
				current = s.Title
				break
			}
		}
	}
	if current == "" && done == total {
		current = a.tr("已完成", "Completed")
	}
	issue := ""
	for _, child := range msg.Subagents {
		if child.Status == "failed" || child.Status == "cancelled" || child.Status == "interrupted" {
			issue = a.progressStatus(child.Status, live)
			break
		}
	}
	for _, step := range steps {
		if step.Status == "failed" || step.Status == "cancelled" || step.Status == "interrupted" {
			issue = a.progressStatus(step.Status, live)
			break
		}
	}
	if issue != "" && !live {
		if done < total && current != "" {
			current = issue + " · " + current
		} else {
			current = issue
		}
	}
	label := fmt.Sprintf("%s %d/%d", title, done, total)
	ui.Column(c.Key("agent-progress-"+key)).FillWidth().Gap(5).Padding(8, 10).
		Background(p.GroupBg.Alpha(.55)).BorderWidth(1).BorderColor(p.Border).Radius(9).Children(func() {
		h := ui.Row(c.Key("toggle")).Height(20).FillWidth().Gap(7).AlignItems(ui.Center).Cursor(ui.CursorPointer).
			Role(ui.RoleButton).Label(label).Unselectable()
		h.Children(func() {
			color := p.AIViolet
			if done == total {
				color = p.Success
			}
			if issue != "" {
				color = p.Warning
			}
			ui.Text(c, label).FontSize(11).Bold().TextColor(color).SingleLine().Shrink(0)
			if !expanded && current != "" {
				ui.Text(c, current).FontSize(11).TextColor(p.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(current)
			} else {
				ui.Box(c).Grow(1)
			}
			if len(steps) > 0 && len(msg.Subagents) > 0 {
				theme.DrawIcon(c, theme.IconSubagent, 12, p.TextMuted)
				ui.Textf(c, a.tr("%d 个子代理", "%d agents"), len(msg.Subagents)).FontSize(10.5).TextColor(p.TextMuted).SingleLine().Shrink(0)
			}
			chev := theme.IconChevR
			if expanded {
				chev = theme.IconChevD
			}
			theme.DrawIcon(c, chev, 10, p.TextMuted)
		})
		if h.Clicked() {
			a.ai.progressExpanded[key] = !expanded
		}
		if !expanded {
			return
		}
		stepSize := max(float32(10.5), a.aiChatFontSize()-0.5)
		for i, s := range steps {
			ui.Row(c.Key(fmt.Sprintf("step-%d", i))).FillWidth().Gap(7).AlignItems(ui.Center).Unselectable().Children(func() {
				a.progressIcon(c, p, s.Status, live)
				col := p.TextMuted
				if s.Status == "in_progress" && live {
					col = p.Text
				} else if s.Status == "failed" {
					col = p.Error
				}
				label := a.progressStatus(s.Status, live)
				ui.Text(c, s.Title).Grow(1).MinWidth(0).FontSize(stepSize).TextColor(col).Wrap().Tooltip(label)
				if s.Status == "failed" || s.Status == "cancelled" || s.Status == "interrupted" || s.Status == "in_progress" && !live {
					ui.Text(c, label).FontSize(10.5).TextColor(col).SingleLine().Shrink(0)
				}
			})
		}
		if len(steps) > 0 && len(msg.Subagents) > 0 {
			ui.Box(c).Height(1).FillWidth().Background(p.Border)
		}
		for _, r := range msg.Subagents {
			a.subagentRow(c, p, key, r, live)
		}
	})
}

func (a *App) subagentRow(c *ui.Context, p theme.Palette, key string, r ai.SubagentRun, live bool) {
	id := "subagent-" + key + "-" + r.ID
	open := a.ai.progressExpanded[id]
	title := r.Title
	if title == "" {
		title = r.Kind
	}
	if title == "" {
		title = a.tr("子代理", "Subagent")
	}
	detail := r.Result
	if detail == "" {
		detail = r.Detail
	}
	fontSize := max(float32(10.5), a.aiChatFontSize()-1)
	row := ui.Row(c.Key(id)).FillWidth().Gap(7).AlignItems(ui.Center).Padding(3, 0).Unselectable()
	if detail != "" {
		row.Cursor(ui.CursorPointer).Role(ui.RoleButton).Label(title)
		if row.Hovered() {
			row.Background(p.Hover).Radius(4)
		}
	}
	row.Children(func() {
		a.progressIcon(c, p, r.Status, live)
		var role string
		switch strings.ToLower(r.Kind) {
		case "gode-worker", "worker":
			role = a.tr("执行", "Worker")
		case "gode-research", "explore", "explorer":
			role = a.tr("调查", "Explore")
		}
		if role != "" {
			ui.Text(c, role).FontSize(10.5).TextColor(p.AIViolet).SingleLine().Shrink(0)
		}
		ui.Text(c, title).FontSize(fontSize).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(strings.TrimSpace(r.Kind + " " + title))
		hint := a.progressStatus(r.Status, live)
		if r.Status == "in_progress" && live && r.Detail != "" {
			hint = r.Detail
		}
		ui.Text(c, hint).FontSize(10.5).TextColor(p.TextMuted).MaxWidth(90).SingleLine().Ellipsis("…").Tooltip(hint)
		if detail != "" {
			ic := theme.IconChevR
			if open {
				ic = theme.IconChevD
			}
			theme.DrawIcon(c, ic, 9, p.TextMuted)
		}
	})
	if row.Clicked() && detail != "" {
		a.ai.progressExpanded[id] = !open
	}
	if open && detail != "" {
		ui.Column(c.Key(id+"-details")).FillWidth().Padding(2, 6, 5, 23).Children(func() {
			ui.Text(c, detail).FontSize(fontSize).TextColor(p.TextMuted).Wrap()
		})
	}
}
