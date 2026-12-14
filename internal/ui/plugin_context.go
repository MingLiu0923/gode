package ui

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/theme"
	"gode/pkg/godeplugin"
)

// The pointer identifies the exact draft/dialog that requested these attachments.
// Loading a new draft invalidates an older reply, even for the same issue.
type pluginContextLoad struct {
	pluginID string
	params   godeplugin.ActionExecuteParams
	forAI    bool
	session  string
	err      string
}

func (a *App) loadPluginContext(load *pluginContextLoad) {
	mgr := a.plugins.mgr
	load.err = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := mgr.ExecuteAction(ctx, load.pluginID, load.params)
		a.postUI(func() {
			if a.plugins.mgr == mgr {
				a.finishPluginContext(load, res, err)
			}
		})
	}()
}

func (a *App) finishPluginContext(load *pluginContextLoad, res godeplugin.ActionExecuteResult, err error) {
	m := &a.plugins.wfModal
	if load.forAI {
		if a.ai.contextLoad != load {
			return
		}
		if load.session != a.ai.activeID || !a.ai.show {
			a.ai.contextLoad = nil
			return
		}
	} else if !m.Open || m.contextLoad != load || m.PluginID != load.pluginID {
		return
	}
	if err != nil {
		load.err = err.Error()
		return
	}
	if res.Toast != "" {
		a.notifyToast(load.pluginID, res.Toast, res.ToastTone)
	}
	if load.forAI && res.InvokeAI != nil && len(res.InvokeAI.Attachments) > 0 {
		for _, att := range res.InvokeAI.Attachments {
			a.addAIAttachment(ai.ContextAttachment{Kind: att.Kind, Label: att.Label, Content: att.Content})
		}
		a.ai.contextLoad = nil
		return
	}
	if spec := res.OpenWorkflowDialog; !load.forAI && spec != nil && m.Spec != nil && spec.IssueKey == m.Spec.IssueKey && len(spec.Attachments) > 0 {
		// The user can edit the branch and test options while content loads.
		if m.BranchName == m.Spec.SuggestedBranch && spec.SuggestedBranch != "" {
			m.BranchName = spec.SuggestedBranch
		}
		m.Spec = spec
		m.SelectedAtt = make([]bool, len(spec.Attachments))
		for i, att := range spec.Attachments {
			m.SelectedAtt[i] = att.Selected
		}
		m.contextLoad = nil
		return
	}
	load.err = a.tr("未能取得任务资料，请重试", "Could not load task context. Please retry.")
}

func (a *App) pluginContextProgress(c *ui.Context, p theme.Palette, load *pluginContextLoad) {
	if load == nil {
		return
	}
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		label, col := a.tr("正在加载任务资料…", "Loading task context…"), p.TextMuted
		if load.err != "" {
			label, col = load.err, p.Error
		}
		ui.Text(c, label).FontSize(11).TextColor(col).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if load.err != "" && wincPillBtn(c, p, "plugin-ctx-retry", a.tr("重试", "Retry"), false) {
			a.loadPluginContext(load)
		}
		if load.forAI && wincPillBtn(c, p, "plugin-ctx-cancel", a.tr("取消加载", "Cancel"), false) {
			a.ai.contextLoad = nil
		}
	})
}
