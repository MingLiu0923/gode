//go:build darwin

package docfmt

import (
	"fmt"
	"image"
	"math"
	"os"
	"runtime"
	"structs"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

type cgPoint struct {
	_    structs.HostLayout
	X, Y float64
}

type cgSize struct {
	_    structs.HostLayout
	W, H float64
}

type cgRect struct {
	_      structs.HostLayout
	Origin cgPoint
	Size   cgSize
}

const (
	cgPDFMediaBox       = 0
	cgPremultipliedLast = 1
	cgByteOrder32Big    = 4 << 12
)

var cgPDF struct {
	once             sync.Once
	ok               bool
	dataProviderMem  func(info, data unsafe.Pointer, size uintptr, release uintptr) uintptr
	releaseProvider  func(p uintptr)
	docCreate        func(provider uintptr) uintptr
	docRelease       func(doc uintptr)
	docNumPages      func(doc uintptr) uintptr
	docGetPage       func(doc uintptr, page uintptr) uintptr
	pageBoxRect      func(page uintptr, box int32) cgRect
	spaceCreate      func() uintptr
	spaceRelease     func(space uintptr)
	bitmapCreate     func(data unsafe.Pointer, w, h, bpc, bpr, space uintptr, info uint32) uintptr
	ctxRelease       func(ctx uintptr)
	ctxSetRGBFill    func(ctx uintptr, r, g, b, a float64)
	ctxFillRect      func(ctx uintptr, rect cgRect)
	ctxScaleCTM      func(ctx uintptr, sx, sy float64)
	ctxTranslateCTM  func(ctx uintptr, tx, ty float64)
	ctxDrawPDFPage   func(ctx uintptr, page uintptr)
}

func loadCGPDF() bool {
	cgPDF.once.Do(func() {
		lib, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&cgPDF.dataProviderMem, lib, "CGDataProviderCreateWithData")
		purego.RegisterLibFunc(&cgPDF.releaseProvider, lib, "CGDataProviderRelease")
		purego.RegisterLibFunc(&cgPDF.docCreate, lib, "CGPDFDocumentCreateWithProvider")
		purego.RegisterLibFunc(&cgPDF.docRelease, lib, "CGPDFDocumentRelease")
		purego.RegisterLibFunc(&cgPDF.docNumPages, lib, "CGPDFDocumentGetNumberOfPages")
		purego.RegisterLibFunc(&cgPDF.docGetPage, lib, "CGPDFDocumentGetPage")
		purego.RegisterLibFunc(&cgPDF.pageBoxRect, lib, "CGPDFPageGetBoxRect")
		purego.RegisterLibFunc(&cgPDF.spaceCreate, lib, "CGColorSpaceCreateDeviceRGB")
		purego.RegisterLibFunc(&cgPDF.spaceRelease, lib, "CGColorSpaceRelease")
		purego.RegisterLibFunc(&cgPDF.bitmapCreate, lib, "CGBitmapContextCreate")
		purego.RegisterLibFunc(&cgPDF.ctxRelease, lib, "CGContextRelease")
		purego.RegisterLibFunc(&cgPDF.ctxSetRGBFill, lib, "CGContextSetRGBFillColor")
		purego.RegisterLibFunc(&cgPDF.ctxFillRect, lib, "CGContextFillRect")
		purego.RegisterLibFunc(&cgPDF.ctxScaleCTM, lib, "CGContextScaleCTM")
		purego.RegisterLibFunc(&cgPDF.ctxTranslateCTM, lib, "CGContextTranslateCTM")
		purego.RegisterLibFunc(&cgPDF.ctxDrawPDFPage, lib, "CGContextDrawPDFPage")
		cgPDF.ok = true
	})
	return cgPDF.ok
}

func inspectPDFNative(filePath string) (int, bool) {
	n, err := openNativePDF(filePath)
	if err != nil {
		return 0, false
	}
	defer n.close()
	return n.pages, true
}

