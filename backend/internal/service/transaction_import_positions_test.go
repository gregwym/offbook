package service_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

func brokerageExtraction(symbol, qty, closing string) *ingestion.Extraction {
	asOf := time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC)
	bal, at, _ := ingestion.ParseClosingBalance(closing, "2026-05-31")
	return &ingestion.Extraction{
		Source: "pdf",
		Rows: []ingestion.ParsedRow{
			ingestion.NewRow(1, "2026-05-15", "100.00", "Dividend", 0.95),
		},
		Positions: []ingestion.ParsedPosition{
			ingestion.NewPosition(1, symbol, "Fixture Fund", "fund", qty, "10", "", "", asOf, 0.95),
			ingestion.NewPosition(2, symbol+"X", "", "fund", "lots", "", "", "", asOf, 0.95),
		},
		ClosingBalance:   &bal,
		ClosingBalanceAt: &at,
	}
}

// TestImportStatement_PositionsReconcile: preview shows positions + resulting
// adjustments and writes nothing; commit reconciles through ReconcilePosition;
// a repeat commit is a no-op (idempotent); a changed statement writes an
// adjustment linked to its observation.
func TestImportStatement_PositionsReconcile(t *testing.T) {
	svc, userID, accountID, g := newImportSvc(t)
	assets := repository.NewAssetRepository(g)
	svc = svc.WithStatementPositions(g, assets)
	ctx := context.Background()
	symbol := fmt.Sprintf("T%d", time.Now().UnixNano()%1_000_000_000)

	t.Cleanup(func() { g.Unscoped().Where("symbol IN ?", []string{symbol, symbol + "X"}).Delete(&model.Asset{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{}) })
	t.Cleanup(func() { g.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{}) })

	// Preview: nothing written, new asset flagged, effects computed.
	prev, err := statementfile.Rows(ctx, svc, service.ImportReview{}, userID, accountID, brokerageExtraction(symbol, "12.5", "1100.00"), false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(prev.Positions) != 2 {
		t.Fatalf("positions = %d, want 2", len(prev.Positions))
	}
	p0 := prev.Positions[0]
	if p0.AssetStatus != service.AssetNew || p0.Effect == nil || !p0.Effect.Adjustment.Equal(decimal.RequireFromString("12.5")) || p0.Effect.Kind != "pending" {
		t.Errorf("position preview = %+v effect=%+v", p0, p0.Effect)
	}
	if prev.Positions[1].Error == "" || prev.Positions[1].Effect != nil {
		t.Errorf("invalid position must carry an error and no effect: %+v", prev.Positions[1])
	}
	// The portfolio total includes securities. Only the dividend changes cash.
	if cb := prev.ClosingBalance; cb != nil {
		t.Errorf("closing balance preview = %+v", cb)
	}
	var n int64
	g.Model(&model.AccountBalanceObservation{}).Where("account_id = ?", accountID).Count(&n)
	if n != 0 {
		t.Fatalf("preview wrote %d observations", n)
	}

	// Commit.
	res, err := statementfile.Rows(ctx, svc, service.ImportReview{}, userID, accountID, brokerageExtraction(symbol, "12.5", "1100.00"), true)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if res.InsertedCount != 1 || res.PositionsReconciled != 1 || res.AdjustmentsWritten != 0 {
		t.Errorf("commit result inserted=%d reconciled=%d adjustments=%d", res.InsertedCount, res.PositionsReconciled, res.AdjustmentsWritten)
	}
	asset, err := assets.GetBySymbolKind(ctx, symbol, "fund")
	if err != nil {
		t.Fatalf("asset not created: %v", err)
	}
	txRepo := repository.NewTransactionRepository(g)
	assertFold(t, txRepo, userID, accountID, asset.ID, "0")
	assertFold(t, txRepo, userID, accountID, usdID(t, g, accountID), "100")
	var pos model.Position
	if err := g.Where("account_id = ? AND asset_id = ?", accountID, asset.ID).First(&pos).Error; err != nil || !pos.Quantity.IsZero() {
		t.Errorf("position row = %+v err=%v", pos, err)
	}

	// Re-import identical: no new reconciling rows, no duplicate flows.
	res, err = statementfile.Rows(ctx, svc, service.ImportReview{}, userID, accountID, brokerageExtraction(symbol, "12.5", "1100.00"), true)
	if err != nil {
		t.Fatalf("re-commit: %v", err)
	}
	if res.InsertedCount != 0 || res.AdjustmentsWritten != 0 {
		t.Errorf("re-import must be a no-op: inserted=%d adjustments=%d", res.InsertedCount, res.AdjustmentsWritten)
	}
	assertFold(t, txRepo, userID, accountID, asset.ID, "0")

	// A later summary can omit both the holdings page and new transactions.
	// The existing fund is enough evidence that its total is not cash.
	summary := brokerageExtraction(symbol, "12.5", "2000")
	summary.Positions, summary.Rows = nil, nil
	preview, err := statementfile.Rows(ctx, svc, service.ImportReview{}, userID, accountID, summary, false)
	if err != nil || preview.ClosingBalance != nil || preview.Rows == nil {
		t.Fatalf("summary preview = %+v, err = %v", preview, err)
	}
	if _, err := statementfile.Rows(ctx, svc, service.ImportReview{}, userID, accountID, summary, true); err != nil {
		t.Fatal(err)
	}
	assertFold(t, txRepo, userID, accountID, usdID(t, g, accountID), "100")

	// A later statement reports a different quantity without altering the ledger.
	prev, _ = statementfile.Rows(ctx, svc, service.ImportReview{}, userID, accountID, brokerageExtraction(symbol, "15", "1100.00"), false)
	if e := prev.Positions[0].Effect; prev.Positions[0].AssetStatus != service.AssetExisting || e.Kind != "pending" || !e.Adjustment.Equal(decimal.RequireFromString("15")) {
		t.Errorf("drift preview effect = %+v", e)
	}
	if _, err = statementfile.Rows(ctx, svc, service.ImportReview{}, userID, accountID, brokerageExtraction(symbol, "15", "1100.00"), true); err != nil {
		t.Fatal(err)
	}
	assertFold(t, txRepo, userID, accountID, asset.ID, "0")
	n = 0
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", accountID, model.KindAdjustment).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("adjustments = %d err=%v", n, err)
	}
	var obs model.AccountBalanceObservation
	if err := g.Where("account_id = ? AND asset_id = ?", accountID, asset.ID).Last(&obs).Error; err != nil || !obs.ObservedQuantity.Equal(decimal.NewFromInt(15)) {
		t.Fatalf("latest observation = %+v err=%v", obs, err)
	}
}

