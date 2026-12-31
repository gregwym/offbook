package ingestion

import (
	"bytes"
	"errors"
	"testing"
)

// StatementKind identifies a PDF by its declared type or extension and never
// looks at the bytes; pdfinfo in Prepare decides whether it can be read.
func TestStatementKind_PDFTypeDoesNotInspectBytes(t *testing.T) {
	for _, tc := range []struct {
		name           string
		mime, filename string
		data           []byte
	}{
		{"CRLF before header", "application/pdf", "statement.pdf", []byte("\r\n%PDF-1.4\nbody")},
		{"5000 newlines before header", "application/pdf", "statement.pdf", append(bytes.Repeat([]byte("\n"), 5000), []byte("%PDF-1.4\nbody")...)},
		{"no PDF header", "application/pdf", "statement.pdf", []byte("1 0 obj\n<< >>\nendobj\n")},
		{"PostScript header", "application/pdf", "statement.pdf", []byte("%!PS-Adobe-3.0 PDF-1.4\n1 0 obj\n")},
		{"HTTP header before PDF", "application/pdf", "statement.pdf", []byte("HTTP/1.1 200 OK\r\n\r\n%PDF-1.4\n")},
		{"HTML renamed to pdf", "application/pdf", "statement.html.pdf", []byte("<!doctype html><html><body>Statement</body></html>")},
		{"empty file", "application/pdf", "statement.pdf", []byte{}},
		{"short bytes", "application/pdf", "", []byte("%PD")},
		{"extension only", "application/octet-stream", "statement.PDF", []byte("not a header")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind, err := StatementKind(Document{Filename: tc.filename, MIME: tc.mime, Data: tc.data})
			if err != nil || kind != "pdf" {
				t.Fatalf("StatementKind = %q, %v, want pdf, nil", kind, err)
			}
		})
	}
}

func TestStatementKind(t *testing.T) {
	for _, tc := range []struct {
		declared, file, data, kind string
		err                        error
	}{
		{"application/pdf; name=x", "", "%PDF-1.4", "pdf", nil},
		{"", "March.PDF", "%PDF-1.4", "pdf", nil},
		{"application/octet-stream", "page.JPG", "x", "photo", nil},
		{"image/png", "statement.pdf", "x", "photo", nil},
		{"application/pdf", "", "%PD", "pdf", nil},
		{"text/csv", "a.pdf", "a,b", "csv", nil},
		{"text/csv", "a.csv", "BM Account,Date\n1,2026-12-01\n", "csv", nil},
		{"text/csv", "a.csv", "BM\x9a\x00\x00\x00 a picture", "", ErrUnsupportedMediaType},
		{"text/csv", "a.csv", "PK\x03\x04 a workbook", "", ErrUnsupportedMediaType},
	} {
		doc := Document{Filename: tc.file, MIME: tc.declared, Data: []byte(tc.data)}
		if kind, err := StatementKind(doc); kind != tc.kind || !errors.Is(err, tc.err) {
			t.Errorf("%q %q: %q, %v", tc.declared, tc.file, kind, err)
		}
	}
}
