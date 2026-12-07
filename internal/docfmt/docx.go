package docfmt

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// DocxDocument holds extracted Markdown and structural metrics from a Word .docx file.
type DocxDocument struct {
	Markdown   string
	Paragraphs int
	Tables     int
	Words      int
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

	data, err := readZipBytes(docFile)
	if err != nil {
		return nil, fmt.Errorf("read word/document.xml: %w", err)
	}

	dec := xml.NewDecoder(bytes.NewReader(data))
	var out strings.Builder
	doc := &DocxDocument{}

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
			line, words := decodeDocxParagraph(dec)
			if strings.TrimSpace(line) != "" {
				doc.Paragraphs++
				doc.Words += words
				if out.Len() > 0 {
					out.WriteString("\n\n")
				}
				out.WriteString(line)
			}
		case "tbl":
			mdTbl, words := decodeDocxTable(dec)
			if mdTbl != "" {
				doc.Tables++
				doc.Words += words
				if out.Len() > 0 {
					out.WriteString("\n\n")
				}
				out.WriteString(mdTbl)
			}
		}
	}

	doc.Markdown = out.String()
	return doc, nil
}

func decodeDocxParagraph(dec *xml.Decoder) (string, int) {
	var style string
	var isList bool
	var body strings.Builder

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
				runText := decodeDocxRun(dec)
				body.WriteString(runText)
			default:
				depth++
			}
		case xml.EndElement:
			depth--
		}
	}

	txt := strings.TrimSpace(body.String())
	if txt == "" {
		return "", 0
	}
	words := len(strings.Fields(txt))
	prefix := docxHeadingPrefix(style)
	if prefix != "" {
		return prefix + txt, words
	}
	if isList {
		return "- " + txt, words
	}
	return txt, words
}

func decodeDocxRun(dec *xml.Decoder) string {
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
		return s
	}
	lead := s[:len(s)-len(strings.TrimLeft(s, " \t"))]
	trail := s[len(strings.TrimRight(s, " \t")):]
	core := strings.TrimSpace(s)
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
	return lead + core + trail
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

func decodeDocxTable(dec *xml.Decoder) (string, int) {
	var rows [][]string
	var curRow []string
	var curCell strings.Builder
	inRow := false
	inCell := false
	depth := 1

	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "tr":
				inRow = true
				curRow = nil
				depth++
			case "tc":
				if inRow {
					inCell = true
					curCell.Reset()
				}
				depth++
			case "t":
				if inCell {
					var v string
					if dec.DecodeElement(&v, &el) == nil {
						curCell.WriteString(v)
					}
					continue
				}
				depth++
			case "br":
				if inCell {
					curCell.WriteString(" ")
				}
				depth++
			default:
				depth++
			}
		case xml.EndElement:
			switch el.Name.Local {
			case "tc":
				if inCell {
					cellTxt := strings.ReplaceAll(strings.TrimSpace(curCell.String()), "|", "\\|")
					cellTxt = strings.ReplaceAll(cellTxt, "\n", " ")
					curRow = append(curRow, cellTxt)
					inCell = false
				}
			case "tr":
				if inRow && len(curRow) > 0 {
					rows = append(rows, curRow)
				}
				inRow = false
			}
			depth--
		}
	}

	if len(rows) == 0 {
		return "", 0
	}
	maxCols := 0
	words := 0
	for _, r := range rows {
		if len(r) > maxCols {
			maxCols = len(r)
		}
		for _, c := range r {
			words += len(strings.Fields(c))
		}
	}
	if maxCols == 0 {
		return "", 0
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
	return strings.TrimRight(b.String(), "\n"), words
}
