package docfmt

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"regexp"
	"strconv"
	"sync"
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
// Returns (nil, nil) on platforms without native PDF rendering. Viewers that
// render several pages should keep a PDFDocument open instead.
func RenderPDFPage(filePath string, page1Based int, scale float64) (*image.RGBA, error) {
	doc, err := OpenPDF(filePath)
	if err != nil {
		return nil, err
	}
	defer doc.Close()
	return doc.RenderPage(page1Based, scale)
}

// PDFDocument is an open PDF whose bytes are read once and reused for every
// page it renders. Its methods are safe for concurrent use; renders are serialized.
type PDFDocument struct {
	mu     sync.Mutex
	native *nativePDF // nil where the platform has no native renderer
	pages  int
	closed bool
}

// OpenPDF opens filePath for rendering. On platforms without native PDF
// rendering it reads nothing and the document renders (nil, nil).
func OpenPDF(filePath string) (*PDFDocument, error) {
	n, err := openNativePDF(filePath)
	if err != nil {
		return nil, err
	}
	d := &PDFDocument{native: n}
	if n != nil {
		d.pages = n.pages
	}
	return d, nil
}

// PageCount returns the number of pages the native renderer reports (0 without one).
func (d *PDFDocument) PageCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pages
}

// RenderPage rasterizes a 1-based page at scale, like RenderPDFPage.
func (d *PDFDocument) RenderPage(page1Based int, scale float64) (*image.RGBA, error) {
	if page1Based < 1 {
		page1Based = 1
	}
	if scale <= 0 {
		scale = 1.5
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, fmt.Errorf("pdf document closed")
	}
	if d.native == nil {
		return nil, nil
	}
	return d.native.render(page1Based, scale)
}

// Close releases the document and its bytes. It is safe to call more than once.
func (d *PDFDocument) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.closed = true
	if d.native != nil {
		d.native.close()
		d.native = nil
	}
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
