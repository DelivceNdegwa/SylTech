package report

import (
	"bytes"
	"compress/zlib"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// PDF writes a printable report: landscape A4, the title and subtitle on every page, a table whose header row
// repeats on every page, page numbers, at most PDFMaxRows rows. PDF's built-in Helvetica (nothing embedded:
// a small file), so text is Latin-1; quotes and dashes that aren't are written as their plain forms.
func PDF(w io.Writer, header []string, rows Rows, title, subtitle string) error {
	var data [][]string
	cut := false
	err := rows(func(row []any) error {
		if len(data) >= PDFMaxRows {
			cut = true
			return errStop
		}
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = latin(strings.TrimLeft(Cell(v), "'"))
		}
		data = append(data, cells)
		return nil
	})
	if err != nil && err != errStop {
		return err
	}
	d := &pdfDoc{title: latin(title), subtitle: latin(subtitle)}
	// column widths from the content (the header and the first 200 rows), within the page
	head := make([]string, len(header))
	for i, h := range header {
		head[i] = latin(h)
	}
	raw := make([]float64, len(head))
	for c := range head {
		m := utf8.RuneCountInString(head[c])
		for _, r := range data[:min(200, len(data))] {
			if c < len(r) {
				m = max(m, utf8.RuneCountInString(r[c]))
			}
		}
		raw[c] = float64(min(m, 48) + 2)
	}
	total := 0.0
	for _, x := range raw {
		total += x
	}
	if total == 0 {
		total = 1
	}
	widths := make([]float64, len(raw))
	sum := 0.0
	for i, x := range raw {
		widths[i] = max(12, pageEPW*x/total)
		sum += widths[i]
	}
	for i := range widths {
		widths[i] *= pageEPW / sum
	}
	d.widths = widths
	d.head = head
	d.newPage()
	for _, r := range data {
		for i := range r {
			if utf8.RuneCountInString(r[i]) > 140 {
				r[i] = string([]rune(r[i])[:140])
			}
		}
		d.row(r, false)
	}
	if cut {
		d.y += 3
		d.text(margin, d.y+4, fontItalic, 8, 0, "Showing the first "+thousands(PDFMaxRows)+" rows. Download Excel for the full table.")
		d.y += 5
	}
	if len(data) == 0 {
		d.text(margin, d.y+5.5, fontRegular, 9, 0, "Nothing to show for these filters.")
	}
	return d.write(w)
}

const (
	pageW, pageH = 297.0, 210.0 // mm, landscape A4
	margin       = 10.0
	bottom       = 12.0
	pageEPW      = pageW - 2*margin
	lineH        = 4.2
	pad          = 1.0
	tableFont    = 7.0
	pt           = 72 / 25.4 // points per mm
)

const (
	fontRegular = iota
	fontBold
	fontItalic
)

type pdfDoc struct {
	title, subtitle string
	head            []string
	widths          []float64
	pages           []*bytes.Buffer
	y               float64
}

func (d *pdfDoc) page() *bytes.Buffer { return d.pages[len(d.pages)-1] }

func (d *pdfDoc) newPage() {
	d.pages = append(d.pages, &bytes.Buffer{})
	d.y = margin
	d.text(margin, d.y+5, fontBold, 12, 0, d.title)
	d.y += 7
	d.text(margin, d.y+3.5, fontRegular, 8, 110, d.subtitle)
	d.y += 5 + 2
	d.row(d.head, true)
}

// row: one table row, its cells wrapped to their columns; a new page (with the header row) when it won't fit.
func (d *pdfDoc) row(cells []string, heading bool) {
	font := fontRegular
	if heading {
		font = fontBold
	}
	lines := make([][]string, len(d.widths))
	n := 1
	for c := range d.widths {
		v := ""
		if c < len(cells) {
			v = cells[c]
		}
		lines[c] = wrap(v, font, tableFont, d.widths[c]-2*pad)
		n = max(n, len(lines[c]))
	}
	h := float64(n)*lineH + 2*pad
	if !heading && d.y+h > pageH-bottom {
		d.newPage()
	}
	p := d.page()
	x := margin
	for c, wd := range d.widths {
		if heading {
			p.WriteString("0.925 0.914 0.886 rg\n")
			rect(p, x, d.y, wd, h, "f")
		}
		p.WriteString("0 G 0.2 w\n")
		rect(p, x, d.y, wd, h, "S")
		for i, l := range lines[c] {
			d.text(x+pad, d.y+pad+float64(i)*lineH+lineH*0.75, font, tableFont, 0, l)
		}
		x += wd
	}
	d.y += h
}

func rect(p *bytes.Buffer, x, y, w, h float64, op string) {
	p.WriteString(num(x*pt) + " " + num((pageH-y-h)*pt) + " " + num(w*pt) + " " + num(h*pt) + " re " + op + "\n")
}

// text at x and baseline y (mm from the top), in a grey from 0 (black) to 255.
func (d *pdfDoc) text(x, y float64, font int, size float64, grey int, s string) {
	textOn(d.page(), x, y, font, size, grey, s)
}

