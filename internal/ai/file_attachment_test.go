package ai

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFilePickerPromptContents(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, text string }{
		{"readme.md", "本地附件\nsecond line"},
		{"log", "plain text without extension"},
		{"code.go", "package service"},
		{"blank.txt", ""},
		{"large.txt", strings.Repeat("中文", 30000)},
		{"opaque.bin", "abc\x00private"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name)
			if err := os.WriteFile(p, []byte(tc.text), 0600); err != nil {
				t.Fatal(err)
			}
			a, err := NewPickedAttachment(p)
			if err != nil || a.Kind != "file" || a.Path != p || a.Label != tc.name {
				t.Fatalf("unexpected attachment: %q %v", a.Label, err)
			}
			prompt := buildPromptWithAttachments(TurnRequest{Prompt: "read", Attachments: []ContextAttachment{a}})
			switch tc.name {
			case "opaque.bin":
				if !a.PathOnly || !strings.Contains(prompt, tc.name) || strings.Contains(prompt, "private") || !strings.Contains(prompt, "contents not embedded") {
					t.Fatalf("unsafe reference: %q", prompt)
				}
			case "large.txt":
				if !a.Truncated || !utf8.ValidString(a.Content) || len(a.Content) > maxFileContextBytes || !strings.HasPrefix(tc.text, a.Content) || !strings.Contains(prompt, "truncated") {
					t.Fatal("missing safe truncation")
				}
			default:
				if a.Content != tc.text || a.PathOnly || !strings.Contains(prompt, tc.text) || strings.Contains(prompt, dir) {
					t.Fatal("expected selected file text without disclosing the local directory")
				}
			}
		})
	}
	if _, err := NewPickedAttachment(dir); err == nil {
		t.Fatal("directory accepted as file")
	}
	if _, err := NewPickedAttachment(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestFilePickerOffice(t *testing.T) {
	for _, tc := range []struct{ name, part, body string }{
		{"letter.docx", "word/document.xml", "<document><body><p><r><t>office text</t></r></p></body></document>"},
		{"report.xlsx", "xl/worksheets/sheet1.xml", `<worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>office text</t></is></c></row></sheetData></worksheet>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), tc.name)
			f, err := os.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			z := zip.NewWriter(f)
			w, err := z.Create(tc.part)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(tc.body)); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			att, err := NewPickedAttachment(p)
			if err != nil || !strings.Contains(att.Content, "office text") {
				t.Fatalf("not extracted: %q %v", att.Content, err)
			}
		})
	}
}
