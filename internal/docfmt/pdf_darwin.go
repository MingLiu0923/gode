//go:build darwin

package docfmt

import (
	"fmt"
	"image"
	"math"
	"os"
	"runtime"
	"strings"
	"structs"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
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
	once               sync.Once
	ok                 bool
	cfDataCreate       func(allocator uintptr, bytes unsafe.Pointer, length uintptr) uintptr
	cfRelease          func(cf uintptr)
	dataProviderCFData func(data uintptr) uintptr
	releaseProvider    func(p uintptr)
	docCreate          func(provider uintptr) uintptr
	docRelease         func(doc uintptr)
	docNumPages        func(doc uintptr) uintptr
	docGetPage         func(doc uintptr, page uintptr) uintptr
	pageBoxRect        func(page uintptr, box int32) cgRect
	spaceCreate        func() uintptr
	spaceRelease       func(space uintptr)
	bitmapCreate       func(data unsafe.Pointer, w, h, bpc, bpr, space uintptr, info uint32) uintptr
	ctxRelease         func(ctx uintptr)
	ctxSetRGBFill      func(ctx uintptr, r, g, b, a float64)
	ctxFillRect        func(ctx uintptr, rect cgRect)
	ctxScaleCTM        func(ctx uintptr, sx, sy float64)
	ctxTranslateCTM    func(ctx uintptr, tx, ty float64)
	ctxDrawPDFPage     func(ctx uintptr, page uintptr)
}

func loadCGPDF() bool {
	cgPDF.once.Do(func() {
		cfLib, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		lib, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&cgPDF.cfDataCreate, cfLib, "CFDataCreate")
		purego.RegisterLibFunc(&cgPDF.cfRelease, cfLib, "CFRelease")
		purego.RegisterLibFunc(&cgPDF.dataProviderCFData, lib, "CGDataProviderCreateWithCFData")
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

var loadPDFKit = sync.OnceValue(func() error {
	_, err := purego.Dlopen("/System/Library/Frameworks/PDFKit.framework/PDFKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	return err
})

// PDFText extracts selectable text for a user-picked attachment. A locked
// document or one without a text layer remains a local file reference.
func PDFText(path string, limit int) (string, bool) {
	if limit <= 0 || loadPDFKit() != nil {
		return "", false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	sel := objc.RegisterName
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(sel("new"))
	defer pool.Send(sel("drain"))
	name := objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), path)
	url := objc.ID(objc.GetClass("NSURL")).Send(sel("fileURLWithPath:"), name)
	doc := objc.ID(objc.GetClass("PDFDocument")).Send(sel("alloc")).Send(sel("initWithURL:"), url)
	if doc == 0 {
		return "", false
	}
	defer doc.Send(sel("release"))
	if objc.Send[bool](doc, sel("isLocked")) || !objc.Send[bool](doc, sel("allowsCopying")) {
		return "", false
	}
	var b strings.Builder
	n := int(doc.Send(sel("pageCount")))
	for i := 0; i < n; i++ {
		if i == 128 || b.Len() >= limit {
			return b.String(), true
		}
		s := doc.Send(sel("pageAtIndex:"), i).Send(sel("string"))
		if s == 0 {
			continue
		}
		text := objc.Send[string](s, sel("UTF8String"))
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		if len(text) > limit-b.Len() {
			b.WriteString(truncateUTF8(text, limit-b.Len()))
			return b.String(), true
		}
		b.WriteString(text)
	}
	return b.String(), false
}

func inspectPDFNative(filePath string) (int, bool) {
	n, err := openNativePDF(filePath)
	if err != nil {
		return 0, false
	}
	defer n.close()
	return n.pages, true
}

// nativePDFReleased counts released native documents (tests watch it).
var nativePDFReleased atomic.Int64

// nativePDFHandle owns the CGPDFDocumentRef so a runtime.AddCleanup callback
// can release it without keeping a pointer back to nativePDF.
type nativePDFHandle struct {
	doc atomic.Uintptr
}

func (h *nativePDFHandle) release() {
	if doc := h.doc.Swap(0); doc != 0 {
		cgPDF.docRelease(doc)
		nativePDFReleased.Add(1)
	}
}

// nativePDF is a CGPDFDocument backed by CoreFoundation-owned bytes (no Go
// memory is pinned). If dropped without close, its GC cleanup releases doc.
type nativePDF struct {
	handle  *nativePDFHandle
	cleanup runtime.Cleanup
	pages   int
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
	cfData := cgPDF.cfDataCreate(0, unsafe.Pointer(&data[0]), uintptr(len(data)))
	runtime.KeepAlive(data)
	if cfData == 0 {
		return nil, fmt.Errorf("failed to create CFData")
	}
	provider := cgPDF.dataProviderCFData(cfData)
	cgPDF.cfRelease(cfData)
	if provider == 0 {
		return nil, fmt.Errorf("failed to create CGDataProvider")
	}
	doc := cgPDF.docCreate(provider)
	cgPDF.releaseProvider(provider)
	if doc == 0 {
		return nil, fmt.Errorf("invalid or encrypted PDF document")
	}
	h := &nativePDFHandle{}
	h.doc.Store(doc)
	n := &nativePDF{
		handle: h,
		pages:  int(cgPDF.docNumPages(doc)),
	}
	n.cleanup = runtime.AddCleanup(n, (*nativePDFHandle).release, h)
	return n, nil
}

// close releases the CGPDFDocument (which drops its retained provider and CFData).
func (n *nativePDF) close() {
	n.cleanup.Stop()
	if n.handle != nil {
		n.handle.release()
	}
}

func (n *nativePDF) render(page1Based int, scale float64) (*image.RGBA, error) {
	defer runtime.KeepAlive(n)
	if n.handle == nil {
		return nil, fmt.Errorf("pdf document closed")
	}
	doc := n.handle.doc.Load()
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
