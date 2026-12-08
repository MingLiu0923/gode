//go:build darwin

package ai

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"time"
)

// ReadClipboardImage reads a PNG/JPEG screenshot or image directly from the
// macOS pasteboard (using pngpaste if installed, falling back to native osascript
// NSPasteboard PNG extraction with zero CGO dependency).
func ReadClipboardImage() ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Fast path: pngpaste if installed on PATH/Homebrew.
	if bin, err := exec.LookPath("pngpaste"); err == nil {
		out, err := exec.CommandContext(ctx, bin, "-").Output()
		if err == nil && len(out) > 0 {
			if mime := DetectImageMime(out, "clipboard.png"); mime != "" {
				return out, mime, nil
			}
		}
	}

	// Built-in macOS path: AppleScript extracting «class PNGf» from clipboard
	// into a private 0600 temporary file.
	tf, err := os.CreateTemp("", "gode-clip-*.png")
	if err != nil {
		return nil, "", errors.New("创建剪贴板图片临时文件失败")
	}
	tmpFile := tf.Name()
	_ = tf.Close()
	defer os.Remove(tmpFile)

	script := `set p to POSIX file ` + strconv.Quote(tmpFile) + `
try
	set imgData to the clipboard as «class PNGf»
on error
	return "NO_IMAGE"
end try
set fh to open for access p with write permission
set eof fh to 0
write imgData to fh
close access fh
return "OK"`
	out, err := exec.CommandContext(ctx, "osascript", "-e", script).Output()
	if err != nil {
		return nil, "", errors.New("剪贴板中未检测到图片")
	}
	if len(out) > 0 && string(out[:min(len(out), 8)]) == "NO_IMAGE" {
		return nil, "", errors.New("剪贴板中未检测到图片")
	}
	data, err := os.ReadFile(tmpFile)
	if err != nil || len(data) == 0 {
		return nil, "", errors.New("剪贴板中未检测到图片")
	}
	mime := DetectImageMime(data, "clipboard.png")
	if mime == "" {
		return nil, "", errors.New("剪贴板图片格式不受支持")
	}
	return data, mime, nil
}
