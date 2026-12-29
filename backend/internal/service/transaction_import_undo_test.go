package service_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

func stmtExtraction(closing string) *ingestion.Extraction {
	bal, at, _ := ingestion.ParseClosingBalance(closing, "2026-05-31")
	return &ingestion.Extraction{
		Source: "pdf",
		Rows: []ingestion.ParsedRow{
			ingestion.NewRow(1, "2026-05-10", "-100.00", "Rent", 1),
			ingestion.NewRow(2, "2026-05-11", "-50.00", "Gas", 1),
		},
		ClosingBalance:   &bal,
		ClosingBalanceAt: &at,
	}
}

// Undoing a statement takes back what it alone called for, and the opening the
// owner had before it.
func TestUndoImport_TakesTheAdjustmentAlong(t *testing.T) {
	svc, userID, accountID, g := newImportSvc(t)
	svc = svc.WithStatementPositions(g, repository.NewAssetRepository(g))
	ctx := context.Background()
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{}) })
	t.Cleanup(func() { g.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{}) })

	var acct model.Account
	if err := g.First(&acct, accountID).Error; err != nil {
		t.Fatal(err)
	}
	desc := "seed"
	seed := model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: acct.PrimaryQuoteAssetID, Kind: model.KindOpeningBalance,
		Amount: decimal.NewFromInt(1000), Description: &desc, TransactionDate: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), Source: "system",
	}
	if err := g.Create(&seed).Error; err != nil {
		t.Fatal(err)
	}
	txRepo := repository.NewTransactionRepository(g)
	fold := func() decimal.Decimal {
		q, err := txRepo.FoldQuantity(ctx, userID, accountID, acct.PrimaryQuoteAssetID)
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	posQty := func() decimal.Decimal {
		var p model.Position
		if err := g.Where("account_id = ? AND asset_id = ?", accountID, acct.PrimaryQuoteAssetID).First(&p).Error; err != nil {
			return decimal.Zero
		}
		return p.Quantity
	}
	doc := csvDoc("may.pdf", "statement-bytes")

	res, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, doc, stmtExtraction("900.00"), true, nil)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if fold().String() != "900" || posQty().String() != "900" {
		t.Fatalf("after import fold=%s pos=%s, want 900", fold(), posQty())
	}
	var tagged int64
	g.Model(&model.Transaction{}).Where("import_job_id = ?", *res.JobID).Count(&tagged)
	if tagged != 2 { // only the two flows
		t.Errorf("rows tagged with job = %d, want 2 (flows only)", tagged)
	}

	accounts := repository.NewAccountRepository(g)
	recon := service.NewReconciliationService(txRepo, repository.NewBalanceObservationRepository(g), accounts, 0.01).WithDB(g)
	owner := service.NewAccountService(g, accounts, repository.NewAssetRepository(g), repository.NewPositionRepository(g))
	report, err := recon.Report(ctx, userID, accountID)
	if err != nil || report.NeedsAttention || len(report.Checkpoints) != 1 {
		t.Fatalf("report: %+v, %v", report, err)
	}
	cp := report.Checkpoints[0]
	if !cp.Difference.IsZero() || cp.CanConfirm || cp.Kind != model.KindAdjustment || cp.Delta.String() != "50" {
		t.Fatalf("checkpoint: %+v", cp)
	}
	// Nothing is left to confirm.
	if _, err := owner.ConfirmDifference(ctx, userID, accountID, service.DifferencePreview{AssetID: cp.AssetID, ObservationID: cp.ObservationID, Current: &cp.Ledger, Difference: &cp.Difference}); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("confirming a settled statement: %v", err)
	}
	look, err := svc.Reviewing(service.ImportReview{Preview: true}).UndoImport(ctx, userID, *res.JobID)
	if err != nil || look.UndoneAt != nil || look.Balance == nil || look.Balance.Before.String() != "900" || look.Balance.After.String() != "1000" {
		t.Fatalf("undo preview: %+v, %v", look, err)
	}
	if fold().String() != "900" {
		t.Fatalf("the preview changed the ledger to %s", fold())
	}
	if _, err := svc.UndoImport(ctx, userID, *res.JobID); err != nil {
		t.Fatal(err)
	}
	if fold().String() != "1000" || posQty().String() != "1000" {
		t.Fatalf("after undo fold=%s pos=%s, want 1000", fold(), posQty())
	}
	for _, left := range []any{&model.AccountBalanceObservation{}, &model.BalanceAnchor{}} {
		var n int64
		if err := g.Model(left).Where("account_id = ?", accountID).Count(&n).Error; err != nil || n != 0 {
			t.Errorf("%T left after undo: %d, %v", left, n, err)
		}
	}
}

