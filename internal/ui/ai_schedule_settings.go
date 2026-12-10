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
		if task.ID == "" || task.Permission != "" {
			task.SetPermission(ai.ScheduleReadOnly)
		} else {
			task.Approval = ai.ApprovalReadOnly
		}
	} else if task.ID == "" {
		task.SetPermission(task.EffectivePermission())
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

func schedulePermissionLabel(task ai.ScheduledTask) string {
	if task.Mode == ai.ModeAsk || task.Mode == ai.ModePlan {
		return schedulePermissionName(ai.ScheduleReadOnly)
	}
	if legacySchedulePolicy(task) {
		label := permissionShortLabel(task.Approval, UILocale() == "en")
		return label + tr("（旧策略）", " (legacy)")
	}
	return schedulePermissionName(task.EffectivePermission())
}

func legacySchedulePolicy(task ai.ScheduledTask) bool {
	return task.Permission == "" && task.ID != "" && task.Mode == ai.ModeAgent &&
		(task.Approval == ai.ApprovalReadOnly || task.Approval == ai.ApprovalReview || task.Approval == ai.ApprovalBypass)
}

func schedulePermissionName(permission ai.SchedulePermission) string {
	switch permission {
	case ai.ScheduleReadOnly:
		return tr("只读", "Read-only")
	case ai.ScheduleAutomatic:
		return tr("自动执行", "Automatic")
	default:
		return tr("需审批", "Require approval")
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
		task.SetPermission(ai.ScheduleReadOnly)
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

func (a *App) schedulePermissionNote(task *ai.ScheduledTask, backend ai.Backend) string {
	switch task.Mode {
	case ai.ModeAsk:
		return a.tr("问答仅读取项目信息。", "Ask only reads project information.")
	case ai.ModePlan:
		return a.tr("规划仅读取项目信息并制定方案。", "Plan only reads project information to prepare a plan.")
	}
	if legacySchedulePolicy(*task) {
		// Existing tasks keep their stored policy until the user picks a tier.
		switch task.Approval {
		case ai.ApprovalReadOnly:
			if task.ExecutionTarget == ai.ScheduleWorktree {
				return a.tr("旧任务沿用「不询问」。Gode 工作树工具只允许读取，原生工具遵循后端策略。", "Legacy Don't Ask policy. Gode worktree tools are read-only. Native tools follow the backend policy.")
			}
			if backend != nil && backend.Kind() == ai.BackendACP {
				return a.tr("旧任务沿用「不询问」。Gode 拒绝 ACP 代理提出的非只读权限请求，原生工具遵循代理策略。", "Legacy Don't Ask policy. Gode denies ACP requests for non-read-only operations. Native tools follow the agent policy.")
			}
			if backend != nil && (backend.Kind() == ai.BackendOpenAICompat || backend.Kind() == ai.BackendClaudeCLI) {
				return a.tr("旧任务沿用「不询问」，允许部分缓冲区编辑。选择「只读」可限制为只读操作。", "Legacy Don't Ask allows some buffer edits. Choose Read-only to restrict this task to read operations.")
			}
			return a.tr("旧任务沿用「不询问」，可执行的操作由后端决定。选择上方权限可更新策略。", "Legacy Don't Ask follows the backend's tool policy. Choose a permission above to update it.")
		case ai.ApprovalBypass:
			return a.tr("旧任务沿用「跳过确认」。选择上方权限可更新策略。", "This task uses the legacy Bypass policy. Choose a permission above to update it.")
		case ai.ApprovalReview:
			return a.tr("旧任务沿用「缓冲审阅」。选择「需审批」可在 Gode 写入或执行命令前确认。", "This task uses the legacy Review policy. Choose Require approval to review Gode writes and commands before they run.")
		}
	}
	switch task.EffectivePermission() {
	case ai.ScheduleReadOnly:
		return a.tr("仅允许读取项目信息。", "Only project reads are allowed.")
	case ai.ScheduleAutomatic:
		return a.tr("自动执行获准的操作，遵循所选后端和工作区的权限限制。", "Runs permitted operations automatically within backend and workspace limits.")
	default:
		return a.tr("Gode 写入文件或执行命令前，需要在该次执行对话中确认。", "Review Gode writes and commands in the run conversation before they execute.")
	}
}

func (a *App) aiSchedulePermissions(c *ui.Context, p theme.Palette, task *ai.ScheduledTask, backend ai.Backend) {
	ui.Text(c, a.tr("执行方式", "Execution mode")).Bold().FontSize(11).TextColor(p.TextMuted)
	ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
		for _, mode := range []ai.AgentMode{ai.ModeAsk, ai.ModePlan, ai.ModeAgent} {
			if wincPillBtn(c, p, "sched-mode-"+string(mode), scheduleModeLabel(mode), task.Mode == mode) {
				chooseScheduleMode(task, mode)
			}
		}
	})
	ui.Text(c, a.tr("执行权限", "Execution permissions")).Bold().FontSize(11).TextColor(p.TextMuted)
	ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
		for _, perm := range []ai.SchedulePermission{ai.ScheduleReadOnly, ai.ScheduleRequireApproval, ai.ScheduleAutomatic} {
			key := "sched-permission-" + string(perm)
			name := schedulePermissionName(perm)
			if task.Mode != ai.ModeAgent && perm != ai.ScheduleReadOnly {
				ui.Row(c.Key(key)).Height(24).Padding(0, 10).Center().Radius(theme.RadiusRow).Background(p.GroupBg).Disabled(true).Children(func() {
					ui.Text(c, name).FontSize(11.5).TextColor(p.TextDim)
				})
				continue
			}
			if wincPillBtn(c, p, key, name, !legacySchedulePolicy(*task) && task.EffectivePermission() == perm) {
				task.SetPermission(perm)
			}
		}
	})
	ui.Text(c, a.schedulePermissionNote(task, backend)).FillWidth().Wrap().FontSize(11).TextColor(p.TextMuted)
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
	a.aiSchedulePermissions(c, p, task, backend)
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
	if scheduleSettingRow(c, p, "schedule-settings", a.tr("后端与模型", "Backend and model"), disclosure, false) {
		s.settingsOpen = !s.settingsOpen
		s.settingsPicker = ""
	}
	if !s.settingsOpen {
		model := task.Model
		if model == "" {
			model = a.tr("默认模型", "Default model")
		}
		ui.Text(c, backendName+" · "+model).
			FillWidth().Wrap().FontSize(11).TextColor(p.TextMuted)
		return
	}
	label := func(text string) { ui.Text(c, text).Bold().FontSize(11).TextColor(p.TextMuted) }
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
