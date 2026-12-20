package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func strp(s string) *string { return &s }

// TestClaudeCategorizer_Roundtrip drives a batch of candidates through the
// categorizer against a fake Messages endpoint. Locks down: the payload sent
// upstream carries only merchant/amount-sign fields (ADR-0022
// §4 PII minimization) plus the category slug list, and an omitted uncertain ref
// leaves both confident suggestions intact.
func TestClaudeCategorizer_Roundtrip(t *testing.T) {
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected bearer")
		}
		if got, want := r.Header.Get("x-api-key"), "sk-test"; got != want {
			t.Errorf("x-api-key = %q, want %q", got, want)
		}
		body, _ := io.ReadAll(r.Body)
		gotBody = body
		inner := `{"verdicts":[` +
			`{"ref":0,"category_slug":"groceries","confidence":0.92},` +
			`{"ref":2,"category_slug":"dining","confidence":0.3}` +
			`]}`
		writeExtractText(t, w, inner)
	}))
	defer srv.Close()

	cat, err := NewPatternCategorizer(&service.ResolvedProvider{Since: new(time.Now()), Provider: "claude", Model: "demo", Token: "sk-test", Endpoint: srv.URL})
	if err != nil {
		t.Fatalf("NewClaudeCategorizer: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	candidates := []categorization.Candidate{
		{Ref: 0, MerchantName: strp("Whole Foods"), AmountSign: categorization.AmountSignDebit},
		{Ref: 1, MerchantName: strp("Mystery Co"), AmountSign: categorization.AmountSignDebit},
		{Ref: 2, MerchantName: strp("Cafe Luna"), AmountSign: categorization.AmountSignDebit},
	}
	options := []categorization.CategoryOption{
		{ID: 1, Slug: "groceries"},
		{ID: 2, Slug: "dining"},
	}

	verdicts, err := cat.Categorize(ctx, candidates, options)
	if err != nil {
		t.Fatalf("Categorize: %v", err)
	}

	if len(verdicts) != 2 {
		t.Fatalf("verdicts = %d, want 2 (uncertain ref omitted)", len(verdicts))
	}
	if verdicts[0].Ref != 0 || verdicts[0].CategorySlug != "groceries" || verdicts[0].Confidence != 0.92 {
		t.Errorf("verdicts[0] = %+v", verdicts[0])
	}
	if verdicts[1].Ref != 2 || verdicts[1].CategorySlug != "dining" || verdicts[1].Confidence != 0.3 {
		t.Errorf("verdicts[1] = %+v", verdicts[1])
	}

	// Payload minimization: no account/user identifiers should ever appear —
	// the request body should only reference merchant text,
	// amount-sign words, category slugs, and the JSON schema/prompt text.
	var req claudeExtractRequest
	if err := json.Unmarshal(gotBody, &req); err != nil || req.Model != "demo" {
		t.Fatal("wrong Claude model", err)
	}
	bodyStr := string(gotBody)
	for _, forbidden := range []string{"account_id", "user_id", "\"amount\":", "transaction_id"} {
		if strings.Contains(bodyStr, forbidden) {
			t.Errorf("request body contains forbidden field %q: %s", forbidden, bodyStr)
		}
	}
	if !strings.Contains(bodyStr, "Whole Foods") || !strings.Contains(bodyStr, "groceries") {
		t.Errorf("request body missing expected candidate/category text: %s", bodyStr)
	}

	if cat.Name() != "claude" {
		t.Errorf("Name() = %q, want claude", cat.Name())
	}
}

func TestClaudeCategorizer_EmptyCandidates(t *testing.T) {
	cat, err := NewPatternCategorizer(&service.ResolvedProvider{Since: new(time.Now()), Provider: "claude", Model: "demo", Token: "sk-test"})
	if err != nil {
		t.Fatalf("NewClaudeCategorizer: %v", err)
	}
	verdicts, err := cat.Categorize(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("Categorize: %v", err)
	}
	if verdicts != nil {
		t.Errorf("verdicts = %+v, want nil for empty candidates (no API call)", verdicts)
	}
}

func TestClaudeCategorizer_Unauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid key"})
	}))
	defer srv.Close()

	cat, err := NewPatternCategorizer(&service.ResolvedProvider{Since: new(time.Now()), Provider: "claude", Model: "demo", Token: "bad-key", Endpoint: srv.URL})
	if err != nil {
		t.Fatalf("NewClaudeCategorizer: %v", err)
	}
	_, err = cat.Categorize(context.Background(),
		[]categorization.Candidate{{Ref: 0, MerchantName: strp("X"), AmountSign: categorization.AmountSignDebit}},
		[]categorization.CategoryOption{{ID: 1, Slug: "groceries"}})
	if err == nil {
		t.Fatal("expected error on 401")
	}
	if !errors.Is(err, ErrUnauthorized) {
		t.Errorf("err = %v, want wrapping ErrUnauthorized", err)
	}
}

