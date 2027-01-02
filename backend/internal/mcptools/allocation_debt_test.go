package mcptools_test

import (
	"encoding/json"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

// reports.allocation uses the same allocation rule as Insights: Cash is only
// non-liability money, and an unlinked loan and a credit card are one negative
// Debt item at the end (#1357).
func TestReportsAllocation_ShowsCashAndDebtSeparately(t *testing.T) {
	w := newWorld(t, config.Config{})
	u := w.user("allocation-debt")
	checking := w.account(u, "Checking", "checking")
	card := w.account(u, "Card", "credit_card")
	loan := w.account(u, "Mortgage", "loan")
	hold := func(a *model.Account, quantity string) {
		add(w, model.Position{UserID: u, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, Quantity: decimal.RequireFromString(quantity)})
	}
	hold(checking, "10000")
	hold(card, "-2000")
	hold(loan, "-300000")

	var out struct {
		Data []service.KindValue `json:"data"`
	}
	w.ok(json.Unmarshal([]byte(w.connect(u).read("reports.allocation", nil)), &out))
	if len(out.Data) != 2 || out.Data[0].Kind != "fiat" || out.Data[0].Value != "10000" ||
		out.Data[1].Kind != model.AllocationKindDebt || out.Data[1].Value != "-302000" {
		t.Fatalf("reports.allocation = %+v, want fiat 10000 then debt -302000", out.Data)
	}
}
