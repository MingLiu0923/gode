package ui

import (
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/theme"
)

// Manual tasks inherit the current session. Explicit chat-proposal settings
// take precedence, and editing the draft never changes the foreground session.
func (a *App) fillScheduleSettings(task *ai.ScheduledTask) {
	if task.BackendID == "" {
		if session := a.currentAISessionSnapshot(); session != nil {
			task.BackendID = session.BackendID
			if task.Model == "" {
				task.Model = session.Model
				if task.Effort == "" {
					task.Effort = session.Effort
				}
				if task.ServiceTier == "" {
					task.ServiceTier = session.ServiceTier
				}
			}
			if task.ScopeRoot == "" {
				task.ScopeRoot = session.ScopeRoot
			}
			if task.Mode == "" {
				task.Mode = session.Mode
			}
			if task.Approval == "" {
				task.Approval = session.Approval
			}
		}
	}
	if task.BackendID == "" {
		id, _, model := a.defaultAIBackendAndModel()
		task.BackendID = id
		if task.Model == "" {
			task.Model = model
		}
	}
	if task.Mode == "" {
		task.Mode = ai.AgentMode(a.cfg.AI.EffectiveMode())
	}
	if task.Approval == "" {
		task.Approval = ai.ApprovalReview
	}
	if task.Mode == ai.ModeAsk || task.Mode == ai.ModePlan {
		task.Approval = ai.ApprovalReadOnly
	}
	if task.ExecutionTarget == "" {
		task.ExecutionTarget = ai.ScheduleWorkspace
	}
}

func (a *App) validateScheduleSettings(task ai.ScheduledTask) error {
	switch task.Mode {
	case ai.ModeAsk, ai.ModePlan, ai.ModeAgent:
	default:
		return errors.New(a.tr("请选择任务的执行方式。", "Choose an execution mode for this task."))
	}
	switch task.Approval {
	case ai.ApprovalReadOnly, ai.ApprovalReview, ai.ApprovalAuto, ai.ApprovalBypass:
	default:
		return errors.New(a.tr("请选择有效的审批策略。", "Choose a valid approval policy."))
	}
	if (task.Mode == ai.ModeAsk || task.Mode == ai.ModePlan) &&
		(task.Approval == ai.ApprovalAuto || task.Approval == ai.ApprovalBypass) {
		return errors.New(a.tr("问答和规划任务使用只读权限。", "Ask and Plan tasks use read-only permissions."))
	}
	switch task.ExecutionTarget {
	case "", ai.ScheduleWorkspace, ai.ScheduleWorktree:
	default:
		return errors.New(a.tr("请选择有效的执行目录。", "Choose a valid execution directory."))
	}
	if task.Enabled {
		if a.ai.mgr == nil || a.ai.mgr.Backend(task.BackendID) == nil {
			return errors.New(a.tr("所选 AI 后端当前不可用，请选择已启用的后端。", "The selected AI backend is unavailable. Choose an enabled backend."))
		}
		if b, ok := a.ai.mgr.Backend(task.BackendID).(*ai.OpenAICompatBackend); ok && strings.TrimSpace(task.Model) == "" && strings.TrimSpace(b.Preset.Model) == "" {
			return errors.New(a.tr("该后端没有默认模型，请输入模型 ID。", "Enter a model ID for this backend, which has no default model."))
		}
	}
	return nil
}

func scheduleModeLabel(mode ai.AgentMode) string {
	switch mode {
	case ai.ModeAsk:
		return tr("问答", "Ask")
	case ai.ModePlan:
		return tr("规划", "Plan")
	default:
		return tr("执行", "Agent")
	}
}

func chooseScheduleBackend(task *ai.ScheduledTask, id string) {
	if task.BackendID != id {
		task.BackendID = id
		task.Model, task.Effort, task.ServiceTier = "", "", ""
	}
}

func chooseScheduleMode(task *ai.ScheduledTask, mode ai.AgentMode) {
	if mode != ai.ModeAgent || task.Mode == ai.ModeAsk || task.Mode == ai.ModePlan {
		task.Approval = ai.ApprovalReadOnly
	}
	task.Mode = mode
}

func (a *App) scheduleModelControls(b ai.Backend, models []ai.ModelOption, model string) ([]string, string) {
	if b == nil {
		return nil, ""
	}
	if strings.TrimSpace(model) == "" && b.Kind() != ai.BackendACP {
		model = a.defaultModelForBackend(b.ID())
	}
	if b.Kind() == ai.BackendOpenAICompat && model != "" && !slices.ContainsFunc(models, func(m ai.ModelOption) bool {
		return strings.EqualFold(m.ID, model)
	}) {
		// Apply the provider's own model rules to a typed ID, just as if it
		// had been returned by the remote model catalog (e.g. Ollama tiers).
		models = ai.RecommendedModels(b.ID(), b.Kind(), a.activeAIPresetFor(b.ID()), []string{model})
	}
	efforts, fastTier := ai.EffortsForModel(models, b.Kind(), model)
	caps := b.Capabilities()
	if !caps.SupportsEffort {
		efforts = nil
	}
	if !caps.SupportsServiceTier {
		fastTier = ""
	}
	return efforts, fastTier
}