// The first uploaded statement can be a cover sheet with only a total.
func TestImportStatement_BrokerageTotalOnly(t *testing.T) {
	for _, kind := range []string{"investment", "crypto"} {
		t.Run(kind, func(t *testing.T) {
			svc, userID, accountID, db := newImportSvc(t)
			svc.WithStatementPositions(db, repository.NewAssetRepository(db))
			if err := db.Model(&model.Account{}).Where("id = ?", accountID).Update("account_type", kind).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Where("account_id = ?", accountID).Delete(&model.IngestionJob{}) })
			total, at, _ := ingestion.ParseClosingBalance("1000", "2026-05-31")
			ext := &ingestion.Extraction{Source: "pdf", ClosingBalance: &total, ClosingBalanceAt: &at}
			ctx := context.Background()
			draft := stagedStatement(t, svc, userID, accountID, ext).Preview
			if draft.Rows == nil || draft.ClosingBalance != nil {
				t.Fatalf("ambiguous summary preview = %+v", draft)
			}
			if _, err := svc.Reviewing(service.ImportReview{Version: draft.Version}).CommitJob(ctx, userID, *draft.JobID, nil); err != nil {
				t.Fatal(err)
			}
			if got := liveTxnCount(t, db, accountID); got != 0 {
				t.Fatalf("total-only summary wrote %d ledger rows", got)
			}
		})
	}
}