func TestUndoImport_RevertsStatementPositions(t *testing.T) {
	svc, userID, accountID, g := newImportSvc(t)
	svc = svc.WithStatementPositions(g, repository.NewAssetRepository(g))
	ctx := context.Background()
	symbol := fmt.Sprintf("U%d", time.Now().UnixNano()%1_000_000_000)
	t.Cleanup(func() { g.Unscoped().Where("symbol IN ?", []string{symbol, symbol + "X"}).Delete(&model.Asset{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{}) })
	t.Cleanup(func() { g.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{}) })

	res, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("b.pdf", "brokerage-bytes"), brokerageExtraction(symbol, "12.5", "1100.00"), true, nil)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	var asset model.Asset
	if err := g.Where("symbol = ?", symbol).First(&asset).Error; err != nil {
		t.Fatal(err)
	}
	txRepo := repository.NewTransactionRepository(g)
	q, _ := txRepo.FoldQuantity(ctx, userID, accountID, asset.ID)
	if !q.IsZero() {
		t.Fatalf("snapshot changed ledger to %s, want 0", q)
	}
	if _, err := svc.UndoImport(ctx, userID, *res.JobID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	q, _ = txRepo.FoldQuantity(ctx, userID, accountID, asset.ID)
	var p model.Position
	g.Where("account_id = ? AND asset_id = ?", accountID, asset.ID).First(&p)
	if !q.IsZero() || !p.Quantity.IsZero() {
		t.Errorf("after undo holding fold=%s position=%s, want 0/0", q, p.Quantity)
	}
	var live int64
	g.Model(&model.Transaction{}).Where("account_id = ?", accountID).Count(&live)
	if live != 0 {
		t.Errorf("live rows after undo = %d, want 0", live)
	}
}

// Statements do not depend on each other, so either can go first (it used to be
// the newest, #489).
func TestUndoImport_AnyOrder(t *testing.T) {
	svc, userID, accountID, g := newImportSvc(t)
	svc = svc.WithStatementPositions(g, repository.NewAssetRepository(g))
	ctx := context.Background()
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{}) })
	t.Cleanup(func() { g.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{}) })

	var acct model.Account
	if err := g.First(&acct, accountID).Error; err != nil {
		t.Fatal(err)
	}
	desc := "seed"
	if err := g.Create(&model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: acct.PrimaryQuoteAssetID, Kind: model.KindOpeningBalance,
		Amount: decimal.NewFromInt(1000), Description: &desc, TransactionDate: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), Source: "system",
	}).Error; err != nil {
		t.Fatal(err)
	}
	res1, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("may.pdf", "may-bytes"), stmtExtraction("900.00"), true, nil)
	if err != nil {
		t.Fatalf("import 1: %v", err)
	}
	bal, at, _ := ingestion.ParseClosingBalance("880.00", "2026-06-30")
	ex2 := &ingestion.Extraction{
		Source:           "pdf",
		Rows:             []ingestion.ParsedRow{ingestion.NewRow(1, "2026-06-10", "-20.00", "Water", 1)},
		ClosingBalance:   &bal,
		ClosingBalanceAt: &at,
	}
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("jun.pdf", "jun-bytes"), ex2, true, nil); err != nil {
		t.Fatalf("import 2: %v", err)
	}
	txRepo := repository.NewTransactionRepository(g)
	assertFold(t, txRepo, userID, accountID, acct.PrimaryQuoteAssetID, "880")
	h, err := svc.ListImportHistory(ctx, userID, accountID)
	if err != nil || len(h) != 2 {
		t.Fatalf("history len=%d err=%v", len(h), err)
	}
	for _, e := range h {
		if !e.CanUndo || e.UndoBlockedBy != nil {
			t.Errorf("import %d can_undo=%v blocked by %v", e.JobID, e.CanUndo, e.UndoBlockedBy)
		}
	}
	if _, err := svc.UndoImport(ctx, userID, *res1.JobID); err != nil {
		t.Fatalf("undo older: %v", err)
	}
	// June still says 880, and one adjustment covers what May explained.
	assertFold(t, txRepo, userID, accountID, acct.PrimaryQuoteAssetID, "880")
	var adjustments []model.Transaction
	if err := g.Where("account_id = ? AND kind = ?", accountID, model.KindAdjustment).Find(&adjustments).Error; err != nil {
		t.Fatal(err)
	}
	if len(adjustments) != 1 || adjustments[0].Amount.String() != "-100" {
		t.Errorf("adjustments = %+v, want one of -100", adjustments)
	}
	if _, err := svc.UndoImport(ctx, userID, h[0].JobID); err != nil {
		t.Fatalf("undo newer: %v", err)
	}
	assertFold(t, txRepo, userID, accountID, acct.PrimaryQuoteAssetID, "1000")
}