// nativePDF is a CGPDFDocument over the file's bytes, which stay pinned (the
// data provider reads them in place) until close releases the document.
type nativePDF struct {
	data     []byte
	pin      runtime.Pinner
	provider uintptr
	doc      uintptr
	pages    int
}

func openNativePDF(filePath string) (*nativePDF, error) {
	if !loadCGPDF() {
		return nil, fmt.Errorf("CoreGraphics unavailable")
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("empty pdf")
	}
	n := &nativePDF{data: data}
	n.pin.Pin(&data[0])
	n.provider = cgPDF.dataProviderMem(nil, unsafe.Pointer(&data[0]), uintptr(len(data)), 0)
	if n.provider == 0 {
		n.close()
		return nil, fmt.Errorf("failed to create CGDataProvider")
	}
	n.doc = cgPDF.docCreate(n.provider)
	if n.doc == 0 {
		n.close()
		return nil, fmt.Errorf("invalid or encrypted PDF document")
	}
	n.pages = int(cgPDF.docNumPages(n.doc))
	return n, nil
}

// close releases the document, then the provider reading data, then unpins data.
func (n *nativePDF) close() {
	if n.doc != 0 {
		cgPDF.docRelease(n.doc)
		n.doc = 0
	}
	if n.provider != 0 {
		cgPDF.releaseProvider(n.provider)
		n.provider = 0
	}
	n.pin.Unpin()
	n.data = nil
}

func (n *nativePDF) render(page1Based int, scale float64) (*image.RGBA, error) {
	doc := n.doc
	if doc == 0 {
		return nil, fmt.Errorf("pdf document closed")
	}
	total := n.pages
	if total <= 0 {
		return nil, fmt.Errorf("PDF contains no pages")
	}
	if page1Based > total {
		page1Based = total
	}
	page := cgPDF.docGetPage(doc, uintptr(page1Based))
	if page == 0 {
		return nil, fmt.Errorf("PDF page %d unavailable", page1Based)
	}

	box := cgPDF.pageBoxRect(page, cgPDFMediaBox)
	if box.Size.W <= 0 || box.Size.H <= 0 {
		box = cgRect{Size: cgSize{W: 612, H: 792}}
	}

	// Cap maximum raster dimension to 2400px to keep RAM bounded even on huge poster PDFs.
	const maxDim = 2400.0
	if box.Size.W*scale > maxDim {
		scale = maxDim / box.Size.W
	}
	if box.Size.H*scale > maxDim {
		scale = maxDim / box.Size.H
	}

	w := max(1, int(math.Ceil(box.Size.W*scale)))
	h := max(1, int(math.Ceil(box.Size.H*scale)))
	img := image.NewRGBA(image.Rect(0, 0, w, h))

	space := cgPDF.spaceCreate()
	if space == 0 {
		return nil, fmt.Errorf("CGColorSpaceCreateDeviceRGB failed")
	}
	defer cgPDF.spaceRelease(space)

	ctx := cgPDF.bitmapCreate(
		unsafe.Pointer(&img.Pix[0]),
		uintptr(w), uintptr(h),
		8, uintptr(w*4),
		space,
		cgPremultipliedLast|cgByteOrder32Big,
	)
	if ctx == 0 {
		return nil, fmt.Errorf("CGBitmapContextCreate failed")
	}
	defer func() {
		cgPDF.ctxRelease(ctx)
		runtime.KeepAlive(img.Pix)
	}()

	// White page backdrop.
	cgPDF.ctxSetRGBFill(ctx, 1, 1, 1, 1)
	cgPDF.ctxFillRect(ctx, cgRect{Size: cgSize{W: float64(w), H: float64(h)}})
	cgPDF.ctxScaleCTM(ctx, scale, scale)
	if box.Origin.X != 0 || box.Origin.Y != 0 {
		cgPDF.ctxTranslateCTM(ctx, -box.Origin.X, -box.Origin.Y)
	}
	cgPDF.ctxDrawPDFPage(ctx, page)
	return img, nil
}
