package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func strp(s string) *string { return &s }

// TestClaudeCategorizer_Roundtrip drives a batch of candidates through the
// categorizer against a fake Messages endpoint. Locks down: the payload sent
// upstream carries only the fields a candidate names (ADR 0043) plus the category slug list, and an omitted uncertain ref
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
	var req claudeRequest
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
			Messages []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "selected" || req.Effort != nil || len(req.Messages) != 2 {
			t.Error("unexpected model or format", err)
			return
		}
		for _, want := range []string{"slug,name,parent,count\nfood,Food,,73\n", "0,Cafe,,,FOOD_AND_DRINK_COFFEE,,,,,debit,24,food,"} {
			if !strings.Contains(req.Messages[1].Content, want) {
				t.Errorf("prompt lacks %q: %s", want, req.Messages[1].Content)
			}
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
	if !errors.Is(transportFailure(context.DeadlineExceeded), ErrTimeout) {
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
		rows := readVerdicts(text, 2, map[string]struct{}{"food": {}})
		got := rows.verdicts()
		if rows.invalid == 0 || len(got) != 1 || got[0].Ref != 0 || got[0].CategorySlug != "food" {
			t.Fatal(bad, got)
		}
	}
}

// The model answers in rows. Complete rows count even when a later one is
// broken, and leaving a row out is an answer.
func TestVerdictRowsFromCSV(t *testing.T) {
	slugs := map[string]struct{}{"groceries": {}, "shopping": {}}
	for _, tc := range []struct {
		text    string
		want    []int
		invalid bool
	}{
		{"```csv\nref,category_slug,confidence,new_name,parent,reason\n0,groceries,0.9,,,\"milk, bread\"\n2,,0.8,Hobbies,Fun,new\n```", []int{0, 2}, false},
		{"0,groceries,0.9,,,one\n0,shopping,0.9,,,two\n1,groceries,0.8,,,ok", []int{1}, true},
		{"0,groceries,0.9,,,ok\n1,shopping,0.8,,,\"unclosed\n2,groceries,0.9,,,after", []int{0}, true},
		{"0,groceries\n1,groceries,NaN\nx,groceries,1\n2,groceries,1", []int{2}, true},
		{"", nil, false},
	} {
		rows := readVerdicts(tc.text, 3, slugs)
		var refs []int
		for _, v := range rows.verdicts() {
			refs = append(refs, v.Ref)
		}
		if !slices.Equal(refs, tc.want) || rows.invalid > 0 != tc.invalid {
			t.Fatalf("%q: refs=%v invalid=%d", tc.text, refs, rows.invalid)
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
				rows := readVerdicts(text, 1, slugs)
				got := rows.verdicts()
				useExistingNames(got, options)
				if rows.invalid != 0 || len(got) != 1 || got[0] != tc.want {
					t.Fatalf("%s: verdicts=%+v problem=%q want %+v", text, got, rows.problem, tc.want)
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
		rows := readVerdicts(tc.text, 3, map[string]struct{}{"food": {}})
		got := rows.verdicts()
		if rows.invalid == 0 || len(got) != 2 || got[0].CategorySlug != "food" || got[1] != (categorization.Verdict{Ref: 1, Reason: tc.reason}) {
			t.Fatalf("%s: verdicts=%+v", tc.text, got)
		}
	}
}

func TestPatternAmbiguousRefStaysPending(t *testing.T) {
	const valid = `{"ref":0,"category_slug":"food","confidence":0.9}`
	const invalid = `{"ref":0,"category_slug":"unknown","confidence":1}`
	for _, pair := range []string{valid + "," + valid, valid + "," + invalid, invalid + "," + valid} {
		text := `{"verdicts":[` + pair + `,{"ref":1,"category_slug":"food","confidence":1}]}`
		rows := readVerdicts(text, 2, map[string]struct{}{"food": {}})
		got := rows.verdicts()
		if rows.invalid == 0 || len(got) != 1 || got[0].Ref != 1 {
			t.Fatal(pair, got)
		}
	}
}