func (a *App) reconcileScheduleModel(task *ai.ScheduledTask, b ai.Backend, models []ai.ModelOption) {
	efforts, fastTier := a.scheduleModelControls(b, models, task.Model)
	if !slices.Contains(efforts, task.Effort) {
		task.Effort = ""
	}
	if task.ServiceTier != fastTier {
		task.ServiceTier = ""
	}
}

// A full-width row truncates provider-supplied names and model IDs in the narrow sidebar.
func scheduleSettingRow(c *ui.Context, p theme.Palette, key, title, value string, selected bool) bool {
	row := ui.Row(c.Key(key)).FillWidth().Height(26).Gap(6).Padding(0, 7).AlignItems(ui.Center).
		Radius(theme.RadiusRow).Background(p.GroupBg).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		label := ui.Text(c, title).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(11.5).TextColor(p.Text)
		if value != "" {
			label.MinWidth(72)
			ui.Text(c, value).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…").FontSize(11).TextColor(p.TextMuted)
		}
		if selected {
			theme.DrawIcon(c, theme.IconCheck, 11, p.AIViolet)
		}
	})
	return row.Clicked()
}

func (a *App) aiScheduleSettings(c *ui.Context, p theme.Palette) {
	s := &a.ai.schedules
	task := &s.form
	var backend ai.Backend
	if a.ai.mgr != nil {
		backend = a.ai.mgr.Backend(task.BackendID)
	}
	backendName := task.BackendID
	if backend != nil {
		backendName = backend.Name()
	}
	toggle := func(picker string) {
		if s.settingsPicker == picker {
			s.settingsPicker = ""
		} else {
			s.settingsPicker = picker
			s.settingsScroll = ui.ScrollState{}
		}
	}
	ui.Text(c, a.tr("执行目录", "Execution directory")).Bold().FontSize(11).TextColor(p.TextMuted)
	ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
		if wincPillBtn(c, p, "schedule-workspace", a.tr("当前工作区", "Current workspace"), task.ExecutionTarget != ai.ScheduleWorktree) {
			task.ExecutionTarget = ai.ScheduleWorkspace
		}
		if wincPillBtn(c, p, "schedule-worktree", a.tr("独立 Git 工作树", "Separate Git worktree"), task.ExecutionTarget == ai.ScheduleWorktree) {
			task.ExecutionTarget = ai.ScheduleWorktree
		}
	})
	if task.ExecutionTarget == ai.ScheduleWorktree {
		ui.Text(c, a.tr("每次从所选仓库的 HEAD 新建工作树，路径保存在执行历史。", "Each run creates a worktree at the selected repository's HEAD. Its path is saved in run history.")).
			FillWidth().Wrap().FontSize(11).TextColor(p.TextMuted)
	}
	roots := a.eng.WorkspaceRoots()
	if len(roots) > 0 && (len(roots) > 1 || task.ScopeRoot != "") {
		name := task.ScopeRoot
		if name == "" {
			name = a.tr("整个工作区", "Whole workspace")
			if task.ExecutionTarget == ai.ScheduleWorktree {
				name = roots[0].Name
			}
		}
		if scheduleSettingRow(c, p, "schedule-settings-root", a.tr("项目目录", "Project root"), name, false) {
			toggle("root")
		}
		if s.settingsPicker == "root" {
			if task.ExecutionTarget != ai.ScheduleWorktree &&
				scheduleSettingRow(c, p, "schedule-root-all", a.tr("整个工作区", "Whole workspace"), "", task.ScopeRoot == "") {
				task.ScopeRoot, s.settingsPicker = "", ""
			}
			for _, root := range roots {
				if scheduleSettingRow(c, p, "schedule-root-"+root.Name, root.Name, "", root.Name == name) {
					task.ScopeRoot, s.settingsPicker = root.Name, ""
				}
			}
		}
	}
	disclosure := a.tr("展开", "Show")
	if s.settingsOpen {
		disclosure = a.tr("收起", "Hide")
	}
	if scheduleSettingRow(c, p, "schedule-settings", a.tr("AI 执行设置", "AI settings"), disclosure, false) {
		s.settingsOpen = !s.settingsOpen
		s.settingsPicker = ""
	}
	if !s.settingsOpen {
		model := task.Model
		if model == "" {
			model = a.tr("默认模型", "Default model")
		}
		ui.Text(c, strings.Join([]string{backendName, model, scheduleModeLabel(task.Mode), permissionShortLabel(task.Approval, UILocale() == "en")}, " · ")).
			FillWidth().Wrap().FontSize(11).TextColor(p.TextMuted)
		return
	}
	label := func(text string) { ui.Text(c, text).Bold().FontSize(11).TextColor(p.TextMuted) }
	label(a.tr("执行方式", "Execution mode"))
	ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
		for _, mode := range []ai.AgentMode{ai.ModeAsk, ai.ModePlan, ai.ModeAgent} {
			if wincPillBtn(c, p, "sched-mode-"+string(mode), scheduleModeLabel(mode), task.Mode == mode) {
				chooseScheduleMode(task, mode)
			}
		}
	})
	if task.Mode == ai.ModeAgent {
		label(a.tr("审批策略", "Approval policy"))
		ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
			for _, pol := range []ai.ApprovalPolicy{ai.ApprovalReview, ai.ApprovalReadOnly, ai.ApprovalAuto, ai.ApprovalBypass} {
				if wincPillBtn(c, p, "sched-policy-"+string(pol), permissionShortLabel(pol, UILocale() == "en"), task.Approval == pol) {
					task.Approval = pol
				}
			}
		})
	}
	if scheduleSettingRow(c, p, "schedule-settings-backend", a.tr("选择后端", "Choose backend"), backendName, false) {
		toggle("backend")
	}
	if s.settingsPicker == "backend" && a.ai.mgr != nil {
		for _, b := range a.ai.mgr.Backends() {
			if scheduleSettingRow(c, p, "schedule-backend-"+b.ID(), b.Name(), "", b.ID() == task.BackendID) {
				chooseScheduleBackend(task, b.ID())
				s.settingsPicker = ""
				backend = b
			}
		}
	}
	var models []ai.ModelOption
	if backend != nil {
		models = ai.RecommendedModelsForBackend(backend, a.activeAIPresetFor(task.BackendID), a.ai.fetchedModelsByID[task.BackendID])
	}
	if scheduleSettingRow(c, p, "schedule-settings-model", a.tr("选择模型", "Choose model"), task.Model, false) {
		toggle("model")
	}
	if s.settingsPicker == "model" {
		if backend != nil && wincPillBtn(c, p, "schedule-models-refresh", a.tr("刷新模型列表", "Refresh models"), false) {
			switch backend.Kind() {
			case ai.BackendClaudeCLI:
				a.probeClaudeModelsAsync(true)
			case ai.BackendACP:
				a.probeACPBackendModelsAsync(backend.ID(), true)
			case ai.BackendOpenAICompat:
				if preset := a.activeAIPresetFor(backend.ID()); preset != nil {
					a.fetchModelsForActivePreset(*preset)
				}
			}
		}
		ui.Scroll(c.Key("schedule-model-choices")).FillWidth().MaxHeight(160).TrackScroll(&s.settingsScroll).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				if scheduleSettingRow(c, p, "schedule-model-default", a.tr("默认模型", "Default model"), "", task.Model == "") {
					task.Model = ""
					a.reconcileScheduleModel(task, backend, models)
					s.settingsPicker = ""
				}
				for _, m := range models {
					if m.ID != "" && scheduleSettingRow(c, p, "schedule-model-"+m.ID, m.Label, "", m.ID == task.Model) {
						task.Model = m.ID
						a.reconcileScheduleModel(task, backend, models)
						s.settingsPicker = ""
					}
				}
			})
		})
	}
	label(a.tr("模型 ID", "Model ID"))
	if ui.TextInput(c.Key("schedule-model-id-"+task.BackendID), &task.Model).FillWidth().Label(a.tr("自定义模型 ID", "Custom model ID")).
		Placeholder(a.tr("留空使用默认模型", "Leave blank for the default model")).Changed() {
		a.reconcileScheduleModel(task, backend, models)
	}
	efforts, tier := a.scheduleModelControls(backend, models, task.Model)
	if len(efforts) > 0 {
		label(a.tr("推理强度", "Reasoning effort"))
		ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
			if wincPillBtn(c, p, "sched-effort-default", a.tr("默认强度", "Default effort"), task.Effort == "") {
				task.Effort = ""
			}
			for _, effort := range efforts {
				if wincPillBtn(c, p, "sched-effort-"+effort, effort, task.Effort == effort) {
					task.Effort = effort
				}
			}
		})
	}
	if tier != "" {
		if wincPillBtn(c, p, "sched-fast-mode", a.tr("快速模式", "Fast mode"), ai.IsFastServiceTier(task.ServiceTier)) {
			if ai.IsFastServiceTier(task.ServiceTier) {
				task.ServiceTier = ""
			} else {
				task.ServiceTier = tier
			}
		}
	}
}
