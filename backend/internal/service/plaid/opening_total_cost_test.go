package plaid_test

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

func openingWithFilledCost(t *testing.T, b redrawBook, cost string) (int64, decimal.Decimal) {
	t.Helper()
	var opening model.Transaction
	if err := b.db.Where("account_id = ? AND asset_id = ? AND kind = ? AND deleted_at IS NULL",
		b.account.ID, b.stock.ID, model.KindOpeningBalance).First(&opening).Error; err != nil {
		t.Fatalf("load opening: %v", err)
	}
	if !opening.Amount.Equal(decimal.NewFromInt(40)) {
		t.Fatalf("opening quantity = %s, want 40", opening.Amount)
	}
	filled := decimal.RequireFromString(cost)
	if err := b.db.Model(&model.Transaction{}).Where("id = ?", opening.ID).Update("total_cost", filled).Error; err != nil {
		t.Fatal(err)
	}
	return opening.ID, filled
}

func openingCost(t *testing.T, b redrawBook, id int64) (decimal.Decimal, decimal.NullDecimal) {
	t.Helper()
	var row struct {
		Amount    decimal.Decimal
		TotalCost decimal.NullDecimal
	}
	if err := b.db.Raw("SELECT amount, total_cost FROM transactions WHERE id = ?", id).Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row.Amount, row.TotalCost
}

// A sync that reports the same quantity leaves the opening and its filled cost alone.
func TestOpeningTotalCostSurvivesSameQuantitySync(t *testing.T) {
	b := newRedrawBook(t, 100)
	openingID, filled := openingWithFilledCost(t, b, "500")
	if err := b.f.sync(b.now.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	amount, cost := openingCost(t, b, openingID)
	if !amount.Equal(decimal.NewFromInt(40)) {
		t.Fatalf("quantity after same-quantity sync = %s, want 40", amount)
	}
	if !cost.Valid || !cost.Decimal.Equal(filled) {
		t.Fatalf("total_cost after same-quantity sync = %v, want 500", cost)
	}
}

// When the system changes the opening quantity, a filled cost no longer
// describes the batch and the holding's cost is unknown again.
func TestOpeningTotalCostClearsWhenSystemChangesQuantity(t *testing.T) {
	b := newRedrawBook(t, 100)
	openingID, _ := openingWithFilledCost(t, b, "500")
	in := ingestion.ParsedRow{Line: 4, Date: may2026(3, 15), Amount: decimal.NewFromInt(4), Symbol: "STKTOTAL", AssetKind: model.AssetKindEquity, Activity: "transfer", Description: "Received", Confidence: 1}
	b.bring("shares", service.ImportReview{Matches: map[int]int64{3: 0}},
		deposit(2, may2026(3, 1), 300), purchase(3, may2026(3, 10), 30, 300), in)
	b.answerSeparately()
	if got := b.opening(b.stock.ID); got != "2026-02-01 6" {
		t.Fatalf("opening after change = %q, want 2026-02-01 6", got)
	}
	amount, cost := openingCost(t, b, openingID)
	if !amount.Equal(decimal.NewFromInt(6)) {
		t.Fatalf("quantity after change = %s, want 6", amount)
	}
	if cost.Valid {
		t.Fatalf("total_cost after quantity change = %s, want cleared", cost.Decimal)
	}
	res, err := valuation.Recompute(t.Context(), repository.NewTransactionRepository(b.db), repository.NewPriceRepository(b.db),
		b.uid, b.account.ID, b.stock.ID, b.account.PrimaryQuoteAssetID)
	if err != nil {
		t.Fatal(err)
	}
	if res.HasCostBasis {
		t.Fatalf("cost after clearing = %s, want unknown", res.CostBasis)
	}
}
