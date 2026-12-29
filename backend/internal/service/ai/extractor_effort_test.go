package ai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

const syntheticExtractionJSON = `{"statement":{"institution":"Example Bank","account_type":"checking","account_last4":"1234","currency":"USD","page_count":1},"pages":[{"page":1,"kind":"transactions","rows_count":1,"complete":true}],"rows":[{"date":"2026-05-15","amount":"-4.50","description":"Coffee","confidence":0.95,"page":1,"source_text":"Coffee -4.50","source_locator":"p1:line 1"}],"summary":{"opening":"100.00","net":"-4.50","closing":"95.50"},"doc_totals":["-4.50"],"closing_balance":"95.50","statement_date":"2026-05-31"}`

// TestDocumentExtractorEffortSerialization checks the document factory and
// real serialized extraction requests for Claude and Ollama levels.
func TestDocumentExtractorEffortSerialization(t *testing.T) {
	for _, tc := range []struct {
		name, provider, model, effort string
		check                         func(*testing.T, map[string]any)
	}{
		{
			name: "claude xhigh", provider: "claude", model: "claude-future", effort: "xhigh",
			check: func(t *testing.T, body map[string]any) {
				if body["model"] != "claude-future" || body["max_tokens"] != float64(65536) {
					t.Fatalf("body = %#v", body)
				}
				thinking, _ := body["thinking"].(map[string]any)
				output, _ := body["output_config"].(map[string]any)
				if thinking["type"] != "adaptive" || output["effort"] != "xhigh" {
					t.Fatalf("thinking=%v output_config=%v", body["thinking"], body["output_config"])
				}
			},
		},
		{
			name: "ollama boolean on", provider: "ollama", model: "qwen3", effort: "bool:true",
			check: func(t *testing.T, body map[string]any) {
				if body["model"] != "qwen3" {
					t.Fatalf("model = %#v", body["model"])
				}
				if got, ok := body["think"].(bool); !ok || !got {
					t.Fatalf("think = %#v, want true bool", body["think"])
				}
				opts, _ := body["options"].(map[string]any)
				if opts["num_predict"] != float64(65536) {
					t.Fatalf("options = %#v", opts)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Error(err)
				}
				if tc.provider == "claude" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"stop_reason": "end_turn",
						"content":     []map[string]any{{"type": "text", "text": syntheticExtractionJSON}},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"message": ollamaMessage{Role: "assistant", Content: syntheticExtractionJSON},
					"done":    true, "done_reason": "stop",
				})
			}))
			defer srv.Close()
			ex, err := NewDocumentExtractor(&service.ResolvedProvider{
				Provider: tc.provider, Model: tc.model, Effort: tc.effort, Endpoint: srv.URL, Token: "fixture",
			})
			if err != nil {
				t.Fatal(err)
			}
			doc := ingestion.Document{Filename: "synthetic.png", MIME: "image/png", Data: []byte("synthetic-image"), Effort: tc.effort}
			ext, err := ex.Extract(t.Context(), doc)
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if ext == nil || len(ext.Rows) != 1 || ext.Statement == nil || ext.Statement.Effort != tc.effort {
				t.Fatalf("extraction = %+v", ext)
			}
			tc.check(t, body)
		})
	}
}

// reader is a document reader that must exist.
func reader(ex ingestion.Extractor, err error) ingestion.Extractor {
	if err != nil {
		panic(err)
	}
	return ex
}
