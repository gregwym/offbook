package ai

import (
	"context"
	"encoding/json"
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
