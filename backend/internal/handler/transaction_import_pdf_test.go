package handler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

// syntheticHandlerPDF writes a small valid PDF. When badText is set the font
// maps A to U+0003, so the first page's bbox text layer is not valid XML.
func syntheticHandlerPDF(badText bool) []byte {
	return syntheticHandlerPDFWithHeader(badText, "%PDF-1.4\n")
}

func syntheticHandlerPDFWithHeader(badText bool, header string) []byte {
	var objects []string
	add := func(body string) int {
		objects = append(objects, body)
		return len(objects)
	}
	add("")
	add("")
	var font int
	if badText {
		const cmap = "/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n1 begincodespacerange\n<00> <FF>\nendcodespacerange\n2 beginbfchar\n<41> <0003>\n<42> <0042>\nendbfchar\nendcmap\nend\n"
		toUnicode := add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cmap), cmap))
		font = add(fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode %d 0 R >>", toUnicode))
	} else {
		font = add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	}
	lines := [][]string{{"AAAA Secret text", "05/15 Coffee -4.50"}, {"BBBB Good page", "05/16 Books -12.00"}}
	if !badText {
		lines = [][]string{{"Example Bank", "05/15 Coffee -4.50"}, {"Closing balance 95.50"}}
	}
	var kids []string
	for _, pageLines := range lines {
		var stream strings.Builder
		stream.WriteString("BT /F1 11 Tf 72 730 Td ")
		for i, line := range pageLines {
			if i > 0 {
				stream.WriteString("0 -18 Td ")
			}
			fmt.Fprintf(&stream, "(%s) Tj ", strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(line))
		}
		stream.WriteString("ET")
		content := add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", stream.Len(), stream.String()))
		page := add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>", font, content))
		kids = append(kids, fmt.Sprintf("%d 0 R", page))
	}
	objects[0] = "<< /Type /Catalog /Pages 2 0 R >>"
	objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids))
	var out bytes.Buffer
	out.WriteString(header)
	offsets := make([]int, len(objects))
	for i, body := range objects {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, at := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", at)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return out.Bytes()
}

func offsetPDFAnswer() []byte {
	inner := map[string]any{
		"statement": map[string]any{"institution": "Example Bank", "account_type": "checking", "currency": "USD", "page_count": 2},
		"pages": []any{
			map[string]any{"page": 1, "kind": "transactions", "rows_count": 1, "complete": true},
			map[string]any{"page": 2, "kind": "summary", "rows_count": 0, "complete": true},
		},
		"rows": []any{map[string]any{
			"date": "2026-05-15", "amount": "-4.50", "description": "Coffee", "confidence": 0.95,
			"page": 1, "source_text": "05/15 Coffee -4.50",
		}},
		"summary":         map[string]any{"opening": "100.00", "net": "-4.50", "closing": "95.50"},
		"closing_balance": "95.50", "statement_date": "2026-05-31",
	}
	content, _ := json.Marshal(inner)
	reply, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"finish_reason": "stop",
			"message":       map[string]any{"role": "assistant", "content": string(content)},
		}},
	})
	return reply
}

func requireRealPopplerTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"pdfinfo", "pdftotext", "pdftoppm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed; the real poppler upload check runs where poppler exists", tool)
		}
	}
}

func catalogPDFAnswer() []byte {
	inner := map[string]any{
		"statement": map[string]any{"institution": "Example Mortgage", "account_type": "loan", "currency": "USD", "page_count": 2},
		"pages": []any{
			map[string]any{"page": 1, "kind": "summary", "rows_count": 0, "complete": true},
			map[string]any{"page": 2, "kind": "transactions", "rows_count": 1, "complete": true},
		},
		"rows": []any{map[string]any{
			"date": "2026-05-16", "amount": "-12.00", "description": "Books", "confidence": 0.95,
			"page": 2, "source_text": "05/16 Books -12.00",
		}},
		"summary":         map[string]any{"closing": "-120000.00"},
		"closing_balance": "-120000.00", "statement_date": "2026-05-31",
	}
	content, _ := json.Marshal(inner)
	reply, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
		"finish_reason": "stop",
		"message":       map[string]any{"role": "assistant", "content": string(content)},
	}}})
	return reply
}

