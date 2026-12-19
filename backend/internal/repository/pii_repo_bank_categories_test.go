package repository_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

// bankCategoriesLegacy is the pre-optimization query kept as an oracle: the
// optimized projection must return exactly the same values for every row.
func bankCategoriesLegacy(ctx context.Context, db *gorm.DB, uid int64, ids []int64) (map[int64]repository.BankCategory, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	type source struct {
		TransactionID    int64
		Product, Value   string
		SecurityMovement bool
	}
	var rows []source
	err := db.WithContext(ctx).Raw(`
 SELECT DISTINCT ON (t.id) t.id AS transaction_id,s.product,p.value,
        s.product='investment' AND t.asset_id <> a.primary_quote_asset_id AS security_movement
 FROM transactions t
 JOIN accounts a ON a.id=t.account_id AND a.user_id=t.user_id
 JOIN plaid_source_rows s ON s.user_id=t.user_id AND s.outcome='booked' AND s.event<>'removed'
 JOIN pii_store p ON p.entity_type='plaid_source_row' AND p.entity_id=s.id AND p.field_name='payload'
 WHERE t.user_id=? AND t.id IN ? AND t.deleted_at IS NULL
   AND (s.transaction_id = t.id
     OR (s.product='investment' AND t.transfer_pair_id IS NOT NULL AND EXISTS (
       SELECT 1 FROM transactions partner
       WHERE partner.user_id=t.user_id AND partner.account_id=t.account_id
         AND partner.deleted_at IS NULL AND s.transaction_id=partner.id
         AND (partner.id=t.transfer_pair_id OR partner.transfer_pair_id=t.transfer_pair_id AND partner.id<>t.id)))
     OR (s.product='investment' AND t.plaid_transaction_id IS NOT NULL
       AND (t.plaid_transaction_id=s.provider_id OR t.plaid_transaction_id=s.provider_id || ':cash')))
 ORDER BY t.id, COALESCE(s.replay_seen_at, s.first_seen_at) DESC, s.id DESC`, uid, ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := map[int64]repository.BankCategory{}
	for _, r := range rows {
		var data struct {
			PFC struct {
				Primary, Detailed string
				Level             string `json:"confidence_level"`
			} `json:"personal_finance_category"`
			Type, Subtype string
		}
		if json.Unmarshal([]byte(r.Value), &data) == nil {
			out[r.TransactionID] = repository.BankCategory{
				Product: r.Product, Primary: data.PFC.Primary, Detailed: data.PFC.Detailed,
				Confidence: data.PFC.Level, Kind: data.Type, Subtype: data.Subtype, SecurityMovement: r.SecurityMovement,
			}
		}
	}
	return out, nil
}

func TestOrganizePreparationBankCategoriesMatchesLegacyQuery(t *testing.T) {
	ctx := context.Background()
	g := openTestDB(t)
	uid := seedTestUser(t, g)
	other := seedTestUser(t, g)
	usd := lookupUSDAssetID(t, g)
	var btc int64
	if err := g.Raw(`SELECT id FROM assets WHERE symbol = 'BTC' AND kind = 'crypto'`).Scan(&btc).Error; err != nil || btc == 0 {
		t.Fatalf("lookup BTC asset: id=%d err=%v", btc, err)
	}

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
			g.Exec("DELETE FROM pii_store WHERE entity_type='plaid_source_row' AND entity_id IN (SELECT id FROM plaid_source_rows WHERE plaid_item_id = ?)", itemID)
			g.Exec("DELETE FROM plaid_source_rows WHERE plaid_item_id = ?", itemID)
			g.Exec("DELETE FROM plaid_items WHERE id = ?", itemID)
		}
		g.Unscoped().Where("user_id IN ?", []int64{uid, other}).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id IN ?", []int64{uid, other}).Delete(&model.Account{})
	})

	day := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	text := func(s string) *string { return &s }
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
	const rawInvest = `{"type":"buy","subtype":"buy"}`
	var sourceIDs []int64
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
		if err := g.Create(&row).Error; err != nil {
			t.Fatalf("seed source: %v", err)
		}
		pii := model.PIIRecord{EntityType: "plaid_source_row", EntityID: row.ID, FieldName: "payload", Value: raw}
		if err := g.Create(&pii).Error; err != nil {
			t.Fatalf("seed source payload: %v", err)
		}
		sourceIDs = append(sourceIDs, row.ID)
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
	// A bank source whose event is investment is excluded only if event removed;
	// non-removed transports are allowed, matching the legacy query.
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

	// Paired investment legs: only the security leg carries the source row, yet
	// both legs project it. The security leg is the one whose asset differs from
	// the account's primary quote asset.
	invDesc := "Synthetic paired trade"
	sec := mkTx(uid, acc1, btc, model.KindTradeLeg, func(r *model.Transaction) { r.Description = text(invDesc) })
	cash := mkTx(uid, acc1, usd, model.KindTradeLeg, func(r *model.Transaction) { r.Description = text(invDesc) })
	if err := g.Model(&sec).Update("transfer_pair_id", cash.ID).Error; err != nil {
		t.Fatalf("link sec partner: %v", err)
	}
	if err := g.Model(&cash).Update("transfer_pair_id", sec.ID).Error; err != nil {
		t.Fatalf("link cash partner: %v", err)
	}
	addSource(uid, acc1, &sec.ID, "pair-provider", "investment", "investment", "booked", rawInvest, older, nil)

	// A partner in another account must not satisfy the same-account lookup.
	foreignPartner := mkTx(uid, acc2, usd, model.KindTradeLeg)
	crossAccount := mkTx(uid, acc1, btc, model.KindTradeLeg, func(r *model.Transaction) { r.TransferPairID = &foreignPartner.ID })
	// Same transfer_pair_id group but partner belongs to another account.
	pairAnchor := mkTx(uid, acc1, usd, model.KindTradeLeg)
	sharedPair := mkTx(uid, acc2, usd, model.KindTradeLeg, func(r *model.Transaction) { r.TransferPairID = &pairAnchor.ID })
	addSource(uid, acc2, &sharedPair.ID, "shared-pair-provider", "investment", "investment", "booked", rawInvest, older, nil)
	crossAccountGroup := mkTx(uid, acc1, btc, model.KindTradeLeg, func(r *model.Transaction) { r.TransferPairID = &pairAnchor.ID })

	// Provider-id fallback: a cash leg matches a source whose provider_id is the
	// base id, and the base id also matches by exact provider id.
	providerBase := mkTx(uid, acc1, btc, model.KindTradeLeg, func(r *model.Transaction) { r.PlaidTransactionID = text("provider-match") })
	providerCash := mkTx(uid, acc1, usd, model.KindTradeLeg, func(r *model.Transaction) { r.PlaidTransactionID = text("provider-match:cash") })
	addSource(uid, acc1, nil, "provider-match", "investment", "investment", "booked", rawInvest, older, nil)
	// A second cash-style provider id for completeness.
	providerOther := mkTx(uid, acc1, usd, model.KindTradeLeg, func(r *model.Transaction) { r.PlaidTransactionID = text("other-match:cash") })
	addSource(uid, acc1, nil, "other-match", "investment", "investment", "booked", rawInvest, older, nil)

	// Another user's rows must never leak into uid's projection.
	otherTx := mkTx(other, accOther, usd, model.KindFlow)
	addSource(other, accOther, &otherTx.ID, "other-provider", "bank", "added", "booked", rawBank("INCOME", "INCOME_WAGES", "HIGH"), older, nil)

	ids := []int64{
		direct.ID, replayTx.ID, tieTx.ID, removed.ID, pendingSource.ID, deletedTx.ID,
		noSource.ID, noPayload.ID, sec.ID, cash.ID, foreignPartner.ID, crossAccount.ID,
		sharedPair.ID, crossAccountGroup.ID, providerBase.ID, providerCash.ID, providerOther.ID, otherTx.ID,
	}
	got, err := repository.BankCategories(ctx, g, uid, ids)
	if err != nil {
		t.Fatalf("BankCategories: %v", err)
	}
	want, err := bankCategoriesLegacy(ctx, g, uid, ids)
	if err != nil {
		t.Fatalf("legacy BankCategories: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BankCategories differs from legacy projection\ngot:  %+v\nwant: %+v", got, want)
	}
	// Spot checks keep the oracle honest about what the fixture covers.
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
	if got[sec.ID].Product != "investment" || got[sec.ID].Kind != "buy" || !got[sec.ID].SecurityMovement {
		t.Fatalf("security leg projection: %+v", got[sec.ID])
	}
	if got[cash.ID].Product != "investment" || got[cash.ID].Kind != "buy" || got[cash.ID].SecurityMovement {
		t.Fatalf("cash leg projection: %+v", got[cash.ID])
	}
	if _, ok := got[crossAccount.ID]; ok {
		t.Fatal("partner in another account matched")
	}
	if _, ok := got[crossAccountGroup.ID]; ok {
		t.Fatal("same pair id in another account matched")
	}
	if got[providerBase.ID].Kind != "buy" || got[providerCash.ID].Kind != "buy" || got[providerOther.ID].Kind != "buy" {
		t.Fatalf("provider id matches missing: base=%+v cash=%+v other=%+v", got[providerBase.ID], got[providerCash.ID], got[providerOther.ID])
	}
	if _, ok := got[otherTx.ID]; ok {
		t.Fatal("other user's transaction projected")
	}

	// Empty selection, unknown ids and a repeated call stay consistent.
	if got, err := repository.BankCategories(ctx, g, uid, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty ids: %+v %v", got, err)
	}
	again, err := repository.BankCategories(ctx, g, uid, ids)
	if err != nil || !reflect.DeepEqual(got, again) {
		t.Fatalf("repeat call changed output: %v", err)
	}

	// Cross-page scale: 1,050 IDs passed in one lookup still match the oracle.
	var batchIDs []int64
	for i := range 1050 {
		row := mkTx(uid, acc2, usd, model.KindFlow, func(r *model.Transaction) {
			v := "Batch description"
			r.Description = &v
		})
		if i < 3 {
			addSource(uid, acc2, &row.ID, "batch-source", "bank", "added", "booked", rawBank("GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_OTHER", "LOW"), older, nil)
		}
		batchIDs = append(batchIDs, row.ID)
	}
	largeGot, err := repository.BankCategories(ctx, g, uid, batchIDs)
	if err != nil {
		t.Fatalf("large BankCategories: %v", err)
	}
	largeWant, err := bankCategoriesLegacy(ctx, g, uid, batchIDs)
	if err != nil {
		t.Fatalf("large legacy BankCategories: %v", err)
	}
	if !reflect.DeepEqual(largeGot, largeWant) {
		t.Fatalf("large selection differs: got len %d want len %d", len(largeGot), len(largeWant))
	}
	_ = sourceIDs
}
