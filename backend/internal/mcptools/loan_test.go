package mcptools_test

import (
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
