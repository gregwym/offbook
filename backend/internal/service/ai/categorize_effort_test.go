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
		{"luna xhigh", "openai", "gpt-6-luna", "xhigh", map[string]any{"reasoning_effort": "xhigh"}, nil, 32768},
		{"sol max", "openai", "gpt-6.2-sol", "max", map[string]any{"reasoning_effort": "max"}, nil, 65536},
		{"luna without depth", "openai", "gpt-6-luna", "", nil, []string{"reasoning_effort"}, 2048},
		{"haiku none", "claude", "claude-haiku-5-5", "none", map[string]any{"thinking": map[string]any{"type": "disabled"}, "output_config": map[string]any{"effort": "low"}}, nil, 2048},
		{"haiku medium", "claude", "claude-haiku-5-5", "medium", map[string]any{"thinking": map[string]any{"type": "adaptive"}, "output_config": map[string]any{"effort": "medium"}}, nil, 8192},
		{"haiku max", "claude", "claude-haiku-5-5", "max", map[string]any{"thinking": map[string]any{"type": "adaptive"}, "output_config": map[string]any{"effort": "max"}}, nil, 65536},
		{"haiku without depth", "claude", "claude-haiku-5-5", "", nil, []string{"thinking", "output_config"}, 2048},
		{"ollama named level", "ollama", "gpt-oss", "high", map[string]any{"think": "high"}, nil, 16384},
		{"ollama boolean on", "ollama", "qwen3", "bool:true", map[string]any{"think": true}, nil, 65536},
		{"ollama boolean off", "ollama", "qwen3", "bool:false", map[string]any{"think": false}, nil, 2048},
		{"ollama without depth", "ollama", "qwen3", "", nil, []string{"think"}, 2048},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Error(err)
				}
				verdicts := `{"verdicts":[]}`
				switch tc.provider {
				case "claude":
					writeExtractText(t, w, verdicts)
				case "ollama":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"message": ollamaMessage{Role: "assistant", Content: verdicts},
						"done":    true, "done_reason": "stop",
					})
				default:
					_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": openAIMessage{Role: "assistant", Content: verdicts}}}})
				}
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
			if tc.provider == "ollama" {
				options, _ := body["options"].(map[string]any)
				if options == nil || options["num_predict"] != tc.maxTokens {
					t.Errorf("options = %v, want num_predict %v", body["options"], tc.maxTokens)
				}
				return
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
