package ui

import (
	"context"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"gode/internal/diagram"
)

type diagramKey struct {
	source, font string
	width        int
}

type diagramResult struct {
	key   diagramKey
	model diagram.Model
	scene *diagram.Scene
	err   error
}

// Accessed on the window thread only. The worker receives immutable input
// and owns its drawing until the result is posted back.
type diagramCache struct {
	slots  chan struct{}
	recent []diagramResult
}

func (c *diagramCache) lookup(k diagramKey) diagramResult {
	for i, res := range c.recent {
		if res.key.source != k.source {
			continue
		}
		if res.key == k {
			copy(c.recent[1:i+1], c.recent[:i])
			c.recent[0] = res
			return res
		}
		return diagramResult{key: k, model: res.model}
	}
	return diagramResult{key: k}
}

func (c *diagramCache) remember(res diagramResult) {
	if res.err != nil || res.scene == nil {
		return
	}
	c.recent = slices.DeleteFunc(c.recent, func(old diagramResult) bool { return old.key.source == res.key.source })
	c.recent = slices.Insert(c.recent, 0, res)
	// Bound retained layouts by both document count and display-list size.
	budget := 8 << 20
	for i, r := range c.recent {
		budget -= 2 * len(r.key.source)
		if model, ok := r.model.(interface{ EstimatedBytes() int }); ok {
			budget -= model.EstimatedBytes()
		}
		for _, it := range r.scene.Items {
			budget -= 144 + len(it.Points)*8 + len(it.Text) + len(it.Tip) + len(it.ID)
		}
		if budget < 0 || i >= 16 {
			c.recent = slices.Delete(c.recent, i, len(c.recent))
			break
		}
	}
}

type diagramRequest struct {
	diagramResult
	cancel     context.CancelFunc
	generation uint64
}

func (d *diagramRequest) stop() {
	d.generation++
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
	d.diagramResult = diagramResult{}
}

func (d *diagramRequest) start(post func(func()), cache *diagramCache, k diagramKey) {
	// A parser rejection is independent of viewport width and font. Keep
	// the existing WebView alive across resizes, but retry on source edits.
	if d.key == k || (d.key.source == k.source && d.model == nil && diagramAuto.useWebView(d.err)) {
		return
	}
	delay := time.Duration(0)
	if d.key.width != 0 {
		delay = 75 * time.Millisecond
		if d.key.source != k.source {
			delay = 200 * time.Millisecond
		}
	}
	d.stop()
	res := cache.lookup(k)
	d.diagramResult = res
	if res.scene != nil {
		return
	}
	generation := d.generation
	accept := func(r diagramResult) {
		if generation != d.generation {
			return
		}
		d.stop()
		d.diagramResult = r
		cache.remember(r)
	}
	if post == nil {
		accept(renderNativeDiagram(res))
		return
	}
	if cache.slots == nil {
		cache.slots = make(chan struct{}, 2)
	}
	slots := cache.slots
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	d.cancel = cancel
	context.AfterFunc(ctx, func() {
		if ctx.Err() == context.DeadlineExceeded {
			post(func() {
				accept(diagramResult{key: k, err: &diagram.Diagnostic{Kind: diagram.Limit, Message: "Diagram render timed out"}})
			})
		}
	})
	go func() {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}
		// A cancelled non-interruptible parser keeps its slot until it returns.
		defer func() { <-slots }()
		if ctx.Err() != nil {
			return
		}
		result := renderNativeDiagram(res)
		if ctx.Err() == nil {
			post(func() { accept(result) })
		}
	}()
}

func renderNativeDiagram(input diagramResult) (result diagramResult) {
	result = input
	defer func() {
		if recover() != nil {
			result = diagramResult{key: input.key, err: &diagram.Diagnostic{Kind: diagram.Invalid, Message: "Could not build diagram"}}
		}
	}()
	if result.model == nil {
		result.model, result.err = diagram.Parse(input.key.source)
		if result.err != nil {
			return
		}
	}
	type label struct {
		text string
		size float32
		bold bool
	}
	widths := make(map[label]float32)
	measure := func(text string, size float32, bold bool) float32 {
		key := label{text, size, bold}
		if width, ok := widths[key]; ok {
			return width
		}
		f := ui.Font{Family: input.key.font, Size: size}
		if bold {
			f.Weight = 600
		}
		// ShapeText uses MyGo's synchronized standalone text system, never
		// a Context, Painter, or mutable window state on the worker.
		width, _ := ui.ShapeText(text, f, 0).Size()
		if len(widths) < 4096 {
			widths[key] = width
		}
		return width
	}
	result.scene, result.err = result.model.Layout(float32(input.key.width), measure)
	if result.err == nil && (result.scene == nil || !(result.scene.Width > 0 && result.scene.Width < diagram.MaxDimension && result.scene.Height > 0 && result.scene.Height < diagram.MaxDimension) || len(result.scene.Items) > diagram.MaxItems) {
		result.scene = nil
		result.err = &diagram.Diagnostic{Kind: diagram.Limit, Message: "Diagram exceeds the drawing limits"}
	}
	return
}
