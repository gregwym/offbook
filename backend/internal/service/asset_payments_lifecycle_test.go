package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// Undoing a loan statement import removes its principal from that month's
// Fixed assets inflow, and deleting a direct payment takes its amount out too.
func TestAssetPayments_UndoImportAndDeletePaymentReduceInflow(t *testing.T) {
	t.Run("undo loan statement import", func(t *testing.T) {
		e := newLoanEnv(t)
		ctx := context.Background()
		home := &model.Account{UserID: e.uid, Name: "Home", AccountType: "fixed_asset", PrimaryQuoteAssetID: e.usd, IsActive: true}
		if err := e.g.Create(home).Error; err != nil {
			t.Fatal(err)
		}
		if err := e.g.Model(e.loan).Update("fixed_asset_account_id", home.ID).Error; err != nil {
			t.Fatal(err)
		}
		rentCat := categorySlugID(t, e.g, "rent-mortgage")
		e.addOpening(t, e.loan, "2029-12-01", "-100000")
		e.addFlow(t, e.checking, "2030-01-15", "-3100", &rentCat)
		rows := []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "500.00", "Principal payment", 1)}
		payments := []ingestion.LoanPayment{
			mortgagePayment("2030-01-15", "3100.00", "500.00", "2000.00", "600.00", "0", "0"),
		}
		imported := importLoanPayments(t, e, "asset", "-99500.00", rows, payments)
		if imported.JobID == nil {
			t.Fatalf("import result has no job: %+v", imported)
		}
		from, to := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2030, 2, 1, 0, 0, 0, 0, time.UTC)
		summary := func() *service.ReportSummary {
			t.Helper()
			out, err := newLoanDash(t, e.g).ReportsSummary(ctx, repository.PersonalBook(e.uid),
				service.ReportQuery{From: from, To: to, Every: service.EveryMonth})
			if err != nil {
				t.Fatalf("summary: %v", err)
			}
			return out
		}
		before := summary()
		fixed, ok := outflowRow(before.OtherOutflows, service.OutflowFixedAssets)
		if !ok || fixed.Amount != "500" || !sameJSON(shareNames(fixed), []string{"Home=500"}) {
			t.Fatalf("after import fixed assets = %+v (%v), want 500 Home=500", fixed, ok)
		}
		if _, err := e.svc.UndoImport(ctx, e.uid, *imported.JobID); err != nil {
			t.Fatalf("undo import: %v", err)
		}
		after := summary()
		if fixed, ok := outflowRow(after.OtherOutflows, service.OutflowFixedAssets); ok {
			t.Fatalf("after undo fixed assets still shown: %+v", fixed)
		}
		if after.PrincipalPaid != nil {
			t.Fatalf("after undo principal paid = %v, want absent", after.PrincipalPaid)
		}
	})

	t.Run("delete direct payment", func(t *testing.T) {
		e := newFAEnv(t)
		ctx := context.Background()
		svc := e.txnService()
		now := e.today
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
		end := start.AddDate(0, 1, 0)
		checking := e.checking("Checking", "USD", "10000", start)
		home := e.asset("Home", "USD", "500000", start)
		fixedCat := e.cat("fixed-assets")
		day := start.AddDate(0, 0, 4).Add(12 * time.Hour)
		pay, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &fixedCat,
			Amount: fdec("-3000"), TransactionDate: day, FixedAssetAccountID: &home.ID})
		if err != nil {
			t.Fatal(err)
		}
		inflow := func() (string, []string) {
			t.Helper()
			sum := summaryFor(t, e, start, end, service.ReportFilter{})
			fixed, ok := outflowRow(sum.OtherOutflows, service.OutflowFixedAssets)
			if !ok {
				return "0", nil
			}
			return fixed.Amount, shareNames(fixed)
		}
		if amount, shares := inflow(); amount != "3000" || !sameJSON(shares, []string{"Home=3000"}) {
			t.Fatalf("after direct payment = %s %v, want 3000 Home=3000", amount, shares)
		}
		if err := svc.SoftDelete(ctx, e.uid, pay.ID); err != nil {
			t.Fatalf("delete payment: %v", err)
		}
		if amount, shares := inflow(); amount != "0" || len(shares) != 0 {
			t.Fatalf("after deleting payment = %s %v, want none", amount, shares)
		}
	})
}