// A holding whose symbol fits two assets is listed with the reason and left
// out; the transactions and the other holdings still import.
func TestImportUnresolvedHoldingKeepsRest(t *testing.T) {
	svc, userID, accountID, g := newAtomicImportSvc(t)
	if err := g.Model(&model.Account{}).Where("id = ?", accountID).Update("account_type", "investment").Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	assets := repository.NewAssetRepository(g)
	suffix := time.Now().Format("150405.000000")
	twice := "TW" + suffix
	symbols := []string{twice, "ONE" + suffix, "NEW" + suffix}
	t.Cleanup(func() {
		g.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{})
		g.Where("account_id = ?", accountID).Delete(&model.Position{})
		g.Where("symbol IN ?", symbols).Delete(&model.Asset{})
	})
	for _, a := range [][2]string{{twice, model.AssetKindEquity}, {twice, model.AssetKindCrypto}, {symbols[1], model.AssetKindEquity}} {
		if _, err := assets.EnsureBySymbolKind(ctx, a[0], a[1], a[0]); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC)
	holding := func(line int, symbol, kind string) ingestion.ParsedPosition {
		return ingestion.ParsedPosition{Line: line, Symbol: symbol, AssetKind: kind, Quantity: decimal.NewFromInt(2), AsOf: at, Confidence: 1}
	}
	view := stagedStatement(t, svc, userID, accountID, &ingestion.Extraction{Source: "pdf", Rows: importRows(), Positions: []ingestion.ParsedPosition{
		holding(1, twice, ""), holding(2, symbols[1], ""), holding(3, symbols[2], model.AssetKindFund),
	}})
	left := func(positions []service.PositionPreview) (out []string) {
		for _, p := range positions {
			if p.Error != "" {
				out = append(out, p.Symbol)
			}
		}
		return out
	}
	if got := left(view.Preview.Positions); len(got) != 1 || got[0] != twice || len(view.Preview.Positions) != 3 {
		t.Fatalf("preview = %+v", view.Preview.Positions)
	}
	res := commitStatement(t, svc, userID, view)
	if got := left(res.Positions); len(got) != 1 || got[0] != twice || res.InsertedCount != 3 || res.PositionsReconciled != 2 {
		t.Fatalf("result = %+v", res)
	}
}

// Money stated in another currency is kept in that currency.
func TestImportRowInAnotherCurrency(t *testing.T) {
	svc, userID, accountID, g := newAtomicImportSvc(t)
	cny := testutil.LookupAssetID(t, g, "CNY", model.AssetKindFiat)
	row := ingestion.NewRow(1, "2026-05-15", "-30", "Tea", 1)
	row.Currency = "CNY"
	unknown := ingestion.NewRow(2, "2026-05-16", "-9", "Stall", 1)
	unknown.Currency = "ZZZ"
	view := stagedStatement(t, svc, userID, accountID, &ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{row, unknown}})
	if rows := view.Preview.Rows; rows[0].Currency != "CNY" || rows[1].Status != service.ImportError || rows[1].Error != "ZZZ differs from the account's USD" {
		t.Fatalf("preview = %+v", rows)
	}
	commitStatement(t, svc, userID, view)
	var stored []model.Transaction
	if err := g.Where("account_id = ?", accountID).Find(&stored).Error; err != nil || len(stored) != 1 || stored[0].AssetID != cny {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
}

