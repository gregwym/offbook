package ingestion

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// MediaType is the type of a file without its parameters. The name decides
// when the sender declared none.
func MediaType(declared, filename string) string {
	mt, _, _ := strings.Cut(declared, ";")
	mt = strings.ToLower(strings.TrimSpace(mt))
	if mt != "" && mt != "application/octet-stream" {
		return mt
	}
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	}
	return mt
}

// StatementKind is what an uploaded statement is stored as: pdf, photo or csv.
// Browsers name the type of a CSV in many ways, so any text can be one.
func StatementKind(doc Document) (string, error) {
	switch MediaType(doc.MIME, doc.Filename) {
	case "application/pdf":
		// The PDF spec allows the header to appear within the first 1024 bytes
		// of the file, and poppler reads it there too.
		if !bytes.Contains(doc.Data[:min(len(doc.Data), 1024)], []byte("%PDF-")) {
			return "", ErrInvalidPDF
		}
		return "pdf", nil
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return "photo", nil
	}
	// Text can begin like the signature of another type, such as "BM". Behind a
	// line break no signature is found, and only the bytes decide.
	if strings.HasPrefix(http.DetectContentType(append([]byte("\n"), doc.Data[:min(len(doc.Data), 512)]...)), "text/") {
		return "csv", nil
	}
	return "", ErrUnsupportedMediaType
}

// Prepare reads the pages of a PDF statement on this server, and renders them
// when the model only takes images. The file is on disk only meanwhile.
func (doc *Document) Prepare(pageImages bool) error {
	report := func(step, kind string) {
		if doc.LocalLog != nil {
			doc.LocalLog(step, kind)
		}
	}
	kind, err := StatementKind(*doc)
	if err != nil {
		report("statement_kind", errorKind(err))
		return err
	}
	if kind != "pdf" {
		return nil
	}
	dir, err := os.MkdirTemp("", "offbook-statement-")
	if err != nil {
		report("prepare", errorKind(err))
		return fmt.Errorf("prepare statement: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "statement.pdf")
	if err := os.WriteFile(path, doc.Data, 0o600); err != nil {
		report("prepare", errorKind(err))
		return fmt.Errorf("prepare statement: %w", err)
	}
	if doc.PDF, err = analyzePDF(path, doc.LocalLog); err != nil {
		return err
	}
	if pageImages {
		if doc.PageImages, err = renderPDFPages(path, dir, len(doc.PDF.Pages)); err != nil {
			report("pdftoppm", errorKind(err))
			return err
		}
	}
	return nil
}
