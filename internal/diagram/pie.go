package diagram

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/f1sherb0y/mermaid-go/diagrams/pie"
)

type pieModel struct {
	title     string
	titleLine int
	showData  bool
	slices    []pieSlice
	total     float64
}

type pieSlice struct {
	label string
	value float64
	line  int
}

func (p *pieModel) EstimatedBytes() int { return 32 * cap(p.slices) }

// The library discards duplicate labels and physical line numbers. Check
// those and the numeric domain before using its parsed sections.
func parsePie(src string) (Model, error) {
	p := &pieModel{}
	seen := make(map[string]bool)
	header := 0
	lines := strings.Split(src, "\n")
	for i, raw := range lines {
		s := strings.TrimSpace(raw)
		line := i + 1
		if s == "" {
			continue
		}
		if header == 0 {
			header = line
			key := strings.Fields(s)[0]
			if !strings.EqualFold(key, "pie") {
				return nil, problem(Unsupported, line, "Unsupported pie header")
			}
			if key != "pie" {
				lines[i] = "pie" + s[len(key):]
				src = strings.Join(lines, "\n")
			}
			s = strings.TrimSpace(s[len(key):])
			if s != "" && strings.Fields(s)[0] == "showData" {
				p.showData = true
				s = strings.TrimSpace(s[len("showData"):])
			}
			if s == "" {
				continue
			}
		}
		if strings.ContainsAny(s, "\\;") || strings.Contains(s, "%%") || graphMarkup.MatchString(s) {
			return nil, problem(Unsupported, line, "Pie label escape, markup or compound statement")
		}
		if strings.Fields(s)[0] == "title" {
			if p.titleLine != 0 {
				return nil, problem(Unsupported, line, "Multiple pie titles")
			}
			p.title, p.titleLine = strings.TrimSpace(s[5:]), line
			if utf8.RuneCountInString(p.title) > 512 {
				return nil, problem(Limit, line, "Pie title too long")
			}
			continue
		}
		if s[0] != '"' {
			return nil, problem(Unsupported, line, "Unsupported pie statement")
		}
		if len(p.slices) >= 128 {
			return nil, problem(Limit, line, "Too many pie slices")
		}
		key, rest, ok := strings.Cut(s[1:], "\"")
		if !ok {
			return nil, problem(Invalid, line, "Unterminated pie label")
		}
		if seen[key] || key == "" || strings.TrimSpace(key) != key {
			return nil, problem(Unsupported, line, "Duplicate or ambiguous pie label")
		}
		if utf8.RuneCountInString(key) > 512 {
			return nil, problem(Limit, line, "Pie label too long")
		}
		seen[key] = true
		num, ok := strings.CutPrefix(strings.TrimSpace(rest), ":")
		if !ok {
			return nil, problem(Invalid, line, "Missing pie value separator")
		}
		num = strings.TrimSpace(num)
		value, err := strconv.ParseFloat(num, 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return nil, problem(Invalid, line, "Expected a finite non-negative pie value")
		}
		if value == 0 || strings.ContainsAny(num, "_xX") {
			return nil, problem(Unsupported, line, "Unsupported pie value")
		}
		p.total += value
		if math.IsInf(p.total, 0) {
			return nil, problem(Invalid, line, "Pie total overflow")
		}
		p.slices = append(p.slices, pieSlice{key, value, line})
	}
	if len(p.slices) == 0 {
		return nil, problem(Invalid, header, "No pie data")
	}
	chart, err := pie.Parse(src)
	if err != nil || chart.Title != p.title || chart.ShowData != p.showData || len(chart.Sections) != len(p.slices) {
		return nil, problem(Unsupported, header, "Unsupported pie syntax")
	}
	for i, section := range chart.Sections {
		row := &p.slices[i]
		if section.Label != row.label || section.Value != row.value {
			return nil, problem(Unsupported, row.line, "Ambiguous pie section")
		}
	}
	return p, nil
}

type pieLegend struct {
	lines      []string
	top        float32
	color      Tone
	meta       Item
	percentage string
	badgeText  string
	badgeWidth float32
}

