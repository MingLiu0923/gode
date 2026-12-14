package ai

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"gode/internal/docfmt"
	"gode/internal/engine"
)

// Each selected file is stored with the turn and sent as prompt context.
// Keep the prefix bounded even when a user selects a very large log.
const maxFileContextBytes = 128 << 10

// NewPickedAttachment is only for files explicitly chosen in the native
// dialog. Never resolve arbitrary paths from restored messages or plugins.
func NewPickedAttachment(path string) (ContextAttachment, error) {
	var a ContextAttachment
	abs, err := filepath.Abs(path)
	if err != nil {
		return a, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return a, err
	}
	if !info.Mode().IsRegular() {
		return a, fmt.Errorf("%s is not a regular file", info.Name())
	}
	if IsSupportedImagePath(abs) {
		return NewImageAttachmentFromFile(abs)
	}
	a = ContextAttachment{Kind: "file", Label: filepath.Base(abs), Path: abs}
	switch strings.ToLower(filepath.Ext(abs)) {
	case ".docx":
		doc, err := docfmt.ParseDOCX(abs)
		if err != nil {
			return a, err
		}
		a.Content, a.Truncated = doc.Text, doc.Truncated
	case ".xlsx", ".xlsm":
		book, err := docfmt.ParseXLSX(abs)
		if err != nil {
			return a, err
		}
		var b strings.Builder
		a.Truncated = book.Notice != ""
		for _, sheet := range book.Sheets {
			fmt.Fprintf(&b, "[%s]\n", sheet.Name)
			b.WriteString(docfmt.SheetToCSV(sheet))
			a.Truncated = a.Truncated || sheet.Truncated || sheet.Notice != ""
			if b.Len() > maxFileContextBytes {
				break
			}
		}
		a.Content = b.String()
	case ".pdf":
		a.Content, a.Truncated = docfmt.PDFText(abs, maxFileContextBytes)
		a.PathOnly = strings.TrimSpace(a.Content) == ""
	default:
		f, err := os.Open(abs)
		if err != nil {
			return a, err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxFileContextBytes+1))
		if err != nil {
			return a, err
		}
		if DetectImageMime(data, "") != "" {
			return NewImageAttachmentFromFile(abs)
		}
		if len(data) > maxFileContextBytes {
			a.Truncated = true
			end := maxFileContextBytes
			for end > maxFileContextBytes-utf8.UTFMax && !utf8.RuneStart(data[end]) {
				end--
			}
			data = data[:end]
		}
		if engine.IsBinaryBytes(data) || !utf8.Valid(data) {
			a.PathOnly = true
			a.Truncated = false
		} else {
			a.Content = string(data)
		}
	}
	if len(a.Content) > maxFileContextBytes {
		end := maxFileContextBytes
		for end > 0 && !utf8.RuneStart(a.Content[end]) {
			end--
		}
		a.Content = strings.Clone(a.Content[:end])
		a.Truncated = true
	}
	return a, nil
}
