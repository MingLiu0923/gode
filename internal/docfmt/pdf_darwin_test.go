//go:build darwin

package docfmt

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// buildTestPDF assembles a PDF with correct xref offsets from 1-based object bodies.
func buildTestPDF(objs []string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

func TestPDFDocumentRendersPagesFromCachedBytes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "two.pdf")
	data := buildTestPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 200] >>",
	})
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := OpenPDF(p)
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	if doc.PageCount() != 2 {
		t.Fatalf("expected 2 pages, got %d", doc.PageCount())
	}
	// The document must not go back to the file for each page.
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	for page, wantW := range map[int]int{1: 200, 2: 100} {
		img, err := doc.RenderPage(page, 1.0)
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		if img == nil || img.Bounds().Dx() != wantW {
			t.Fatalf("page %d: unexpected image %v", page, img)
		}
	}
	doc.Close()
	if _, err := doc.RenderPage(1, 1.0); err == nil {
		t.Fatalf("expected an error rendering a closed document")
	}
}
