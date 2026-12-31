package mcptools_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

func TestLoanView_ReadsTermsPaymentsAndProjection(t *testing.T) {
	w := newWorld(t, config.Config{})
	u := w.user("loan")
	acct := w.account(u, "mortgage", "loan")
	rate := decimal.RequireFromString("6")
	pi := decimal.RequireFromString("2398.20")
	escrow := decimal.RequireFromString("500")
	day := time.Date(today().Year(), today().Month(), today().Day(), 0, 0, 0, 0, time.UTC)
	principal := decimal.RequireFromString("120000")
	add(w, model.Transaction{UserID: u, AccountID: acct.ID, AssetID: acct.PrimaryQuoteAssetID, Kind: model.KindOpeningBalance,
		Source: "manual", TransactionDate: day, Amount: principal.Neg()})
	due := day
	matures := today().AddDate(30, 0, 0)
	term := add(w, model.LoanTerm{UserID: u, AccountID: acct.ID, EffectiveOn: due, Rate: &rate,
		PrincipalAndInterest: &pi, Escrow: &escrow, MaturesOn: &matures, Source: "statement"})
	total := decimal.RequireFromString("2898.20")
	principalPart := decimal.RequireFromString("398.20")
	interest := decimal.RequireFromString("2000")
	add(w, model.LoanPayment{UserID: u, AccountID: acct.ID, PaymentDate: today(),
		Total: &total, Principal: &principalPart, Interest: &interest, Escrow: &escrow, Source: "statement"})

	c := w.connect(u)
	out := c.read("loan", obj{"account_id": acct.ID})
	contains(t, out, `"current_terms"`, `"rate":"6"`, `"payments"`, `"interest":"2000"`, `"projection"`, `"payoff_date"`)
	// Terms can be changed through the same records path as the web app.
	c.call("change", obj{"edits": []obj{{"table": "loan_terms", "action": "update", "id": term.ID, "fields": obj{"rate": "5.5"}}}})
	out = c.read("loan", obj{"account_id": acct.ID})
	contains(t, out, `"rate":"5.5"`)
}

func TestLoanView_HistoryUsesRealTermChanges(t *testing.T) {
	w := newWorld(t, config.Config{})
	u := w.user("loan-history")
	acct := w.account(u, "mortgage", "loan")
	principal := decimal.RequireFromString("400000")
	add(w, model.Transaction{UserID: u, AccountID: acct.ID, AssetID: acct.PrimaryQuoteAssetID, Kind: model.KindOpeningBalance,
		Source: "manual", TransactionDate: time.Date(2049, 12, 1, 0, 0, 0, 0, time.UTC), Amount: principal.Neg()})
	pi := decimal.RequireFromString("2400")
	rate := decimal.RequireFromString("6")
	matures := time.Date(2080, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, row := range []model.LoanTerm{
		{UserID: u, AccountID: acct.ID, EffectiveOn: time.Date(2050, 1, 1, 0, 0, 0, 0, time.UTC), Rate: &rate,
			PrincipalAndInterest: &pi, Escrow: decimalPtr("600"), MaturesOn: &matures, EscrowBalance: decimalPtr("1000"), Source: "statement"},
		{UserID: u, AccountID: acct.ID, EffectiveOn: time.Date(2050, 2, 1, 0, 0, 0, 0, time.UTC), Rate: &rate,
			PrincipalAndInterest: &pi, Escrow: decimalPtr("600"), MaturesOn: &matures, EscrowBalance: decimalPtr("1400"), Source: "statement"},
		{UserID: u, AccountID: acct.ID, EffectiveOn: time.Date(2050, 3, 1, 0, 0, 0, 0, time.UTC), Rate: &rate,
			PrincipalAndInterest: &pi, Escrow: decimalPtr("750"), MaturesOn: &matures, EscrowBalance: decimalPtr("1500"), Source: "statement"},
	} {
		add(w, row)
	}
	c := w.connect(u)
	text := c.read("loan", obj{"account_id": acct.ID})
	var out struct {
		Data struct {
			TermsHistory []struct {
				EffectiveOn string   `json:"effective_on"`
				Changed     []string `json:"changed"`
			} `json:"terms_history"`
			CurrentTerms struct {
				Escrow        string `json:"escrow"`
				EscrowBalance string `json:"escrow_balance"`
			} `json:"current_terms"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("decode loan view: %v", err)
	}
	if len(out.Data.TermsHistory) != 2 {
		t.Fatalf("terms_history = %+v, want only first period and escrow adjustment", out.Data.TermsHistory)
	}
	if out.Data.TermsHistory[0].EffectiveOn != "2050-01-01" || out.Data.TermsHistory[1].EffectiveOn != "2050-03-01" {
		t.Fatalf("terms_history dates = %+v, want 2050-01-01 and 2050-03-01", out.Data.TermsHistory)
	}
	if want := []string{"escrow"}; !reflect.DeepEqual(out.Data.TermsHistory[1].Changed, want) {
		t.Fatalf("adjustment changed = %v, want %v", out.Data.TermsHistory[1].Changed, want)
	}
	if out.Data.CurrentTerms.Escrow != "750" || out.Data.CurrentTerms.EscrowBalance != "1500" {
		t.Fatalf("current terms = %+v, want latest escrow 750 and balance 1500", out.Data.CurrentTerms)
	}
}

func decimalPtr(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func TestLoanView_EmptyAccountIsNotPaidOff(t *testing.T) {
	w := newWorld(t, config.Config{})
	u := w.user("loan-empty")
	acct := w.account(u, "empty loan", "loan")
	c := w.connect(u)
	out := c.read("loan", obj{"account_id": acct.ID})
	contains(t, out, `"projection"`, `"remaining_interest":"0"`)
	lacks(t, out, `"paid_off"`, `"payoff_date"`)
}

func TestLoanView_RefusesOtherUsersAccount(t *testing.T) {
	w := newWorld(t, config.Config{})
	owner := w.user("owner-loan")
	acct := w.account(owner, "their-mortgage", "loan")
	other := w.user("other-loan")
	c := w.connect(other)
	c.refuses("loan", obj{"account_id": acct.ID}, "not found")
}

var _ = time.Now
