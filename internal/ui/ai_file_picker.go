package ui

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/loading"
	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/theme"
)

type attachmentDialog func(mygo.OpenDialogOptions) ([]string, error)

type attachmentPick struct {
	session string
	cancel  context.CancelFunc
}

func (a *App) cancelAttachmentPick() {
	if pick := a.ai.filePick; pick != nil {
		pick.cancel()
		a.ai.filePick = nil
	}
}

func (a *App) attachmentPickerButton(c *ui.Context, p theme.Palette) {
	label := a.tr("选择图片或文件", "Attach images or files")
	btn := ui.Row(c.Key("ai-img-attach")).Width(23).Height(22).Shrink(0).Center().Radius(5).
		Role(ui.RoleButton).Label(label).Tooltip(a.tr("选择图片或文件（可多选）", "Attach images or files (multiple selection)"))
	if a.ai.filePick != nil {
		btn.Disabled(true).Children(func() { loading.Arc(c, loading.Options{Size: 13, Color: p.Accent}) })
		return
	}
	btn.Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() { theme.DrawIcon(c, theme.IconAttachment, 14, p.TextMuted) })
	if btn.Clicked() {
		a.pickAIAttachments()
	}
}

func (a *App) pickAIAttachments() {
	if a.ai.filePick != nil || a.ai.activeID == "" {
		return
	}
	open := a.ai.fileDialog
	win := a.windowSnapshot()
	if open == nil {
		if win == nil {
			return
		}
		open = mygo.Dialog.Open
	}
	opts := mygo.OpenDialogOptions{
		Parent: win, Multiple: true,
		Title:       a.tr("选择图片或文件", "Attach images or files"),
		ButtonLabel: a.tr("添加", "Attach"),
	}
	eng := a.eng
	ctx, cancel := context.WithCancel(context.Background())
	pick := &attachmentPick{session: a.ai.activeID, cancel: cancel}
	a.ai.filePick = pick
	a.ai.popover = ""
	// Keep both the native sheet and document extraction off the render path.
	go func() {
		defer cancel()
		paths, err := open(opts)
		var selected []ai.ContextAttachment
		var failures []string
		if err != nil {
			failures = append(failures, err.Error())
		}
		for _, path := range paths {
			if ctx.Err() != nil {
				return
			}
			if strings.TrimSpace(path) == "" {
				continue
			}
			att, err := ai.NewPickedAttachment(path)
			if err != nil {
				failures = append(failures, filepath.Base(path)+" · "+err.Error())
				continue
			}
			selected = append(selected, att)
		}
		a.postUI(func() {
			if a.ai.filePick != pick {
				return
			}
			a.ai.filePick = nil
			if a.eng != eng || a.ai.activeID != pick.session || !a.ai.show {
				return
			}
			for _, att := range selected {
				if att.Kind == "file" && eng != nil {
					if _, _, ok := eng.RootForAbsPath(att.Path); ok {
						att.Label = eng.VirtualRelPath(att.Path)
					}
				}
				a.addAIAttachment(att)
			}
			if len(failures) > 0 {
				a.notifyToast(a.tr("部分附件无法添加", "Could not attach files"), strings.Join(failures, "\n"), "error")
			}
		})
	}()
}

func (a *App) fileAttachmentLabel(att ai.ContextAttachment) string {
	if att.PathOnly {
		return a.tr("仅路径 · ", "Path only · ") + att.Label
	}
	if att.Truncated {
		return a.tr("已截断 · ", "Truncated · ") + att.Label
	}
	return att.Label
}
