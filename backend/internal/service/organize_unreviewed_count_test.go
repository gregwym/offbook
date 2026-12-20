package service_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// #1031: Apply preview's remaining count subtracts each selected group's
// Unreviewed from the Needs review total. Only rows in ReviewRows can be
// unreviewed, so investment trade legs, reviewed rows and rows outside Needs
// review must never lower that count.
func TestOrganizePreviewUnreviewedMatchesNeedsReview(t *testing.T) {
	ctx := t.Context()
	_, uid, acct, _, db := newRuleApplySvc(t)
	svc, _ := patternsForTest(t, db, uid, &fakeCategorizer{})
	day := time.Date(2026, time.May, 12, 0, 0, 0, 0, time.UTC)

	usd := testutil.LookupUSDAssetID(t, db)
	security, err := repository.NewAssetRepository(db).EnsureBySymbolKind(ctx, "CNTINV", model.AssetKindCrypto, "Synthetic count investment")
	if err != nil {
		t.Fatal(err)
	}
	txs := repository.NewTransactionRepository(db)

	// Three uncategorized investment trade pairs: both legs have reviewed_at
	// nil but trade legs never enter the Needs review inbox.
	for i := range 3 {
		desc := fmt.Sprintf("BUY COUNTER %d", i+1)
		base := fmt.Sprintf("count-inv-buy-%d", i)
		sec := &model.Transaction{
			UserID: uid, AccountID: acct, AssetID: security.ID, Kind: model.KindTradeLeg,
			Amount: decimal.NewFromInt(int64(i + 1)), Description: new(desc), MerchantName: new(desc), DescriptionClean: new(desc),
			TransactionDate: day.AddDate(0, 0, i), Source: "plaid",
			ExternalID: new(base + ":sec"), PlaidTransactionID: new(base),
		}
		cash := &model.Transaction{
			UserID: uid, AccountID: acct, AssetID: usd, Kind: model.KindTradeLeg,
			Amount: decimal.NewFromInt(-int64(100 * (i + 1))), Description: new(desc), MerchantName: new(desc), DescriptionClean: new(desc),
			TransactionDate: day.AddDate(0, 0, i), Source: "plaid",
			ExternalID: new(base + ":cash"), PlaidTransactionID: new(base + ":cash"),
		}
		if err := txs.CreateTradePair(ctx, sec, cash); err != nil {
			t.Fatalf("seed investment pair %d: %v", i, err)
		}
		sourceFor(t, db, sec, "investment", `{"type":"buy","subtype":"buy"}`)
	}

	// Reviewed uncategorized flow rows still show up as organizer decisions,
	// but they are already reviewed and not in Needs review.
	reviewedAt := time.Date(2026, time.December, 18, 11, 0, 0, 0, time.UTC)
	for i := range 2 {
		row := mkTxn(t, db, uid, acct, withDescription(fmt.Sprintf("Membership reward %d", i)), func(r *model.Transaction) {
			r.AssetID = security.ID
			r.Amount = decimal.NewFromInt(int64(10 + i))
			r.ReviewedAt = &reviewedAt
		})
		sourceFor(t, db, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
	}

	preview, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Inbox == nil || preview.Inbox.Total != 0 {
		t.Fatalf("Needs review total = %+v, want 0", preview.Inbox)
	}
	if len(preview.Groups) == 0 {
		t.Fatal("expected preview groups for investment and reviewed rows")
	}
	sawTrade, sawReviewed := false, false
	for _, g := range preview.Groups {
		if g.Unreviewed != 0 {
			t.Errorf("group %q reports unreviewed=%d, want 0 (group=%+v)", g.Merchant, g.Unreviewed, g)
		}
		name := strings.ToUpper(g.Merchant)
		if strings.HasPrefix(name, "BUY COUNTER") {
			sawTrade = true
		}
		if strings.HasPrefix(name, "MEMBERSHIP REWARD") {
			sawReviewed = true
		}
	}
	if !sawTrade {
		t.Fatalf("investment trade group missing from preview: %+v", preview.Groups)
	}
	if !sawReviewed {
		t.Fatalf("reviewed uncategorized group missing from preview: %+v", preview.Groups)
	}
	remaining := preview.Inbox.Total
	for _, g := range preview.Groups {
		remaining -= g.Unreviewed
	}
	if remaining != 0 {
		t.Fatalf("frontend remaining = %d, want 0", remaining)
	}

	// Second case: three Needs review rows, two of them in the selected group.
	_, uid2, acct2, _, db2 := newRuleApplySvc(t)
	svc2, _ := patternsForTest(t, db2, uid2, &fakeCategorizer{})
	for i := range 2 {
		mkTxn(t, db2, uid2, acct2, merchant("Corner Coffee"), func(r *model.Transaction) {
			r.Source = "csv"
			r.Description = new("Corner Coffee")
			r.Amount = decimal.NewFromInt(-int64(4 + i))
		})
	}
	mkTxn(t, db2, uid2, acct2, merchant("Paper Books"), func(r *model.Transaction) {
		r.Source = "csv"
		r.Description = new("Paper Books")
		r.Amount = decimal.NewFromInt(-12)
	})
	preview2, err := svc2.Organize(ctx, uid2, true, service.PatternRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if preview2.Inbox == nil || preview2.Inbox.Total != 3 {
		t.Fatalf("Needs review total = %+v, want 3", preview2.Inbox)
	}
	var selected []service.PatternGroup
	for _, g := range preview2.Groups {
		if strings.HasPrefix(strings.ToUpper(g.Merchant), "CORNER COFFEE") {
			selected = append(selected, g)
		}
	}
	if len(selected) != 1 {
		t.Fatalf("expected one selected group for Corner Coffee, got %+v (all=%+v)", selected, preview2.Groups)
	}
	if selected[0].Unreviewed != 2 {
		t.Fatalf("selected group unreviewed=%d, want 2 (%+v)", selected[0].Unreviewed, selected[0])
	}
	remaining2 := preview2.Inbox.Total - selected[0].Unreviewed
	if remaining2 != 1 {
		t.Fatalf("frontend remaining = %d, want 1", remaining2)
	}
}
