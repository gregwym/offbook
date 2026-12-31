package ingestion

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeTestPDF(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "statement.pdf")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// toolShim puts executable scripts named like the poppler tools first and only
// on PATH. A nil script hides that tool. It returns the shim directory so a
// test can place payload files next to a script.
func toolShim(t *testing.T, scripts map[string]*string) string {
	t.Helper()
	dir := t.TempDir()
	for tool, body := range scripts {
		if body == nil {
			continue
		}
		path := filepath.Join(dir, tool)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+*body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

func lookPathIn(path, name string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", os.ErrNotExist
}

func requireRealPoppler(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"pdfinfo", "pdftotext", "pdftoppm"} {
		if _, err := lookPathIn(os.Getenv("PATH"), tool); err != nil {
			t.Skipf("%s is not installed; the real poppler fixture check runs where poppler exists", tool)
		}
	}
}

func script(s string) *string { return &s }

const badLayerBBox = `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head></head><body><doc>
  <page width="612.000000" height="792.000000">
    <word xMin="72.000000" yMin="54.102000" xMax="101.348000" yMax="64.277000">` + "\x03\x03\x03\x03" + `</word>
    <word xMin="104.406000" yMin="54.102000" xMax="123.975000" yMax="64.277000">Bad</word>
    <word xMin="72.000000" yMin="72.102000" xMax="99.522000" yMax="82.277000">05/15</word>
    <word xMin="102.580000" yMin="72.102000" xMax="134.986000" yMax="82.277000">Coffee</word>
    <word xMin="138.044000" yMin="72.102000" xMax="163.113000" yMax="82.277000">-4.50</word>
  </page>
  <page width="612.000000" height="792.000000">
    <word xMin="72.000000" yMin="54.102000" xMax="101.348000" yMax="64.277000">BBBB</word>
    <word xMin="104.406000" yMin="54.102000" xMax="131.312000" yMax="64.277000">Good</word>
    <word xMin="134.370000" yMin="54.102000" xMax="160.055000" yMax="64.277000">page</word>
    <word xMin="72.000000" yMin="72.102000" xMax="99.522000" yMax="82.277000">05/16</word>
    <word xMin="102.580000" yMin="72.102000" xMax="133.149000" yMax="82.277000">Books</word>
    <word xMin="136.207000" yMin="72.102000" xMax="167.392000" yMax="82.277000">-12.00</word>
  </page>
</doc></body></html>
`

const normalBBox = `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head></head><body><doc>
  <page width="612.000000" height="792.000000">
    <word xMin="72.000000" yMin="54.102000" xMax="114.790000" yMax="64.277000">Example</word>
    <word xMin="117.848000" yMin="54.102000" xMax="142.917000" yMax="64.277000">Bank</word>
    <word xMin="145.975000" yMin="54.102000" xMax="196.113000" yMax="64.277000">Statement</word>
    <word xMin="72.000000" yMin="72.102000" xMax="99.522000" yMax="82.277000">05/15</word>
    <word xMin="102.580000" yMin="72.102000" xMax="134.986000" yMax="82.277000">Coffee</word>
    <word xMin="138.044000" yMin="72.102000" xMax="163.113000" yMax="82.277000">-4.50</word>
    <word xMin="166.171000" yMin="72.102000" xMax="205.914000" yMax="82.277000">Balance</word>
    <word xMin="208.972000" yMin="72.102000" xMax="236.494000" yMax="82.277000">95.50</word>
  </page>
  <page width="612.000000" height="792.000000">
    <word xMin="72.000000" yMin="54.102000" xMax="108.674000" yMax="64.277000">Closing</word>
    <word xMin="111.732000" yMin="54.102000" xMax="139.254000" yMax="64.277000">balance</word>
    <word xMin="142.312000" yMin="54.102000" xMax="169.834000" yMax="64.277000">95.50</word>
  </page>
</doc></body></html>
`

func normalExpectedPages() []PDFPage {
	return []PDFPage{
		{Number: 1, Width: 612, Height: 792, Text: "Example Bank Statement\n05/15 Coffee -4.50 Balance 95.50", Lines: []PDFLine{
			{Y: 54.102, Text: "Example Bank Statement"},
			{Y: 72.102, Text: "05/15 Coffee -4.50 Balance 95.50"},
		}},
		{Number: 2, Width: 612, Height: 792, Text: "Closing balance 95.50", Lines: []PDFLine{
			{Y: 54.102, Text: "Closing balance 95.50"},
		}},
	}
}

func shimBadLayerTools(t *testing.T) string {
	t.Helper()
	dir := toolShim(t, map[string]*string{
		"pdfinfo":   script("echo 'Pages: 2'"),
		"pdftotext": script(`exec /bin/cat "${0%/*}/bbox.xml"`),
		"pdftoppm":  script("for last; do :; done\nprintf 'png-bytes' > \"$last.png\""),
	})
	if err := os.WriteFile(filepath.Join(dir, "bbox.xml"), []byte(badLayerBBox), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Acceptance 1: one page with an illegal XML character in its text layer is
// treated as image-only, and the other page keeps its text. This drives the
// analyzer with synthetic poppler output, so it runs without poppler installed.
func TestAnalyzePDF_BadTextLayerPageKeepsOtherPages(t *testing.T) {
	shimBadLayerTools(t)
	out, err := AnalyzePDF(writeTestPDF(t, []byte("%PDF-1.4 synthetic")))
	if err != nil {
		t.Fatalf("AnalyzePDF: %v", err)
	}
	if len(out.Pages) != 2 {
		t.Fatalf("pages = %d, want 2", len(out.Pages))
	}
	if got := out.Pages[0]; got.Number != 1 || got.Text != "" || len(got.Lines) != 0 || got.Width != 612 || got.Height != 792 {
		t.Fatalf("page 1 = %+v, want no text layer with its page size", got)
	}
	want := PDFPage{Number: 2, Width: 612, Height: 792, Text: "BBBB Good page\n05/16 Books -12.00", Lines: []PDFLine{
		{Y: 54.102, Text: "BBBB Good page"},
		{Y: 72.102, Text: "05/16 Books -12.00"},
	}}
	if !reflect.DeepEqual(out.Pages[1], want) {
		t.Fatalf("page 2 = %+v, want %+v", out.Pages[1], want)
	}
}

// Acceptance 4: parsing ordinary bbox output keeps every line, word and Y
// position unchanged. The real-poppler twin below checks the same fixture.
func TestParseBBoxPages_NormalTextAndLinePositions(t *testing.T) {
	out, degraded, err := parseBBoxPages([]byte(normalBBox), 2)
	if err != nil || len(degraded) != 0 {
		t.Fatalf("parseBBoxPages: %v, degraded %v", err, degraded)
	}
	if want := normalExpectedPages(); !reflect.DeepEqual(out, want) {
		t.Fatalf("pages = %#v, want %#v", out, want)
	}
}

// Page boundaries are found in the raw bytes: a non-ASCII character or an
// invalid UTF-8 byte on page 1 must not shift the offsets of later pages.
func TestParseBBoxPages_PageBoundariesSurviveNonASCIIAndBadBytes(t *testing.T) {
	bbox := func(page1Word string) []byte {
		return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head></head><body><doc>
  <page width="612.000000" height="792.000000">
    <word xMin="72.000000" yMin="54.102000" xMax="200.000000" yMax="64.277000">` + page1Word + `</word>
  </page>
  <page width="612.000000" height="792.000000">
    <word xMin="72.000000" yMin="54.102000" xMax="150.000000" yMax="64.277000">Second</word>
    <word xMin="153.000000" yMin="54.102000" xMax="180.000000" yMax="64.277000">page</word>
  </page>
</doc></body></html>
`)
	}
	t.Run("non-ASCII letter that changes length when lowercased", func(t *testing.T) {
		raw := bbox("İstanbul")
		out, degraded, err := parseBBoxPages(raw, 2)
		if err != nil || len(degraded) != 0 {
			t.Fatalf("parseBBoxPages: %v, degraded %v", err, degraded)
		}
		if len(out) != 2 || out[0].Text != "İstanbul" || out[1].Text != "Second page" {
			t.Fatalf("pages = %+v, want İstanbul and Second page", out)
		}
	})
	t.Run("invalid UTF-8 byte degrades only its own page", func(t *testing.T) {
		raw := bbox("Bad\xff\xfeWord")
		out, degraded, err := parseBBoxPages(raw, 2)
		if err != nil {
			t.Fatalf("parseBBoxPages: %v", err)
		}
		if len(out) != 2 || len(degraded) != 1 || degraded[0] != "*xml.SyntaxError" {
			t.Fatalf("pages = %+v, degraded = %v, want page 1 degraded only", out, degraded)
		}
		if out[0].Text != "" || out[0].Lines != nil || out[0].Width != 612 || out[0].Height != 792 {
			t.Fatalf("page 1 = %+v, want blank with its page size", out[0])
		}
		if out[1].Text != "Second page" {
			t.Fatalf("page 2 text = %q, want Second page", out[1].Text)
		}
	})
}

// Acceptance 1 and 3 with the real poppler commands: a synthetic PDF whose font
// maps A to U+0003, a normal PDF's exact output, and a broken PDF. Skipped only
// where the test runner has no poppler tools.
func TestAnalyzePDF_RealPopplerFixtures(t *testing.T) {
	requireRealPoppler(t)
	bad, err := AnalyzePDF(writeTestPDF(t, badTextLayerPDF()))
	if err != nil {
		t.Fatalf("bad text layer PDF: %v", err)
	}
	if len(bad.Pages) != 2 || bad.Pages[0].Text != "" || len(bad.Pages[0].Lines) != 0 || !strings.Contains(bad.Pages[1].Text, "BBBB Good page") {
		t.Fatalf("bad text layer pages = %+v", bad.Pages)
	}
	normal, err := AnalyzePDF(writeTestPDF(t, normalTwoPagePDF()))
	if err != nil {
		t.Fatalf("normal PDF: %v", err)
	}
	if want := normalExpectedPages(); !reflect.DeepEqual(normal.Pages, want) {
		t.Fatalf("normal pages = %#v, want %#v", normal.Pages, want)
	}
	if _, err := AnalyzePDF(writeTestPDF(t, []byte("%PDF-1.4 this is not a real pdf"))); !errors.Is(err, ErrInvalidPDF) {
		t.Fatalf("broken pdf error = %v, want ErrInvalidPDF", err)
	}
	doc := Document{Filename: "native.pdf", MIME: "application/pdf", Data: badTextLayerPDF()}
	if err := doc.Prepare(false); err != nil {
		t.Fatalf("Prepare native PDF: %v", err)
	}
	if doc.PDF == nil || len(doc.PDF.Pages) != 2 || len(doc.PageImages) != 0 {
		t.Fatalf("native Prepare = %+v images %d", doc.PDF, len(doc.PageImages))
	}
}

// Acceptance 2: when pdftotext fails, prints broken XML, disagrees with pdfinfo
// about page count, or is missing, the document still opens with pdfinfo's
// pages and no text layer.
func TestAnalyzePDF_TextLayerFailureFallsBackToPageImages(t *testing.T) {
	onePage := `<?xml version="1.0" encoding="UTF-8"?><html><body><doc><page width="612" height="792"><word xMin="1" yMin="1" xMax="2" yMax="2">Only</word></page></doc></body></html>`
	for _, tc := range []struct {
		name   string
		script *string
	}{
		{"pdftotext exits with an error", script("echo 'syntax error' >&2\nexit 1")},
		{"pdftotext output is not XML", script("printf 'this is not xml'")},
		{"pdftotext prints fewer pages than pdfinfo", script("printf '%s' '" + strings.ReplaceAll(onePage, "'", `'\''`) + "'")},
		{"pdftotext is missing", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			toolShim(t, map[string]*string{
				"pdfinfo":   script("echo 'Pages: 2'"),
				"pdftotext": tc.script,
			})
			out, err := AnalyzePDF(writeTestPDF(t, []byte("%PDF-1.4 synthetic")))
			if err != nil {
				t.Fatalf("AnalyzePDF: %v", err)
			}
			if len(out.Pages) != 2 {
				t.Fatalf("pages = %d, want pdfinfo's 2", len(out.Pages))
			}
			for i, p := range out.Pages {
				if p.Number != i+1 || p.Text != "" || len(p.Lines) != 0 {
					t.Errorf("page %d = %+v, want an image-only page", i+1, p)
				}
			}
		})
	}
}

// Acceptance 3: content that is not a PDF and password-protected PDFs keep
// their existing errors.
func TestAnalyzePDF_InvalidAndEncryptedStayErrors(t *testing.T) {
	dir := toolShim(t, map[string]*string{
		"pdfinfo":   script("echo 'Syntax Error: Could not find trailer dictionary' >&2\nexit 1"),
		"pdftotext": script("exit 1"),
	})
	if _, err := AnalyzePDF(writeTestPDF(t, []byte("%PDF-1.4 broken"))); !errors.Is(err, ErrInvalidPDF) {
		t.Fatalf("broken pdf error = %v, want ErrInvalidPDF", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pdfinfo"), []byte("#!/bin/sh\necho 'Command Line Error: Incorrect password' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := AnalyzePDF(writeTestPDF(t, []byte("%PDF-1.4 synthetic"))); !errors.Is(err, ErrEncryptedPDF) {
		t.Fatalf("encrypted pdf error = %v, want ErrEncryptedPDF", err)
	}
}

// Acceptance 1 and 2 at the Prepare step: a readable PDF with a broken text
// layer still has its pages rendered as images when the model asks for images.
func TestPrepare_BadTextLayerStillRendersPages(t *testing.T) {
	shimBadLayerTools(t)
	doc := Document{Filename: "private-statement.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic")}
	if err := doc.Prepare(true); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if doc.PDF == nil || len(doc.PDF.Pages) != 2 || doc.PDF.Pages[0].Text != "" || !strings.Contains(doc.PDF.Pages[1].Text, "Books") {
		t.Fatalf("PDF pages = %+v", doc.PDF)
	}
	if len(doc.PageImages) != 2 {
		t.Fatalf("rendered pages = %d, want 2", len(doc.PageImages))
	}
	for i, img := range doc.PageImages {
		if len(img) == 0 {
			t.Errorf("page %d rendered no image", i+1)
		}
	}
}

func TestPrepare_NotAPDFStaysInvalid(t *testing.T) {
	toolShim(t, map[string]*string{
		"pdfinfo":   script("echo 'Syntax Error: May not be a PDF file' >&2\nexit 1"),
		"pdftotext": script("exit 1"),
	})
	var notes []string
	doc := Document{Filename: "not-a-pdf.pdf", MIME: "application/pdf", Data: []byte("not a pdf")}
	doc.LocalLog = func(step, kind string) { notes = append(notes, step+":"+kind) }
	if err := doc.Prepare(true); !errors.Is(err, ErrInvalidPDF) {
		t.Fatalf("Prepare error = %v, want ErrInvalidPDF", err)
	}
	if len(notes) == 0 || !strings.Contains(notes[0], "pdfinfo") {
		t.Fatalf("local notes = %v, want the failing step and kind", notes)
	}
}

// A direct-PDF model still receives the original file when the text layer is
// degraded, because Prepare only fails when pdfinfo cannot read the PDF.
func TestPrepare_NativePDFSurvivesBadTextLayer(t *testing.T) {
	shimBadLayerTools(t)
	doc := Document{Filename: "native.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic")}
	if err := doc.Prepare(false); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if doc.PDF == nil || len(doc.PDF.Pages) != 2 || len(doc.PageImages) != 0 {
		t.Fatalf("PDF = %+v images = %d, want two pages and no rendered images", doc.PDF, len(doc.PageImages))
	}
}

// The local log receives the step and error kind for a degraded text layer,
// and nothing from the document itself.
func TestPrepare_LocalLogNamesStepAndKindOnly(t *testing.T) {
	shimBadLayerTools(t)
	var notes []string
	doc := Document{Filename: "private-secret-name.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic")}
	doc.LocalLog = func(step, kind string) { notes = append(notes, step+":"+kind) }
	if err := doc.Prepare(true); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(notes) == 0 || notes[0] != "text_layer:*xml.SyntaxError" {
		t.Fatalf("local notes = %v, want text_layer:*xml.SyntaxError", notes)
	}
	for _, n := range notes {
		if strings.Contains(n, "private-secret-name") || strings.Contains(n, "Secret") || strings.Contains(n, "Good page") {
			t.Fatalf("local note leaked document data: %q", n)
		}
	}
}

// The real poppler path renders the bad-text-layer PDF too, where installed.
func TestPrepare_RealPopplerRendersBadTextLayer(t *testing.T) {
	requireRealPoppler(t)
	doc := Document{Filename: "private-statement.pdf", MIME: "application/pdf", Data: badTextLayerPDF()}
	if err := doc.Prepare(true); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(doc.PageImages) != 2 {
		t.Fatalf("rendered pages = %d, want 2", len(doc.PageImages))
	}
	for i, img := range doc.PageImages {
		if !strings.HasPrefix(string(img), "\x89PNG") {
			t.Errorf("page %d is not a PNG", i+1)
		}
	}
}

// Acceptance 1 and the 12/30 supplement: every PDF that poppler can open is
// read like the original file: same page count and text, rendered page images,
// and the original bytes kept untouched. This includes files with no PDF header
// at all or a PostScript header.
func TestPrepare_RealPopplerAcceptsPDFHeaderOffsetAndKeepsBytes(t *testing.T) {
	requireRealPoppler(t)
	base := normalTwoPagePDF()
	prepend := func(prefix []byte) []byte {
		return append(append([]byte(nil), prefix...), base...)
	}
	baseline := Document{Filename: "statement.pdf", MIME: "application/pdf", Data: append([]byte(nil), base...)}
	if err := baseline.Prepare(true); err != nil {
		t.Fatalf("Prepare baseline: %v", err)
	}
	if baseline.PDF == nil || len(baseline.PDF.Pages) != 2 || len(baseline.PageImages) != 2 {
		t.Fatalf("baseline = %+v images=%d, want 2 pages with 2 images", baseline.PDF, len(baseline.PageImages))
	}
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"CRLF", prepend([]byte("\r\n"))},
		{"UTF-8 BOM", prepend([]byte{0xEF, 0xBB, 0xBF})},
		{"300 newlines", prepend(bytes.Repeat([]byte("\n"), 300))},
		{"5000 newlines", prepend(bytes.Repeat([]byte("\n"), 5000))},
		{"no PDF header", normalTwoPagePDFWithHeader("")},
		{"PostScript header", normalTwoPagePDFWithHeader("%!PS-Adobe-3.0 PDF-1.4\n")},
		{"HTTP response header", prepend([]byte("HTTP/1.1 200 OK\r\nContent-Type: application/pdf\r\nContent-Length: 1234\r\n\r\n"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := append([]byte(nil), tc.data...)
			doc := Document{Filename: "statement.pdf", MIME: "application/pdf", Data: append([]byte(nil), original...)}
			if err := doc.Prepare(true); err != nil {
				t.Fatalf("Prepare: %v", err)
			}
			if !bytes.Equal(doc.Data, original) {
				t.Fatalf("Prepare changed the original bytes")
			}
			if doc.PDF == nil || len(doc.PDF.Pages) != len(baseline.PDF.Pages) {
				t.Fatalf("pages = %+v, want %d", doc.PDF, len(baseline.PDF.Pages))
			}
			for i, page := range doc.PDF.Pages {
				if page.Text != baseline.PDF.Pages[i].Text {
					t.Errorf("page %d text = %q, want %q", i+1, page.Text, baseline.PDF.Pages[i].Text)
				}
			}
			if len(doc.PageImages) != len(baseline.PageImages) {
				t.Fatalf("rendered pages = %d, want %d", len(doc.PageImages), len(baseline.PageImages))
			}
			for i, img := range doc.PageImages {
				if len(img) == 0 || !strings.HasPrefix(string(img), "\x89PNG") {
					t.Errorf("page %d is not a rendered PNG", i+1)
				}
			}
		})
	}
}