func TestPatternOpenAI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("x-api-key") != "" {
			t.Error("unexpected OpenAI request")
		}
		var req struct {
			Model    string
			Effort   *string `json:"reasoning_effort"`
			Messages []openAIMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "selected" || req.Effort != nil || len(req.Messages) != 2 {
			t.Error("unexpected model or format", err)
			return
		}
		want := `{"categories":[{"slug":"food","name":"Food","count":73}],"patterns":[{"ref":0,"merchant":"Cafe","count":24,"current":"food","bank":"FOOD_AND_DRINK_COFFEE","direction":"debit"}]}`
		if req.Messages[1].Content != want {
			t.Errorf("unexpected wire fields %s", req.Messages[1].Content)
		}
		msg := openAIMessage{Role: "assistant", Content: `{"verdicts":[{"ref":0,"category_slug":"food","confidence":0.89,"new_name":"Coffee","parent":"food"}]}`}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": msg}}})
	}))
	defer srv.Close()
	cat, err := NewPatternCategorizer(&service.ResolvedProvider{Since: new(time.Now()), Provider: "openai", Model: "selected", Token: "fixture", Endpoint: srv.URL + "/v1/"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := cat.Categorize(t.Context(), []categorization.Candidate{{MerchantName: new("Cafe"), Count: 24, Current: "food", Bank: "FOOD_AND_DRINK_COFFEE", AmountSign: "debit"}}, []categorization.CategoryOption{{ID: 587, Slug: "food", Name: "Food", Count: 73}})
	if err != nil || len(got) != 1 || got[0].NewName != "Coffee" || got[0].Confidence != .89 {
		t.Fatal(got, err)
	}
}

func TestPatternProviderFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   service.AnalysisFailure
	}{
		{"unauthorized", 401, "private", service.AnalysisDenied},
		{"forbidden", 403, "private", service.AnalysisDenied},
		{"rejected", 400, "private", service.AnalysisRejected},
		{"rate", 429, "private", service.AnalysisLimited},
		{"quota", 429, `{"error":{"code":"insufficient_quota","message":"private"}}`, service.AnalysisQuota},
		{"timeout", 504, "private", service.AnalysisTimeout},
		{"unavailable", 503, "private", service.AnalysisUnavailable},
		{"invalid JSON", 200, `{"choices":[{"finish_reason":"stop","message":{"content":"private"}}]}`, service.AnalysisInvalid},
		{"bad reference", 200, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"verdicts\":[{}]}"}}]}`, service.AnalysisInvalid},
		{"missing finish", 200, `{"choices":[{"message":{"content":"{\"verdicts\":[]}"}}]}`, service.AnalysisInvalid},
		{"length", 200, `{"choices":[{"finish_reason":"length","message":{"content":""}}]}`, service.AnalysisTruncated},
		{"claude", 200, `{"stop_reason":"max_tokens","content":[{"type":"text","text":"{\"verdicts\":[]}"}]}`, service.AnalysisTruncated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			provider := "openai"
			if tc.name == "claude" {
				provider = "claude"
			}
			cat, err := NewPatternCategorizer(&service.ResolvedProvider{Since: new(time.Now()), Provider: provider, Model: "demo", Token: "fixture", Endpoint: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			got, err := cat.Categorize(t.Context(), []categorization.Candidate{{Count: 1}}, nil)
			if len(got) != 0 || !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") {
				t.Fatal(got, err)
			}
		})
	}
	if categorizationTransportError(context.DeadlineExceeded) != service.AnalysisTimeout {
		t.Fatal("lost client timeout")
	}
}

func TestPatternMalformedVerdictPreservesOtherRefs(t *testing.T) {
	for _, bad := range []string{
		`{"ref":1,"category_slug":"--","confidence":0.99}`,
		`{"category_slug":"food","confidence":1}`,
		`{"ref":1,"category_slug":"food"}`,
		`{"ref":2,"category_slug":"food","confidence":0.8}`,
		`{"ref":1,"category_slug":"food","confidence":1.1}`,
		`{"ref":1,"category_slug":"food","confidence":"unknown"}`,
		`{"ref":"bad","category_slug":"food","confidence":1}`,
		`null`,
	} {
		text := `{"verdicts":[{"ref":0,"category_slug":"food","confidence":1},` + bad + `]}`
		got, err := parseCategorizeJSON(text, 2, map[string]struct{}{"food": {}})
		if err != service.AnalysisInvalid || len(got) != 1 || got[0].Ref != 0 || got[0].CategorySlug != "food" {
			t.Fatal(bad, got, err)
		}
	}
}

func TestUnlistedCategoryBecomesProposal(t *testing.T) {
	slugs := map[string]struct{}{"groceries": {}, "fees": {}}
	options := []categorization.CategoryOption{
		{ID: 1, Slug: "groceries", Name: "Groceries"}, {ID: 2, Slug: "fees", Name: "Fees & Charges"},
		{ID: 3, Slug: "shopping", Name: "Shopping & Retail"}, {ID: 4, Slug: "shopping.books", Name: "Books", Parent: "shopping"},
	}
	for _, tc := range []struct {
		name, slug, newName, parent string
		want                        categorization.Verdict
	}{
		{"listed", "groceries", "", "", categorization.Verdict{CategorySlug: "groceries", Confidence: .9}},
		{"blank slug", "", "Stock Purchases", "Investments", categorization.Verdict{NewName: "Stock Purchases", Parent: "Investments", Confidence: .9}},
		{"unlisted slug and name", "investment", "Stock Purchases", "Investments", categorization.Verdict{NewName: "Stock Purchases", Parent: "Investments", Confidence: .9}},
		{"unlisted slug only", "investment-buys", "", "", categorization.Verdict{NewName: "Investment Buys", Confidence: .9}},
		{"listed name", "", "fees & charges", "", categorization.Verdict{CategorySlug: "fees", Confidence: .9}},
		{"listed name as slug", "Groceries", "", "", categorization.Verdict{CategorySlug: "groceries", Confidence: .9}},
		{"listed child by parent slug", "", "Books", "shopping", categorization.Verdict{CategorySlug: "shopping.books", Confidence: .9}},
		{"listed child by parent name", "", "books", "shopping & retail", categorization.Verdict{CategorySlug: "shopping.books", Confidence: .9}},
		// The same name in another place is the owner's decision.
		{"child named like a listed root", "", "Groceries", "shopping", categorization.Verdict{NewName: "Groceries", Parent: "shopping", Confidence: .9}},
		{"root named like a listed child", "", "Books", "", categorization.Verdict{NewName: "Books", Confidence: .9}},
		{"explicitly unsure", "uncategorized", "", "", categorization.Verdict{Reason: categorization.NoSuggestionReason}},
		{"all blank", "", "", "", categorization.Verdict{Reason: categorization.NoSuggestionReason}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			object, _ := json.Marshal(map[string]any{"ref": 0, "category_slug": tc.slug, "confidence": .9, "new_name": tc.newName, "parent": tc.parent})
			for _, text := range []string{
				`{"verdicts":[` + string(object) + `]}`,
				"0," + tc.slug + ",0.9," + tc.newName + "," + tc.parent + ",",
			} {
				got, err := parseCategorizeJSON(text, 1, slugs)
				useExistingNames(got, options)
				if err != nil || len(got) != 1 || got[0] != tc.want {
					t.Fatalf("%s: verdicts=%+v err=%v want %+v", text, got, err, tc.want)
				}
			}
		})
	}
}

// An explicit "no category" stays an answer next to an unusable row, so only
// the unusable one is sent again. Its reason is kept for the owner.
func TestExplicitNoCategoryIsAnAnswer(t *testing.T) {
	for _, tc := range []struct {
		text, reason string
	}{
		{"0,food,0.9,,,ok\n1,none,0.2,,,unclear\n2,food,7,,,bad", "unclear"},
		{`{"verdicts":[{"ref":0,"category_slug":"food","confidence":0.9,"reason":"ok"},{"ref":1,"category_slug":"none","confidence":0.2},{"ref":2,"category_slug":"food","confidence":7}]}`, categorization.NoSuggestionReason},
	} {
		got, err := parseCategorizeJSON(tc.text, 3, map[string]struct{}{"food": {}})
		if err != service.AnalysisInvalid || len(got) != 2 || got[0].CategorySlug != "food" || got[1] != (categorization.Verdict{Ref: 1, Reason: tc.reason}) {
			t.Fatalf("%s: verdicts=%+v err=%v", tc.text, got, err)
		}
	}
}

func TestPatternAmbiguousRefStaysPending(t *testing.T) {
	const valid = `{"ref":0,"category_slug":"food","confidence":0.9}`
	const invalid = `{"ref":0,"category_slug":"unknown","confidence":1}`
	for _, pair := range []string{valid + "," + valid, valid + "," + invalid, invalid + "," + valid} {
		text := `{"verdicts":[` + pair + `,{"ref":1,"category_slug":"food","confidence":1}]}`
		got, err := parseCategorizeJSON(text, 2, map[string]struct{}{"food": {}})
		if err != service.AnalysisInvalid || len(got) != 1 || got[0].Ref != 1 {
			t.Fatal(pair, got, err)
		}
	}
}
