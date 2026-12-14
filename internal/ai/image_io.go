package ai

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

const maxImageAttachmentBytes = 10 * 1024 * 1024 // 10 MB hard safety cap

var imageAttachSeq atomic.Uint64

// DetectImageMime inspects magic bytes (or filename extension) and returns an
// allowed multimodal image MIME type ("image/png", "image/jpeg", "image/gif", "image/webp").
func DetectImageMime(data []byte, filename string) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return "image/png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))):
		return "image/gif"
	case len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	}
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	}
	return ""
}

// IsSupportedImagePath reports whether path has a supported multimodal image extension.
func IsSupportedImagePath(path string) bool {
	return DetectImageMime(nil, path) != ""
}

// SaveImageAttachment persists raw image bytes to a private temp file and
// returns a ready-to-attach ContextAttachment (Kind == "image").
func SaveImageAttachment(data []byte, preferredName string) (ContextAttachment, error) {
	if len(data) == 0 {
		return ContextAttachment{}, errors.New("图片内容为空")
	}
	if len(data) > maxImageAttachmentBytes {
		return ContextAttachment{}, fmt.Errorf("图片超过最大限制 (%d MB)", maxImageAttachmentBytes/(1024*1024))
	}
	mime := DetectImageMime(data, preferredName)
	if mime == "" {
		return ContextAttachment{}, errors.New("仅支持 PNG / JPEG / GIF / WebP 图片格式")
	}
	ext := ".png"
	shortType := "PNG"
	switch mime {
	case "image/jpeg":
		ext = ".jpg"
		shortType = "JPG"
	case "image/gif":
		ext = ".gif"
		shortType = "GIF"
	case "image/webp":
		ext = ".webp"
		shortType = "WEBP"
	}
	dir := filepath.Join(os.TempDir(), "gode-ai-images")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ContextAttachment{}, err
	}
	seq := imageAttachSeq.Add(1)
	filePath := filepath.Join(dir, fmt.Sprintf("img-%d-%d%s", time.Now().UnixNano(), seq, ext))
	if err := os.WriteFile(filePath, data, 0o600); err != nil {
		return ContextAttachment{}, err
	}
	label := strings.TrimSpace(preferredName)
	if label == "" {
		label = fmt.Sprintf("截图 %d (%s · %s)", seq, shortType, formatByteSize(len(data)))
	} else {
		label = fmt.Sprintf("%s (%s)", filepath.Base(label), formatByteSize(len(data)))
	}
	return ContextAttachment{
		Kind:      "image",
		Label:     label,
		Path:      filePath,
		MimeType:  mime,
		ImagePath: filePath,
	}, nil
}

// NewImageAttachmentFromFile validates an existing local image file and wraps
// it as a ContextAttachment (Kind == "image").
func NewImageAttachmentFromFile(filePath string) (ContextAttachment, error) {
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		return ContextAttachment{}, fmt.Errorf("无法读取图片文件: %s", filePath)
	}
	if info.Size() == 0 || info.Size() > maxImageAttachmentBytes {
		return ContextAttachment{}, fmt.Errorf("图片大小超出限制 (0 < size <= %d MB)", maxImageAttachmentBytes/(1024*1024))
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return ContextAttachment{}, err
	}
	mime := DetectImageMime(data, filePath)
	if mime == "" {
		return ContextAttachment{}, errors.New("不支持的图片格式（支持 PNG/JPG/GIF/WebP）")
	}
	abs, err := filepath.Abs(filePath)
	if err != nil {
		abs = filePath
	}
	return ContextAttachment{
		Kind:      "image",
		Label:     fmt.Sprintf("%s (%s)", filepath.Base(abs), formatByteSize(len(data))),
		Path:      abs,
		MimeType:  mime,
		ImagePath: abs,
	}, nil
}

// ImageAttachmentBytes reads a local attachment for display without a base64
// round trip. Restored history can also contain an inline image.
func ImageAttachmentBytes(att ContextAttachment) ([]byte, error) {
	if att.Kind != "image" {
		return nil, errors.New("attachment is not an image")
	}
	if inline := strings.TrimSpace(att.DataBase64); inline != "" {
		if len(inline) > base64.StdEncoding.EncodedLen(maxImageAttachmentBytes) {
			return nil, errors.New("image exceeds 10 MB")
		}
		data, err := base64.StdEncoding.DecodeString(inline)
		if err != nil || len(data) == 0 || len(data) > maxImageAttachmentBytes {
			return nil, errors.New("invalid inline image")
		}
		return data, nil
	}
	p := firstNonEmptyImagePath(att)
	if p == "" {
		return nil, errors.New("图片路径为空")
	}
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxImageAttachmentBytes {
		return nil, errors.New("图片大小无效或超过 10MB")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxImageAttachmentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxImageAttachmentBytes {
		return nil, errors.New("图片大小无效或超过 10MB")
	}
	return data, nil
}

// LoadImageAttachmentBase64 resolves the image for multimodal backends.
func LoadImageAttachmentBase64(att ContextAttachment) (string, string, error) {
	if inline := strings.TrimSpace(att.DataBase64); att.Kind == "image" && inline != "" {
		mime := att.MimeType
		if mime == "" {
			mime = "image/png"
		}
		return mime, inline, nil
	}
	data, err := ImageAttachmentBytes(att)
	if err != nil {
		return "", "", err
	}
	mime := att.MimeType
	if mime == "" {
		mime = DetectImageMime(data, firstNonEmptyImagePath(att))
	}
	if mime == "" {
		return "", "", errors.New("无法识别图片 MIME 类型")
	}
	return mime, base64.StdEncoding.EncodeToString(data), nil
}

func firstNonEmptyImagePath(att ContextAttachment) string {
	if path := strings.TrimSpace(att.ImagePath); path != "" {
		return path
	}
	return strings.TrimSpace(att.Path)
}

func formatByteSize(n int) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1fMB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%dKB", (n+512)/1024)
	default:
		return fmt.Sprintf("%dB", n)
	}
}