const handlerBadLayerBBox = `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head></head><body><doc>
  <page width="612.000000" height="792.000000">
    <word xMin="72.000000" yMin="54.102000" xMax="101.348000" yMax="64.277000">` + "\x03\x03\x03\x03" + `</word>
    <word xMin="104.406000" yMin="54.102000" xMax="123.975000" yMax="64.277000">Secret</word>
    <word xMin="127.033000" yMin="54.102000" xMax="152.718000" yMax="64.277000">text</word>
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

// installPDFTools puts small shell shims first on PATH so the handler tests do
// not depend on poppler being installed in the test runner.
func installPDFTools(t *testing.T, pdfinfo, pdftotext, pdftoppm string) string {
	t.Helper()
	dir := t.TempDir()
	for tool, body := range map[string]string{"pdfinfo": pdfinfo, "pdftotext": pdftotext, "pdftoppm": pdftoppm} {
		if body == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "bbox.xml"), []byte(handlerBadLayerBBox), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return dir
}

func installBadLayerTools(t *testing.T) {
	t.Helper()
	installPDFTools(t,
		"echo 'Pages: 2'",
		`exec /bin/cat "${0%/*}/bbox.xml"`,
		"for last; do :; done\nprintf 'png-bytes' > \"$last.png\"",
	)
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })
	return &buf
}

func logLineWith(buf *bytes.Buffer, marker string) string {
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, marker) {
			return line
		}
	}
	return ""
}

// Acceptance 1, 4 and 5: a PDF whose first page has an unusable text layer is
// read with page images, keeps the second page's text, and logs only the job,
// step and error kind, never the file name or extracted text.
func TestImportPDF_BadTextLayerReadsWithImagesAndLogsReason(t *testing.T) {
	env := newStatementTestEnv(t)
	installBadLayerTools(t)
	var calls atomic.Int32
	reply := catalogPDFAnswer()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-vision")

	logs := captureLogs(t)
	code, jobID, status := env.postExtractJSON(t, "private-mortgage-statement.pdf", syntheticHandlerPDF(true), version)
	if code != http.StatusAccepted || jobID == 0 || status != "processing" {
		t.Fatalf("upload = code %d job %d status %q", code, jobID, status)
	}
	done := env.waitJobDone(t, jobID)
	if done.Status != "extracted" || done.ErrorCode != nil {
		t.Fatalf("job = %+v, want extracted", done)
	}
	if calls.Load() != 1 {
		t.Fatalf("model calls = %d, want 1", calls.Load())
	}
	view, err := env.svc.GetImportJob(t.Context(), env.userID, jobID)
	if err != nil || view.Preview == nil || view.Preview.Statement == nil {
		t.Fatalf("view = %+v, err %v", view, err)
	}
	if pages := view.Preview.Statement.Pages; len(pages) != 2 || pages[0].TextAvailable || !pages[1].TextAvailable {
		t.Fatalf("page text availability = %+v, want page 1 image-only and page 2 readable", pages)
	}
	line := logLineWith(logs, fmt.Sprintf("job %d", jobID))
	if line == "" || !strings.Contains(line, "step=text_layer") || !strings.Contains(line, "error=*xml.SyntaxError") {
		t.Fatalf("job log line = %q, want job %d with step and error kind", line, jobID)
	}
	for _, leaked := range []string{"private-mortgage-statement", "secret", "secret text", "Good page", "Books"} {
		if strings.Contains(strings.ToLower(line), strings.ToLower(leaked)) {
			t.Fatalf("job log line leaked %q: %s", leaked, line)
		}
	}
}

// Content that is not a PDF and a password-protected PDF keep their existing
// messages and send nothing. A non-PDF now starts a job and fails in local
// reading, the same as a broken PDF (#1269 supplement 12/30 19:22).
func TestImportPDF_InvalidAndEncryptedKeepMessagesAndSendNothing(t *testing.T) {
	t.Run("not a pdf header", func(t *testing.T) {
		env := newStatementTestEnv(t)
		installPDFTools(t, "echo 'Syntax Error: May not be a PDF file' >&2\nexit 1", "exit 1", "")
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		_, version := env.bindExtraction(t, srv.URL, "mock-vision")
		code, jobID, status := env.postExtractJSON(t, "plain.pdf", []byte("this is not a pdf"), version)
		if code != http.StatusAccepted || jobID == 0 || status != "processing" {
			t.Fatalf("upload = code %d job %d status %q, want a new processing job", code, jobID, status)
		}
		done := env.waitJobDone(t, jobID)
		if done.Status != "failed" || done.ErrorCode == nil || *done.ErrorCode != "invalid_file" ||
			done.ErrorMessage == nil || *done.ErrorMessage != "This PDF could not be read. Check that it opens in a PDF viewer and choose it again. Nothing was sent." ||
			done.DispatchState != "not_sent" {
			t.Fatalf("job = %+v, want the existing invalid file failure", done)
		}
		if calls.Load() != 0 {
			t.Fatalf("model calls = %d, want 0", calls.Load())
		}
	})

	t.Run("broken pdf body", func(t *testing.T) {
		env := newStatementTestEnv(t)
		installPDFTools(t, "echo 'Syntax Error: Could not find trailer dictionary' >&2\nexit 1", "exit 1", "")
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		_, version := env.bindExtraction(t, srv.URL, "mock-vision")
		logs := captureLogs(t)
		code, jobID, _ := env.postExtractJSON(t, "broken.pdf", []byte("%PDF-1.4 not really a pdf"), version)
		if code != http.StatusAccepted || jobID == 0 {
			t.Fatalf("upload = %d job %d", code, jobID)
		}
		done := env.waitJobDone(t, jobID)
		if done.Status != "failed" || done.ErrorCode == nil || *done.ErrorCode != "invalid_file" ||
			done.ErrorMessage == nil || *done.ErrorMessage != "This PDF could not be read. Check that it opens in a PDF viewer and choose it again. Nothing was sent." ||
			done.DispatchState != "not_sent" {
			t.Fatalf("job = %+v, want the existing invalid file failure", done)
		}
		if calls.Load() != 0 {
			t.Fatalf("model calls = %d, want 0", calls.Load())
		}
		line := logLineWith(logs, fmt.Sprintf("job %d", jobID))
		if line == "" || !strings.Contains(line, "step=pdfinfo") || !strings.Contains(line, "error=*exec.ExitError") {
			t.Fatalf("job log line = %q", line)
		}
		if strings.Contains(line, "broken.pdf") {
			t.Fatalf("job log line leaked the file name: %s", line)
		}
	})

	t.Run("encrypted pdf", func(t *testing.T) {
		env := newStatementTestEnv(t)
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		_, version := env.bindExtraction(t, srv.URL, "mock-vision")

		installPDFTools(t, "echo 'Command Line Error: Incorrect password' >&2\nexit 1", "exit 1", "")
		logs := captureLogs(t)
		code, jobID, _ := env.postExtractJSON(t, "locked.pdf", syntheticHandlerPDF(false), version)
		if code != http.StatusAccepted || jobID == 0 {
			t.Fatalf("upload = %d job %d", code, jobID)
		}
		done := env.waitJobDone(t, jobID)
		if done.Status != "failed" || done.ErrorCode == nil || *done.ErrorCode != "encrypted" ||
			done.ErrorMessage == nil || *done.ErrorMessage != "This PDF is password protected. Remove the password and choose the file again. Nothing was sent." ||
			done.DispatchState != "not_sent" {
			t.Fatalf("job = %+v, want the existing password failure", done)
		}
		if calls.Load() != 0 {
			t.Fatalf("model calls = %d, want 0", calls.Load())
		}
		line := logLineWith(logs, fmt.Sprintf("job %d", jobID))
		if line == "" || !strings.Contains(line, "step=pdfinfo") || !strings.Contains(line, "error=encrypted_pdf") || strings.Contains(line, "locked.pdf") {
			t.Fatalf("job log line = %q", line)
		}
	})
}

// Overlay 1: a file that failed under the old code is read again with the new
// rules from the same bytes, and the old failure is no longer listed.
func TestImportPDF_OldFailureRetriedWithNewRules(t *testing.T) {
	env := newStatementTestEnv(t)
	installBadLayerTools(t)
	var calls atomic.Int32
	reply := catalogPDFAnswer()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-vision")

	pdf := syntheticHandlerPDF(true)
	sum := sha256.Sum256(pdf)
	hash := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	oldName := "march-mortgage.pdf"
	oldCode, oldMsg := "invalid_file", "This PDF could not be read. Check that it opens in a PDF viewer and choose it again. Nothing was sent."
	oldJob := model.IngestionJob{
		UserID: env.userID, AccountID: &env.accountID, Source: "pdf", FileName: &oldName,
		Status: "failed", ErrorCode: &oldCode, ErrorMessage: &oldMsg, DispatchState: "not_sent",
		ConsentedAt: &now, ContentHash: &hash,
	}
	if err := env.g.Create(&oldJob).Error; err != nil {
		t.Fatalf("seed old failed job: %v", err)
	}

	code, jobID, status := env.postExtractJSON(t, oldName, pdf, version)
	if code != http.StatusAccepted || jobID == 0 || jobID == oldJob.ID || status != "processing" {
		t.Fatalf("retry = code %d job %d status %q, want a new job after %d", code, jobID, status, oldJob.ID)
	}
	done := env.waitJobDone(t, jobID)
	if done.Status != "extracted" || calls.Load() != 1 {
		t.Fatalf("retry job = %+v calls = %d, want extracted after one read", done, calls.Load())
	}
	failed, err := env.svc.ListFailedImports(t.Context(), env.userID, env.accountID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range failed {
		if f.ID == oldJob.ID {
			t.Fatalf("old failure is still listed after the retry succeeded: %+v", f)
		}
	}
}

// Acceptance 1, the 12/30 supplement and overlay 1: every PDF that poppler can
// open creates a job, reads the same pages and text as the original through
// real poppler, and keeps its original hash. The old rejection left no job to
// migrate.
func TestImportPDF_HeaderOffsetAcceptedAndReadsLikeOriginal(t *testing.T) {
	requireRealPopplerTools(t)
	env := newStatementTestEnv(t)
	var mu sync.Mutex
	var bodies [][]byte
	reply := offsetPDFAnswer()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-vision")

	var before int64
	if err := env.g.Model(&model.IngestionJob{}).Where("account_id = ?", env.accountID).Count(&before).Error; err != nil || before != 0 {
		t.Fatalf("jobs before upload = %d, err %v, want none", before, err)
	}
	base := syntheticHandlerPDF(false)
	prepend := func(prefix []byte) []byte {
		return append(append([]byte(nil), prefix...), base...)
	}
	samples := []struct {
		name string
		data []byte
	}{
		{"baseline", base},
		{"CRLF", prepend([]byte("\r\n"))},
		{"UTF-8 BOM", prepend([]byte{0xEF, 0xBB, 0xBF})},
		{"300 newlines", prepend(bytes.Repeat([]byte("\n"), 300))},
		{"5000 newlines", prepend(bytes.Repeat([]byte("\n"), 5000))},
		{"no PDF header", syntheticHandlerPDFWithHeader(false, "")},
		{"PostScript header", syntheticHandlerPDFWithHeader(false, "%!PS-Adobe-3.0 PDF-1.4\n")},
		{"HTTP response header", prepend([]byte("HTTP/1.1 200 OK\r\nContent-Type: application/pdf\r\nContent-Length: 1234\r\n\r\n"))},
	}
	for i, tc := range samples {
		t.Run(tc.name, func(t *testing.T) {
			data := append([]byte(nil), tc.data...)
			code, jobID, status := env.postExtractJSON(t, "statement.pdf", data, version)
			if code != http.StatusAccepted || jobID == 0 || status != "processing" {
				t.Fatalf("upload = code %d job %d status %q, want a new processing job", code, jobID, status)
			}
			done := env.waitJobDone(t, jobID)
			if done.Status != "extracted" || done.ErrorCode != nil {
				t.Fatalf("job = %+v, want extracted", done)
			}
			job := env.jobState(t, jobID)
			sum := sha256.Sum256(data)
			if job.Source != "pdf" || job.ContentHash == nil || *job.ContentHash != hex.EncodeToString(sum[:]) {
				t.Fatalf("job source=%q hash=%v, want pdf with hash of the original bytes %x", job.Source, job.ContentHash, sum)
			}
			view, err := env.svc.GetImportJob(t.Context(), env.userID, jobID)
			if err != nil || view.Preview == nil || view.Preview.Statement == nil {
				t.Fatalf("view = %+v, err %v", view, err)
			}
			st := view.Preview.Statement
			if st.PageCount != 2 || len(st.Pages) != 2 || !st.Pages[0].TextAvailable || !st.Pages[1].TextAvailable {
				t.Fatalf("pages = %+v (count %d), want two pages with readable text", st.Pages, st.PageCount)
			}
			mu.Lock()
			if len(bodies) != i+1 {
				mu.Unlock()
				t.Fatalf("model requests = %d, want %d", len(bodies), i+1)
			}
			body := append([]byte(nil), bodies[i]...)
			mu.Unlock()
			for _, text := range []string{"Example Bank", "05/15 Coffee -4.50", "Closing balance 95.50"} {
				if !bytes.Contains(body, []byte(text)) {
					t.Fatalf("model request is missing page text %q", text)
				}
			}
		})
	}
}

// Supplement 12/30 19:22: a file that is not a PDF starts a job and fails in
// local reading with the existing message, sending nothing to the model.
func TestImportPDF_NotPDFCreatesJobAndFailsWithoutModelRequest(t *testing.T) {
	requireRealPopplerTools(t)
	env := newStatementTestEnv(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-vision")
	for _, tc := range []struct {
		name, filename string
		data           []byte
	}{
		{"HTML renamed to PDF", "statement.html.pdf", []byte("<!doctype html><html><body><h1>Example Bank</h1></body></html>")},
		{"empty file", "empty.pdf", []byte{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, jobID, status := env.postExtractJSON(t, tc.filename, tc.data, version)
			if code != http.StatusAccepted || jobID == 0 || status != "processing" {
				t.Fatalf("upload = code %d job %d status %q, want a new processing job", code, jobID, status)
			}
			done := env.waitJobDone(t, jobID)
			if done.Status != "failed" || done.ErrorCode == nil || *done.ErrorCode != "invalid_file" ||
				done.ErrorMessage == nil || *done.ErrorMessage != "This PDF could not be read. Check that it opens in a PDF viewer and choose it again. Nothing was sent." ||
				done.DispatchState != "not_sent" {
				t.Fatalf("job = %+v, want the existing invalid file failure", done)
			}
			view, err := env.svc.GetImportJob(t.Context(), env.userID, jobID)
			if err != nil || view.Status != "failed" || view.Preview != nil {
				t.Fatalf("view = %+v, err %v, want a failed job without preview", view, err)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("model calls = %d, want 0", calls.Load())
	}
	var txns int64
	if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&txns).Error; err != nil || txns != 0 {
		t.Fatalf("ledger rows = %d, err %v, want none", txns, err)
	}
}

// Overlay 2: choosing several files sends each one to the same import route.
// A prefixed PDF in that batch is accepted like it is when chosen alone.
func TestImportPDF_PrefixedFileInMultiFileBatchUsesSameRule(t *testing.T) {
	env := newStatementTestEnv(t)
	installBadLayerTools(t)
	reply := catalogPDFAnswer()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-vision")
	pdf := syntheticHandlerPDF(true)
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"first.pdf", pdf},
		{"bom-in-batch.pdf", append([]byte{0xEF, 0xBB, 0xBF}, pdf...)},
		{"crlf-in-batch.pdf", append([]byte("\r\n"), pdf...)},
		{"http-in-batch.pdf", append([]byte("HTTP/1.1 200 OK\r\nContent-Type: application/pdf\r\n\r\n"), pdf...)},
	} {
		req := statementfile.Multipart(t, fmt.Sprintf("/api/v1/imports?account_id=%d", env.accountID), file.name, file.data, map[string]string{
			"consent": "true", "config_version": version,
		})
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		var resp struct {
			Data struct {
				ID     int64  `json:"id"`
				Status string `json:"status"`
			} `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if rec.Code != http.StatusAccepted || resp.Data.ID == 0 || resp.Data.Status != "processing" {
			t.Fatalf("%s upload = %d %s, want a new processing job", file.name, rec.Code, rec.Body.String())
		}
		if done := env.waitJobDone(t, resp.Data.ID); done.Status != "extracted" {
			t.Fatalf("%s job = %+v, want extracted", file.name, done)
		}
	}
}
