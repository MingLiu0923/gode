package docfmt

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// MaxDOCXMarkdownBytes caps the Markdown produced for a .docx preview.
const MaxDOCXMarkdownBytes = 8 << 20

// DocxDocument holds extracted Markdown and structural metrics from a Word .docx file.
// The document's own text is escaped, so it can never form Markdown links,
// images, raw HTML or block syntax: only the structure Gode derives does.
type DocxDocument struct {
	Markdown   string
	Text       string // plain text, unescaped: paragraphs, and table rows of tab-separated cells
	Paragraphs int
	Tables     int
	Words      int
	Truncated  bool // Markdown and Text stop at MaxDOCXMarkdownBytes
}

// appendDocxBlock adds block to b after a blank line, cutting it off at
// MaxDOCXMarkdownBytes; it reports false once the cap is reached.
func appendDocxBlock(b *strings.Builder, block string) bool {
	sep := 0
	if b.Len() > 0 {
		sep = 2
	}
	room := MaxDOCXMarkdownBytes - b.Len() - sep
	if room <= 0 {
		return false
	}
	if sep > 0 {
		b.WriteString("\n\n")
	}
	if len(block) > room {
		b.WriteString(truncateUTF8(block, room))
		return false
	}
	b.WriteString(block)
	return true
}

// ParseDOCX parses a Word .docx file into clean GFM Markdown (headings, inline
// bold/italic/strike, bullet lists, and tables) using pure Go stdlib.
func ParseDOCX(filePath string) (*DocxDocument, error) {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, fmt.Errorf("open docx archive: %w", err)
	}
	defer zr.Close()

	var docFile *zip.File
	for _, f := range zr.File {
		if strings.EqualFold(strings.ReplaceAll(f.Name, "\\", "/"), "word/document.xml") {
			docFile = f
			break
		}
	}
	if docFile == nil {
		return nil, fmt.Errorf("missing word/document.xml in docx")
	}

	rc, err := openZipPart(docFile, MaxPreviewPartBytes)
	if err != nil {
		return nil, fmt.Errorf("read word/document.xml: %w", err)
	}
	defer rc.Close()

	dec := xml.NewDecoder(rc)
	var out, plain strings.Builder
	doc := &DocxDocument{}
	appendBlock := func(md, text string) bool {
		mdOK := appendDocxBlock(&out, md)
		textOK := appendDocxBlock(&plain, text)
		if !mdOK || !textOK {
			doc.Truncated = true
			return false
		}
		return true
	}

parse:
	for {
		tok, tErr := dec.Token()
		if tErr == io.EOF {
			break
		}
		if tErr != nil {
			return nil, fmt.Errorf("parse word/document.xml: %w", tErr)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "p":
			line, text, words := decodeDocxParagraph(dec)
			if strings.TrimSpace(line) == "" {
				continue
			}
			doc.Paragraphs++
			doc.Words += words
			if !appendBlock(line, text) {
				break parse
			}
		case "tbl":
			mdTbl, text, words := decodeDocxTable(dec)
			if mdTbl == "" {
				continue
			}
			doc.Tables++
			doc.Words += words
			if !appendBlock(mdTbl, text) {
				break parse
			}
		}
	}

	doc.Markdown = out.String()
	doc.Text = plain.String()
	return doc, nil
}

// decodeDocxParagraph returns a paragraph as Markdown, as plain text, and its word count.
func decodeDocxParagraph(dec *xml.Decoder) (string, string, int) {
	var style string
	var isList bool
	var body, raw strings.Builder

	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "pStyle":
				for _, a := range el.Attr {
					if a.Name.Local == "val" {
						style = a.Value
					}
				}
				depth++
			case "numPr":
				isList = true
				depth++
			case "r":
				md, text := decodeDocxRun(dec)
				body.WriteString(md)
				raw.WriteString(text)
			default:
				depth++
			}
		case xml.EndElement:
			depth--
		}
	}

	txt := strings.TrimSpace(body.String())
	if txt == "" {
		return "", "", 0
	}
	txt = escapeMarkdownLineStarts(txt)
	text := strings.TrimSpace(raw.String())
	words := len(strings.Fields(text))
	prefix := docxHeadingPrefix(style)
	if prefix != "" {
		return prefix + txt, text, words
	}
	if isList {
		return "- " + txt, text, words
	}
	return txt, text, words
}

// decodeDocxRun returns a run as Markdown (escaped text in its emphasis) and as plain text.
func decodeDocxRun(dec *xml.Decoder) (string, string) {
	var bold, italic, strike bool
	var txt strings.Builder
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "b":
				bold = !docxAttrFalse(el.Attr)
				depth++
			case "i":
				italic = !docxAttrFalse(el.Attr)
				depth++
			case "strike":
				strike = !docxAttrFalse(el.Attr)
				depth++
			case "t":
				var v string
				if dec.DecodeElement(&v, &el) == nil {
					txt.WriteString(v)
				}
			case "tab":
				txt.WriteString("    ")
				depth++
			case "br":
				txt.WriteString("\n")
				depth++
			default:
				depth++
			}
		case xml.EndElement:
			depth--
		}
	}
	s := txt.String()
	if strings.TrimSpace(s) == "" {
		return s, s
	}
	lead := s[:len(s)-len(strings.TrimLeft(s, " \t"))]
	trail := s[len(strings.TrimRight(s, " \t")):]
	core := escapeMarkdownInline(strings.TrimSpace(s))
	if strike {
		core = "~~" + core + "~~"
	}
	if bold && italic {
		core = "***" + core + "***"
	} else if bold {
		core = "**" + core + "**"
	} else if italic {
		core = "*" + core + "*"
	}
	return lead + core + trail, s
}

