package docfmt

import (
	"bytes"
	"image"
	"os"
	"regexp"
	"strconv"
)

// PDFInfo describes basic metadata for a PDF document.
type PDFInfo struct {
	PageCount int
	SizeBytes int64
	CanRender bool
}

var (
	pdfPageCountRe = regexp.MustCompile(`/Count\s+(\d+)`)
	pdfPageObjRe   = regexp.MustCompile(`/Type\s*/Page\b`)
)

// InspectPDF extracts page count and file size for path. On macOS it queries
// native CoreGraphics CGPDFDocument; on other platforms it falls back to a
// lightweight PDF structure scan.
func InspectPDF(filePath string) (PDFInfo, error) {
	st, err := os.Stat(filePath)
	if err != nil {
		return PDFInfo{}, err
	}
	info := PDFInfo{SizeBytes: st.Size()}
	if n, ok := inspectPDFNative(filePath); ok {
		info.PageCount = n
		info.CanRender = n > 0
		return info, nil
	}
	info.PageCount = fallbackPDFPageCount(filePath)
	return info, nil
}

// RenderPDFPage rasterizes a 1-based PDF page into an RGBA image at scale (e.g. 2.0 for Retina).
// Returns (nil, nil) on platforms without native PDF rendering.
func RenderPDFPage(filePath string, page1Based int, scale float64) (*image.RGBA, error) {
	if page1Based < 1 {
		page1Based = 1
	}
	if scale <= 0 {
		scale = 1.5
	}
	return renderPDFPageNative(filePath, page1Based, scale)
}

func fallbackPDFPageCount(filePath string) int {
	data, err := os.ReadFile(filePath)
	if err != nil || !bytes.HasPrefix(data, []byte("%PDF-")) {
		return 0
	}
	best := 0
	for _, m := range pdfPageCountRe.FindAllSubmatch(data, -1) {
		if n, err := strconv.Atoi(string(m[1])); err == nil && n > best && n < 100000 {
			best = n
		}
	}
	if best > 0 {
		return best
	}
	return len(pdfPageObjRe.FindAll(data, -1))
}
