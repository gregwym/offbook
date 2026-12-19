package service_test

import (
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func TestInvestmentIncomeCoverageProbe(t *testing.T) {
	f := newAutoFixture(t)
	ctx := t.Context()
	a, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "SYNTHYIELD", model.AssetKindCrypto, "Synthetic yield")
	if err != nil {
		t.Fatal(err)
	}
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			t.Logf("Input %s %s:%s", c.TransactionName, c.BankKind, c.BankSubtype)
			out = append(out, categorization.Verdict{Ref: c.Ref, Confidence: .98, CategorySlug: "income", Reason: "fixture"})
		}
		return out
	}
	ids := []int64{}
	for i, s := range []string{"Membership reward", "Yield interest", "CREDIT", "Wallet transfer", "DEBIT"} {
		n := int64(10 + i)
		if s == "DEBIT" {
			n = -n
		}
		r := mkTxn(t, f.db, f.uid, f.acct, withDescription(s), repeatAmount(n), func(x *model.Transaction) { x.AssetID = a.ID; x.ReviewedAt = new(time.Now().UTC()) })
		sourceFor(t, f.db, r, "investment", `{"type":"transfer","subtype":"transfer"}`)
		ids = append(ids, r.ID)
	}
	snapshot := func() string {
		var sig string
		if e := f.db.Raw("SELECT json_agg(ROW(t.asset_id,t.amount,t.kind,t.account_id,t.transaction_date,s.is_transfer,s.is_refund,s.amount) ORDER BY t.id)::text FROM transactions t JOIN spend_lines s ON s.id=t.id WHERE t.id IN ?", ids).Scan(&sig).Error; e != nil {
			t.Fatal(e)
		}
		return sig
	}
	before := snapshot()
	if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, ids, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	res := f.run(t)
	t.Logf("automatic=%+v inbox=%d", res, f.inboxTotal(t))
	for i, id := range ids {
		r := f.reload(t, id)
		if i < 2 {
			if r.CategoryID == nil || *r.CategoryID != f.categoryID(t, "income") {
				t.Errorf("%s missing income", *r.Description)
			}
		} else if r.CategoryID != nil {
			t.Errorf("%s was guessed", *r.Description)
		}
	}
	if before != snapshot() {
		t.Fatal("asset amounts or spending/refund changed")
	}
	if f.run(t).Applied != 0 {
		t.Fatal("repeat write")
	}
}
func TestHistoricIncomeCoverageProbe(t *testing.T) {
	ctx := t.Context()
	f := newMPFixture(t)
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, Confidence: .98, CategorySlug: "income", Reason: "fixture"})
		}
		return out
	}
	a, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "SYNTHYIELD", model.AssetKindCrypto, "Synthetic yield")
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{}
	for _, s := range []string{"Membership reward", "Yield interest", "CREDIT", "Wallet transfer"} {
		r := mkTxn(t, f.db, f.uid, f.acct, withDescription(s), repeatAmount(9), func(x *model.Transaction) { x.AssetID = a.ID; x.ReviewedAt = new(time.Now().UTC()) })
		sourceFor(t, f.db, r, "investment", `{"type":"transfer","subtype":"transfer"}`)
		ids = append(ids, r.ID)
	}
	req := service.PatternRequest{Reanalyze: true}
	start, err := f.svc.Organize(ctx, f.uid, true, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Since = start.ReanalyzeSince
	req.Analyze = true
	req.AnalysisKey = start.AnalysisKey
	preview, err := f.svc.Organize(ctx, f.uid, true, req)
	if err != nil {
		t.Fatal(err)
	}
	selected := []string{}
	for _, g := range preview.Groups {
		t.Logf("%s suggestion=%s limitation=%s", g.Merchant, g.To, g.Limitation)
		if g.To == "Income" && g.Limitation == "" {
			selected = append(selected, g.Key)
		}
	}
	if len(selected) != 2 {
		t.Fatalf("safe income suggestions: %d", len(selected))
	}
	for _, id := range ids {
		if repeatReload(t, f.db, f.uid, id).CategoryID != nil {
			t.Fatal("preview changed row")
		}
	}
	applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince, Selected: selected})
	if err != nil || applied.RunID == nil {
		t.Fatal(applied, err)
	}
	for i, id := range ids {
		got := repeatReload(t, f.db, f.uid, id)
		if (i < 2) != (got.CategoryID != nil && *got.CategoryID == categorySlugID(t, f.db, "income")) {
			t.Fatalf("unexpected outcome %v", got)
		}
	}
	if _, err := f.svc.UndoApply(ctx, f.uid, *applied.RunID); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if repeatReload(t, f.db, f.uid, id).CategoryID != nil {
			t.Fatal("undo failed")
		}
	}
}
