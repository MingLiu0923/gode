package docfmt

import (
	"errors"
	"fmt"
	"image"
	"sync"
	"time"
)

// PDFPageSource is an open document a PDFRenderer draws pages from; *PDFDocument is one.
type PDFPageSource interface {
	RenderPage(page1Based int, scale float64) (*image.RGBA, error)
	Close()
}

// ErrPDFRenderDropped is what a request's Done receives when a newer request
// replaced it before it started.
var ErrPDFRenderDropped = errors.New("pdf render request superseded")

// PDFRenderRequest asks for one page of one version of a file.
type PDFRenderRequest struct {
	Path        string
	ModUnixNano int64
	Size        int64
	Page        int
	Scale       float64
	// Done receives the result, on the renderer's goroutine (or Submit's, for
	// a dropped request).
	Done func(img *image.RGBA, err error)
}

type pdfDocKey struct {
	path        string
	modUnixNano int64
	size        int64
}

// PDFRenderer renders PDF pages one at a time on a goroutine of its own. It
// keeps the last document it opened for the next request of the same file
// version, so paging does not re-read the file, and releases it once idle.
// Only the newest waiting request is kept: fast paging renders the page the
// viewer stops at rather than every page it passed.
type PDFRenderer struct {
	open    func(path string) (PDFPageSource, error)
	idleFor time.Duration

	mu      sync.Mutex
	pending *PDFRenderRequest
	running bool
	idle    *time.Timer

	renderMu sync.Mutex // serializes renders; guards doc and docKey
	doc      PDFPageSource
	docKey   pdfDocKey
}

// NewPDFRenderer returns a renderer opening documents with open, or OpenPDF when nil.
func NewPDFRenderer(open func(path string) (PDFPageSource, error)) *PDFRenderer {
	if open == nil {
		open = func(path string) (PDFPageSource, error) { return OpenPDF(path) }
	}
	return &PDFRenderer{open: open, idleFor: 30 * time.Second}
}

// Submit queues req behind the render in progress, dropping the request that
// was still waiting there, if any.
func (r *PDFRenderer) Submit(req PDFRenderRequest) {
	r.mu.Lock()
	dropped := r.pending
	r.pending = &req
	start := !r.running
	if start {
		r.running = true
		if r.idle != nil {
			r.idle.Stop()
			r.idle = nil
		}
	}
	r.mu.Unlock()

	if dropped != nil && dropped.Done != nil {
		dropped.Done(nil, ErrPDFRenderDropped)
	}
	if start {
		go r.loop()
	}
}

func (r *PDFRenderer) loop() {
	for {
		r.mu.Lock()
		req := r.pending
		r.pending = nil
		if req == nil {
			r.running = false
			r.idle = time.AfterFunc(r.idleFor, r.releaseIfIdle)
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		r.Render(*req)
	}
}

// Render renders req on the calling goroutine, still one render at a time,
// and hands the result to req.Done.
func (r *PDFRenderer) Render(req PDFRenderRequest) {
	img, err := r.render(req)
	if req.Done != nil {
		req.Done(img, err)
	}
}

func (r *PDFRenderer) render(req PDFRenderRequest) (img *image.RGBA, err error) {
	r.renderMu.Lock()
	defer r.renderMu.Unlock()
	defer func() {
		if p := recover(); p != nil {
			// The document may be in a bad state: drop it, report, keep running.
			r.closeDocLocked()
			img, err = nil, fmt.Errorf("pdf renderer crashed: %v", p)
		}
	}()
	key := pdfDocKey{path: req.Path, modUnixNano: req.ModUnixNano, size: req.Size}
	if r.doc == nil || r.docKey != key {
		r.closeDocLocked()
		doc, oErr := r.open(req.Path)
		if oErr != nil {
			return nil, oErr
		}
		r.doc, r.docKey = doc, key
	}
	return r.doc.RenderPage(req.Page, req.Scale)
}

func (r *PDFRenderer) closeDocLocked() {
	if r.doc != nil {
		r.doc.Close()
		r.doc = nil
		r.docKey = pdfDocKey{}
	}
}

// releaseIfIdle frees the cached document (and the file bytes it holds) once
// no render has been asked for during idleFor.
func (r *PDFRenderer) releaseIfIdle() {
	r.mu.Lock()
	busy := r.running || r.pending != nil
	r.mu.Unlock()
	if busy {
		return
	}
	r.renderMu.Lock()
	r.closeDocLocked()
	r.renderMu.Unlock()
}