func textOn(p *bytes.Buffer, x, y float64, font int, size float64, grey int, s string) {
	if s == "" {
		return
	}
	p.WriteString("BT " + num(float64(grey)/255) + " g /F" + strconv.Itoa(font+1) + " " + num(size) + " Tf " +
		num(x*pt) + " " + num((pageH-y)*pt) + " Td (" + pdfString(s) + ") Tj ET\n")
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', 2, 64) }

func pdfString(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '(', ')':
			b.WriteByte('\\')
			b.WriteByte(byte(r))
		default:
			if r < 256 {
				if r < 32 {
					b.WriteByte(' ')
				} else if r > 126 {
					b.WriteString("\\" + strconv.FormatInt(int64(r), 8))
				} else {
					b.WriteByte(byte(r))
				}
			}
		}
	}
	return b.String()
}

// wrap breaks text into lines that fit width mm (long words are split).
func wrap(s string, font int, size, width float64) []string {
	if s == "" {
		return []string{""}
	}
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		line := ""
		for _, word := range strings.Fields(para) {
			try := word
			if line != "" {
				try = line + " " + word
			}
			if textWidth(try, font, size) <= width {
				line = try
				continue
			}
			if line != "" {
				out = append(out, line)
			}
			line = ""
			for _, r := range word { // a word wider than the column
				if textWidth(line+string(r), font, size) > width && line != "" {
					out = append(out, line)
					line = ""
				}
				line += string(r)
			}
		}
		out = append(out, line)
	}
	return out
}

func textWidth(s string, font int, size float64) float64 {
	t := helvetica
	if font == fontBold {
		t = helveticaBold
	}
	units := 0
	for _, r := range s {
		if r >= 32 && r <= 126 {
			units += int(t[r-32])
		} else {
			units += 556
		}
	}
	return float64(units) * size / 1000 / pt
}

// Helvetica and Helvetica-Bold advance widths for space … tilde (the standard font metrics).
var helvetica = [95]uint16{278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556, 1015,
	667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944,
	667, 667, 611, 278, 278, 278, 469, 556, 333,
	556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556, 556, 556, 333, 500, 278, 556, 500, 722,
	500, 500, 500, 334, 260, 334, 584}

var helveticaBold = [95]uint16{278, 333, 474, 556, 556, 889, 722, 238, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 333, 333, 584, 584, 584, 611, 975,
	722, 722, 722, 722, 667, 611, 778, 722, 278, 556, 722, 611, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944,
	667, 667, 611, 333, 278, 333, 584, 556, 333,
	556, 611, 556, 611, 556, 333, 611, 611, 278, 278, 556, 278, 889, 611, 611, 611, 611, 389, 556, 333, 611, 556, 778,
	556, 556, 500, 389, 280, 389, 584}

var latinSubs = strings.NewReplacer("\u2019", "'", "\u2018", "'", "\u201c", `"`, "\u201d", `"`, "\u2013", "-", "\u2014", "-",
	"\u2026", "...", "\u00a0", " ", "\u2192", "->", "\u00b7", "-")

// latin: the text in Latin-1 (what the built-in fonts show); anything else becomes "?".
func latin(s string) string {
	s = latinSubs.Replace(s)
	var b strings.Builder
	for _, r := range s {
		if r < 256 {
			b.WriteRune(r)
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}

// write lays out the file: catalog, pages, fonts, then each page's footer and content; the cross-reference table.
func (d *pdfDoc) write(w io.Writer) error {
	var out bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, out.Len())
		out.WriteString(strconv.Itoa(len(offsets)) + " 0 obj\n" + body + "\nendobj\n")
	}
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	n := len(d.pages)
	// 1 catalog, 2 pages, 3–5 fonts, then a page and its content for each page
	kids := make([]string, n)
	for i := range d.pages {
		kids[i] = strconv.Itoa(6+2*i) + " 0 R"
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [" + strings.Join(kids, " ") + "] /Count " + strconv.Itoa(n) + " >>")
	for _, f := range []string{"Helvetica", "Helvetica-Bold", "Helvetica-Oblique"} {
		obj("<< /Type /Font /Subtype /Type1 /BaseFont /" + f + " /Encoding /WinAnsiEncoding >>")
	}
	fonts := "<< /F1 3 0 R /F2 4 0 R /F3 5 0 R >>"
	for i, p := range d.pages {
		foot := "Syltech - page " + strconv.Itoa(i+1) + " of " + strconv.Itoa(n)
		fw := textWidth(foot, fontRegular, 7)
		textOn(p, pageW-margin-fw, pageH-10+3.5, fontRegular, 7, 130, foot)
		obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 " + num(pageW*pt) + " " + num(pageH*pt) + "] /Resources << /Font " + fonts +
			" >> /Contents " + strconv.Itoa(7+2*i) + " 0 R >>")
		var z bytes.Buffer
		zw, _ := zlib.NewWriterLevel(&z, zlib.BestSpeed)
		_, _ = zw.Write(p.Bytes())
		_ = zw.Close()
		obj("<< /Length " + strconv.Itoa(z.Len()) + " /Filter /FlateDecode >>\nstream\n" + z.String() + "\nendstream")
	}
	xref := out.Len()
	out.WriteString("xref\n0 " + strconv.Itoa(len(offsets)+1) + "\n0000000000 65535 f \n")
	for _, o := range offsets {
		s := strconv.Itoa(o)
		out.WriteString(strings.Repeat("0", 10-len(s)) + s + " 00000 n \n")
	}
	out.WriteString("trailer\n<< /Size " + strconv.Itoa(len(offsets)+1) + " /Root 1 0 R >>\nstartxref\n" + strconv.Itoa(xref) + "\n%%EOF\n")
	_, err := w.Write(out.Bytes())
	return err
}
