//go:build !darwin

package ai

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

// ReadClipboardImage reads a PNG image from the clipboard on Linux (Wayland/X11)
// when wl-paste or xclip is available.
func ReadClipboardImage() ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if bin, err := exec.LookPath("wl-paste"); err == nil {
		if out, err := exec.CommandContext(ctx, bin, "--no-newline", "--type", "image/png").Output(); err == nil && len(out) > 0 {
			if mime := DetectImageMime(out, "clipboard.png"); mime != "" {
				return out, mime, nil
			}
		}
	}
	if bin, err := exec.LookPath("xclip"); err == nil {
		if out, err := exec.CommandContext(ctx, bin, "-selection", "clipboard", "-t", "image/png", "-o").Output(); err == nil && len(out) > 0 {
			if mime := DetectImageMime(out, "clipboard.png"); mime != "" {
				return out, mime, nil
			}
		}
	}
	return nil, "", errors.New("当前系统剪贴板中未检测到图片（可直接拖入图片文件或通过 @ 选择）")
}
