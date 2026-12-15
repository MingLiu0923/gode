package diagram

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Both charts have one column per declaration. Sections are ranges of
// columns, never lookups by name. A continuation does not start a column.
type columnLabel struct {
	text string
	line int
}

type columnSection struct {
	columnLabel
	first int
}

type chartColumn struct {
	columnLabel
	section int // -1 before any section
}

type columnChart struct {
	header   int
	title    columnLabel
	sections []columnSection
	columns  []chartColumn
}

func (c *columnChart) emptySection() bool {
	return len(c.sections) > 0 && c.sections[len(c.sections)-1].first == len(c.columns)
}

var columnMarkup = regexp.MustCompile(`[#;\\\r]|%%|\*\*|__|~~|\]\(`)

// The library discards metadata and accepts some partial statements.
// Index the original labels before parsing and canonicalize just the
// keywords on the library's copy (timeline.Parse is case-sensitive).
func (c *columnChart) read(src, kind string, row func(string, int) error) (string, error) {
	lines := strings.Split(src, "\n")
	for i, raw := range lines {
		line, s := i+1, strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if c.header == 0 {
			if !strings.EqualFold(s, kind) {
				return "", problem(Unsupported, line, "Unsupported %s header or direction", kind)
			}
			c.header, lines[i] = line, kind
			continue
		}
		key := strings.Fields(s)[0]
		word := strings.ToLower(key)
		if strings.HasPrefix(word, "acctitle") || strings.HasPrefix(word, "accdescr") ||
			word == kind || word == "direction" || strings.HasPrefix(s, "%") ||
			columnMarkup.MatchString(s) || graphMarkup.MatchString(s) {
			return "", problem(Unsupported, line, "Unsupported %s directive, separator or markup", kind)
		}
		if word != "title" && word != "section" {
			if err := row(s, line); err != nil {
				return "", err
			}
			continue
		}
		name := strings.TrimSpace(s[len(key):])
		if name == "" {
			return "", problem(Invalid, line, "Missing %s text", word)
		}
		if utf8.RuneCountInString(name) > 512 {
			return "", problem(Limit, line, "Chart heading too long")
		}
		lines[i] = word + " " + name
		if word == "title" {
			if c.title.line != 0 {
				return "", problem(Unsupported, line, "Multiple %s titles", kind)
			}
			c.title = columnLabel{name, line}
			continue
		}
		if c.emptySection() {
			return "", problem(Unsupported, c.sections[len(c.sections)-1].line, "Section has no columns")
		}
		if strings.Contains(name, ":") || kind == "timeline" && len(c.columns) > 0 && len(c.sections) == 0 {
			return "", problem(Unsupported, line, "Ambiguous %s section", kind)
		}
		c.sections = append(c.sections, columnSection{columnLabel{name, line}, len(c.columns)})
	}
	if c.emptySection() {
		return "", problem(Unsupported, c.sections[len(c.sections)-1].line, "Section has no columns")
	}
	if len(c.columns) == 0 {
		return "", problem(Invalid, c.header, "Empty %s", kind)
	}
	return strings.Join(lines, "\n"), nil
}

func (c *columnChart) add(name string, line int) error {
	if name == "" {
		return problem(Invalid, line, "Missing column name")
	}
	if len(c.columns) >= MaxNodes || utf8.RuneCountInString(name) > 512 {
		return problem(Limit, line, "Too many columns or column label too long")
	}
	c.columns = append(c.columns, chartColumn{columnLabel{name, line}, len(c.sections) - 1})
	return nil
}

func (c *columnChart) matches(i int, name, section string) bool {
	col := c.columns[i]
	want := ""
	if col.section >= 0 {
		want = c.sections[col.section].text
	}
	return col.text == name && want == section
}

const columnPad = float32(16)

var columnTones = [...][2]Tone{{Accent, AccentSoft}, {Purple, PurpleSoft}, {Success, SuccessSoft}, {Warning, WarningSoft}}

type columnLayout struct {
	scene   Scene
	cards   []graphBox
	centers []float32
	wrap, y float32
}

func (c *columnChart) measure(width float32, m Measure, prefix string) *columnLayout {
	n := len(c.columns)
	l := &columnLayout{
		cards: make([]graphBox, n), centers: make([]float32, n), y: columnPad,
		wrap: max(108, min(200, (width-columnPad)/float32(n)-columnPad-28)),
	}
	if c.title.line > 0 {
		lines, w := graphLines(c.title.text, max(180, min(660, width-2*columnPad)), 16, true, m)
		for _, text := range lines {
			l.scene.Add(Item{Shape: Label, Bounds: Rect{columnPad, l.y, w, 23}, Align: Left, Text: text,
				FontSize: 16, Bold: true, Fill: Ink, Line: c.title.line, ID: "title", Tip: c.title.text})
			l.y += 23
		}
		l.y += 10
		l.scene.Width = w + 2*columnPad
	}
	for i, col := range c.columns {
		color := col.section
		if color < 0 {
			color = i
		}
		pair := columnTones[color%len(columnTones)]
		node := graphNode{id: prefix + strconv.Itoa(i), text: col.text, line: col.line, bold: true, radius: 6, stroke: pair[0], fill: pair[1]}
		l.cards[i] = node.measure(l.wrap, m)
		l.cards[i].w = max(108, l.cards[i].w)
	}
	return l
}

// Event cards or actor markers may widen a column after the first pass.
// Measure section headings against those final spans before placing rows.
func (l *columnLayout) place(c *columnChart, m Measure, bodyItems int) error {
	x, h := columnPad, float32(0)
	items := len(l.scene.Items) + bodyItems
	for i, card := range l.cards {
		l.centers[i] = x + card.w/2
		h = max(h, card.h)
		x += card.w + columnPad
		items += 1 + len(card.lines)
		if items > MaxItems || !(x < MaxDimension) {
			return problem(Limit, card.line, "Chart exceeds the drawing limits")
		}
	}
	l.scene.Width = max(l.scene.Width, x)
	if !(l.scene.Width < MaxDimension) {
		return problem(Limit, c.header, "Chart heading too wide")
	}
	groups := make([]graphBox, len(c.sections))
	var groupH float32
	for i, section := range c.sections {
		end := len(l.cards)
		if i+1 < len(c.sections) {
			end = c.sections[i+1].first
		}
		first, last := section.first, end-1
		w := l.centers[last] + l.cards[last].w/2 - (l.centers[first] - l.cards[first].w/2)
		node := graphNode{id: "section:" + strconv.Itoa(i), text: section.text, line: section.line, bold: true, fill: Subtle, radius: 5}
		groups[i] = node.measure(w-28, m)
		items += 1 + len(groups[i].lines)
		if items > MaxItems {
			return problem(Limit, section.line, "Too many section drawing items")
		}
		groups[i].w = w
		groupH = max(groupH, groups[i].h)
	}
	for i, g := range groups {
		first := c.sections[i].first
		g.h = groupH
		g.draw(&l.scene, Point{l.centers[first] + (g.w-l.cards[first].w)/2, l.y + groupH/2})
	}
	if groupH > 0 {
		l.y += groupH + 9
	}
	for i, b := range l.cards {
		b.h = h
		b.draw(&l.scene, Point{l.centers[i], l.y + h/2})
	}
	l.y += h
	return nil
}
