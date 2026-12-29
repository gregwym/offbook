package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

const (
	wantUserAgent     = "offbook/1.0"
	wantSessionHeader = "x-opencode-session"
)

type recordedRequest struct {
	userAgent        string
	session          string
	authorization    string
	apiKey           string
	anthropicVersion string
}

type requestRecorder struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

func (r *requestRecorder) add(req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, recordedRequest{
		userAgent:        req.Header.Get("User-Agent"),
		session:          req.Header.Get(wantSessionHeader),
		authorization:    req.Header.Get("Authorization"),
		apiKey:           req.Header.Get("x-api-key"),
		anthropicVersion: req.Header.Get("anthropic-version"),
	})
}

func (r *requestRecorder) all() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedRequest(nil), r.reqs...)
}

func writeCategorizerReply(w http.ResponseWriter, provider string) {
	const content = `{"verdicts":[]}`
	switch provider {
	case "claude":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"stop_reason": "end_turn",
			"content":     []map[string]any{{"type": "text", "text": content}},
		})
	case "ollama":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": ollamaMessage{Role: "assistant", Content: content},
			"done":    true, "done_reason": "stop",
		})
	default:
		writeOpenAIReply(w, "stop", content)
	}
}

func assertOffbookUserAgent(t *testing.T, got string) {
	t.Helper()
	if got != wantUserAgent {
		t.Errorf("User-Agent = %q, want %q", got, wantUserAgent)
	}
	if strings.Contains(strings.ToLower(got), "go-http-client") {
		t.Errorf("User-Agent = %q, must not be the Go client default", got)
	}
}

func assertOffbookSession(t *testing.T, got string) {
	t.Helper()
	if got == "" {
		t.Fatal("x-opencode-session is empty")
	}
	for _, secret := range []string{"Whole Foods", "sk-test", "official-key", "fixture"} {
		if strings.Contains(got, secret) {
			t.Errorf("x-opencode-session %q contains private or account data %q", got, secret)
		}
	}
}

func TestCategorizerSendsOffbookHeaders(t *testing.T) {
	for _, provider := range []string{"openai", "claude", "ollama"} {
		t.Run(provider, func(t *testing.T) {
			var rec requestRecorder
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.add(r)
				writeCategorizerReply(w, provider)
			}))
			defer srv.Close()
			cat, err := NewPatternCategorizer(&service.ResolvedProvider{
				Since: new(time.Now()), Provider: provider, Model: "demo", Token: "fixture", Endpoint: srv.URL,
			})
			if err != nil {
				t.Fatal(err)
			}
			candidates := []categorization.Candidate{{Ref: 0, MerchantName: strp("Whole Foods"), AmountSign: categorization.AmountSignDebit}}
			for range 2 {
				if _, err := cat.Categorize(context.Background(), candidates, nil); err != nil {
					t.Fatalf("Categorize: %v", err)
				}
			}
			reqs := rec.all()
			if len(reqs) != 2 {
				t.Fatalf("requests = %d, want 2", len(reqs))
			}
			for _, got := range reqs {
				assertOffbookUserAgent(t, got.userAgent)
				switch provider {
				case "openai":
					if got.authorization != "Bearer fixture" {
						t.Errorf("Authorization = %q, want bearer", got.authorization)
					}
					assertOffbookSession(t, got.session)
				case "claude":
					if got.apiKey != "fixture" || got.anthropicVersion != anthropicVersion {
						t.Errorf("claude auth headers = %q / %q", got.apiKey, got.anthropicVersion)
					}
					assertOffbookSession(t, got.session)
				case "ollama":
					if got.authorization != "" || got.apiKey != "" {
						t.Errorf("ollama auth headers = %q / %q, want none", got.authorization, got.apiKey)
					}
				}
			}
			if provider != "ollama" && reqs[0].session == reqs[1].session {
				t.Errorf("independent calls shared x-opencode-session %q", reqs[0].session)
			}
		})
	}
}

