package records_test

import (
	"database/sql"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service/records"
)

// Loan terms and payments go through the same records path as the web app:
// create, update, delete, preview and undo, with a record change row per edit.
func TestLoanTermsAndPayments_RecordsRoundTrip(t *testing.T) {
	b := newBook(t)
	acct := b.account("loan", "")
	term := b.create("loan_terms", fields{
		"account_id": acct, "effective_on": "2027-01-01", "rate": "6.25", "rate_type": "fixed",
		"principal_and_interest": "2398.20", "escrow": "500", "matures_on": "2057-01-01",
	})
	updated := b.change(edit("loan_terms", "update", term, fields{"rate": "5.5", "escrow": nil}))
	if len(updated.Changes) == 0 {
		t.Fatalf("update receipt had no changes")
	}
	var rate, escrow sql.NullString
	b.ok(b.db.Raw(`SELECT rate::text, escrow::text FROM loan_terms WHERE id = ?`, term).Row().Scan(&rate, &escrow))
	if !rate.Valid || !decimal.RequireFromString(rate.String).Equal(decimal.RequireFromString("5.5")) || escrow.Valid {
		t.Fatalf("term after update rate=%v escrow=%v, want 5.5 and null", rate, escrow)
	}
	// Undo restores the previous rate and escrow.
	b.undo(updated)
	b.ok(b.db.Raw(`SELECT rate::text, escrow::text FROM loan_terms WHERE id = ?`, term).Row().Scan(&rate, &escrow))
	if !rate.Valid || !decimal.RequireFromString(rate.String).Equal(decimal.RequireFromString("6.25")) || !escrow.Valid || !decimal.RequireFromString(escrow.String).Equal(decimal.RequireFromString("500")) {
		t.Fatalf("term after undo rate=%v escrow=%v, want 6.25 and 500", rate, escrow)
	}

	pay := b.create("loan_payments", fields{
		"account_id": acct, "date": "2027-01-15", "total": "3000", "principal": "700", "interest": "1800", "escrow": "500",
	})
	payUp := b.change(edit("loan_payments", "update", pay, fields{"interest": "1750", "fees": "50"}))
	b.undo(payUp)
	var interest string
	b.db.Raw(`SELECT interest::text FROM loan_payments WHERE id = ?`, pay).Row().Scan(&interest)
	if !decimal.RequireFromString(interest).Equal(decimal.RequireFromString("1800")) {
		t.Fatalf("payment interest after undo = %s, want 1800", interest)
	}

	// Preview writes nothing.
	before := b.count("loan_payments")
	if _, err := b.svc.Change(b.Context(), b.user, records.Request{
		Edits: []records.Edit{edit("loan_payments", "create", 0, fields{"account_id": acct, "date": "2027-02-15", "total": "10"})}, Preview: true,
	}); err != nil {
		t.Fatal(err)
	}
	if after := b.count("loan_payments"); after != before {
		t.Fatalf("preview wrote %d -> %d payments", before, after)
	}

	del := b.change(edit("loan_payments", "delete", pay, nil))
	if b.count("loan_payments") != 0 {
		t.Fatalf("payment not deleted")
	}
	b.undo(del)
	if b.count("loan_payments") != 1 {
		t.Fatalf("undo delete did not restore payment")
	}
}
