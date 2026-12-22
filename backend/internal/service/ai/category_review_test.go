package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func TestCategoryReviewProviderRoundtrip(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "demo" || len(req.Messages) != 2 || req.Messages[0].Role != "system" || req.Messages[1].Role != "user" {
			t.Error("unexpected summary request shape")
			return
		}
		gotBody = req.Messages[1].Content
		content := `{"suggestions":[{"action":"rename","category_slug":"coffee","new_name":"Cafes","reason":"Most examples are cafes.","confidence":0.9},{"action":"merge","category_slug":"snacks","target_slug":"coffee","reason":"Snacks fit coffee.","confidence":0.8},{"action":"delete","category_slug":"snacks","reason":"Unused.","confidence":0.9},{"action":"rename","category_slug":"snacks","reason":"","confidence":0.9},{"action":"rename","category_slug":"snacks","reason":"Sure.","confidence":2},{"action":"move","category_slug":"treats","new_parent_slug":"dining","reason":"Treats belong with dining.","confidence":0.85}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": content}}}})
	}))
	defer srv.Close()
	cat, err := NewPatternCategorizer(&service.ResolvedProvider{Since: new(time.Now()), Provider: "openai", Model: "demo", Token: "fixture", Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	input := categorization.CategoryReviewInput{
		Categories: []categorization.CategoryReviewCategory{
			{Slug: "coffee", Name: "Coffee", Parent: "dining", Usage: categorization.CategoryReviewUsage{Transactions: 12}, Examples: []string{"Synthetic Coffee Morning"}},
			{Slug: "dining", Name: "Dining"},
			{Slug: "snacks", Name: "Snacks", Parent: "dining", Usage: categorization.CategoryReviewUsage{Transactions: 2}},
			{Slug: "treats", Name: "Treats", Usage: categorization.CategoryReviewUsage{Transactions: 1}},
		},
		Outcomes: []categorization.CategoryReviewOutcome{{Current: "Coffee", Proposed: "Cafes", Direction: "debit", Reason: "AI 90% · visits", Count: 12, Examples: []string{"Synthetic Coffee Morning"}}},
	}
	reviewer, ok := cat.(categorization.CategoryReviewer)
	if !ok {
		t.Fatal("provider does not implement category review")
	}
	got, err := reviewer.ReviewCategories(context.Background(), input)
	if err != nil || len(got) != 3 || got[0].Action != "rename" || got[0].NewName != "Cafes" || got[1].TargetSlug != "coffee" || got[2].NewParentSlug != "dining" {
		t.Fatalf("review suggestions=%+v err=%v", got, err)
	}
	for _, want := range []string{"Synthetic Coffee Morning", "coffee", "outcomes"} {
		if !strings.Contains(gotBody, want) {
			t.Fatalf("summary prompt missing %q: %s", want, gotBody)
		}
	}
	for _, forbidden := range []string{"account_id", "transaction_id", "user_id", "contact@"} {
		if strings.Contains(gotBody, forbidden) {
			t.Fatalf("summary prompt leaked %q: %s", forbidden, gotBody)
		}
	}
}

func TestCategoryReviewRejectsUnusableReplyWithoutContent(t *testing.T) {
	for _, reply := range []string{
		`not json private`,
		`{"suggestions":null}`,
		`{"suggestions":[{"action":"rename","category_slug":"coffee","reason":"x","confidence":"high"}]}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": reply}}}})
		}))
		cat, err := NewPatternCategorizer(&service.ResolvedProvider{Since: new(time.Now()), Provider: "openai", Model: "demo", Token: "fixture", Endpoint: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		reviewer, ok := cat.(categorization.CategoryReviewer)
		if !ok {
			t.Fatal("provider does not implement category review")
		}
		_, err = reviewer.ReviewCategories(context.Background(), categorization.CategoryReviewInput{Categories: []categorization.CategoryReviewCategory{{Slug: "coffee", Name: "Coffee"}}})
		srv.Close()
		if err != service.AnalysisInvalid || strings.Contains(err.Error(), "private") {
			t.Fatalf("reply %q err=%v", reply, err)
		}
	}
}