// A statement in another currency keeps its rows and closing balance in it.
func TestImportStatementInAnotherCurrency(t *testing.T) {
	for _, tc := range []struct{ currency, kept string }{{"CNY", "CNY"}, {"ZZZ", ""}} {
		t.Run(tc.currency, func(t *testing.T) {
			svc, userID, accountID, g := newAtomicImportSvc(t)
			t.Cleanup(func() {
				g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{})
				g.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{})
			})
			total, at, _ := ingestion.ParseClosingBalance("100", "2026-05-31")
			page := checkingPage(ingestion.StatementSummary{})
			page.Currency = tc.currency
			view := stagedStatement(t, svc, userID, accountID, &ingestion.Extraction{
				Source: "pdf", Statement: page, ClosingBalance: &total, ClosingBalanceAt: &at,
				Rows: []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "-30", "Tea", 1)},
			})
			if tc.kept == "" {
				if p := view.Preview; p.ClosingBalance != nil || p.Rows[0].Status != service.ImportError {
					t.Fatalf("preview = %+v", p)
				}
				return
			}
			if p := view.Preview; p.ClosingBalance == nil || p.ClosingBalance.Symbol != tc.kept || p.Rows[0].Currency != tc.kept {
				t.Fatalf("preview = %+v", p)
			}
			commitStatement(t, svc, userID, view)
			kept := testutil.LookupAssetID(t, g, tc.kept, model.AssetKindFiat)
			for _, table := range []any{&model.Transaction{}, &model.AccountBalanceObservation{}} {
				var all, foreign int64
				if err := g.Model(table).Where("account_id = ?", accountID).Count(&all).Error; err != nil {
					t.Fatal(err)
				}
				if err := g.Model(table).Where("account_id = ? AND asset_id = ?", accountID, kept).Count(&foreign).Error; err != nil {
					t.Fatal(err)
				}
				if all == 0 || all != foreign {
					t.Fatalf("%T: %d of %d in %s", table, foreign, all, tc.kept)
				}
			}
		})
	}
}

func usdID(t *testing.T, g *gorm.DB, accountID int64) int64 {
	t.Helper()
	var a model.Account
	if err := g.First(&a, accountID).Error; err != nil {
		t.Fatal(err)
	}
	return a.PrimaryQuoteAssetID
}

// TestImportStatement_LiabilityClosingBalanceSigned: a credit-card closing
// balance arrives as the signed account value (the extractor contract) and is
// kept as-is: an amount owed stays negative, a credit stays positive (#670),
// and preview, observation, ledger and position agree; a re-import is a no-op.
func TestImportStatement_LiabilityClosingBalanceSigned(t *testing.T) {
	for _, tc := range []struct{ name, closing string }{
		{"owed", "-450.00"},
		{"in credit", "20.00"},
		{"zero", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, userID, accountID, g := newImportSvc(t)
			svc = svc.WithStatementPositions(g, repository.NewAssetRepository(g))
			if err := g.Model(&model.Account{}).Where("id = ?", accountID).Update("account_type", "credit_card").Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
			t.Cleanup(func() { g.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{}) })
			ctx := context.Background()
			want := decimal.RequireFromString(tc.closing)
			bal, at, _ := ingestion.ParseClosingBalance(tc.closing, "2026-05-31")
			ext := &ingestion.Extraction{
				Source:           "pdf",
				Rows:             []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-20", "-30.00", "Card purchase", 0.95)},
				ClosingBalance:   &bal,
				ClosingBalanceAt: &at,
			}
			prev, err := statementfile.Rows(ctx, svc, service.ImportReview{}, userID, accountID, ext, false)
			if err != nil {
				t.Fatal(err)
			}
			if prev.ClosingBalance == nil || !prev.ClosingBalance.Reported.Equal(want) || prev.Balance == nil || !prev.Balance.After.Equal(want) || len(prev.Balance.Adjustments) != 0 {
				t.Fatalf("preview = %+v %+v, want balance %s", prev.ClosingBalance, prev.Balance, want)
			}
			txRepo := repository.NewTransactionRepository(g)
			cash := usdID(t, g, accountID)
			for range 2 {
				if _, err := statementfile.Rows(ctx, svc, service.ImportReview{}, userID, accountID, ext, true); err != nil {
					t.Fatal(err)
				}
				assertFold(t, txRepo, userID, accountID, cash, tc.closing)
				var pos model.Position
				if err := g.Where("account_id = ? AND asset_id = ?", accountID, cash).First(&pos).Error; err != nil {
					t.Fatalf("position: %v", err)
				}
				if !pos.Quantity.Equal(want) {
					t.Errorf("position = %s, want %s", pos.Quantity, want)
				}
			}
			var obs []model.AccountBalanceObservation
			if err := g.Where("account_id = ?", accountID).Find(&obs).Error; err != nil {
				t.Fatal(err)
			}
			for _, o := range obs {
				if !o.ObservedQuantity.Equal(want) {
					t.Errorf("observation = %s, want %s", o.ObservedQuantity, want)
				}
			}
			var rows []model.Transaction
			if err := g.Where("account_id = ? AND kind IN ?", accountID, []string{model.KindOpeningBalance, model.KindAdjustment}).Find(&rows).Error; err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].Kind != model.KindOpeningBalance || !rows[0].Amount.Equal(want.Add(decimal.NewFromInt(30))) {
				t.Errorf("reconciling rows = %+v, want one opening", rows)
			}
		})
	}
}

