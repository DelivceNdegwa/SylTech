package report

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"io"
	"strings"
	"testing"
	"time"
)

func sample(n int) Rows {
	at := time.Date(2026, 12, 20, 13, 5, 0, 0, time.UTC)
	return func(yield func([]any) error) error {
		for i := 0; i < n; i++ {
			if err := yield([]any{"Jane, \"J\" Doe", "=1+1", "+254712345678", nil, true, at, Money(150050), Decimal("-1.28333"), i,
				"Ünïcode – “quotes” 😀"}); err != nil {
				return err
			}
		}
		return nil
	}
}

var head = []string{"Name", "Formula", "Phone", "Empty", "Flag", "When", "Amount (KES)", "Lat", "N", "Text"}

func TestCSV(t *testing.T) {
	var b bytes.Buffer
	if err := CSV(&b, head, sample(2)); err != nil {
		t.Fatal(err)
	}
	want := "\ufeffName,Formula,Phone,Empty,Flag,When,Amount (KES),Lat,N,Text\r\n" +
		"\"Jane, \"\"J\"\" Doe\",'=1+1,+254712345678,,Yes,2026-12-20 16:05,1500.50,-1.28,0,Ünïcode – “quotes” 😀\r\n"
	if got := b.String(); !strings.HasPrefix(got, want) || strings.Count(got, "\r\n") != 3 {
		t.Fatalf("csv:\n%q", got)
	}
	b.Reset()
	_ = CSV(&b, head, sample(MaxRows+5))
	if !strings.HasSuffix(b.String(), "\"Stopped at 100,000 rows. Narrow the filters to download the rest.\"\r\n") ||
		strings.Count(b.String(), "\r\n") != MaxRows+2 {
		t.Fatal("csv cap")
	}
}

func TestExcel(t *testing.T) {
	for _, n := range []int{0, 3, 450} {
		var b bytes.Buffer
		if err := Excel(&b, head, sample(n), "Payments", "Westside · downloaded"); err != nil {
			t.Fatal(err)
		}
		z, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
		if err != nil {
			t.Fatal(err)
		}
		var sheet string
		for _, f := range z.File {
			if f.Name == "xl/worksheets/sheet1.xml" {
				r, _ := f.Open()
				x, _ := io.ReadAll(r)
				sheet = string(x)
			}
		}
		if got := strings.Count(sheet, "<row "); got != n+3 {
			t.Fatalf("%d rows: %d row elements", n, got)
		}
		if n > 0 && (!strings.Contains(sheet, `<t xml:space="preserve">=1+1</t>`) || !strings.Contains(sheet, `s="4"><v>1500.50</v>`) ||
			!strings.Contains(sheet, `<v>46376.67013888889</v>`)) {
			t.Fatalf("cells: %s", sheet[:min(2000, len(sheet))])
		}
		if !strings.Contains(sheet, `<autoFilter ref="A4:J`) || len(z.File) != 6 {
			t.Fatal("filter or parts")
		}
	}
}

func TestPDF(t *testing.T) {
	for _, n := range []int{0, 5, PDFMaxRows + 1} {
		var b bytes.Buffer
		if err := PDF(&b, head, sample(n), "Westside Wi-Fi · Payments", "Downloaded 20 Dec 2026, 16:05 by Jane"); err != nil {
			t.Fatal(err)
		}
		s := b.String()
		if !strings.HasPrefix(s, "%PDF-1.4") || !strings.HasSuffix(s, "%%EOF\n") || false {
			t.Fatalf("%d rows: not a report", n)
		}
		pages := strings.Count(s, "/Type /Page ")
		text := pdfText(t, b.Bytes())
		if !strings.Contains(text, "page "+itoa(pages)+" of "+itoa(pages)) || !strings.Contains(text, "Westside Wi-Fi - Payments") {
			t.Fatalf("%d rows: page numbers (%d pages): %.600s", n, pages, text)
		}
		if n == 0 && !strings.Contains(text, "Nothing to show") || n > PDFMaxRows && !strings.Contains(text, "Showing the first 2,000 rows") {
			t.Fatalf("%d rows: notes", n)
		}
		if n > PDFMaxRows && pages < 20 {
			t.Fatalf("%d pages for 2000 rows", pages)
		}
	}
}

func itoa(n int) string { return thousands(n) }

func TestTwoPlaces(t *testing.T) {
	for in, want := range map[string]string{"-1.11500": "-1.12", "37.03500": "37.04", "1.125": "1.12", "1.12501": "1.13", "0.005": "0.00",
		"-0.004": "-0.00", "12": "12.00", "5.5": "5.50", "-36.86667": "-36.87"} {
		if got := twoPlaces(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// pdfText: the page streams, unpacked.
func pdfText(t *testing.T, b []byte) string {
	var out strings.Builder
	for {
		i := bytes.Index(b, []byte(">>\nstream\n"))
		if i < 0 {
			break
		}
		b = b[i+len(">>\nstream\n"):]
		end := bytes.Index(b, []byte("\nendstream"))
		r, err := zlib.NewReader(bytes.NewReader(b[:end]))
		if err != nil {
			t.Fatal(err)
		}
		x, _ := io.ReadAll(r)
		out.Write(x)
		b = b[end:]
	}
	return out.String()
}
