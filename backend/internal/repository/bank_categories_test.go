package repository_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

// What the bank says about an entry comes from its latest booked record,
// whether the record names the entry or only its provider id.
func TestBankCategories(t *testing.T) {
	ctx := context.Background()
	g := openTestDB(t)
	uid := seedTestUser(t, g)
	other := seedTestUser(t, g)
	usd := lookupUSDAssetID(t, g)
	mkAccount := func(user int64, name string, typ string) int64 {
		acc := &model.Account{UserID: user, Name: name, InstitutionSlug: "fixture", AccountType: typ, Currency: "USD", PrimaryQuoteAssetID: usd}
		if err := g.Create(acc).Error; err != nil {
			t.Fatalf("seed account: %v", err)
		}
		return acc.ID
	}
	acc1 := mkAccount(uid, "Bank Categories A", "investment")
	acc2 := mkAccount(uid, "Bank Categories B", "checking")
	accOther := mkAccount(other, "Bank Categories Other", "checking")
	items := map[int64]int64{}
	for _, pair := range []struct {
		user, acc int64
		label     string
	}{{uid, acc1, "a1"}, {uid, acc2, "a2"}, {other, accOther, "o1"}} {
		item := model.PlaidItem{UserID: pair.user, PlaidItemID: "bank-cat-item-" + pair.label + "-" + time.Now().Format("150405.000000000"), AccessTokenEnc: []byte("fake"), Status: "active"}
		if err := g.Create(&item).Error; err != nil {
			t.Fatalf("seed item: %v", err)
		}
		items[pair.acc] = item.ID
	}
	t.Cleanup(func() {
		for _, itemID := range items {
			g.Exec("DELETE FROM plaid_source_rows WHERE plaid_item_id = ?", itemID)
			g.Exec("DELETE FROM plaid_items WHERE id = ?", itemID)
		}
		g.Unscoped().Where("user_id IN ?", []int64{uid, other}).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id IN ?", []int64{uid, other}).Delete(&model.Account{})
	})

	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	mkTx := func(user, acc, asset int64, kind string, opts ...func(*model.Transaction)) *model.Transaction {
		tx := &model.Transaction{UserID: user, AccountID: acc, AssetID: asset, Kind: kind, Amount: decimal.NewFromInt(-10), TransactionDate: day, Source: "plaid"}
		for _, opt := range opts {
			opt(tx)
		}
		if err := g.Create(tx).Error; err != nil {
			t.Fatalf("seed tx: %v", err)
		}
		return tx
	}
	rawBank := func(primary, detailed, confidence string) string {
		return `{"personal_finance_category":{"primary":"` + primary + `","detailed":"` + detailed + `","confidence_level":"` + confidence + `"}}`
	}
	sourceSeq := 0
	addSource := func(user, acc int64, txID *int64, providerID, product, event, outcome, raw string, firstSeen time.Time, replaySeen *time.Time) {
		itemID := items[acc]
		lastSeen := firstSeen
		sourceSeq++
		digest := fmt.Sprintf("%s-%s-%s-%d", providerID, outcome, event, sourceSeq)
		row := plaidsource.Row{
			UserID: user, PlaidItemID: itemID, AccountID: &acc, ProviderAccountID: "provider-acct",
			ProviderID: providerID, Product: product, Event: event, BookedDate: day.Format(time.DateOnly),
			PayloadDigest: digest, FirstRequestID: "req", FirstSeenAt: firstSeen, LastSeenAt: lastSeen,
			ReplaySeenAt: replaySeen, Outcome: outcome, TransactionID: txID,
		}
		if err := plaidsource.New(g).Save(ctx, row, raw, ""); err != nil {
			t.Fatalf("seed source: %v", err)
		}
	}

	// Direct link with two revisions: replay_seen_at beats a later first_seen_at.
	direct := mkTx(uid, acc1, usd, model.KindFlow)
	older := time.Date(2026, time.May, 2, 10, 0, 0, 0, time.UTC)
	newerReplay := time.Date(2026, time.May, 3, 10, 0, 0, 0, time.UTC)
	addSource(uid, acc1, &direct.ID, "direct-rev", "bank", "added", "booked", rawBank("FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "LOW"), older, nil)
	addSource(uid, acc1, &direct.ID, "direct-rev", "bank", "modified", "booked", rawBank("TRANSPORTATION", "TRANSPORTATION_TAXI", "HIGH"), newerReplay, &newerReplay)
	// A later replay_seen_at wins over a later first_seen_at.
	replayTx := mkTx(uid, acc1, usd, model.KindFlow)
	replayFirst := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	replayLate := time.Date(2026, time.May, 9, 0, 0, 0, 0, time.UTC)
	addSource(uid, acc1, &replayTx.ID, "replay-id", "bank", "modified", "booked", rawBank("FOOD_AND_DRINK", "FOOD_AND_DRINK_COFFEE", "LOW"), replayFirst, &replayLate)
	// Tie on seen_at falls to the newest source row id.
	tieTx := mkTx(uid, acc1, usd, model.KindFlow)
	tieAt := time.Date(2026, time.May, 4, 0, 0, 0, 0, time.UTC)
	addSource(uid, acc1, &tieTx.ID, "tie-a", "bank", "added", "booked", rawBank("GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_OTHER", "LOW"), tieAt, nil)
	addSource(uid, acc1, &tieTx.ID, "tie-b", "bank", "modified", "booked", rawBank("GENERAL_SERVICES", "GENERAL_SERVICES_OTHER", "MEDIUM"), tieAt, nil)

	// Removed or non-booked source rows must be ignored even when linked directly.
	removed := mkTx(uid, acc1, usd, model.KindFlow)
	addSource(uid, acc1, &removed.ID, "removed-src", "bank", "removed", "removed", rawBank("FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "LOW"), older, nil)
	pendingSource := mkTx(uid, acc1, usd, model.KindFlow)
	addSource(uid, acc1, &pendingSource.ID, "pending-src", "bank", "added", "pending_review", rawBank("FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "LOW"), older, nil)
	deletedTx := mkTx(uid, acc1, usd, model.KindFlow)
	addSource(uid, acc1, &deletedTx.ID, "deleted-src", "bank", "added", "booked", rawBank("FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "LOW"), older, nil)
	if err := g.Delete(&model.Transaction{}, deletedTx.ID).Error; err != nil {
		t.Fatalf("soft delete tx: %v", err)
	}
	// No source row at all.
	noSource := mkTx(uid, acc1, usd, model.KindFlow)
	// Source row without a payload record.
	noPayload := mkTx(uid, acc1, usd, model.KindFlow)
	orphanSource := plaidsource.Row{
		UserID: uid, PlaidItemID: items[acc1], AccountID: &acc1, ProviderAccountID: "provider-acct",
		ProviderID: "no-payload", Product: "bank", Event: "added", BookedDate: day.Format(time.DateOnly),
		PayloadDigest: "no-payload-digest", FirstRequestID: "req", FirstSeenAt: older, LastSeenAt: older,
		Outcome: "booked", TransactionID: &noPayload.ID,
	}
	if err := g.Create(&orphanSource).Error; err != nil {
		t.Fatalf("seed orphan source: %v", err)
	}

	// An investment record that names only its provider id.
	byProvider := mkTx(uid, acc1, usd, model.KindFlow, func(r *model.Transaction) { r.PlaidTransactionID = new("provider-match") })
	addSource(uid, acc1, nil, "provider-match", "investment", "investment", "booked", `{"type":"cash","subtype":"dividend"}`, older, nil)

	// Another user's rows must never leak into uid's projection.
	otherTx := mkTx(other, accOther, usd, model.KindFlow)
	addSource(other, accOther, &otherTx.ID, "other-provider", "bank", "added", "booked", rawBank("INCOME", "INCOME_WAGES", "HIGH"), older, nil)

	ids := []int64{
		direct.ID, replayTx.ID, tieTx.ID, removed.ID, pendingSource.ID, deletedTx.ID,
		noSource.ID, noPayload.ID, byProvider.ID, otherTx.ID,
	}
	got, err := repository.BankCategories(ctx, g, uid, ids)
	if err != nil {
		t.Fatalf("BankCategories: %v", err)
	}
	if got[direct.ID].Detailed != "TRANSPORTATION_TAXI" || got[direct.ID].Confidence != "HIGH" {
		t.Fatalf("latest replay revision not chosen: %+v", got[direct.ID])
	}
	if got[replayTx.ID].Detailed != "FOOD_AND_DRINK_COFFEE" {
		t.Fatalf("replay_seen_at ordering lost: %+v", got[replayTx.ID])
	}
	if got[tieTx.ID].Detailed != "GENERAL_SERVICES_OTHER" {
		t.Fatalf("same-instant tie did not use newest source id: %+v", got[tieTx.ID])
	}
	if _, ok := got[removed.ID]; ok {
		t.Fatal("removed source projected")
	}
	if _, ok := got[pendingSource.ID]; ok {
		t.Fatal("non-booked source projected")
	}
	if _, ok := got[deletedTx.ID]; ok {
		t.Fatal("deleted transaction projected")
	}
	if _, ok := got[noSource.ID]; ok {
		t.Fatal("transaction without source projected")
	}
	if _, ok := got[noPayload.ID]; ok {
		t.Fatal("source without payload projected")
	}
	if got[byProvider.ID].Product != "investment" || got[byProvider.ID].Subtype != "dividend" {
		t.Fatalf("provider id match missing: %+v", got[byProvider.ID])
	}
	if _, ok := got[otherTx.ID]; ok {
		t.Fatal("other user's transaction projected")
	}

	if got, err := repository.BankCategories(ctx, g, uid, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty ids: %+v %v", got, err)
	}
	// More entries than one lookup takes.
	many := []int64{direct.ID}
	for range 1000 {
		many = append(many, 0)
	}
	many = append(many, tieTx.ID)
	if got, err := repository.BankCategories(ctx, g, uid, many); err != nil || len(got) != 2 {
		t.Fatalf("several lookups: %+v %v", got, err)
	}
}
