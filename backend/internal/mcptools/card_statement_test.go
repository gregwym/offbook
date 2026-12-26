package mcptools_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

// A linked card that the bank reports lower than the ledger waits for its
// statement. Every view says the same and none of them calls it a problem.
func TestOpenCardDifference(t *testing.T) {
	w := newWorld(t, config.Config{})
	h := w.household()
	card := w.account(h.member, "member-card", "credit_card")
	w.ok(w.db.Model(card).Updates(map[string]any{"plaid_item_id": w.unique("item"), "plaid_account_id": w.unique("card")}).Error)
	w.entry(card, "shoes", "-100", today().AddDate(0, 0, -3))
	w.entry(card, "shoes", "-100", today().AddDate(0, 0, -1))
	add(w, model.Position{UserID: h.member, AccountID: card.ID, AssetID: w.usd, Quantity: decimal.NewFromInt(-200)})
	add(w, model.AccountBalanceObservation{UserID: h.member, AccountID: card.ID, AssetID: w.usd, ObservedQuantity: decimal.NewFromInt(-100), AsOf: time.Now().UTC(), Source: "plaid"})

	c, one := w.connect(h.member), obj{"account_id": card.ID}
	for _, text := range []string{c.read("accounts", obj{"account_type": "credit_card"}), c.read("account", one), c.read("reconciliation", one)} {
		contains(t, text, `"open_difference":"100"`, `"statement_status":"unverified"`, `"needs_attention":false`)
	}
	lacks(t, c.read("account", obj{"account_id": h.theirs.ID}), "open_difference")
}
