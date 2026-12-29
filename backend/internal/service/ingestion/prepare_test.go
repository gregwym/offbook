package ingestion

import (
	"errors"
	"testing"
)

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