func docxAttrFalse(attrs []xml.Attr) bool {
	for _, a := range attrs {
		if a.Name.Local == "val" {
			v := strings.ToLower(strings.TrimSpace(a.Value))
			return v == "0" || v == "false" || v == "off"
		}
	}
	return false
}

func docxHeadingPrefix(style string) string {
	low := strings.ToLower(strings.TrimSpace(style))
	switch {
	case low == "title" || low == "heading1" || low == "heading 1" || low == "1":
		return "# "
	case low == "subtitle" || low == "heading2" || low == "heading 2" || low == "2":
		return "## "
	case low == "heading3" || low == "heading 3" || low == "3":
		return "### "
	case low == "heading4" || low == "heading 4" || low == "4":
		return "#### "
	case low == "heading5" || low == "heading 5" || low == "5":
		return "##### "
	case low == "heading6" || low == "heading 6" || low == "6":
		return "###### "
	default:
		return ""
	}
}

// decodeDocxTable returns a table as GFM Markdown, as plain text (a line of
// tab-separated cells per row), and its word count.
func decodeDocxTable(dec *xml.Decoder) (string, string, int) {
	var rows, rawRows [][]string
	var curRow, curRaw []string
	var cell docxTextJoiner
	inRow := false
	inCell := false
	words := 0
	depth := 1

	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "tbl":
				// A table nested in a cell joins that cell's text rather than
				// adding (and losing) rows of the outer table.
				nested := flattenDocxTable(dec)
				if inCell {
					cell.separate(docxSepSpace)
					cell.write(nested)
					cell.separate(docxSepSpace)
				}
				continue
			case "tr":
				inRow = true
				curRow, curRaw = nil, nil
			case "tc":
				if inRow {
					inCell = true
					cell.reset()
				}
			case "t":
				if inCell {
					var v string
					if dec.DecodeElement(&v, &el) == nil {
						cell.write(v)
					}
					continue
				}
			case "br", "tab":
				if inCell {
					cell.separate(docxSepSpace)
				}
			}
			depth++
		case xml.EndElement:
			switch el.Name.Local {
			case "p":
				if inCell {
					cell.separate(docxSepSpace)
				}
			case "tc":
				if inCell {
					cellTxt := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(cell.String()))
					words += len(strings.Fields(cellTxt))
					curRow = append(curRow, escapeMarkdownInline(cellTxt))
					curRaw = append(curRaw, cellTxt)
					inCell = false
				}
			case "tr":
				if inRow && len(curRow) > 0 {
					rows = append(rows, curRow)
					rawRows = append(rawRows, curRaw)
				}
				inRow = false
			}
			depth--
		}
	}

	if len(rows) == 0 {
		return "", "", 0
	}
	maxCols := 0
	for _, r := range rows {
		maxCols = max(maxCols, len(r))
	}
	if maxCols == 0 {
		return "", "", 0
	}
	plain := make([]string, len(rawRows))
	for i, r := range rawRows {
		plain[i] = strings.Join(r, "\t")
	}

	var b strings.Builder
	writeRow := func(r []string) {
		b.WriteByte('|')
		for i := 0; i < maxCols; i++ {
			b.WriteByte(' ')
			if i < len(r) {
				b.WriteString(r[i])
			}
			b.WriteString(" |")
		}
		b.WriteByte('\n')
	}
	writeRow(rows[0])
	b.WriteByte('|')
	for i := 0; i < maxCols; i++ {
		b.WriteString(" --- |")
	}
	b.WriteByte('\n')
	for _, r := range rows[1:] {
		writeRow(r)
	}
	return strings.TrimRight(b.String(), "\n"), strings.Join(plain, "\n"), words
}

// flattenDocxTable reads a table through its end tag and returns its plain
// text on one line, cells joined by " / " and rows by "; ". Tables nested in
// it, to any depth, flatten the same way, without recursion.
func flattenDocxTable(dec *xml.Decoder) string {
	var j docxTextJoiner
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch el := tok.(type) {
		case xml.StartElement:
			if el.Name.Local == "t" {
				var v string
				if dec.DecodeElement(&v, &el) == nil {
					j.write(v)
				}
				continue
			}
			depth++
		case xml.EndElement:
			depth--
			switch el.Name.Local {
			case "p", "br", "tab":
				j.separate(docxSepSpace)
			case "tc":
				j.separate(docxSepCell)
			case "tr":
				j.separate(docxSepRow)
			}
		}
	}
	return strings.TrimSpace(j.String())
}

const (
	docxSepSpace = " "
	docxSepCell  = " / "
	docxSepRow   = "; "
)

func docxSepRank(sep string) int {
	switch sep {
	case docxSepSpace:
		return 1
	case docxSepCell:
		return 2
	case docxSepRow:
		return 3
	default:
		return 0
	}
}

// docxTextJoiner concatenates text, writing the strongest separator asked for
// between two pieces of it (never before the first or after the last).
type docxTextJoiner struct {
	b   strings.Builder
	sep string
}

func (j *docxTextJoiner) write(s string) {
	if s == "" {
		return
	}
	if j.b.Len() > 0 && j.sep != "" {
		j.b.WriteString(j.sep)
	}
	j.sep = ""
	j.b.WriteString(s)
}

func (j *docxTextJoiner) separate(sep string) {
	if docxSepRank(sep) > docxSepRank(j.sep) {
		j.sep = sep
	}
}

func (j *docxTextJoiner) reset() {
	j.b.Reset()
	j.sep = ""
}

func (j *docxTextJoiner) String() string { return j.b.String() }
