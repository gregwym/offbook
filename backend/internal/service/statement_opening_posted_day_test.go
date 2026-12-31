package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

func dayValue(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (b *statementBook) flow(t *testing.T, day, posted, amount, description string) *model.Transaction {
	b.Helper()
	in := service.CreateTransactionInput{
		AccountID: b.aid, Amount: decimal.RequireFromString(amount), Description: new(description), TransactionDate: dayValue(t, day),
	}
	if posted != "" {
		d := dayValue(t, posted)
		in.PostedDate = &d
	}
	tx, err := b.svc.Create(context.Background(), b.uid, in)
	b.ok(err)
	return tx
}

func (b *statementBook) balance() decimal.Decimal {
	b.Helper()
	var sum decimal.Decimal
	b.ok(b.db.Raw("SELECT COALESCE(SUM(amount), 0) FROM transactions WHERE account_id = ? AND deleted_at IS NULL AND NOT pending", b.aid).Scan(&sum).Error)
	return sum
}

// The opening printed for a period is the balance before its first posting:
// a transfer dated before the period but posted on its first day belongs to
// the period, not to the opening (issue #1301).
func TestStatementOpeningCountsPostedDay(t *testing.T) {
	b := newStatementBook(t)
	b.flow(t, "2024-11-07", "2024-11-09", "74216.00", "Transfer in")
	preview, _ := b.importPrinted("nov", printedBank("2024-11-09", "2024-11-10", "0.00", "74216.37",
		"2024-11-09 74216.00 Transfer in", "2024-11-10 0.37 Interest"))
	if d := preview.Balance.Differences; len(d) != 0 {
		t.Fatalf("preview differences = %+v, want none", d)
	}
	if got := b.balance(); !got.Equal(decimal.RequireFromString("74216.37")) {
		t.Errorf("current balance = %s, want 74216.37", got)
	}
	report := b.report()
	if report.NeedsAttention {
		t.Errorf("needs_attention = true, want false")
	}
	if d := report.StatementDifferences; len(d) != 0 {
		t.Errorf("statement differences = %+v, want none", d)
	}
	found := 0
	for _, cp := range report.Checkpoints {
		switch cp.ReportKind {
		case "opening":
			if cp.AsOf.Format(time.DateOnly) != "2024-11-09" {
				continue
			}
			found++
			if !cp.Ledger.Equal(decimal.RequireFromString("0")) || !cp.Difference.Equal(decimal.RequireFromString("0")) {
				t.Errorf("opening checkpoint ledger = %s difference = %s, want 0 and 0", cp.Ledger, cp.Difference)
			}
		case "closing":
			if cp.AsOf.Format(time.DateOnly) != "2024-11-10" {
				continue
			}
			found++
			if !cp.Ledger.Equal(decimal.RequireFromString("74216.37")) || !cp.Difference.Equal(decimal.RequireFromString("0")) {
				t.Errorf("closing checkpoint ledger = %s difference = %s, want 74216.37 and 0", cp.Ledger, cp.Difference)
			}
		}
	}
	if found != 2 {
		t.Errorf("found %d statement checkpoints, want opening and closing: %+v", found, report.Checkpoints)
	}
}

// A real mismatch at the opening is still shown: the statement prints 100,
// the ledger holds 0.
func TestStatementOpeningShowsRealDifference(t *testing.T) {
	b := newStatementBook(t)
	first, _ := b.importPrinted("oct", printedBank("2024-10-14", "2024-11-02", "0.00", "0.00"))
	if d := first.Balance.Differences; len(d) != 0 {
		t.Fatalf("first statement differences = %+v, want none", d)
	}
	preview, _ := b.importPrinted("nov-end", printedBank("2024-11-09", "2024-11-10", "100.00", "100.00"))
	if len(preview.Balance.Differences) != 1 {
		t.Fatalf("preview differences = %+v, want one opening difference", preview.Balance.Differences)
	}
	d := preview.Balance.Differences[0]
	if d.Kind != "opening" || d.Day.Format(time.DateOnly) != "2024-11-09" ||
		!d.Reported.Equal(decimal.RequireFromString("100")) || !d.Ledger.Equal(decimal.RequireFromString("0")) ||
		!d.Difference.Equal(decimal.RequireFromString("100")) {
		t.Errorf("difference = %+v, want opening 2024-11-09 reported 100 ledger 0 difference 100", d)
	}
	report := b.report()
	if len(report.StatementDifferences) != 1 || !report.StatementDifferences[0].Difference.Equal(decimal.RequireFromString("100")) {
		t.Errorf("statement differences = %+v, want opening 100", report.StatementDifferences)
	}
}

// Old ledger rows without a posted day still count from their transaction date.
func TestStatementOpeningWithoutPostedDateCountsByTransactionDate(t *testing.T) {
	b := newStatementBook(t)
	b.flow(t, "2024-11-08", "", "64.00", "Deposit")
	preview, _ := b.importPrinted("nov", printedBank("2024-11-09", "2024-11-10", "64.00", "64.00"))
	if d := preview.Balance.Differences; len(d) != 0 {
		t.Fatalf("preview differences = %+v, want none", d)
	}
	report := b.report()
	for _, cp := range report.Checkpoints {
		if cp.ReportKind == "opening" && cp.AsOf.Format(time.DateOnly) == "2024-11-09" {
			if !cp.Ledger.Equal(decimal.RequireFromString("64")) || !cp.Difference.IsZero() {
				t.Errorf("opening checkpoint ledger = %s difference = %s, want 64 and 0", cp.Ledger, cp.Difference)
			}
			return
		}
	}
	t.Fatalf("no opening checkpoint: %+v", report.Checkpoints)
}

// Moving the transfer's posted day before the opening shows the real 74,216
// difference there; undoing the statement removes that row again.
func TestStatementOpeningPostedDateChangeAndUndo(t *testing.T) {
	b := newStatementBook(t)
	transfer := b.flow(t, "2024-11-07", "2024-11-09", "74216.00", "Transfer in")
	_, done := b.importPrinted("nov", printedBank("2024-11-09", "2024-11-10", "0.00", "74216.37",
		"2024-11-09 74216.00 Transfer in", "2024-11-10 0.37 Interest"))
	if transfer == nil {
		t.Fatal("transfer not created")
	}
	earlier := dayValue(t, "2024-11-08")
	if _, err := b.svc.Update(context.Background(), b.uid, transfer.ID, service.UpdateTransactionInput{PostedDate: &earlier}); err != nil {
		t.Fatal(err)
	}
	report := b.report()
	if len(report.StatementDifferences) != 1 || !report.StatementDifferences[0].Difference.Equal(decimal.RequireFromString("74216")) {
		t.Errorf("statement differences after posted date change = %+v, want one difference of 74216", report.StatementDifferences)
	}
	if _, err := b.svc.UndoImport(context.Background(), b.uid, *done.JobID); err != nil {
		t.Fatal(err)
	}
	after := b.report()
	for _, cp := range after.Checkpoints {
		if cp.ReportKind == "opening" {
			t.Errorf("statement opening checkpoint still shown after undo: %+v", cp)
		}
	}
	if d := after.StatementDifferences; len(d) != 0 {
		t.Errorf("statement differences after undo = %+v, want none", d)
	}
	if got := b.balance(); !got.Equal(decimal.RequireFromString("74216")) {
		t.Errorf("balance after undo = %s, want 74216", got)
	}
}

// Card purchase made before the closing day but posted after it does not count
// in the statement's period; one posted on the closing day does.
func TestCardStatementPostedDayCutoff(t *testing.T) {
	b := newCardBook(t)
	b.ok(b.db.Model(&model.Account{}).Where("id = ?", b.aid).Updates(map[string]any{
		"plaid_item_id": "fixture-linked", "plaid_account_id": "fixture-card",
	}).Error)
	late := b.flow(t, "2026-03-31", "2026-04-02", "-100.00", "Late posted")
	onDay := b.flow(t, "2026-03-25", "2026-03-31", "-40.00", "Posted on close")

	owner := service.NewAccountService(b.db, repository.NewAccountRepository(b.db), repository.NewAssetRepository(b.db), repository.NewPositionRepository(b.db))
	p, err := owner.CardStatement(context.Background(), b.uid, b.aid, service.CardStatementInput{Day: "2026-03-31", Balance: "-40.00"})
	b.ok(err)
	if !p.Ledger.Equal(decimal.RequireFromString("-40")) || !p.Difference.IsZero() {
		t.Errorf("preview ledger = %s difference = %s, want -40 and 0", p.Ledger, p.Difference)
	}
	if len(p.ClosingDay) != 1 || p.ClosingDay[0].ID != onDay.ID {
		t.Errorf("closing day = %+v, want only %d (not %d)", p.ClosingDay, onDay.ID, late.ID)
	}
	saved, err := owner.CardStatement(context.Background(), b.uid, b.aid, service.CardStatementInput{Day: "2026-03-31", Balance: "-40.00", Save: true, Version: p.Version})
	b.ok(err)
	if !saved.Ledger.Equal(p.Ledger) || !saved.Difference.Equal(p.Difference) {
		t.Errorf("saved ledger/difference = %s/%s, preview was %s/%s", saved.Ledger, saved.Difference, p.Ledger, p.Difference)
	}
	report := b.report()
	found := false
	for _, cp := range report.Checkpoints {
		if cp.ReportKind == "closing" && cp.AsOf.Format(time.DateOnly) == "2026-03-31" && cp.Resolution != nil {
			found = true
			if !cp.Ledger.Equal(p.Ledger) || !cp.Difference.IsZero() || !cp.ObservedQuantity.Equal(decimal.RequireFromString("-40")) {
				t.Errorf("saved closing checkpoint ledger = %s difference = %s observed = %s, preview ledger = %s", cp.Ledger, cp.Difference, cp.ObservedQuantity, p.Ledger)
			}
		}
	}
	if !found {
		t.Errorf("no saved card statement checkpoint: %+v", report.Checkpoints)
	}
}

// A closing report accepts a difference on a day when no entry is counted
// there, even if one is dated that day and posted later.
func TestReconciliationCutoffAndConfirmUsePostedDay(t *testing.T) {
	b := newStatementBook(t)
	owner := service.NewAccountService(b.db, repository.NewAccountRepository(b.db), repository.NewAssetRepository(b.db), repository.NewPositionRepository(b.db))
	late := b.flow(t, "2026-03-31", "2026-04-02", "-100.00", "Dated on close, posted later")
	onDay := b.flow(t, "2026-03-25", "2026-03-31", "40.00", "Posted on close")
	b.flow(t, "2026-03-20", "", "10.00", "Old row")

	obs := model.AccountBalanceObservation{UserID: b.uid, AccountID: b.aid, AssetID: b.asset,
		Source: "manual", ReportKind: "closing", AsOf: dayValue(t, "2026-03-31"), ObservedQuantity: decimal.RequireFromString("50")}
	b.ok(b.db.Create(&obs).Error)
	report := b.report()
	cp := report.Checkpoints[0]
	if !cp.CutoffUncertain {
		t.Errorf("cutoff_uncertain = false, want true: entry %d is counted on the closing day", onDay.ID)
	}
	// posted later entries do not make the cutoff uncertain
	lateID, onDayID := late.ID, onDay.ID
	b.ok(b.db.Model(&model.Transaction{}).Where("id = ?", onDayID).Update("posted_date", dayValue(t, "2026-04-03")).Error)
	b.ok(b.db.Model(&model.Transaction{}).Where("id = ?", lateID).Update("posted_date", dayValue(t, "2026-04-02")).Error)
	// no row is counted on the closing day now: 10 (old) only.
	report = b.report()
	cp = report.Checkpoints[0]
	if cp.CutoffUncertain {
		t.Errorf("cutoff_uncertain = true, want false when no entry is counted on the closing day")
	}
	if !cp.Ledger.Equal(decimal.RequireFromString("10")) {
		t.Errorf("checkpoint ledger = %s, want 10 (only the old row without a posted day)", cp.Ledger)
	}

	// ConfirmDifference: a row dated the closing day but posted later does not
	// block, and the difference counts the ledger by posted day.
	current := b.balance()
	fold := metricLedger(b, "2026-03-31")
	difference := obs.ObservedQuantity.Sub(fold)
	if _, err := owner.ConfirmDifference(context.Background(), b.uid, b.aid, service.DifferencePreview{
		AssetID: b.asset, ObservationID: obs.ID, Difference: &difference, Current: &current,
	}); err != nil {
		t.Fatalf("ConfirmDifference: %v", err)
	}
}

func metricLedger(b *statementBook, day string) decimal.Decimal {
	b.Helper()
	rows, err := repository.NewTransactionRepository(b.db).ListByAccountAndAsset(context.Background(), b.uid, b.aid, b.asset)
	b.ok(err)
	total := decimal.Zero
	d, _ := time.Parse(time.DateOnly, day)
	for _, r := range rows {
		if r.Kind == model.KindOpeningBalance {
			total = total.Add(r.Amount)
			continue
		}
		if r.Pending || r.Kind == model.KindAdjustment {
			continue
		}
		on := r.TransactionDate
		if r.PostedDate != nil && r.PostedDate.After(on) {
			on = *r.PostedDate
		}
		if !on.After(d) {
			total = total.Add(r.Amount)
		}
	}
	return total
}
