package ai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// TestCategorizeThinkingDepthRequest locks the provider parameters each
// thinking depth sends (#954). A model outside the capability table gets no
// thinking field at all.
func TestCategorizeThinkingDepthRequest(t *testing.T) {
	for _, tc := range []struct {
		name, provider, model, effort string
		want                          map[string]any
		absent                        []string
		maxTokens                     float64
	}{
		{"luna none", "openai", "gpt-6-luna", "none", map[string]any{"reasoning_effort": "none"}, nil, 2048},
		{"luna high", "openai", "gpt-6-luna", "high", map[string]any{"reasoning_effort": "high"}, nil, 16384},
		{"unknown openai", "openai", "selected", "high", nil, []string{"reasoning_effort"}, 2048},
		{"luna without depth", "openai", "gpt-6-luna", "", nil, []string{"reasoning_effort"}, 2048},
		{"haiku none", "claude", "claude-haiku-5-5", "none", map[string]any{"thinking": map[string]any{"type": "disabled"}, "output_config": map[string]any{"effort": "low"}}, nil, 2048},
		{"haiku medium", "claude", "claude-haiku-5-5", "medium", map[string]any{"thinking": map[string]any{"type": "adaptive"}, "output_config": map[string]any{"effort": "medium"}}, nil, 8192},
		{"unknown claude", "claude", "claude-sonnet-5-5", "none", nil, []string{"thinking", "output_config"}, 2048},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Error(err)
				}
				verdicts := `{"verdicts":[]}`
				if tc.provider == "claude" {
					writeExtractText(t, w, verdicts)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": openAIMessage{Role: "assistant", Content: verdicts}}}})
			}))
			defer srv.Close()
			cat, err := NewPatternCategorizer(&service.ResolvedProvider{Since: new(time.Now()), Provider: tc.provider, Model: tc.model, Effort: tc.effort, Token: "fixture", Endpoint: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cat.Categorize(t.Context(), []categorization.Candidate{{MerchantName: new("Cafe"), Count: 1, AmountSign: "debit"}}, []categorization.CategoryOption{{ID: 1, Slug: "food"}}); err != nil {
				t.Fatal(err)
			}
			for k, v := range tc.want {
				got, _ := json.Marshal(body[k])
				want, _ := json.Marshal(v)
				if string(got) != string(want) {
					t.Errorf("%s = %s, want %s", k, got, want)
				}
			}
			for _, k := range tc.absent {
				if _, ok := body[k]; ok {
					t.Errorf("unexpected %s = %v", k, body[k])
				}
			}
			key := "max_tokens"
			if tc.provider == "openai" {
				key = "max_completion_tokens"
			}
			if body[key] != tc.maxTokens {
				t.Errorf("%s = %v, want %v", key, body[key], tc.maxTokens)
			}
		})
	}
}

// The re-analysis estimate counts the fixed instructions per call.
func TestEstimatedPromptTokensCoverSystemPrompt(t *testing.T) {
	if got := len(categorizeSystemPrompt) / 4; got > categorization.EstimatedPromptTokens {
		t.Fatalf("system prompt is about %d tokens, estimate assumes %d", got, categorization.EstimatedPromptTokens)
	}
}