func TestCategorizationJobSharesSessionAcrossBatches(t *testing.T) {
	for _, provider := range []string{"openai", "claude"} {
		t.Run(provider, func(t *testing.T) {
			var rec requestRecorder
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.add(r)
				writeCategorizerReply(w, provider)
			}))
			defer srv.Close()
			cat, err := NewPatternCategorizer(&service.ResolvedProvider{
				Since: new(time.Now()), Provider: provider, Model: "demo", Token: "fixture", Endpoint: srv.URL,
			})
			if err != nil {
				t.Fatal(err)
			}
			candidates := []categorization.Candidate{{Ref: 0, MerchantName: strp("Whole Foods"), AmountSign: categorization.AmountSignDebit}}
			for _, ctx := range []context.Context{
				categorization.WithAnalysisBatch(context.Background(), categorization.AnalysisBatchInfo{JobID: 4242, Sequence: 1}),
				categorization.WithAnalysisBatch(context.Background(), categorization.AnalysisBatchInfo{JobID: 4242, Sequence: 2}),
				categorization.WithAnalysisBatch(context.Background(), categorization.AnalysisBatchInfo{JobID: 4243, Sequence: 1}),
				context.Background(),
			} {
				if _, err := cat.Categorize(ctx, candidates, nil); err != nil {
					t.Fatalf("Categorize: %v", err)
				}
			}
			reqs := rec.all()
			if len(reqs) != 4 {
				t.Fatalf("requests = %d, want 4", len(reqs))
			}
			for _, got := range reqs {
				assertOffbookUserAgent(t, got.userAgent)
				assertOffbookSession(t, got.session)
			}
			if reqs[0].session != reqs[1].session {
				t.Errorf("batches of one job used sessions %q and %q", reqs[0].session, reqs[1].session)
			}
			if reqs[0].session == reqs[2].session {
				t.Errorf("different jobs shared session %q", reqs[0].session)
			}
			if reqs[3].session == reqs[0].session || reqs[3].session == reqs[2].session {
				t.Errorf("one-off call reused job session %q", reqs[3].session)
			}
		})
	}
}

func TestDocumentExtractorsSendOffbookHeaders(t *testing.T) {
	doc := ingestion.Document{Filename: "synthetic.png", MIME: "image/png", Data: []byte("synthetic-image")}
	for _, provider := range []string{"openai", "claude", "ollama"} {
		t.Run(provider, func(t *testing.T) {
			var rec requestRecorder
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.add(r)
				switch provider {
				case "claude":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"stop_reason": "end_turn",
						"content":     []map[string]any{{"type": "text", "text": syntheticExtractionJSON}},
					})
				case "ollama":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"message": ollamaMessage{Role: "assistant", Content: syntheticExtractionJSON},
						"done":    true, "done_reason": "stop",
					})
				default:
					writeOpenAIReply(w, "stop", syntheticExtractionJSON)
				}
			}))
			defer srv.Close()
			var ex ingestion.Extractor
			switch provider {
			case "openai":
				ex = reader(NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Token: "official-key", Endpoint: srv.URL + "/v1", Model: "gpt-6-luna"}))
			case "claude":
				var err error
				if ex, err = NewDocumentExtractor(&service.ResolvedProvider{Provider: "claude", Token: "sk-test", Endpoint: srv.URL}); err != nil {
					t.Fatal(err)
				}
			case "ollama":
				ex = reader(NewDocumentExtractor(&service.ResolvedProvider{Provider: "ollama", Endpoint: srv.URL, Model: "qwen3"}))
			}
			for range 2 {
				ext, err := ex.Extract(context.Background(), doc)
				if err != nil || len(ext.Rows) != 1 {
					t.Fatalf("Extract = %+v, %v", ext, err)
				}
			}
			reqs := rec.all()
			if len(reqs) != 2 {
				t.Fatalf("requests = %d, want 2", len(reqs))
			}
			for _, got := range reqs {
				assertOffbookUserAgent(t, got.userAgent)
				switch provider {
				case "openai":
					if got.authorization != "Bearer official-key" {
						t.Errorf("Authorization = %q, want bearer", got.authorization)
					}
					assertOffbookSession(t, got.session)
				case "claude":
					if got.apiKey != "sk-test" || got.anthropicVersion != anthropicVersion {
						t.Errorf("claude auth headers = %q / %q", got.apiKey, got.anthropicVersion)
					}
					assertOffbookSession(t, got.session)
				case "ollama":
					if got.authorization != "" || got.apiKey != "" {
						t.Errorf("ollama auth headers = %q / %q, want none", got.authorization, got.apiKey)
					}
				}
			}
			if provider != "ollama" && reqs[0].session == reqs[1].session {
				t.Errorf("two independent extractions shared x-opencode-session %q", reqs[0].session)
			}
		})
	}
}

