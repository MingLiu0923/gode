package docfmt

import (
	"errors"
	"image"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakePDFSource struct {
	render func(page int) (*image.RGBA, error)
	closed *atomic.Int32
}

func (f *fakePDFSource) RenderPage(page int, _ float64) (*image.RGBA, error) { return f.render(page) }
func (f *fakePDFSource) Close()                                              { f.closed.Add(1) }

type renderResult struct {
	page int
	img  *image.RGBA
	err  error
}

func TestPDFRendererSerializesKeepsDocumentAndDropsStaleRequests(t *testing.T) {
	var opens, closes, active, maxActive atomic.Int32
	release := make(chan struct{})
	started := make(chan int, 8)
	var mu sync.Mutex
	var rendered []int

	r := NewPDFRenderer(func(path string) (PDFPageSource, error) {
		opens.Add(1)
		return &fakePDFSource{closed: &closes, render: func(page int) (*image.RGBA, error) {
			n := active.Add(1)
			defer active.Add(-1)
			for {
				m := maxActive.Load()
				if n <= m || maxActive.CompareAndSwap(m, n) {
					break
				}
			}
			started <- page
			if page == 1 {
				<-release
			}
			mu.Lock()
			rendered = append(rendered, page)
			mu.Unlock()
			return image.NewRGBA(image.Rect(0, 0, page, page)), nil
		}}, nil
	})

	results := make(chan renderResult, 8)
	submit := func(page int, mod int64) {
		r.Submit(PDFRenderRequest{Path: "/x.pdf", ModUnixNano: mod, Size: 10, Page: page, Scale: 2,
			Done: func(img *image.RGBA, err error) { results <- renderResult{page, img, err} }})
	}
	wait := func() renderResult {
		select {
		case res := <-results:
			return res
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for a render result")
			return renderResult{}
		}
	}

	submit(1, 1)
	if got := <-started; got != 1 {
		t.Fatalf("expected page 1 to start, got %d", got)
	}
	submit(2, 1) // waits behind page 1 ...
	submit(3, 1) // ... and is replaced by page 3
	if res := wait(); res.page != 2 || !errors.Is(res.err, ErrPDFRenderDropped) {
		t.Fatalf("expected page 2 to be dropped, got page %d err %v", res.page, res.err)
	}
	close(release)
	for _, want := range []int{1, 3} {
		res := wait()
		if res.page != want || res.err != nil || res.img == nil {
			t.Fatalf("expected page %d rendered, got page %d img=%v err=%v", want, res.page, res.img != nil, res.err)
		}
	}
	mu.Lock()
	if len(rendered) != 2 || rendered[0] != 1 || rendered[1] != 3 {
		t.Fatalf("expected pages [1 3] rendered, got %v", rendered)
	}
	mu.Unlock()
	if maxActive.Load() != 1 {
		t.Fatalf("expected one render at a time, saw %d at once", maxActive.Load())
	}
	if opens.Load() != 1 {
		t.Fatalf("expected the document opened once for one file version, opened %d times", opens.Load())
	}

	// A new file version reopens the document and closes the old one.
	submit(1, 2)
	<-started
	if res := wait(); res.err != nil {
		t.Fatal(res.err)
	}
	if opens.Load() != 2 || closes.Load() != 1 {
		t.Fatalf("expected reopen on file change: opens=%d closes=%d", opens.Load(), closes.Load())
	}
}

func TestPDFRendererRecoversFromPanicsAndReleasesWhenIdle(t *testing.T) {
	var closes atomic.Int32
	r := NewPDFRenderer(func(path string) (PDFPageSource, error) {
		return &fakePDFSource{closed: &closes, render: func(page int) (*image.RGBA, error) {
			if page == 2 {
				panic("boom")
			}
			return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
		}}, nil
	})
	r.idleFor = 20 * time.Millisecond

	var gotErr error
	r.Render(PDFRenderRequest{Path: "/x.pdf", Page: 2, Done: func(_ *image.RGBA, err error) { gotErr = err }})
	if gotErr == nil || !strings.Contains(gotErr.Error(), "boom") {
		t.Fatalf("expected the panic to come back as an error, got %v", gotErr)
	}

	done := make(chan error, 1)
	r.Submit(PDFRenderRequest{Path: "/x.pdf", Page: 1, Done: func(_ *image.RGBA, err error) { done <- err }})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for closes.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if closes.Load() < 2 {
		t.Fatalf("expected the cached document to be released after the idle period, closes=%d", closes.Load())
	}
}
