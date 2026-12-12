// Package pdfdoc writes simple reports as PDF: a title, a block of facts, then sections of
// label and value pairs, paragraphs and tables. The look is the same for every report, so
// reports of several applications and sites fit together.
package pdfdoc

import (
	"fmt"
	"io"
	"strings"
	"time"

	"codeberg.org/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
)

// Pair is a label with its value.
type Pair struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Table is a table with a header row.
type Table struct {
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

// Block is one part of a section, in order: a paragraph, a list of pairs or a table.
type Block struct {
	Text  string `json:"text,omitempty"`
	Pairs []Pair `json:"pairs,omitempty"`
	Table *Table `json:"table,omitempty"`
}

// Section is a heading with its content. Level 1 starts a part (a plugin, an application),
// level 2 is a heading inside it and level 3 one below that.
type Section struct {
	Title  string  `json:"title"`
	Level  int     `json:"level"`
	Blocks []Block `json:"blocks"`
}

// Document is a whole report.
type Document struct {
	Title    string
	Author   string
	Created  time.Time
	Facts    []Pair
	Sections []Section
	// PageLabel formats the page number, e.g. "Page %d of %s"; %s stands for the count.
	PageLabel string
	// Header is a line at the top of every page after the first, e.g. application and version.
	Header string
}

const (
	family     = "Go"
	marginLeft = 18.0
	marginTop  = 18.0
	labelWidth = 48.0
	bodySize   = 10.0
	lineHeight = 5.0
)

// Write renders the document as PDF.
func Write(w io.Writer, d Document) error {
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.AddUTF8FontFromBytes(family, "", goregular.TTF)
	pdf.AddUTF8FontFromBytes(family, "B", gobold.TTF)
	pdf.SetMargins(marginLeft, marginTop, marginLeft)
	pdf.SetAutoPageBreak(true, 18)
	pdf.SetTitle(d.Title, true)
	pdf.SetAuthor(d.Author, true)
	pdf.SetCreator(d.Author, true)
	if !d.Created.IsZero() {
		pdf.SetCreationDate(d.Created)
		pdf.SetModificationDate(d.Created)
	}
	alias := "{nb}"
	pdf.AliasNbPages(alias)
	label := d.PageLabel
	if label == "" {
		label = "%d / %s"
	}
	pdf.SetFooterFunc(func() {
		pdf.SetY(-12)
		pdf.SetFont(family, "", 8)
		pdf.SetTextColor(110, 110, 110)
		pdf.CellFormat(0, 4, fmt.Sprintf(label, pdf.PageNo(), alias), "", 0, "R", false, 0, "")
	})
	if d.Header != "" {
		header := clean(d.Header)
		pdf.SetHeaderFunc(func() {
			if pdf.PageNo() == 1 {
				return
			}
			pdf.SetY(8)
			pdf.SetFont(family, "", 8)
			pdf.SetTextColor(110, 110, 110)
			pdf.CellFormat(0, 4, header, "", 0, "L", false, 0, "")
			pdf.SetY(marginTop)
		})
	}
	pdf.AddPage()
	width, _ := pdf.GetPageSize()
	inner := width - 2*marginLeft

	pdf.SetTextColor(20, 20, 20)
	pdf.SetFont(family, "B", 17)
	pdf.MultiCell(inner, 8, clean(d.Title), "", "L", false)
	pdf.Ln(2)
	pairs(pdf, d.Facts, inner)
	for _, s := range d.Sections {
		heading(pdf, s, inner)
		for _, b := range s.Blocks {
			switch {
			case b.Table != nil:
				table(pdf, *b.Table, inner)
			case len(b.Pairs) > 0:
				pairs(pdf, b.Pairs, inner)
			case b.Text != "":
				pdf.SetFont(family, "", bodySize)
				pdf.SetTextColor(20, 20, 20)
				pdf.MultiCell(inner, lineHeight, clean(b.Text), "", "L", false)
				pdf.Ln(1.5)
			}
		}
	}
	if err := pdf.Error(); err != nil {
		return err
	}
	return pdf.Output(w)
}

func heading(pdf *fpdf.Fpdf, s Section, inner float64) {
	_, h := pdf.GetPageSize()
	size, gap := 12.5, 5.0
	switch {
	case s.Level <= 1:
		size, gap = 14.0, 7.0
	case s.Level >= 3:
		size, gap = 11.0, 4.0
	}
	// A heading never stands alone at the bottom of a page.
	if pdf.GetY()+gap+size+18 > h-18 {
		pdf.AddPage()
	} else {
		pdf.Ln(gap)
	}
	pdf.SetFont(family, "B", size)
	pdf.SetTextColor(20, 20, 20)
	pdf.MultiCell(inner, size*0.5, clean(s.Title), "", "L", false)
	if s.Level <= 1 {
		y := pdf.GetY() + 1
		pdf.SetDrawColor(190, 190, 190)
		pdf.Line(marginLeft, y, marginLeft+inner, y)
		pdf.Ln(3)
	} else {
		pdf.Ln(1.5)
	}
}

// pairs writes labels in a left column and the values beside them; a value may run over
// several lines and pages.
func pairs(pdf *fpdf.Fpdf, list []Pair, inner float64) {
	_, h := pdf.GetPageSize()
	for _, p := range list {
		pdf.SetFont(family, "", bodySize)
		lines := pdf.SplitText(clean(p.Value), inner-labelWidth)
		if len(lines) == 0 {
			lines = []string{"–"}
		}
		pdf.SetFont(family, "B", bodySize)
		labelLines := pdf.SplitText(clean(p.Label), labelWidth-3)
		// Keep a short pair together on one page.
		need := float64(max(len(lines), len(labelLines))) * lineHeight
		labelHeight := float64(len(labelLines)) * lineHeight
		if (need < 40 && pdf.GetY()+need > h-18) || pdf.GetY()+labelHeight > h-18 {
			pdf.AddPage()
		}
		top, page := pdf.GetY(), pdf.PageNo()
		pdf.SetTextColor(80, 80, 80)
		for _, l := range labelLines {
			pdf.SetX(marginLeft)
			pdf.CellFormat(labelWidth, lineHeight, l, "", 1, "L", false, 0, "")
		}
		labelEnd, labelPage := pdf.GetY(), pdf.PageNo()
		pdf.SetPage(page)
		pdf.SetY(top)
		pdf.SetFont(family, "", bodySize)
		pdf.SetTextColor(20, 20, 20)
		for _, l := range lines {
			if pdf.GetY()+lineHeight > h-18 {
				pdf.AddPage()
			}
			pdf.SetX(marginLeft + labelWidth)
			pdf.CellFormat(inner-labelWidth, lineHeight, l, "", 1, "L", false, 0, "")
		}
		if pdf.PageNo() == labelPage && labelEnd > pdf.GetY() {
			pdf.SetY(labelEnd)
		}
		pdf.Ln(1.2)
	}
}

// table writes a table whose columns share the width by the length of their content.
func table(pdf *fpdf.Fpdf, t Table, inner float64) {
	n := len(t.Columns)
	if n == 0 {
		return
	}
	_, h := pdf.GetPageSize()
	weights := make([]float64, n)
	for i, c := range t.Columns {
		weights[i] = float64(min(len([]rune(c)), 40)) + 4
	}
	for _, r := range t.Rows {
		for i := 0; i < n && i < len(r); i++ {
			weights[i] = max(weights[i], float64(min(len([]rune(r[i])), 40))+4)
		}
	}
	total := 0.0
	for _, w := range weights {
		total += w
	}
	widths := make([]float64, n)
	for i := range weights {
		widths[i] = inner * weights[i] / total
	}
	row := func(cells []string, bold bool) {
		style := ""
		if bold {
			style = "B"
		}
		pdf.SetFont(family, style, 9)
		split := make([][]string, n)
		height := 1
		for i := 0; i < n; i++ {
			v := ""
			if i < len(cells) {
				v = cells[i]
			}
			split[i] = pdf.SplitText(clean(v), widths[i]-2)
			if len(split[i]) == 0 {
				split[i] = []string{""}
			}
			height = max(height, len(split[i]))
		}
		rh := float64(height)*4.4 + 2
		if pdf.GetY()+rh > h-18 {
			pdf.AddPage()
		}
		y := pdf.GetY()
		x := marginLeft
		for i := 0; i < n; i++ {
			if bold {
				pdf.SetFillColor(238, 238, 238)
				pdf.Rect(x, y, widths[i], rh, "F")
			}
			pdf.SetDrawColor(205, 205, 205)
			pdf.Rect(x, y, widths[i], rh, "D")
			for j, l := range split[i] {
				pdf.SetXY(x+1, y+1+float64(j)*4.4)
				pdf.CellFormat(widths[i]-2, 4.4, l, "", 0, "L", false, 0, "")
			}
			x += widths[i]
		}
		pdf.SetXY(marginLeft, y+rh)
	}
	pdf.SetTextColor(20, 20, 20)
	row(t.Columns, true)
	for _, r := range t.Rows {
		row(r, false)
	}
	pdf.Ln(2)
}

// clean keeps what the fonts can show: tabs become spaces, other control characters go.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case r < 0x20 || (r >= 0x7f && r < 0xa0):
			return -1
		}
		return r
	}, s)
}
