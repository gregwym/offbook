package ingestion

import (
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

// toolShim puts executable scripts named like the poppler tools first on PATH.
// A nil script hides that tool from PATH.
func toolShim(t *testing.T, scripts map[string]*string) {
	t.Helper()
	dir := t.TempDir()
	realDir := os.Getenv("PATH")
	for _, tool := range []string{"pdfinfo", "pdftotext", "pdftoppm"} {
		if body, ok := scripts[tool]; ok {
			if body == nil {
				continue
			}
			path := filepath.Join(dir, tool)
			if err := os.WriteFile(path, []byte("#!/bin/sh\n"+*body+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		real, err := lookPathIn(realDir, tool)
		if err != nil {
			t.Skipf("%s is not installed: %v", tool, err)
		}
		if err := os.Symlink(real, filepath.Join(dir, tool)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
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

func script(s string) *string { return &s }

// Acceptance 1: one page with an illegal XML character in its text layer is
// treated as image-only, and the other page keeps its text.
func TestAnalyzePDF_BadTextLayerPageKeepsOtherPages(t *testing.T) {
	out, err := AnalyzePDF(writeTestPDF(t, badTextLayerPDF()))
	if err != nil {
		t.Fatalf("AnalyzePDF: %v", err)
	}
	if len(out.Pages) != 2 {
		t.Fatalf("pages = %d, want 2", len(out.Pages))
	}
	if got := out.Pages[0]; got.Number != 1 || got.Text != "" || len(got.Lines) != 0 {
		t.Fatalf("page 1 = %+v, want no text layer", got)
	}
	want := PDFPage{Number: 2, Width: 612, Height: 792, Text: "BBBB Good page\n05/16 Books -12.00", Lines: []PDFLine{
		{Y: 54.102, Text: "BBBB Good page"},
		{Y: 72.102, Text: "05/16 Books -12.00"},
	}}
	if !reflect.DeepEqual(out.Pages[1], want) {
		t.Fatalf("page 2 = %+v, want %+v", out.Pages[1], want)
	}
}

// Acceptance 4: an ordinary PDF keeps exactly the text and line positions it
// had before the text layer became forgiving.
func TestAnalyzePDF_NormalPDFKeepsTextAndLines(t *testing.T) {
	out, err := AnalyzePDF(writeTestPDF(t, normalTwoPagePDF()))
	if err != nil {
		t.Fatalf("AnalyzePDF: %v", err)
	}
	want := []PDFPage{
		{Number: 1, Width: 612, Height: 792, Text: "Example Bank Statement\n05/15 Coffee -4.50 Balance 95.50", Lines: []PDFLine{
			{Y: 54.102, Text: "Example Bank Statement"},
			{Y: 72.102, Text: "05/15 Coffee -4.50 Balance 95.50"},
		}},
		{Number: 2, Width: 612, Height: 792, Text: "Closing balance 95.50", Lines: []PDFLine{
			{Y: 54.102, Text: "Closing balance 95.50"},
		}},
	}
	if !reflect.DeepEqual(out.Pages, want) {
		t.Fatalf("pages = %#v, want %#v", out.Pages, want)
	}
}

// Acceptance 2: when pdftotext fails, prints broken XML, or disagrees with
// pdfinfo about the page count, the document still opens with pdfinfo's pages
// and no text layer.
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
			toolShim(t, map[string]*string{"pdftotext": tc.script})
			out, err := AnalyzePDF(writeTestPDF(t, normalTwoPagePDF()))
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
// their existing errors and messages.
func TestAnalyzePDF_InvalidAndEncryptedStayErrors(t *testing.T) {
	if _, err := AnalyzePDF(writeTestPDF(t, []byte("%PDF-1.4 this is not a real pdf"))); !errors.Is(err, ErrInvalidPDF) {
		t.Fatalf("broken pdf error = %v, want ErrInvalidPDF", err)
	}
	toolShim(t, map[string]*string{
		"pdfinfo":   script("echo 'Command Line Error: Incorrect password' >&2\nexit 1"),
		"pdftotext": script("exit 1"),
	})
	if _, err := AnalyzePDF(writeTestPDF(t, normalTwoPagePDF())); !errors.Is(err, ErrEncryptedPDF) {
		t.Fatalf("encrypted pdf error = %v, want ErrEncryptedPDF", err)
	}
}

// Acceptance 1 and 2 at the Prepare step: a readable PDF with a broken text
// layer still has its pages rendered as images when the model asks for images.
func TestPrepare_BadTextLayerStillRendersPages(t *testing.T) {
	doc := Document{Filename: "private-statement.pdf", MIME: "application/pdf", Data: badTextLayerPDF()}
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
		if !strings.HasPrefix(string(img), "\x89PNG") {
			t.Errorf("page %d is not a PNG", i+1)
		}
	}
}

func TestPrepare_NotAPDFStaysInvalid(t *testing.T) {
	var notes []string
	doc := Document{Filename: "not-a-pdf.pdf", MIME: "application/pdf", Data: []byte("not a pdf")}
	doc.LocalLog = func(step, kind string) { notes = append(notes, step+":"+kind) }
	if err := doc.Prepare(true); !errors.Is(err, ErrInvalidPDF) {
		t.Fatalf("Prepare error = %v, want ErrInvalidPDF", err)
	}
	if len(notes) == 0 || !strings.Contains(notes[0], "statement_kind") {
		t.Fatalf("local notes = %v, want the failing step and kind", notes)
	}
}

// A direct-PDF model still receives the original file when the text layer is
// degraded, because Prepare only fails when pdfinfo cannot read the PDF.
func TestPrepare_NativePDFSurvivesBadTextLayer(t *testing.T) {
	doc := Document{Filename: "native.pdf", MIME: "application/pdf", Data: badTextLayerPDF()}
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
	var notes []string
	doc := Document{Filename: "private-secret-name.pdf", MIME: "application/pdf", Data: badTextLayerPDF()}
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
