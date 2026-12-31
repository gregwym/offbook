package ingestion

import (
	"bytes"
	"errors"
	"testing"
)

// A PDF reader may meet a header anywhere in the first 1024 bytes (PDF spec,
// implementation note 13). The upload check accepts the same bytes poppler
// accepts and still refuses anything else with the existing error.
func TestStatementKind_PDFHeaderWithinFirst1024Bytes(t *testing.T) {
	pdf := []byte("%PDF-1.4\nbody")
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"at the first byte", pdf, nil},
		{"after CRLF", append([]byte("\r\n"), pdf...), nil},
		{"after UTF-8 BOM", append([]byte{0xEF, 0xBB, 0xBF}, pdf...), nil},
		{"after 300 newlines", append(bytes.Repeat([]byte("\n"), 300), pdf...), nil},
		{"ending at byte 1024", append(bytes.Repeat([]byte(" "), 1019), pdf...), nil},
		{"starting at byte 1024", append(bytes.Repeat([]byte(" "), 1024), pdf...), ErrInvalidPDF},
		{"after 1024 bytes", append(bytes.Repeat([]byte("\n"), 1100), pdf...), ErrInvalidPDF},
		{"HTML renamed to pdf", []byte("<!doctype html><html><body>Statement</body></html>"), ErrInvalidPDF},
		{"empty file", []byte{}, ErrInvalidPDF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := Document{Filename: "statement.pdf", MIME: "application/pdf", Data: tc.data}
			kind, err := StatementKind(doc)
			if tc.want == nil {
				if err != nil || kind != "pdf" {
					t.Fatalf("StatementKind = %q, %v, want pdf, nil", kind, err)
				}
				return
			}
			if !errors.Is(err, tc.want) || kind != "" {
				t.Fatalf("StatementKind = %q, %v, want %v", kind, err, tc.want)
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
		{"application/pdf", "", "%PD", "", ErrInvalidPDF},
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
