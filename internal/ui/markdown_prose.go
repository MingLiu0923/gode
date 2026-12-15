package ui

import (
	"strings"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func (d *markdownDocument) outline() []mdHeading {
	if d.headings == nil {
		d.headings = extractMarkdownHeadings(d.source)
		if d.headings == nil {
			d.headings = []mdHeading{}
		}
	}
	return d.headings
}

const (
	proseThreshold = 1024
	prosePageSize  = 32
	proseOverscan  = 480 // DIPs above and below the viewport
)

// Each visible string is an exact slice of source. This makes it possible to
// reconstruct selections whose middle paragraphs aren't currently mounted.
type proseBlock struct {
	start, body, end int
	level            int
}

type markdownProse struct {
	source  string
	blocks  []proseBlock
	anchors map[string]int
	ids     map[uint64]int
}

func indexMarkdownProse(src string, extensions parser.Extensions) *markdownProse {
	if len(src) < 2*proseThreshold || strings.Count(src, "\n") < 2*(proseThreshold-1) {
		return nil
	}
	doc := parser.New(extensions)
	doc.Set(src)
	if doc.Len() <= proseThreshold {
		return nil
	}
	p := &markdownProse{
		source:  src,
		blocks:  make([]proseBlock, 0, doc.Len()-1),
		ids:     make(map[uint64]int, doc.Len()-1),
		anchors: make(map[string]int),
	}
	slugCount := make(map[string]int)
	end := 0
	for i := range doc.Children(0) {
		b := doc.Block(i)
		if (b.Kind != parser.Paragraph && b.Kind != parser.Heading) || doc.LineCount(i) != 1 {
			return nil
		}
		// A skipped link definition, hidden syntax, or formatted inline
		// needs Markdown's full document and selection semantics.
		in := doc.Inlines(i)
		if len(in) != 1 || in[0].Kind != parser.Text || in[0].Start < b.Start || in[0].End != b.End ||
			in[0].Text != src[in[0].Start:b.End] || strings.TrimSpace(src[end:b.Start]) != "" {
			return nil
		}
		if b.Kind == parser.Heading && b.Level <= 4 {
			p.anchors[nextMarkdownHeadingSlug(in[0].Text, slugCount)] = len(p.blocks)
		}
		p.blocks = append(p.blocks, proseBlock{b.Start, in[0].Start, b.End, b.Level})
		end = b.End
	}
	if len(p.blocks) < proseThreshold || strings.TrimSpace(src[end:]) != "" {
		return nil
	}
	return p
}

type proseLayout struct {
	doc           *markdownProse
	style         *markdown.Theme
	base          ui.Theme
	theme         *markdown.Theme
	width, scale  float32
	anchor        string
	anchorVersion uint64
	top           int
}

func (d *markdownDocument) view(c *ui.Context, key string, opts *markdown.Options, viewport ui.Rect) {
	if !d.indexed {
		d.prose = indexMarkdownProse(d.source, opts.Extensions)
		d.indexed = true
	}
	if d.prose == nil {
		markdown.View(c.Key(key), d.source, opts).FillWidth()
		return
	}
	root := ui.Column(c.Key(key + ":prose")).FillWidth().Selectable()
	d.prose.render(c, root, opts, viewport)
}

func (p *markdownProse) render(c *ui.Context, root ui.Element, opts *markdown.Options, viewport ui.Rect) {
	state := ui.Local(root, "prose", func() proseLayout { return proseLayout{} })
	w, scale := root.LayoutBounds().W, c.Preferences().TextScale
	styleChanged := state.style != opts.Theme || state.base != *c.Theme()
	if styleChanged {
		state.style, state.base = opts.Theme, *c.Theme()
		th := markdown.DefaultTheme(c.Theme())
		th.FontSize, th.Text, th.Rule = opts.Theme.FontSize, opts.Theme.Text, opts.Theme.Rule
		state.theme = th
	}
	measure := state.doc != p || styleChanged || (state.width > 0 && state.width != w) || state.scale != scale
	jump := -1
	if opts.Anchor != "" && (state.doc != p || state.anchor != opts.Anchor || state.anchorVersion != opts.AnchorVersion) {
		if target, ok := p.anchors[strings.TrimPrefix(opts.Anchor, "#")]; ok {
			jump = target
		}
	} else if measure && state.doc == p && state.top > 0 {
		jump = state.top
	}
	state.doc, state.width, state.scale = p, w, scale
	state.anchor, state.anchorVersion, state.top = opts.Anchor, opts.AnchorVersion, jump

	th := state.theme
	root.FontSize(th.FontSize).LineHeight(th.LineHeight).TextColor(th.Text)
	if th.Font != "" {
		root.Font(th.Font)
	}
	p.bindCopy(c, root)
	first, last := -1, -1
	if parts := root.SelectedTexts(); len(parts) != 0 {
		first, last = p.ids[parts[0].ID], p.ids[parts[len(parts)-1].ID]
	}
	// Measure real heights on the first layout and after reflow. Keeping the
	// same boxes avoids estimates and scrollbar drift with mixed line wraps.
	root.Children(func() {
		for start := 0; start < len(p.blocks); start += prosePageSize {
			end := min(start+prosePageSize, len(p.blocks))
			page := ui.Column(c.Key(start)).FillWidth()
			contains := func(i int) bool { return start <= i && i < end }
			// Keep both document ends for Select All and both selection ends
			// for dragging or copying after either endpoint scrolls offscreen.
			if !measure && start != 0 && end != len(p.blocks) && !contains(first) && !contains(last) &&
				!contains(jump) && !page.FocusWithin() && !page.InViewMargin(proseOverscan, 0) {
				if height := page.LayoutBounds().H; height > 0 {
					page.Height(height)
					continue
				}
			}
			page.Children(func() {
				for i := start; i < end; i++ {
					el := p.paragraph(c, th, i)
					p.ids[el.ID()] = i
					if i == jump {
						el.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
					}
					if state.top < 0 {
						r := el.Bounds()
						if r.H > 0 && r.Y+r.H > viewport.Y && r.Y < viewport.Y+viewport.H {
							state.top = i
						}
					}
				}
			})
		}
	})
}

// Match MyGo's spacing between adjacent top-level blocks, also across pages.
func (p *markdownProse) paragraph(c *ui.Context, th *markdown.Theme, i int) ui.Element {
	b := p.blocks[i]
	gap := th.BlockSpacing
	if i > 0 && p.blocks[i-1].level > 0 {
		gap = th.Headings[p.blocks[i-1].level-1].Bottom
	}
	span := ui.Span{Text: p.source[b.body:b.end], Font: th.Font, Size: th.FontSize}
	if b.level > 0 {
		h := th.Headings[b.level-1]
		span.Size, span.Weight = h.Size*th.FontSize, h.Weight
		gap = max(gap, h.Top)
	}
	el := ui.RichText(c.Key(i), span)
	if b.level > 0 {
		el.Role(ui.RoleHeading).Level(b.level)
		if th.Headings[b.level-1].Rule {
			el.BorderWidth(0, 0, 1, 0).BorderColor(th.Rule).Padding(0, 0, th.FontSize*0.3, 0)
		}
	}
	if i > 0 {
		el.Margin(gap*th.FontSize, 0, 0, 0)
	}
	return el
}

func (p *markdownProse) bindCopy(c *ui.Context, root ui.Element) {
	root.CopyData(p.copyData)
	copyMarkdown := func() {
		_, md := p.selection(root.SelectedTexts())
		c.Services().WriteClipboardData(transfer.New(transfer.NewItem(
			transfer.Bytes(transfer.Text, []byte(md)), transfer.Bytes(transfer.Markdown, []byte(md)))))
	}
	root.ContextMenu(func(m *ui.Menu) {
		m.EditItems()
		if m.Item(tr("复制为 Markdown", "Copy as Markdown")).Chosen() {
			copyMarkdown()
		}
	})
	if root.FocusWithin() && root.Shortcut(ui.Cmd|ui.Shift, ui.KeyC) {
		copyMarkdown()
	}
}

// The selection endpoints are in runes, the parser offsets in bytes.
func proseByteOffset(text string, n int) int {
	for i := range text {
		if n <= 0 {
			return i
		}
		n--
	}
	return len(text)
}

func (p *markdownProse) selection(parts []ui.SelectedText) (text, md string) {
	if len(parts) == 0 {
		return "", p.source
	}
	first, last := parts[0], parts[len(parts)-1]
	lo, foundFirst := p.ids[first.ID]
	hi, foundLast := p.ids[last.ID]
	if !foundFirst || !foundLast || lo > hi {
		return "", ""
	}
	a, b := p.blocks[lo], p.blocks[hi]
	if first.Text != p.source[a.body:a.end] || last.Text != p.source[b.body:b.end] {
		return "", ""
	}
	start := a.body + proseByteOffset(first.Text, first.Start)
	end := b.body + proseByteOffset(last.Text, last.End)
	if end < start {
		return "", ""
	}
	var out strings.Builder
	for i := lo; i <= hi; i++ {
		if i > lo {
			out.WriteString("\n\n")
		}
		block := p.blocks[i]
		out.WriteString(p.source[max(block.body, start):min(block.end, end)])
	}
	if first.Start == 0 {
		start = a.start
	}
	return out.String(), p.source[start:end]
}

func (p *markdownProse) copyData(parts []ui.SelectedText) transfer.Data {
	text, md := p.selection(parts)
	doc := parser.New(parser.Default)
	doc.Set(md)
	return transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte(text)),
		transfer.Bytes(transfer.HTML, []byte(`<meta charset="utf-8">`+doc.HTML())),
		transfer.Bytes(transfer.Markdown, []byte(md)),
	))
}