func (p *pieModel) Layout(width float32, measure Measure) (*Scene, error) {
	const margin, gap, keyWidth, lineH = float32(16), float32(26), float32(22), float32(19)
	tones := [...]Tone{Accent, Purple, Success, Warning, Danger, Muted, AccentSoft, PurpleSoft, SuccessSoft, WarningSoft, DangerSoft}
	room := max(176, width-2*margin)
	legends := make([]pieLegend, len(p.slices))
	var legendW, legendH, shareW float32
	showShares := false
	var visibleTotal float64
	var visible int
	for i, row := range p.slices {
		value := strconv.FormatFloat(row.value, 'g', -1, 64)
		pct := row.value / p.total * 100
		percentage := strconv.FormatFloat(math.Round(pct*100)/100, 'f', -1, 64) + "%"
		if percentage == "0%" {
			percentage = "<0.01%"
		}
		entry := &legends[i]
		entry.meta = Item{ID: "pie/" + strconv.Itoa(i), Line: row.line, Tip: row.label + " · " + value + " · " + percentage}
		entry.color = tones[i%len(tones)]
		// Reserve a column for shares that cannot fit their own badge,
		// even at the smallest radius allowed by this layout.
		entry.percentage = percentage
		shareW = max(shareW, measure(percentage, 12, true)+10)
		entry.badgeText = strconv.Itoa(int(math.Round(pct))) + "%"
		badge := measure(entry.badgeText, 12, true) + 12
		space := 88 * min(.35, .65*math.Sin(math.Pi*min(.5, pct/100)))
		if math.Hypot(float64(badge), 22)/2 < space {
			entry.badgeWidth = badge
		} else {
			showShares = true
		}
		// Match the bundled renderer's 1% cutoff, preserving every legend.
		if pct >= 1 {
			visibleTotal += row.value
			visible++
		}
	}
	if !showShares {
		shareW = 0
	}
	for i, row := range p.slices {
		text := row.label
		if p.showData {
			text += " [" + strconv.FormatFloat(row.value, 'g', -1, 64) + "]"
		}
		lines, w := graphLines(text, min(room-keyWidth-shareW, 260), 13, false, measure)
		legends[i].lines, legends[i].top = lines, legendH
		legendW = max(legendW, keyWidth+w+shareW)
		legendH += lineH*float32(len(lines)) + 7
	}
	legendH -= 7
	allTiny := visible == 0
	if allTiny {
		visibleTotal, visible = p.total, len(p.slices)
	}
	side := room >= 216+gap+legendW
	diameter := min(room, 276)
	if side {
		diameter = min(room-gap-legendW, 310)
	}
	title, titleW := graphLines(p.title, min(room, 620), 16, true, measure)
	chartW, chartH := max(diameter, legendW), diameter+gap+legendH
	if side {
		chartW, chartH = diameter+gap+legendW, max(diameter, legendH)
	}
	w := max(titleW, chartW)
	s := &Scene{Width: w + 2*margin}
	top := margin
	for _, line := range title {
		s.Add(Item{Shape: Label, Bounds: Rect{margin, top, w, 24}, Text: line, FontSize: 16, Bold: true, Fill: Ink, ID: "pie/title", Tip: p.title, Line: p.titleLine})
		top += 24
	}
	if len(title) > 0 {
		top += 12
	}
	s.Height = top + chartH + margin
	r := diameter / 2
	center := Point{s.Width / 2, top + r}
	lx, ly := (s.Width-legendW)/2, top+diameter+gap
	if side {
		center = Point{(s.Width-chartW)/2 + r, top + chartH/2}
		lx, ly = center.X+r+gap, top+(chartH-legendH)/2
	}
	var labels []Item
	start := 0.0
	vertices := 0
	for i, row := range p.slices {
		entry := legends[i]
		meta := entry.meta
		if allTiny || row.value/p.total*100 >= 1 {
			end := start + row.value/visibleTotal*2*math.Pi
			visible--
			if visible == 0 {
				end = 2 * math.Pi
			}
			slice := meta
			slice.Fill, slice.Stroke, slice.StrokeWidth = entry.color, Background, 1.5
			slice.Bounds = Rect{center.X - r, center.Y - r, diameter, diameter}
			if start == 0 && visible == 0 {
				slice.Shape = Ellipse
			} else {
				slice.Shape = Polygon
				// Bound the sagitta (arc-to-chord distance) to 0.1 DIP at 1x.
				n := max(2, int(math.Ceil((end-start)/(2*math.Acos(1-.1/float64(r))))))
				vertices += n + 2
				if vertices > 32768 {
					return nil, problem(Limit, row.line, "Too many pie vertices")
				}
				slice.Points = make([]Point, n+2)
				slice.Points[0] = center
				for j := 0; j <= n; j++ {
					angle := start + (end-start)*float64(j)/float64(n)
					if j == n {
						angle = end
					}
					slice.Points[j+1] = piePoint(center, r, angle)
				}
			}
			s.Add(slice)
			if badgeW := entry.badgeWidth; badgeW > 0 {
				mid := piePoint(center, r*.65, (start+end)/2)
				if slice.Shape == Ellipse {
					mid = center
				}
				badge := meta
				badge.Shape, badge.Fill, badge.Radius = Box, Background, 7
				badge.Bounds = Rect{mid.X - badgeW/2, mid.Y - 11, badgeW, 22}
				labels = append(labels, badge)
				badge.Shape, badge.Text, badge.FontSize, badge.Bold, badge.Fill = Label, entry.badgeText, 12, true, Ink
				labels = append(labels, badge)
			}
			start = end
		}
		key := meta
		key.Shape, key.Fill, key.Radius = Box, entry.color, 4
		key.Bounds = Rect{lx, ly + entry.top + 2.5, 14, 14}
		s.Add(key)
		if showShares {
			share := meta
			share.Shape, share.Text, share.FontSize, share.Bold, share.Align, share.Fill = Label, entry.percentage, 12, true, Right, Ink
			share.Bounds = Rect{lx + legendW - shareW + 10, ly + entry.top, shareW - 10, lineH}
			s.Add(share)
		}
		for j, text := range entry.lines {
			label := meta
			label.Shape, label.Text, label.FontSize, label.Align, label.Fill = Label, text, 13, Left, Ink
			label.Bounds = Rect{lx + keyWidth, ly + entry.top + float32(j)*lineH, legendW - keyWidth - shareW, lineH}
			s.Add(label)
		}
	}
	s.Add(labels...)
	return s, nil
}

func piePoint(c Point, r float32, angle float64) Point {
	if angle == 2*math.Pi {
		angle = 0
	}
	sin, cos := math.Sincos(angle)
	return Point{c.X + r*float32(sin), c.Y - r*float32(cos)}
}