// A holdings export states units and cash. Importing it adds reports to compare
// with and no money movement, and Undo takes them back (#720).
func TestImportHoldingsExport(t *testing.T) {
	svc, userID, accountID, db := newAtomicImportSvc(t)
	if err := db.Model(&model.Account{}).Where("id = ?", accountID).Update("account_type", "crypto").Error; err != nil {
		t.Fatal(err)
	}
	symbol := "H" + time.Now().Format("150405000000")
	t.Cleanup(func() { db.Unscoped().Where("symbol = ?", symbol).Delete(&model.Asset{}) })
	t.Cleanup(func() { db.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
	t.Cleanup(func() { db.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{}) })

	file := "Symbol,Quantity,Price,Market Value,As Of\n" + symbol + ",10,100,1000,2026-05-31\nCash,,,25.50,2026-05-31\n"
	doc := ingestion.Document{Filename: "positions.csv", MIME: "text/csv", Data: []byte(file)}
	ext, err := ingestion.CSVExtractor{}.Extract(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := statementfile.Import(t.Context(), svc, service.ImportReview{}, userID, accountID, doc, ext, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := preview.Positions; len(p) != 1 || p[0].AssetKind != model.AssetKindCrypto || p[0].Effect == nil || preview.NewCount != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	if _, err := statementfile.Import(t.Context(), svc, service.ImportReview{}, userID, accountID, doc, ext, true, nil); err != nil {
		t.Fatal(err)
	}
	reports := func() string {
		var rows []model.AccountBalanceObservation
		if err := db.Where("account_id = ?", accountID).Order("report_kind DESC").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, r := range rows {
			out += fmt.Sprintf("%s %s %s;", r.ReportKind, r.ObservedQuantity, r.AsOf.UTC().Format(time.DateOnly))
		}
		return out
	}
	if got, want := reports(), "position 10 2026-05-31;closing 25.5 2026-05-31;"; got != want {
		t.Fatalf("reports = %s, want %s", got, want)
	}
	if n := liveTxnCount(t, db, accountID); n != 0 {
		t.Fatalf("a snapshot posted %d entries", n)
	}
	history, err := svc.ListImportHistory(t.Context(), userID, accountID)
	if err != nil || len(history) != 1 || !history[0].CanUndo {
		t.Fatalf("history = %+v, err %v", history, err)
	}
	if _, err := svc.UndoImport(t.Context(), userID, history[0].JobID); err != nil {
		t.Fatal(err)
	}
	if got := reports(); got != "" {
		t.Fatalf("after undo: %s", got)
	}
}

func holdingsFile(t *testing.T, body string) (ingestion.Document, *ingestion.Extraction) {
	t.Helper()
	doc := ingestion.Document{Filename: "positions.csv", MIME: "text/csv", Data: []byte("Symbol,Quantity,As Of\n" + body)}
	ext, err := ingestion.CSVExtractor{}.Extract(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	return doc, ext
}

// A file that names no kind can mean a share or a coin with the same symbol.
func TestImportHoldingsSameSymbolShareAndCoin(t *testing.T) {
	for _, tc := range []struct {
		name, account string
		exist         []string
		held          string
		want          string // the kind, or empty when the file must say it
		status        service.AssetStatus
	}{
		{"coin account, only the share exists", "crypto", []string{"equity"}, "", "crypto", service.AssetNew},
		{"coin account, both exist", "crypto", []string{"equity", "crypto"}, "", "crypto", service.AssetExisting},
		{"brokerage, only the coin exists", "investment", []string{"crypto"}, "", "", ""},
		{"brokerage, both exist", "investment", []string{"equity", "crypto"}, "", "", ""},
		{"brokerage that holds the coin", "investment", []string{"equity", "crypto"}, "crypto", "crypto", service.AssetExisting},
		{"brokerage, only the share exists", "investment", []string{"equity"}, "", "equity", service.AssetExisting},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, userID, accountID, db := newAtomicImportSvc(t)
			if err := db.Model(&model.Account{}).Where("id = ?", accountID).Update("account_type", tc.account).Error; err != nil {
				t.Fatal(err)
			}
			symbol := "K" + time.Now().Format("150405000000")
			t.Cleanup(func() { db.Unscoped().Where("symbol = ?", symbol).Delete(&model.Asset{}) })
			t.Cleanup(func() { db.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
			t.Cleanup(func() { db.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{}) })
			for _, kind := range tc.exist {
				asset := model.Asset{Symbol: symbol, Kind: kind}
				if err := db.Create(&asset).Error; err != nil {
					t.Fatal(err)
				}
				if kind == tc.held {
					if err := db.Create(&model.Position{UserID: userID, AccountID: accountID, AssetID: asset.ID, Quantity: decimal.NewFromInt(1)}).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			doc, ext := holdingsFile(t, symbol+",10,2026-05-31\n")
			preview, err := statementfile.Import(t.Context(), svc, service.ImportReview{}, userID, accountID, doc, ext, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			p := preview.Positions[0]
			if (tc.want == "") != (p.Error != "") || p.AssetStatus != tc.status || (tc.want != "" && p.AssetKind != tc.want) {
				t.Fatalf("preview = %+v", p)
			}
			if tc.want == "" {
				return
			}
			if _, err := statementfile.Import(t.Context(), svc, service.ImportReview{}, userID, accountID, doc, ext, true, nil); err != nil {
				t.Fatal(err)
			}
			var kinds []string
			if err := db.Raw("SELECT a.kind FROM account_balance_observations o JOIN assets a ON a.id = o.asset_id WHERE o.account_id = ?", accountID).Scan(&kinds).Error; err != nil || len(kinds) != 1 || kinds[0] != tc.want {
				t.Fatalf("saved %v, err %v", kinds, err)
			}
		})
	}
}

// A file can be the whole account or a part of it. What it leaves out changes
// only when the owner says it is the whole account.
func TestImportHoldingsLeftOut(t *testing.T) {
	svc, userID, accountID, db := newAtomicImportSvc(t)
	prefix := "L" + time.Now().Format("150405000000")
	t.Cleanup(func() { db.Unscoped().Where("symbol LIKE ?", prefix+"%").Delete(&model.Asset{}) })
	t.Cleanup(func() { db.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
	t.Cleanup(func() { db.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{}) })
	t.Cleanup(func() { db.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{}) })
	hold := func(name string, day int) {
		t.Helper()
		asset := model.Asset{Symbol: prefix + name, Kind: model.AssetKindEquity}
		if err := db.Create(&asset).Error; err != nil {
			t.Fatal(err)
		}
		for _, row := range []any{
			&model.Transaction{UserID: userID, AccountID: accountID, AssetID: asset.ID, Amount: decimal.NewFromInt(4), Kind: model.KindTradeLeg, Source: "manual", TransactionDate: time.Date(2026, 5, day, 0, 0, 0, 0, time.UTC)},
			&model.Position{UserID: userID, AccountID: accountID, AssetID: asset.ID, Quantity: decimal.NewFromInt(4)},
		} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	hold("KEPT", 1)
	hold("GONE", 1)
	hold("ZERO", 1)
	hold("LATER", 25) // bought after the day of the file
	doc, ext := holdingsFile(t, prefix+"KEPT,4,2026-05-20\n"+prefix+"ZERO,0,2026-05-20\n")

	reports := func() string {
		t.Helper()
		var rows []string
		if err := db.Raw(`SELECT substr(a.symbol, ?) || ' ' || trim_scale(o.observed_quantity) FROM account_balance_observations o
			JOIN assets a ON a.id = o.asset_id WHERE o.account_id = ? ORDER BY a.symbol`, len(prefix)+1, accountID).Scan(&rows).Error; err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(rows)
	}
	undo := func() {
		t.Helper()
		history, err := svc.ListImportHistory(t.Context(), userID, accountID)
		if err != nil || len(history) == 0 {
			t.Fatalf("history %+v, err %v", history, err)
		}
		if _, err := svc.UndoImport(t.Context(), userID, history[0].JobID); err != nil {
			t.Fatal(err)
		}
		if got := reports(); got != "[]" {
			t.Fatalf("after undo: %s", got)
		}
	}
	run := func(review service.ImportReview, commit bool) *service.ImportResult {
		t.Helper()
		res, err := statementfile.Import(t.Context(), svc, review, userID, accountID, doc, ext, commit, nil)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	preview := run(service.ImportReview{}, false)
	if a := preview.Absent; len(a) != 1 || a[0].Symbol != prefix+"GONE" || !a[0].Quantity.Equal(decimal.NewFromInt(4)) {
		t.Fatalf("left out = %+v", a)
	}
	run(service.ImportReview{}, true)
	if got := reports(); got != "[KEPT 4 ZERO 0]" {
		t.Fatalf("part of an account: %s", got)
	}
	undo()

	whole := service.ImportReview{AbsentSold: true}
	whole.Version = run(whole, false).Version
	run(whole, true)
	if got := reports(); got != "[GONE 0 KEPT 4 ZERO 0]" {
		t.Fatalf("whole account: %s", got)
	}
	if n := liveTxnCount(t, db, accountID); n != 4 {
		t.Fatalf("%d entries, want the 4 trades", n)
	}
	undo()

	// Nothing is reported as sold from a preview the ledger has moved past.
	hold("NEW", 2)
	if _, err := statementfile.Import(t.Context(), svc, whole, userID, accountID, doc, ext, true, nil); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("stale preview: %v", err)
	}
}

// What was bought after the day of a file is not missing from it.
func TestImportHoldingsKeepTheirDay(t *testing.T) {
	svc, userID, accountID, db := newAtomicImportSvc(t)
	symbol := "C" + time.Now().Format("150405000000")
	t.Cleanup(func() { db.Unscoped().Where("symbol = ?", symbol).Delete(&model.Asset{}) })
	t.Cleanup(func() { db.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
	t.Cleanup(func() { db.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{}) })
	asset := model.Asset{Symbol: symbol, Kind: model.AssetKindEquity}
	if err := db.Create(&asset).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&model.Transaction{UserID: userID, AccountID: accountID, AssetID: asset.ID, Amount: decimal.NewFromInt(4), Kind: model.KindTradeLeg, Source: "manual", TransactionDate: time.Date(2026, 5, 25, 0, 0, 0, 0, time.UTC)},
		&model.Position{UserID: userID, AccountID: accountID, AssetID: asset.ID, Quantity: decimal.NewFromInt(4)},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for file, want := range map[string]int{
		"Cash,25.50,2026-05-20\n":                0,
		"Cash,25.50,2026-05-31\n":                1,
		symbol + "X,1,2026-05-20\nCash,25.50,\n": 0,
		symbol + "X,1,2026-05-31\nCash,25.50,\n": 1,
	} {
		doc, ext := holdingsFile(t, file)
		preview, err := statementfile.Import(t.Context(), svc, service.ImportReview{}, userID, accountID, doc, ext, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(preview.Absent) != want {
			t.Fatalf("%q left out %+v, want %d", file, preview.Absent, want)
		}
	}
}

// A save reads its own writes inside the transaction: a ticker whose rows
// create a fund asset and whose position names no kind must book that position
// to the same fund, not create a second equity asset. A holding printed by
// name only makes the save read the account's holdings before those writes.
func TestImportStatement_SaveReadsItsOwnWrites(t *testing.T) {
	svc, userID, accountID, g := newAtomicImportSvc(t)
	ctx := context.Background()
	if err := g.Model(&model.Account{}).Where("id = ?", accountID).Update("account_type", "investment").Error; err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1_000_000_000)
	heldSymbol, etfSymbol := "H"+suffix, "E"+suffix
	display := "Example Holdings " + suffix
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", accountID).Delete(&model.SourceRecord{})
		g.Unscoped().Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{})
		g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{})
		g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{})
		g.Unscoped().Where("symbol IN ?", []string{heldSymbol, etfSymbol}).Delete(&model.Asset{})
	})
	held, err := repository.NewAssetRepository(g).EnsureBySymbolKind(ctx, heldSymbol, model.AssetKindEquity, display)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Create(&model.Position{UserID: userID, AccountID: accountID, AssetID: held.ID, Quantity: decimal.NewFromInt(1)}).Error; err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC)
	row := ingestion.NewRow(1, "2026-05-15", "-1000.00", "Buy Example ETF", 1)
	row = ingestion.WithActivity(row, "buy", etfSymbol, model.AssetKindFund, "10", "-1000.00", "Buy Example ETF")
	ext := &ingestion.Extraction{
		Source: "pdf",
		Rows:   []ingestion.ParsedRow{row},
		Positions: []ingestion.ParsedPosition{
			{Line: 1, Symbol: "EXAMPLE-HOLDINGS", Name: "Example Holdings", Security: display, AssetKind: model.AssetKindEquity, Quantity: decimal.NewFromInt(1), AsOf: at, Confidence: 1},
			{Line: 2, Symbol: etfSymbol, Name: "Example ETF", AssetKind: "", Quantity: decimal.NewFromInt(10), AsOf: at, Confidence: 1},
		},
	}
	view := stagedStatement(t, svc, userID, accountID, ext)
	if res := commitStatement(t, svc, userID, view); res.InsertedCount == 0 {
		t.Fatalf("inserted = %d, want rows", res.InsertedCount)
	}
	var assets []model.Asset
	if err := g.Where("symbol = ?", etfSymbol).Find(&assets).Error; err != nil {
		t.Fatal(err)
	}
	if len(assets) != 1 || assets[0].Kind != model.AssetKindFund {
		t.Fatalf("assets for %s = %+v, want one fund", etfSymbol, assets)
	}
	etfID := assets[0].ID
	var flow model.Transaction
	if err := g.Where("account_id = ? AND asset_id = ?", accountID, etfID).First(&flow).Error; err != nil {
		t.Fatalf("flow on fund asset %d: %v", etfID, err)
	}
	var obs model.AccountBalanceObservation
	if err := g.Where("account_id = ? AND report_kind = ?", accountID, "position").Last(&obs).Error; err != nil {
		t.Fatalf("position observation: %v", err)
	}
	if obs.AssetID != etfID || !obs.ObservedQuantity.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("position observation = %+v, want asset %d quantity 10", obs, etfID)
	}
	var pos model.Position
	if err := g.Where("account_id = ? AND asset_id = ?", accountID, etfID).First(&pos).Error; err != nil {
		t.Fatalf("position on fund asset %d: %v", etfID, err)
	}
	if !pos.Quantity.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("position quantity = %s, want 10", pos.Quantity)
	}
}
