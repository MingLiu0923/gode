package ui

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"gode/internal/ai"
	"gode/internal/theme"
)

// Read PNG from the native paste event, including menu paste and clipboard
// items which offer both image and text. Leave ordinary text to the editor.
func (a *App) pasteAIContent(svc ui.Services, text string) bool {
	if data, err := svc.ReadClipboardData(transfer.PNG).Read(transfer.PNG); err == nil && len(data) > 0 {
		a.attachAIImage(data, "")
		return true
	}
	return text == "" && a.pasteAIImageFromClipboard()
}

type chatImage struct {
	bitmap *ui.Bitmap
	err    error
	used   uint64
}

type chatImageState struct {
	thumbs  map[string]*chatImage
	clock   uint64
	loading int
	full    *chatImage
	title   string
}

func chatImageKey(att ai.ContextAttachment) string {
	if att.DataBase64 != "" {
		return fmt.Sprintf("%x", sha256.Sum256([]byte(att.DataBase64)))
	}
	if att.ImagePath != "" {
		return att.ImagePath
	}
	return att.Path
}

func decodeChatImage(att ai.ContextAttachment, maxSide int) (*ui.Bitmap, error) {
	data, err := ai.ImageAttachmentBytes(att)
	if err != nil {
		return nil, err
	}
	// A tiny compressed image can still expand to an enormous pixel buffer.
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 32_000_000/cfg.Height {
		return nil, errors.New("invalid or oversized image")
	}
	return ui.DecodeBitmapScaled(data, maxSide)
}

func (a *App) loadChatImage(att ai.ContextAttachment, maxSide int, out *chatImage) {
	if a.win == nil {
		out.bitmap, out.err = decodeChatImage(att, maxSide)
		return
	}
	a.ai.images.loading++
	go func() {
		bitmap, err := decodeChatImage(att, maxSide)
		a.postUI(func() {
			a.ai.images.loading--
			out.bitmap, out.err = bitmap, err
		})
	}()
}

func (a *App) chatThumbnail(att ai.ContextAttachment) *chatImage {
	s := &a.ai.images
	key := chatImageKey(att)
	s.clock++
	if cached := s.thumbs[key]; cached != nil {
		cached.used = s.clock
		return cached
	}
	// A completed decode schedules a frame, so defer the next item when busy.
	if s.loading >= 2 {
		return nil
	}
	if s.thumbs == nil {
		s.thumbs = make(map[string]*chatImage)
	}
	if len(s.thumbs) >= 48 {
		oldest, oldKey := s.clock, ""
		for k, item := range s.thumbs {
			if item.used < oldest {
				oldest, oldKey = item.used, k
			}
		}
		delete(s.thumbs, oldKey)
	}
	item := &chatImage{used: s.clock}
	s.thumbs[key] = item
	a.loadChatImage(att, 240, item)
	return item
}

func (a *App) chatImageTile(c *ui.Context, p theme.Palette, key string, att ai.ContextAttachment, removable bool) bool {
	label := a.tr("预览图片 ", "Preview image ") + att.Label
	tile := ui.Box(c.Key(key)).Width(108).Height(86).Shrink(0).Center().Clip().Radius(9).
		Role(ui.RoleButton).Label(label).Tooltip(label).Cursor(ui.CursorPointer).
		Background(p.CardBg).BorderWidth(1).BorderColor(p.Border)
	if tile.Hovered() {
		tile.BorderColor(p.Accent)
	}
	remove := false
	bounds := tile.Bounds()
	_, height := c.Size()
	var thumb *chatImage
	if a.win == nil || (bounds.H > 0 && bounds.Y+bounds.H >= 0 && bounds.Y <= height) {
		thumb = a.chatThumbnail(att)
	} else if bounds.H == 0 {
		c.Invalidate()
	}
	tile.Children(func() {
		switch {
		case thumb != nil && thumb.bitmap != nil:
			ui.Image(c, thumb.bitmap).Fill().Fit(ui.Contain)
		case thumb != nil && thumb.err != nil:
			ui.Column(c).Center().Padding(6).Gap(4).Children(func() {
				theme.DrawIcon(c, theme.IconImage, 16, p.TextDim)
				ui.Text(c, a.tr("图片不可用", "Unavailable")).FontSize(10).TextColor(p.TextMuted)
				ui.Text(c, att.Label).FontSize(10).SingleLine().Ellipsis("…").TextColor(p.TextDim)
			})
		default:
			theme.DrawIcon(c, theme.IconImage, 16, p.TextDim)
		}
		if removable {
			tip := a.tr("移除图片 ", "Remove image ") + att.Label
			btn := ui.Box(c.Key("remove")).Absolute().Top(4).Right(4).Width(20).Height(20).Center().Radius(10).
				Background(p.CardBg.Alpha(.92)).Cursor(ui.CursorPointer).Role(ui.RoleButton).Label(tip).Tooltip(tip)
			if btn.Hovered() {
				btn.Background(p.Hover)
			}
			btn.Children(func() { theme.DrawIcon(c, theme.IconClose, 11, p.Text) })
			remove = btn.Clicked()
		}
	})
	if tile.Clicked() && !remove {
		a.ai.images.title = att.Label
		a.ai.images.full = &chatImage{}
		a.loadChatImage(att, 3000, a.ai.images.full)
	}
	return remove
}

func (a *App) chatImageDialog(c *ui.Context, p theme.Palette) {
	item := a.ai.images.full
	w, h := a.viewportSize(c)
	open := true
	wincDialog(c, p, &open, min(w-48, 1200), min(h-64, 900), true, func() {
		ui.Column(c).Fill().Children(func() {
			ui.Row(c).Height(40).FillWidth().Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
				theme.DrawIcon(c, theme.IconImage, 15, p.Accent)
				ui.Text(c, a.ai.images.title).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TextColor(p.Text)
				if wincIconBtn(c, p, "ai-img-close", theme.IconClose, 24, false, false, a.tr("关闭图片预览", "Close image preview")) {
					open = false
				}
			})
			ui.Box(c).FillWidth().Grow(1).MinHeight(0).Center().Clip().Padding(8).Background(p.FrameBg).Children(func() {
				switch {
				case item.bitmap != nil:
					ui.Image(c, item.bitmap).Fill().Fit(ui.Contain)
				case item.err != nil:
					ui.Text(c, a.tr("图片已失效或无法预览", "Image unavailable or unsupported")).TextColor(p.TextMuted)
				default:
					ui.Text(c, a.tr("正在加载图片…", "Loading image…")).TextColor(p.TextMuted)
				}
			})
		})
	})
	if !open {
		a.ai.images.full = nil
	}
}
