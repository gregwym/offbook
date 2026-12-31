package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func TestOpenAIPDFInput(t *testing.T) {
	var calls atomic.Int32
	var got map[string]any
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		if r.Header.Get("Authorization") != "Bearer official-key" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		reply := map[string]any{
			"choices": []any{map[string]any{
				"finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": `{
					"statement":{"institution":"Example Bank","account_type":"checking","account_last4":"1234","currency":"USD","period_start":"2026-05-01","period_end":"2026-05-31","page_count":1},
					"pages":[{"page":1,"kind":"transactions","rows_count":1,"complete":true}],
					"rows":[{"date":"2026-05-15","amount":"-4.50","description":"Coffee","confidence":0.95,"page":1,"source_text":"05/15 Coffee -4.50","source_locator":"p1:line 3"}],
					"summary":{"opening":"100.00","net":"-4.50","closing":"95.50"},
					"doc_totals":["-4.50"],"closing_balance":"95.50","statement_date":"2026-05-31"
				}`},
			}},
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()

	pdf := []byte("%PDF-1.4 synthetic bytes")
	ex := reader(NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Token: "official-key", Endpoint: srv.URL + "/v1", Model: "gpt-6-luna", Effort: "high"}))
	doc := ingestion.Document{
		Filename: "private-bank-name.pdf", MIME: "application/pdf", Data: pdf,
		PDF:        &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{Number: 1, Text: "05/15 Coffee -4.50 Balance 95.50"}}},
		TargetHost: "api.openai.com", Model: "gpt-6-luna", Effort: "high",
	}
	ext, err := ex.Extract(context.Background(), doc)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if calls.Load() != 1 || gotPath != "/v1/chat/completions" {
		t.Fatalf("calls=%d path=%q", calls.Load(), gotPath)
	}
	if got["model"] != "gpt-6-luna" || got["reasoning_effort"] != "high" || got["stream"] != false {
		t.Fatalf("request fields = %#v", got)
	}
	msgs, _ := got["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %#v", got["messages"])
	}
	userMsg, _ := msgs[1].(map[string]any)
	parts, _ := userMsg["content"].([]any)
	var file map[string]any
	images := 0
	for _, raw := range parts {
		p, _ := raw.(map[string]any)
		if p["type"] == "image_url" {
			images++
		}
		if p["type"] == "file" {
			file, _ = p["file"].(map[string]any)
		}
	}
	if images != 0 || file == nil || file["filename"] != "statement.pdf" {
		t.Fatalf("content parts = %#v", parts)
	}
	wantData := "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(pdf)
	if file["file_data"] != wantData {
		t.Fatalf("file_data does not preserve original PDF bytes")
	}
	rawRequest, _ := json.Marshal(got)
	if strings.Contains(string(rawRequest), "private-bank-name.pdf") || strings.Contains(string(rawRequest), "/files") {
		t.Fatalf("request leaked original filename or used Files API: %s", rawRequest)
	}
	if len(ext.Rows) != 1 || ext.Statement == nil || !ext.Rows[0].Valid() || ext.Rows[0].Page != 1 {
		t.Fatalf("extraction = %+v", ext)
	}

	// A rejected response is returned once and never retried.
	calls.Store(0)
	reject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"echo official-key"}`)
	}))
	defer reject.Close()
	_, err = reader(NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Token: "official-key", Endpoint: reject.URL + "/v1", Model: "gpt-6-luna"})).Extract(context.Background(), doc)
	if err != ErrRejected || calls.Load() != 1 || strings.Contains(err.Error(), "official-key") {
		t.Fatalf("reject err=%v calls=%d", err, calls.Load())
	}
}

// Acceptance 3: a direct-PDF provider gets the uploaded bytes exactly as they
// were chosen, including any extra bytes before the PDF header, and the
// document keeps its original bytes after extraction.
func TestNativePDFForwardingPreservesLeadingBytes(t *testing.T) {
	original := []byte("\r\n%PDF-1.4 synthetic prefixed bytes")
	answer := `{"rows":[{"date":"2026-05-15","amount":"-4.50","description":"Coffee","confidence":0.95}]}`
	t.Run("openai", func(t *testing.T) {
		var got map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &got)
			reply := map[string]any{"choices": []any{map[string]any{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": answer},
			}}}
			_ = json.NewEncoder(w).Encode(reply)
		}))
		defer srv.Close()
		doc := ingestion.Document{Filename: "stmt.pdf", MIME: "application/pdf", Data: append([]byte(nil), original...)}
		ex := reader(NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Token: "official-key", Endpoint: srv.URL + "/v1", Model: "gpt-6-luna"}))
		if _, err := ex.Extract(context.Background(), doc); err != nil {
			t.Fatalf("Extract: %v", err)
		}
		msgs, _ := got["messages"].([]any)
		userMsg, _ := msgs[1].(map[string]any)
		parts, _ := userMsg["content"].([]any)
		file, _ := parts[0].(map[string]any)["file"].(map[string]any)
		data, _ := file["file_data"].(string)
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(data, "data:application/pdf;base64,"))
		if err != nil || !bytes.Equal(raw, original) {
			t.Fatalf("sent PDF = %q (err %v), want original bytes %q", raw, err, original)
		}
		if !bytes.Equal(doc.Data, original) {
			t.Fatalf("Extract changed the document bytes")
		}
	})
	t.Run("claude", func(t *testing.T) {
		var gotReq claudeRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &gotReq)
			writeExtractText(t, w, answer)
		}))
		defer srv.Close()
		doc := ingestion.Document{Filename: "stmt.pdf", MIME: "application/pdf", Data: append([]byte(nil), original...)}
		ex, err := NewDocumentExtractor(&service.ResolvedProvider{Provider: "claude", Token: "sk-test", Endpoint: srv.URL})
		if err != nil {
			t.Fatalf("NewDocumentExtractor: %v", err)
		}
		if _, err := ex.Extract(context.Background(), doc); err != nil {
			t.Fatalf("Extract: %v", err)
		}
		if len(gotReq.Messages) != 1 || len(gotReq.Messages[0].Content) == 0 || gotReq.Messages[0].Content[0].Source == nil {
			t.Fatalf("request = %+v, want a document block", gotReq)
		}
		raw, err := base64.StdEncoding.DecodeString(gotReq.Messages[0].Content[0].Source.Data)
		if err != nil || !bytes.Equal(raw, original) {
			t.Fatalf("sent PDF = %q (err %v), want original bytes %q", raw, err, original)
		}
		if !bytes.Equal(doc.Data, original) {
			t.Fatalf("Extract changed the document bytes")
		}
	})
}

func hasIssue(ext *ingestion.Extraction, code string) bool {
	return slices.ContainsFunc(ext.Statement.Issues, func(i ingestion.StatementIssue) bool { return i.Code == code })
}

func TestStatementEvidence(t *testing.T) {
	doc := ingestion.Document{
		MIME: "application/pdf", PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{
			{Number: 1, Text: "05/15 Coffee -4.50\n05/15 Coffee -4.50", Lines: []ingestion.PDFLine{
				{Text: "05/15 Coffee -4.50"}, {Text: "05/15 Coffee -4.50"},
			}},
			{Number: 2, Text: "Closing balance 95.50", Lines: []ingestion.PDFLine{{Text: "Closing balance 95.50"}}},
		}},
	}
	parsed := &documentExtraction{
		Statement: documentStatement{Institution: "Example Bank", AccountLastFour: "1234", Currency: "USD", PageCount: 2},
		Pages: []documentPage{
			{Page: 1, Kind: "transactions", Rows: 2, Complete: true},
			{Page: 2, Kind: "summary", Complete: true},
		},
		Rows: []extractedRow{
			{Date: "2026-05-15", Amount: "-4.50", Description: "Coffee", Confidence: 0.95, Page: 1, SourceText: "05/15 Coffee -4.50"},
			{Date: "2026-05-15", Amount: "-4.50", Description: "Coffee", Confidence: 0.95, Page: 1, SourceText: "05/15 Coffee -4.50"},
		},
		Summary: documentSummary{Opening: "104.50", Net: "-9.00", Closing: "95.50"},
	}
	ext, err := buildExtraction(parsed, "pdf", doc, "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	if len(ext.Rows) != 2 || ext.Rows[0].Page != 1 || ext.Rows[1].Amount.String() != "-4.5" || ext.Statement == nil {
		t.Fatalf("same-day same-amount evidence was collapsed: %+v", ext.Rows)
	}
	if len(ext.Statement.Issues) != 0 {
		t.Fatalf("complete evidence has notices: %+v", ext.Statement.Issues)
	}

	// Missing page, missing row page, a source mismatch and an unbalanced
	// summary are each reported.
	bad := *parsed
	bad.Pages = []documentPage{{Page: 1, Kind: "transactions", Complete: false}}
	bad.Rows = []extractedRow{{Date: "2026-05-15", Amount: "-99.99", Description: "Unknown", Confidence: 0.9, Page: 3}}
	bad.Summary.Closing = "1.00"
	partial, err := buildExtraction(&bad, "pdf", doc, "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"page_missing", "incomplete", "missing_source_page", "unbalanced"} {
		if !hasIssue(partial, want) {
			t.Errorf("missing notice %q in %+v", want, partial.Statement.Issues)
		}
	}

	// One fictional deposit statement page with two coordinate lines. The
	// correct extraction passes; a swapped merchant, flipped signs, or a
	// declared row omitted from the result are all reported. Missing rows are also caught by arithmetic
	// without any doc_totals and without a row-count mismatch.
	acceptanceDoc := ingestion.Document{
		MIME: "application/pdf",
		PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{
			Number: 1, Width: 612, Height: 792,
			Text: "05/15 Coffee -4.50\n05/16 Books -12.00",
			Lines: []ingestion.PDFLine{
				{Y: 100, Text: "05/15 Coffee -4.50"},
				{Y: 120, Text: "05/16 Books -12.00"},
			},
		}}},
	}
	mkAcceptance := func() *documentExtraction {
		return &documentExtraction{
			Statement: documentStatement{
				Institution: "Example Bank", AccountType: "checking", AccountLastFour: "1234",
				Currency: "USD", PageCount: 1, PeriodStart: "2026-05-01", PeriodEnd: "2026-05-31",
			},
			Pages: []documentPage{{Page: 1, Kind: "transactions", Rows: 2, Complete: true}},
			Rows: []extractedRow{
				{Date: "2026-05-15", Amount: "-4.50", Description: "Coffee", Confidence: 0.98, Page: 1, SourceText: "05/15 Coffee -4.50"},
				{Date: "2026-05-16", Amount: "-12.00", Description: "Books", Confidence: 0.98, Page: 1, SourceText: "05/16 Books -12.00"},
			},
			Summary:   documentSummary{Opening: "100.00", Net: "-16.50", Closing: "83.50"},
			DocTotals: []string{"-16.50"},
		}
	}
	good, err := buildExtraction(mkAcceptance(), "pdf", acceptanceDoc, "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	if len(good.Statement.Issues) != 0 {
		t.Fatalf("correct acceptance fixture has issues: %+v", good.Statement.Issues)
	}

	swapped := mkAcceptance()
	swapped.Rows[0].Description, swapped.Rows[1].Description = "Books", "Coffee"
	if got, _ := buildExtraction(swapped, "pdf", acceptanceDoc, "native_pdf"); len(got.Statement.Issues) == 0 {
		t.Fatalf("swapped merchants were not reported: %+v", got.Statement.Issues)
	}

	flipped := mkAcceptance()
	flipped.Rows[0].Amount, flipped.Rows[1].Amount = "4.50", "12.00"
	if got, _ := buildExtraction(flipped, "pdf", acceptanceDoc, "native_pdf"); len(got.Statement.Issues) == 0 {
		t.Fatalf("flipped signs were not reported: %+v", got.Statement.Issues)
	}

	omitted := mkAcceptance()
	omitted.Rows = omitted.Rows[:1]
	if got, _ := buildExtraction(omitted, "pdf", acceptanceDoc, "native_pdf"); len(got.Statement.Issues) == 0 {
		t.Fatalf("omitted row was not reported: %+v", got.Statement.Issues)
	}

	noTotals := mkAcceptance()
	noTotals.Pages[0].Rows = 1
	noTotals.Rows = noTotals.Rows[:1]
	noTotals.DocTotals = nil
	missing, err := buildExtraction(noTotals, "pdf", acceptanceDoc, "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	if !hasIssue(missing, "unbalanced") {
		t.Fatalf("missing row without doc_totals did not trip arithmetic: %+v", missing.Statement.Issues)
	}

	// Same-day same-amount rows on distinct lines remain valid, while an
	// unsigned source amount is reported once as unverified.
	sameDay := ingestion.Document{
		MIME: "application/pdf",
		PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{
			Number: 1, Text: "05/15 Coffee -4.50\n05/15 Coffee -4.50",
			Lines: []ingestion.PDFLine{{Text: "05/15 Coffee -4.50"}, {Text: "05/15 Coffee -4.50"}},
		}}},
	}
	sameParsed := mkAcceptance()
	sameParsed.Pages[0].Rows = 2
	sameParsed.Rows = []extractedRow{
		{Date: "2026-05-15", Amount: "-4.50", Description: "Coffee", Confidence: 0.98, Page: 1},
		{Date: "2026-05-15", Amount: "-4.50", Description: "Coffee", Confidence: 0.98, Page: 1},
	}
	sameParsed.Summary = documentSummary{Opening: "100.00", Net: "-9.00", Closing: "91.00"}
	sameParsed.DocTotals = nil
	same, _ := buildExtraction(sameParsed, "pdf", sameDay, "native_pdf")
	if hasIssue(same, "unbalanced") || len(same.Rows) != 2 {
		t.Fatalf("same-day same-amount lines were rejected: %+v", same.Statement.Issues)
	}
	unsigned := ingestion.Document{
		MIME: "application/pdf",
		PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{
			Number: 1, Text: "05/15 Coffee 4.50",
			Lines: []ingestion.PDFLine{{Text: "05/15 Coffee 4.50"}},
		}}},
	}
	unsignedParsed := mkAcceptance()
	unsignedParsed.Pages[0].Rows = 1
	unsignedParsed.Rows = unsignedParsed.Rows[:1]
	unsignedParsed.Summary = documentSummary{Opening: "100.00", Net: "-4.50", Closing: "95.50"}
	unsignedParsed.DocTotals = nil
	unverified, _ := buildExtraction(unsignedParsed, "pdf", unsigned, "native_pdf")
	if len(unverified.Statement.Issues) != 1 || !hasIssue(unverified, "source_unverified") {
		t.Fatalf("unsigned source amount should be one unverified notice: %+v", unverified.Statement.Issues)
	}
}
