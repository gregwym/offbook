package mcptools_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

// reports.summary returns the same Principal paid and spending split that
// Reports and Insights show (#1247).
func TestReportsSummary_PrincipalPaidAndLoanCategories(t *testing.T) {
	w := newWorld(t, config.Config{})
	u := w.user("loan-summary")
	checking := w.account(u, "Checking", "checking")
	loan := w.account(u, "Home loan", "loan")
	// The 15th, or today on the first half of a month, so rows never sit after today.
	day := time.Date(today().Year(), today().Month(), min(15, today().Day()), 0, 0, 0, 0, time.UTC)
	cat := func(slug string) int64 {
		var id int64
		w.ok(w.db.Raw(`SELECT id FROM categories WHERE slug = ? AND deleted_at IS NULL`, slug).Scan(&id).Error)
		if id == 0 {
			t.Fatalf("category %s missing", slug)
		}
		return id
	}
	rent, interest, escrow := cat("rent-mortgage"), cat("mortgage-interest"), cat("escrow")
	flow := func(a *model.Account, category int64, amount string, day time.Time) *model.Transaction {
		desc := "loan"
		return add(w, model.Transaction{UserID: u, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, CategoryID: &category,
			Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString(amount), TransactionDate: day, Description: &desc})
	}
	flow(checking, rent, "-3350", day)
	total, principal, intPart, esc := decimal.RequireFromString("3100"), decimal.RequireFromString("500"), decimal.RequireFromString("2000"), decimal.RequireFromString("600")
	payment := add(w, model.LoanPayment{UserID: u, AccountID: loan.ID, PaymentDate: day, Total: &total, Principal: &principal,
		Interest: &intPart, Escrow: &esc, Source: "statement"})
	total2, principal2 := decimal.RequireFromString("250"), decimal.RequireFromString("250")
	extra := add(w, model.LoanPayment{UserID: u, AccountID: loan.ID, PaymentDate: day.AddDate(0, 0, 1), Total: &total2, Principal: &principal2, Source: "statement"})
	part := func(v string) *string { return &v }
	tx := func(category int64, amount string, paymentID int64, p string, day time.Time) {
		add(w, model.Transaction{UserID: u, AccountID: loan.ID, AssetID: loan.PrimaryQuoteAssetID, CategoryID: &category,
			Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString(amount), TransactionDate: day,
			LoanPaymentID: &paymentID, LoanPaymentPart: part(p)})
	}
	tx(rent, "3100", payment.ID, model.LoanPartReceipt, day)
	tx(interest, "-2000", payment.ID, model.LoanPartInterest, day)
	tx(escrow, "-600", payment.ID, model.LoanPartEscrow, day)
	tx(rent, "250", extra.ID, model.LoanPartReceipt, day.AddDate(0, 0, 1))

	out := w.connect(u).read("reports.summary", obj{"period": "current_month"})
	contains(t, out, `"spending":"2600"`, `"principal_paid":"750"`, `"Mortgage Interest"`, `"Escrow"`)
	lacks(t, out, `"Rent/Mortgage"`)
	contains(t, w.connect(u).read("reports.cash_flow", obj{"months": 1}), `"outflow":"2600","other_outflows":[{"key":"fixed_assets","name":"Fixed assets","amount":"750","complete":true,"shares":[{"key":"fixed_assets:other","name":"Other fixed assets","amount":"750","complete":true}]}],"net":"-3350"`)
}
