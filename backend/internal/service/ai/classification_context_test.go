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

func TestPatternCategorizerExtendedContextAndNewParentResponse(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		content := `{"verdicts":[{"ref":0,"category_slug":"shopping","confidence":0.93,"reason":"bank activity","new_name":"Buy","parent":"Investments"}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": openAIMessage{Role: "assistant", Content: content}}}})
	}))
	defer srv.Close()
	cat, err := NewPatternCategorizer(&service.ResolvedProvider{Since: new(time.Now()), Provider: "openai", Model: "fixture", Token: "fixture", Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	candidate := categorization.Candidate{
		MerchantName: strp("nebula-tools.example"), TransactionName: "Orbit Editor", Descriptions: []string{"Orbit Editor"},
		BankPrimary: "GENERAL_SERVICES", BankKind: "buy", BankSubtype: "buy", BankConfidence: "LOW",
		Count: 1, Current: "uncategorized", Bank: "GENERAL_SERVICES_OTHER_GENERAL_SERVICES", AmountSign: categorization.AmountSignDebit,
		Currency: "USD", Asset: "UNIT", History: []categorization.ChoiceHistory{{Category: "Groceries", Count: 2}},
		PriorProposals: []categorization.ProposalSummary{{Category: "shopping", Name: "Rewards", Parent: "Investments", Count: 1}},
	}
	got, err := cat.Categorize(context.Background(), []categorization.Candidate{candidate}, []categorization.CategoryOption{{ID: 11, Slug: "shopping", Name: "Shopping"}})
	if err != nil || len(got) != 1 || got[0].NewName != "Buy" || got[0].Parent != "Investments" {
		t.Fatalf("extended verdict = %+v err=%v", got, err)
	}
	for _, want := range []string{"nebula-tools.example", "Orbit Editor", "transaction_name", "bank_kind", "buy", "history", "Groceries", "prior_proposals", "Rewards", "Investments"} {
		if !strings.Contains(gotBody, want) {
			t.Fatalf("request body missing %q: %s", want, gotBody)
		}
	}
	for _, forbidden := range []string{"account_id", "user_id", "transaction_id", "plaid_transaction_id"} {
		if strings.Contains(gotBody, forbidden) {
			t.Fatalf("request body leaked %q: %s", forbidden, gotBody)
		}
	}
}

func TestSystemPromptIsolatedToActiveOrganize(t *testing.T) {
	for _, tc := range []struct {
		name     string
		active   bool
		guidance string
		want     string
	}{
		{"daily and sample keep legacy prompt", false, "", categorization.LegacySystemPrompt},
		{"active organize default guidance", true, "", categorization.DefaultSystemPrompt},
		{"active organize edited guidance", true, "Use this scan guidance.", categorization.SystemPrompt("Use this scan guidance.")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				gotBody = string(raw)
				content := `{"verdicts":[{"ref":0,"category_slug":"shopping","confidence":0.9,"reason":"synthetic"}]}`
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": openAIMessage{Role: "assistant", Content: content}}}})
			}))
			defer srv.Close()
			p := &service.ResolvedProvider{Since: new(time.Now()), Provider: "openai", Model: "fixture", Token: "fixture", Endpoint: srv.URL, ScanAnalysis: tc.active, ClassificationPrompt: tc.guidance}
			cat, err := NewPatternCategorizer(p)
			if err != nil {
				t.Fatal(err)
			}
			cands := []categorization.Candidate{{MerchantName: strp("nebula-tools.example"), Count: 1, AmountSign: categorization.AmountSignDebit}}
			opts := []categorization.CategoryOption{{ID: 1, Slug: "shopping", Name: "Shopping"}}
			if _, err := cat.Categorize(t.Context(), cands, opts); err != nil {
				t.Fatal(err)
			}
			var req struct {
				Messages []struct{ Role, Content string } `json:"messages"`
			}
			if err := json.Unmarshal([]byte(gotBody), &req); err != nil || len(req.Messages) != 2 || req.Messages[0].Role != "system" {
				t.Fatalf("request = %s err=%v", gotBody, err)
			}
			if req.Messages[0].Content != tc.want {
				t.Fatalf("system prompt = %q, want %q", req.Messages[0].Content, tc.want)
			}
			bound, _, err := CategorizeRequestBound(p, cands, opts)
			if err != nil {
				t.Fatal(err)
			}
			if bound <= len(gotBody) {
				t.Fatalf("request bound %d does not cover payload %d", bound, len(gotBody))
			}
		})
	}
}

func TestCompactVerdictCSVValidation(t *testing.T) {
	slugs := map[string]struct{}{"groceries": {}, "shopping": {}}
	text := "ref,category_slug,confidence,new_name,parent,reason\n2,shopping,0.93,Buy,Investments,\"quoted, reason\nline\"\n9,groceries,0.9,,,out of range\n0,unknown,0.9,,,bad slug\n"
	verdicts, err := parseCategorizeJSON(text, 3, slugs)
	if !errors.Is(err, service.AnalysisInvalid) || len(verdicts) != 1 {
		t.Fatalf("compact parse verdicts=%+v err=%v", verdicts, err)
	}
	v := verdicts[0]
	if v.Ref != 2 || v.CategorySlug != "shopping" || v.Confidence != .93 || v.NewName != "Buy" || v.Parent != "Investments" || v.Reason != "quoted, reason\nline" {
		t.Fatalf("compact verdict=%+v", v)
	}
	// Duplicate ref invalidates both answers while another valid row survives.
	verdicts, err = parseCategorizeJSON("0,groceries,0.9,,,one\n0,shopping,0.9,,,two\n1,groceries,0.8,,,ok\n", 2, slugs)
	if !errors.Is(err, service.AnalysisInvalid) || len(verdicts) != 1 || verdicts[0].Ref != 1 {
		t.Fatalf("duplicate parse verdicts=%+v err=%v", verdicts, err)
	}
	// A broken quote keeps the complete rows before it and trusts nothing after.
	verdicts, err = parseCategorizeJSON("0,groceries,0.9,,,ok\n1,shopping,0.8,,,\"unclosed\n2,groceries,0.9,,,after\n", 3, slugs)
	if !errors.Is(err, service.AnalysisInvalid) || len(verdicts) != 1 || verdicts[0].Ref != 0 || verdicts[0].CategorySlug != "groceries" {
		t.Fatalf("broken quote verdicts=%+v err=%v", verdicts, err)
	}
}