func TestStatementExtractionSharesSessionAcrossPartsRetriesAndReview(t *testing.T) {
	for _, provider := range []string{"openai", "claude"} {
		t.Run(provider, func(t *testing.T) {
			waits := retryWaits
			retryWaits = []time.Duration{time.Millisecond, time.Millisecond}
			t.Cleanup(func() { retryWaits = waits })

			server := &partServer{pages: 5, rows: 8, fits: 16, closing: "960.00", busy: 2, claude: provider == "claude"}
			srv := httptest.NewServer(server)
			defer srv.Close()
			extract := func() *ingestion.Extraction {
				var ex ingestion.Extractor
				if provider == "claude" {
					var err error
					if ex, err = NewDocumentExtractor(&service.ResolvedProvider{Provider: "claude", Token: "sk-test", Endpoint: srv.URL}); err != nil {
						t.Fatal(err)
					}
				} else {
					ex = reader(NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Token: "official-key", Endpoint: srv.URL, Model: "synthetic"}))
				}
				ext, err := ex.Extract(context.Background(), longStatement(5, 8))
				if err != nil {
					t.Fatalf("Extract: %v", err)
				}
				return ext
			}

			first := extract()
			if len(first.Rows) != 40 {
				t.Fatalf("rows = %d, want 40", len(first.Rows))
			}
			firstReqs := server.recorded()
			if len(firstReqs) < 6 {
				t.Fatalf("requests = %d, want multipart, bisect, retries and review", len(firstReqs))
			}
			for _, got := range firstReqs {
				assertOffbookUserAgent(t, got.userAgent)
				assertOffbookSession(t, got.session)
				if got.session != firstReqs[0].session {
					t.Errorf("one extraction used sessions %q and %q", firstReqs[0].session, got.session)
				}
			}

			if ext := extract(); len(ext.Rows) != 40 {
				t.Fatalf("second extract rows = %d, want 40", len(ext.Rows))
			}
			all := server.recorded()
			if len(all) <= len(firstReqs) {
				t.Fatalf("second extraction sent no requests")
			}
			secondReqs := all[len(firstReqs):]
			for _, got := range secondReqs {
				assertOffbookUserAgent(t, got.userAgent)
				assertOffbookSession(t, got.session)
				if got.session != secondReqs[0].session {
					t.Errorf("second extraction used sessions %q and %q", secondReqs[0].session, got.session)
				}
			}
			if secondReqs[0].session == firstReqs[0].session {
				t.Errorf("two independent extractions shared x-opencode-session %q", firstReqs[0].session)
			}
		})
	}
}

func TestModelCatalogSendsOffbookUserAgent(t *testing.T) {
	for _, protocol := range []string{"openai", "claude", "ollama"} {
		t.Run(protocol, func(t *testing.T) {
			var rec requestRecorder
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.add(r)
				switch {
				case protocol == "ollama" && r.URL.Path == "/api/tags":
					_, _ = io.WriteString(w, `{"models":[{"name":"local"}]}`)
				case protocol == "ollama" && r.URL.Path == "/api/show":
					_, _ = io.WriteString(w, `{"capabilities":[]}`)
				default:
					_, _ = io.WriteString(w, `{"data":[{"id":"demo"}]}`)
				}
			}))
			defer srv.Close()
			endpoint := srv.URL
			if protocol == "claude" {
				endpoint = srv.URL + "/v1/messages"
			}
			conn := Connection{Protocol: protocol, Endpoint: endpoint, Token: "fixture"}
			if _, err := conn.ModelCatalog(context.Background()); err != nil {
				t.Fatalf("ModelCatalog: %v", err)
			}
			reqs := rec.all()
			if len(reqs) == 0 {
				t.Fatal("no model catalog requests recorded")
			}
			for _, got := range reqs {
				assertOffbookUserAgent(t, got.userAgent)
			}
			switch protocol {
			case "openai":
				if reqs[0].authorization != "Bearer fixture" {
					t.Errorf("Authorization = %q", reqs[0].authorization)
				}
			case "claude":
				if reqs[0].apiKey != "fixture" || reqs[0].anthropicVersion != anthropicVersion {
					t.Errorf("claude auth headers = %q / %q", reqs[0].apiKey, reqs[0].anthropicVersion)
				}
			case "ollama":
				if len(reqs) != 2 {
					t.Errorf("ollama model catalog requests = %d, want tags and show", len(reqs))
				}
				for _, got := range reqs {
					if got.authorization != "" || got.apiKey != "" {
						t.Errorf("ollama sent auth headers %q / %q", got.authorization, got.apiKey)
					}
				}
			}
		})
	}
}
