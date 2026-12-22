package service_test

import (
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func proposalNamesAndParents(groups []service.PatternGroup, match func(service.PatternGroup) bool) map[string]bool {
	out := map[string]bool{}
	for _, g := range groups {
		if !match(g) {
			continue
		}
		parent := g.Parent
		if g.ParentNew {
			parent = "new:" + parent
		}
		out[g.To+"|"+parent] = true
	}
	return out
}

func proposalKeys(groups []service.PatternGroup, match func(service.PatternGroup) bool) []string {
	var keys []string
	for _, g := range groups {
		if match(g) {
			keys = append(keys, g.Key)
		}
	}
	sort.Strings(keys)
	return keys
}

func TestOrganizeProposalConsistency(t *testing.T) {
	t.Run("reopened investment preview uses one name and parent per purpose", func(t *testing.T) {
		ctx := t.Context()
		_, uid, acct, _, db := newRuleApplySvc(t)
		crypto, err := repository.NewAssetRepository(db).EnsureBySymbolKind(ctx, "SYNTHPROP", model.AssetKindCrypto, "Synthetic proposal unit")
		if err != nil {
			t.Fatal(err)
		}
		var account model.Account
		if err := db.First(&account, acct).Error; err != nil {
			t.Fatal(err)
		}
		fake := &fakeCategorizer{}
		buys, sells := 0, 0
		fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				v := categorization.Verdict{Ref: c.Ref, Confidence: .95, Reason: "synthetic purpose evidence"}
				switch strings.ToLower(c.BankKind + ":" + c.BankSubtype) {
				case "buy:buy":
					buys++
					switch buys {
					case 3:
						v.NewName, v.Parent = "Equity Buys", "Investments"
					case 4:
						// A generic top-level name must not split the clear buy purpose.
						v.NewName, v.Parent = "Investments", ""
					case 2:
						v.NewName, v.Parent = "Stock Purchase", " investments "
					default:
						v.NewName, v.Parent = "Stock Purchase", "Investments"
					}
				case "sell:sell":
					sells++
					if sells == 3 {
						v.NewName, v.Parent = "Stock Disposal", "Brokerage Root"
					} else {
						v.NewName, v.Parent = "Stock Sale", "Investments"
					}
				case "buy:dividend reinvestment":
					v.NewName, v.Parent = "Dividend Reinvestment", "Investments"
				default:
					t.Fatalf("unexpected candidate: %+v", c)
				}
				out = append(out, v)
			}
			return out
		}
		svc, _ := patternsForTest(t, db, uid, fake)
		var buyPairs, sellPairs []*[2]*model.Transaction
		var ids []int64
		for i := range 4 {
			s, c := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID,
				"DEBIT", "buy", "buy", 1, int64(-100*(i+1)))
			pair := [2]*model.Transaction{s, c}
			buyPairs = append(buyPairs, &pair)
			ids = append(ids, s.ID, c.ID)
		}
		for i := range 3 {
			s, c := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID,
				"CREDIT", "sell", "sell", -1, int64(100*(i+1)))
			pair := [2]*model.Transaction{s, c}
			sellPairs = append(sellPairs, &pair)
			ids = append(ids, s.ID, c.ID)
		}
		reSec, reCash := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID,
			"DEBIT", "buy", "dividend reinvestment", 2, -64)
		ids = append(ids, reSec.ID, reCash.ID)
		stateBefore := investmentCoverageState(t, db, ids)
		ledgerBefore := investmentCoverageLedger(t, db, ids)

		start, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || start.PendingPatterns != 8 || start.Calls != 0 || fake.calls != 0 {
			t.Fatalf("initial preview: %+v calls=%d err=%v", start, fake.calls, err)
		}
		analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: start.AnalysisKey})
		if err != nil || analyzed.Calls != 1 || analyzed.SavedPatterns != 8 || analyzed.PendingPatterns != 0 || fake.calls != 1 {
			t.Fatalf("analysis: %+v calls=%d err=%v", analyzed, fake.calls, err)
		}
		if after := investmentCoverageState(t, db, ids); after != stateBefore {
			t.Fatalf("analysis preview changed ledger")
		}
		cached, err := repository.PatternVerdicts(ctx, db, uid)
		if err != nil || len(cached) != 8 {
			t.Fatalf("cache rows=%d err=%v", len(cached), err)
		}

		// Reopening the existing unapplied result improves it without calling
		// the model, rewriting saved verdicts or touching the ledger.
		reopened, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || fake.calls != 1 || reopened.Calls != 0 || reopened.PendingPatterns != 0 || reopened.SavedPatterns != 0 {
			t.Fatalf("reopen: %+v calls=%d err=%v", reopened, fake.calls, err)
		}
		if after := investmentCoverageState(t, db, ids); after != stateBefore {
			t.Fatalf("reopened preview changed ledger")
		}
		afterCache, err := repository.PatternVerdicts(ctx, db, uid)
		if err != nil || !reflect.DeepEqual(cached, afterCache) {
			t.Fatalf("reopening rewrote cached verdicts")
		}
		isBuy := func(g service.PatternGroup) bool {
			return g.Create && g.Direction == categorization.AmountSignDebit && g.Evidence == "buy buy"
		}
		isSell := func(g service.PatternGroup) bool {
			return g.Create && g.Direction == categorization.AmountSignCredit && g.Evidence == "sell sell"
		}
		isReinvest := func(g service.PatternGroup) bool {
			return g.Create && g.Evidence == "buy dividend reinvestment"
		}
		buysSet := proposalNamesAndParents(reopened.Groups, isBuy)
		sellsSet := proposalNamesAndParents(reopened.Groups, isSell)
		reinvestSet := proposalNamesAndParents(reopened.Groups, isReinvest)
		if !reflect.DeepEqual(buysSet, map[string]bool{"Stock Purchase|new:Investments": true}) {
			t.Fatalf("buy proposals=%v all=%+v", buysSet, reopened.Groups)
		}
		if !reflect.DeepEqual(sellsSet, map[string]bool{"Stock Sale|new:Investments": true}) {
			t.Fatalf("sell proposals=%v all=%+v", sellsSet, reopened.Groups)
		}
		if !reflect.DeepEqual(reinvestSet, map[string]bool{"Dividend Reinvestment|new:Investments": true}) {
			t.Fatalf("reinvest proposals=%v all=%+v", reinvestSet, reopened.Groups)
		}
		for _, g := range reopened.Groups {
			if g.Create && strings.Contains(g.Reason, "· choose one") {
				t.Fatalf("clear purpose fell back to naming conflict: %+v", g)
			}
		}
		if first := proposalKeys(reopened.Groups, isBuy); len(first) != 1 {
			t.Fatalf("ordinary buy pairs should stay one display group after unified proposal: keys=%v groups=%+v", first, reopened.Groups)
		}

		// One explicit buy selection creates the shared child and parent once,
		// updates every buy leg while separate sell and reinvestment legs stay
		// untouched, and undo restores everything.
		buyKey := proposalKeys(reopened.Groups, isBuy)
		applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{
			Selected: buyKey,
			Creates:  map[string]service.PatternCategory{buyKey[0]: {Name: "Stock Purchase", ParentName: "Investments"}},
		})
		if err != nil || applied.RunID == nil || applied.Updated != 8 || fake.calls != 1 {
			t.Fatalf("apply buy proposal: %+v calls=%d err=%v", applied, fake.calls, err)
		}
		var parent, child model.Category
		if err := db.Where("user_id = ? AND name = ?", uid, "Investments").First(&parent).Error; err != nil || parent.ParentID != nil {
			t.Fatalf("buy parent: %+v err=%v", parent, err)
		}
		if err := db.Where("user_id = ? AND name = ? AND parent_id = ?", uid, "Stock Purchase", parent.ID).First(&child).Error; err != nil {
			t.Fatal(err)
		}
		for _, pair := range buyPairs {
			for _, row := range pair {
				got := repeatReload(t, db, uid, row.ID)
				if got.CategoryID == nil || *got.CategoryID != child.ID || valueStr(got.CategorizationMethod) != "manual" {
					t.Fatalf("buy leg not applied: %+v", got)
				}
			}
		}
		for _, pair := range sellPairs {
			for _, row := range pair {
				got := repeatReload(t, db, uid, row.ID)
				if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
					t.Fatalf("unselected sell leg changed: %+v", got)
				}
			}
		}
		for _, row := range []*model.Transaction{reSec, reCash} {
			got := repeatReload(t, db, uid, row.ID)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
				t.Fatalf("unselected reinvestment leg changed: %+v", got)
			}
		}
		if _, err := svc.UndoApply(ctx, uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, db, uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
				t.Fatalf("undo left row changed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, db, ids); after != ledgerBefore {
			t.Fatalf("apply/undo changed cash flow or holdings")
		}
		var left int64
		db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", uid, []string{"Investments", "Stock Purchase"}).Count(&left)
		if left != 0 {
			t.Fatalf("undo kept unused categories: %d", left)
		}
	})

	t.Run("same named reinvestment proposal stays separate from ordinary buys", func(t *testing.T) {
		ctx := t.Context()
		_, uid, acct, _, db := newRuleApplySvc(t)
		crypto, err := repository.NewAssetRepository(db).EnsureBySymbolKind(ctx, "SYNTHREINVSEP", model.AssetKindCrypto, "Synthetic reinvestment separation unit")
		if err != nil {
			t.Fatal(err)
		}
		var account model.Account
		if err := db.First(&account, acct).Error; err != nil {
			t.Fatal(err)
		}
		fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				v := categorization.Verdict{Ref: c.Ref, Confidence: .95, Reason: "synthetic shared-name investment evidence"}
				switch strings.ToLower(c.BankKind + ":" + c.BankSubtype) {
				case "buy:buy":
					v.NewName, v.Parent = "Investment Purchases", "Investments"
				case "buy:dividend reinvestment":
					// The model gives the reinvestment activity the same generic
					// name and parent as ordinary buys.
					v.NewName, v.Parent = "Investment Purchases", "Investments"
				case "sell:sell":
					v.NewName, v.Parent = "Investment Sales", "Investments"
				default:
					t.Fatalf("unexpected candidate: %+v", c)
				}
				out = append(out, v)
			}
			return out
		}}
		svc, _ := patternsForTest(t, db, uid, fake)
		var buyPairs, sellPairs []*[2]*model.Transaction
		var ids []int64
		for i := range 4 {
			s, c := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID,
				"DEBIT", "buy", "buy", 1, int64(-100*(i+1)))
			pair := [2]*model.Transaction{s, c}
			buyPairs = append(buyPairs, &pair)
			ids = append(ids, s.ID, c.ID)
		}
		for i := range 3 {
			s, c := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID,
				"CREDIT", "sell", "sell", -1, int64(100*(i+1)))
			pair := [2]*model.Transaction{s, c}
			sellPairs = append(sellPairs, &pair)
			ids = append(ids, s.ID, c.ID)
		}
		reSec, reCash := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID,
			"DEBIT", "buy", "dividend reinvestment", 2, -64)
		ids = append(ids, reSec.ID, reCash.ID)
		stateBefore := investmentCoverageState(t, db, ids)
		ledgerBefore := investmentCoverageLedger(t, db, ids)

		start, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || start.PendingPatterns != 8 || start.Calls != 0 || fake.calls != 0 {
			t.Fatalf("initial preview: %+v calls=%d err=%v", start, fake.calls, err)
		}
		analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: start.AnalysisKey})
		if err != nil || analyzed.Calls != 1 || analyzed.SavedPatterns != 8 || analyzed.PendingPatterns != 0 || fake.calls != 1 {
			t.Fatalf("analysis: %+v calls=%d err=%v", analyzed, fake.calls, err)
		}
		cached, err := repository.PatternVerdicts(ctx, db, uid)
		if err != nil || len(cached) != 8 {
			t.Fatalf("cache rows=%d err=%v", len(cached), err)
		}
		reopened, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || fake.calls != 1 || reopened.Calls != 0 || reopened.PendingPatterns != 0 || reopened.SavedPatterns != 0 {
			t.Fatalf("reopen: %+v calls=%d err=%v", reopened, fake.calls, err)
		}
		if afterCache, err := repository.PatternVerdicts(ctx, db, uid); err != nil || !reflect.DeepEqual(cached, afterCache) {
			t.Fatalf("reopening rewrote cached verdicts")
		}
		if after := investmentCoverageState(t, db, ids); after != stateBefore {
			t.Fatalf("reopened preview changed ledger")
		}
		isBuy := func(g service.PatternGroup) bool {
			return g.Create && g.Direction == categorization.AmountSignDebit && g.Evidence == "buy buy"
		}
		isSell := func(g service.PatternGroup) bool {
			return g.Create && g.Direction == categorization.AmountSignCredit && g.Evidence == "sell sell"
		}
		isReinvest := func(g service.PatternGroup) bool {
			return g.Create && g.Evidence == "buy dividend reinvestment"
		}
		buysSet := proposalNamesAndParents(reopened.Groups, isBuy)
		sellsSet := proposalNamesAndParents(reopened.Groups, isSell)
		reinvestSet := proposalNamesAndParents(reopened.Groups, isReinvest)
		if !reflect.DeepEqual(buysSet, map[string]bool{"Investment Purchases|new:Investments": true}) {
			t.Fatalf("buy proposals=%v all=%+v", buysSet, reopened.Groups)
		}
		if !reflect.DeepEqual(sellsSet, map[string]bool{"Investment Sales|new:Investments": true}) {
			t.Fatalf("sell proposals=%v all=%+v", sellsSet, reopened.Groups)
		}
		if !reflect.DeepEqual(reinvestSet, map[string]bool{"Dividend Reinvestment|new:Investments": true}) {
			t.Fatalf("reinvest proposals=%v all=%+v", reinvestSet, reopened.Groups)
		}
		for _, g := range reopened.Groups {
			if g.Create && strings.Contains(g.Reason, "· choose one") {
				t.Fatalf("clear purpose fell back to naming conflict: %+v", g)
			}
		}
		buyKeys := proposalKeys(reopened.Groups, isBuy)
		sellKeys := proposalKeys(reopened.Groups, isSell)
		reinvestKeys := proposalKeys(reopened.Groups, isReinvest)
		if len(buyKeys) != 1 || len(sellKeys) != 1 || len(reinvestKeys) != 1 ||
			buyKeys[0] == sellKeys[0] || buyKeys[0] == reinvestKeys[0] || sellKeys[0] == reinvestKeys[0] {
			t.Fatalf("purpose group keys overlap: buy=%v sell=%v reinvest=%v groups=%+v", buyKeys, sellKeys, reinvestKeys, reopened.Groups)
		}

		// Selecting only the ordinary buy card applies preview-derived names and
		// touches every buy leg while sell and reinvestment legs stay untouched.
		applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: buyKeys})
		if err != nil || applied.RunID == nil || applied.Updated != 8 || fake.calls != 1 {
			t.Fatalf("apply buy proposal: %+v calls=%d err=%v", applied, fake.calls, err)
		}
		var parent, child model.Category
		if err := db.Where("user_id = ? AND name = ?", uid, "Investments").First(&parent).Error; err != nil || parent.ParentID != nil {
			t.Fatalf("buy parent: %+v err=%v", parent, err)
		}
		if err := db.Where("user_id = ? AND name = ? AND parent_id = ?", uid, "Investment Purchases", parent.ID).First(&child).Error; err != nil {
			t.Fatal(err)
		}
		var reinvestCats int64
		db.Model(&model.Category{}).Where("user_id = ? AND name = ?", uid, "Dividend Reinvestment").Count(&reinvestCats)
		if reinvestCats != 0 {
			t.Fatalf("unselected reinvestment created category: %d", reinvestCats)
		}
		for _, pair := range buyPairs {
			for _, row := range pair {
				got := repeatReload(t, db, uid, row.ID)
				if got.CategoryID == nil || *got.CategoryID != child.ID || valueStr(got.CategorizationMethod) != "manual" {
					t.Fatalf("buy leg not applied: %+v", got)
				}
			}
		}
		for _, pair := range sellPairs {
			for _, row := range pair {
				got := repeatReload(t, db, uid, row.ID)
				if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
					t.Fatalf("unselected sell leg changed: %+v", got)
				}
			}
		}
		for _, row := range []*model.Transaction{reSec, reCash} {
			got := repeatReload(t, db, uid, row.ID)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
				t.Fatalf("unselected reinvestment leg changed: %+v", got)
			}
		}
		if _, err := svc.UndoApply(ctx, uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, db, uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
				t.Fatalf("undo left row changed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, db, ids); after != ledgerBefore {
			t.Fatalf("apply/undo changed cash flow or holdings")
		}
		var left int64
		db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", uid, []string{"Investments", "Investment Purchases"}).Count(&left)
		if left != 0 {
			t.Fatalf("undo kept unused categories: %d", left)
		}
	})

	t.Run("generic buy with mixed reinvestment descriptions shares one reinvestment proposal", func(t *testing.T) {
		ctx := t.Context()
		_, uid, acct, _, db := newRuleApplySvc(t)
		crypto, err := repository.NewAssetRepository(db).EnsureBySymbolKind(ctx, "SYNTHDESCREINV", model.AssetKindCrypto, "Synthetic described reinvestment unit")
		if err != nil {
			t.Fatal(err)
		}
		var account model.Account
		if err := db.First(&account, acct).Error; err != nil {
			t.Fatal(err)
		}
		fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{
					Ref: c.Ref, Confidence: .95, Reason: "synthetic described reinvestment evidence",
					NewName: "Investment Purchases", Parent: "Investments",
				})
			}
			return out
		}}
		svc, _ := patternsForTest(t, db, uid, fake)
		var buyPairs []*[2]*model.Transaction
		var ids []int64
		for i := range 2 {
			s, c := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID,
				"DEBIT", "buy", "buy", 1, int64(-100*(i+1)))
			pair := [2]*model.Transaction{s, c}
			buyPairs = append(buyPairs, &pair)
			ids = append(ids, s.ID, c.ID)
		}
		reSec, reCash := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID,
			"DIVIDEND REINVESTMENT", "buy", "buy", 2, -64)
		re2Sec, re2Cash := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID,
			"REINVEST 2 SYNTHDESCREINV @ 32", "buy", "buy", 2, -32)
		ids = append(ids, reSec.ID, reCash.ID, re2Sec.ID, re2Cash.ID)
		stateBefore := investmentCoverageState(t, db, ids)
		ledgerBefore := investmentCoverageLedger(t, db, ids)

		start, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || start.PendingPatterns != 4 || start.Calls != 0 || fake.calls != 0 {
			t.Fatalf("described preview: %+v calls=%d err=%v", start, fake.calls, err)
		}
		analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: start.AnalysisKey})
		if err != nil || analyzed.Calls != 1 || analyzed.SavedPatterns != 4 || analyzed.PendingPatterns != 0 || fake.calls != 1 {
			t.Fatalf("described analysis: %+v calls=%d err=%v", analyzed, fake.calls, err)
		}
		reopened, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || fake.calls != 1 || reopened.Calls != 0 || reopened.PendingPatterns != 0 {
			t.Fatalf("described reopen: %+v calls=%d err=%v", reopened, fake.calls, err)
		}
		if after := investmentCoverageState(t, db, ids); after != stateBefore {
			t.Fatalf("described reopen changed ledger")
		}
		created := proposalNamesAndParents(reopened.Groups, func(g service.PatternGroup) bool {
			return g.Create && g.Direction == categorization.AmountSignDebit
		})
		if !reflect.DeepEqual(created, map[string]bool{
			"Investment Purchases|new:Investments":  true,
			"Dividend Reinvestment|new:Investments": true,
		}) {
			t.Fatalf("described proposals=%v all=%+v", created, reopened.Groups)
		}
		counts := map[string]int{}
		for _, g := range reopened.Groups {
			if g.Create && g.Direction == categorization.AmountSignDebit {
				counts[g.To] += g.Count
				if strings.Contains(g.Reason, "· choose one") {
					t.Fatalf("described purpose fell back to naming conflict: %+v", g)
				}
			}
		}
		if !reflect.DeepEqual(counts, map[string]int{"Investment Purchases": 2, "Dividend Reinvestment": 2}) {
			t.Fatalf("described proposal pair counts=%v all=%+v", counts, reopened.Groups)
		}
		buyKeys := proposalKeys(reopened.Groups, func(g service.PatternGroup) bool {
			return g.Create && g.To == "Investment Purchases"
		})
		reinvestKeys := proposalKeys(reopened.Groups, func(g service.PatternGroup) bool {
			return g.Create && g.To == "Dividend Reinvestment"
		})
		if len(buyKeys) != 1 || len(reinvestKeys) == 0 {
			t.Fatalf("described proposal cards missing: buy=%v reinvest=%v groups=%+v", buyKeys, reinvestKeys, reopened.Groups)
		}
		for _, key := range reinvestKeys {
			if key == buyKeys[0] {
				t.Fatalf("described keys overlap: buy=%v reinvest=%v groups=%+v", buyKeys, reinvestKeys, reopened.Groups)
			}
		}
		applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: buyKeys})
		if err != nil || applied.RunID == nil || applied.Updated != 4 || fake.calls != 1 {
			t.Fatalf("apply described buy: %+v calls=%d err=%v", applied, fake.calls, err)
		}
		var parent, child model.Category
		if err := db.Where("user_id = ? AND name = ?", uid, "Investments").First(&parent).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Where("user_id = ? AND name = ? AND parent_id = ?", uid, "Investment Purchases", parent.ID).First(&child).Error; err != nil {
			t.Fatal(err)
		}
		var reinvestCats int64
		db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", uid, []string{"Dividend Reinvestment", "Reinvestment"}).Count(&reinvestCats)
		if reinvestCats != 0 {
			t.Fatalf("unselected described reinvestment created category: %d", reinvestCats)
		}
		for _, pair := range buyPairs {
			for _, row := range pair {
				got := repeatReload(t, db, uid, row.ID)
				if got.CategoryID == nil || *got.CategoryID != child.ID || valueStr(got.CategorizationMethod) != "manual" {
					t.Fatalf("described buy leg not applied: %+v", got)
				}
			}
		}
		for _, row := range []*model.Transaction{reSec, reCash, re2Sec, re2Cash} {
			got := repeatReload(t, db, uid, row.ID)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
				t.Fatalf("unselected described reinvestment leg changed: %+v", got)
			}
		}
		if _, err := svc.UndoApply(ctx, uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, db, uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
				t.Fatalf("described undo left row changed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, db, ids); after != ledgerBefore {
			t.Fatalf("described apply/undo changed cash flow or holdings")
		}
		var left int64
		db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", uid, []string{"Investments", "Investment Purchases", "Dividend Reinvestment", "Reinvestment"}).Count(&left)
		if left != 0 {
			t.Fatalf("described undo kept unused categories: %d", left)
		}

		// Selecting the single reinvestment card once applies both mixed
		// reinvestment pairs and leaves ordinary buys untouched.
		appliedReinvest, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: reinvestKeys})
		if err != nil || appliedReinvest.RunID == nil || appliedReinvest.Updated != 4 || fake.calls != 1 {
			t.Fatalf("apply described reinvestment: %+v calls=%d err=%v", appliedReinvest, fake.calls, err)
		}
		var reinvestParent, reinvestChild model.Category
		if err := db.Where("user_id = ? AND name = ?", uid, "Investments").First(&reinvestParent).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Where("user_id = ? AND name = ? AND parent_id = ?", uid, "Dividend Reinvestment", reinvestParent.ID).First(&reinvestChild).Error; err != nil {
			t.Fatal(err)
		}
		for _, pair := range [][2]*model.Transaction{{reSec, reCash}, {re2Sec, re2Cash}} {
			for _, row := range pair {
				got := repeatReload(t, db, uid, row.ID)
				if got.CategoryID == nil || *got.CategoryID != reinvestChild.ID || valueStr(got.CategorizationMethod) != "manual" {
					t.Fatalf("described reinvestment leg not applied: %+v", got)
				}
			}
		}
		for _, pair := range buyPairs {
			for _, row := range pair {
				got := repeatReload(t, db, uid, row.ID)
				if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
					t.Fatalf("unselected described buy leg changed: %+v", got)
				}
			}
		}
		if _, err := svc.UndoApply(ctx, uid, *appliedReinvest.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, db, uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
				t.Fatalf("described reinvestment undo left row changed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, db, ids); after != ledgerBefore {
			t.Fatalf("described reinvestment apply/undo changed cash flow or holdings")
		}
		db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", uid, []string{"Investments", "Investment Purchases", "Dividend Reinvestment", "Reinvestment"}).Count(&left)
		if left != 0 {
			t.Fatalf("described reinvestment undo kept unused categories: %d", left)
		}
	})

	t.Run("common consumption unifies variants and keeps manual decisions", func(t *testing.T) {
		ctx := t.Context()
		_, uid, first, _, db := newRuleApplySvc(t)
		second := seedAccount(t, db, uid)
		third := seedAccount(t, db, uid)
		manualAcct := seedAccount(t, db, uid)
		food := categorySlugID(t, db, "food-and-dining")
		fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				v := categorization.Verdict{Ref: c.Ref, Confidence: .92, Reason: "synthetic cafe evidence"}
				switch {
				case len(c.Amounts) > 0 && strings.HasPrefix(c.Amounts[0], "-13"):
					v.NewName, v.Parent = "Cafes", "food-and-dining"
				default:
					v.NewName, v.Parent = "Coffee Shops", "Food & Dining"
				}
				out = append(out, v)
			}
			return out
		}}
		svc, _ := patternsForTest(t, db, uid, fake)
		var rows []*model.Transaction
		for i, acct := range []int64{first, second, third} {
			amount := int64(-11 - i)
			row := mkTxn(t, db, uid, acct, merchant("Synthetic Cafe"), withDescription("Synthetic Cafe Monthly"), func(r *model.Transaction) {
				r.Amount = decimal.NewFromInt(amount)
				r.TransactionDate = time.Date(2026, time.May, 10+i, 0, 0, 0, 0, time.UTC)
			})
			rows = append(rows, row)
		}
		manual := mkTxn(t, db, uid, manualAcct, merchant("Synthetic Cafe"), withDescription("Synthetic Cafe Monthly"),
			withManualCategory(food), repeatReviewed(food, "manual"))
		originalManual := repeatReload(t, db, uid, manual.ID)
		allIDs := []int64{rows[0].ID, rows[1].ID, rows[2].ID, manual.ID}
		beforeState := investmentCoverageState(t, db, allIDs)
		beforeLedger := investmentCoverageLedger(t, db, allIDs)

		start, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || start.PendingPatterns != 3 || fake.calls != 0 {
			t.Fatalf("consumption preview: %+v calls=%d err=%v", start, fake.calls, err)
		}
		key := start.AnalysisKey
		for {
			step, stepErr := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: key})
			if stepErr != nil || step.Calls == 0 {
				t.Fatalf("consumption analyze: %+v err=%v", step, stepErr)
			}
			key = step.AnalysisKey
			if step.PendingPatterns == 0 {
				break
			}
		}
		analyzedCalls := fake.calls
		cached, err := repository.PatternVerdicts(ctx, db, uid)
		if err != nil || len(cached) != 3 || analyzedCalls != 3 {
			t.Fatalf("consumption cache=%d calls=%d err=%v", len(cached), analyzedCalls, err)
		}
		reopened, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || fake.calls != analyzedCalls || reopened.PendingPatterns != 0 {
			t.Fatalf("consumption reopen: %+v calls=%d err=%v", reopened, fake.calls, err)
		}
		if after := investmentCoverageState(t, db, allIDs); after != beforeState {
			t.Fatalf("consumption preview changed rows")
		}
		if after, _ := repository.PatternVerdicts(ctx, db, uid); !reflect.DeepEqual(cached, after) {
			t.Fatalf("consumption reopen rewrote cache")
		}
		created := 0
		var keys []string
		for _, g := range reopened.Groups {
			if !g.Create {
				continue
			}
			created++
			keys = append(keys, g.Key)
			if g.To != "Coffee Shops" || g.Parent != "Food & Dining" || g.ParentNew || g.Count != 3 {
				t.Fatalf("unified cafe proposal wrong: %+v", g)
			}
		}
		if created != 1 || len(keys) != 1 {
			t.Fatalf("cafe proposal groups=%d keys=%v all=%+v", created, keys, reopened.Groups)
		}
		creates := map[string]service.PatternCategory{}
		for _, key := range keys {
			creates[key] = service.PatternCategory{Name: "Coffee Shops", ParentID: &food}
		}
		applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: keys, Creates: creates})
		if err != nil || applied.RunID == nil || applied.Updated != 3 || fake.calls != analyzedCalls {
			t.Fatalf("cafe apply: %+v calls=%d err=%v", applied, fake.calls, err)
		}
		var coffee model.Category
		if err := db.Where("user_id = ? AND name = ? AND parent_id = ?", uid, "Coffee Shops", food).First(&coffee).Error; err != nil {
			t.Fatalf("coffee category: %v", err)
		}
		for _, row := range rows {
			got := repeatReload(t, db, uid, row.ID)
			if got.CategoryID == nil || *got.CategoryID != coffee.ID || valueStr(got.CategorizationMethod) != "manual" {
				t.Fatalf("cafe row not applied: %+v", got)
			}
		}
		gotManual := repeatReload(t, db, uid, manual.ID)
		if gotManual.CategoryID == nil || *gotManual.CategoryID != food || gotManual.ReviewedAt == nil || !gotManual.ReviewedAt.Equal(*originalManual.ReviewedAt) {
			t.Fatalf("manual decision overwritten: %+v", gotManual)
		}
		if _, err := svc.UndoApply(ctx, uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			got := repeatReload(t, db, uid, row.ID)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
				t.Fatalf("cafe undo failed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, db, allIDs); after != beforeLedger {
			t.Fatalf("cafe undo changed cash flow or holdings")
		}
		var left int64
		db.Model(&model.Category{}).Where("user_id = ? AND name = ?", uid, "Coffee Shops").Count(&left)
		if left != 0 {
			t.Fatalf("undo kept coffee category: %d", left)
		}
	})

	t.Run("counterexamples: distinct purposes stay separate and generic cross-direction names conflict", func(t *testing.T) {
		ctx := t.Context()
		_, uid, acct, _, db := newRuleApplySvc(t)
		crypto, err := repository.NewAssetRepository(db).EnsureBySymbolKind(ctx, "SYNTHCOUNTER", model.AssetKindCrypto, "Synthetic counterexample unit")
		if err != nil {
			t.Fatal(err)
		}
		var account model.Account
		if err := db.First(&account, acct).Error; err != nil {
			t.Fatal(err)
		}
		fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				v := categorization.Verdict{Ref: c.Ref, Confidence: .93, Reason: "synthetic counterexample"}
				name := ""
				if c.MerchantName != nil {
					name = strings.ToUpper(*c.MerchantName)
				}
				switch {
				case strings.EqualFold(c.BankKind+":"+c.BankSubtype, "buy:buy") || strings.EqualFold(c.BankKind+":"+c.BankSubtype, "sell:sell"):
					// The same generic new name crosses a debit buy and a credit
					// sell purpose; neither may be proposed as one shared category.
					v.NewName, v.Parent = "Generic Pot", "Food & Dining"
				case strings.Contains(name, "ALPHA"):
					v.NewName, v.Parent = "Shared Child", "Dining New"
				case strings.Contains(name, "BETA"):
					v.NewName, v.Parent = "Shared Child", "Travel New"
				case strings.Contains(name, "BISTRO") && strings.Contains(c.TransactionName, "Catering"):
					v.NewName, v.Parent = "Catering", "Catering Root"
				case strings.Contains(name, "BISTRO"):
					v.NewName, v.Parent = "Dining Out", "Dining Root"
				default:
					t.Fatalf("unexpected counterexample candidate: %+v", c)
				}
				out = append(out, v)
			}
			return out
		}}
		svc, _ := patternsForTest(t, db, uid, fake)
		// Distinct descriptions of one merchant stay distinct purposes.
		mkTxn(t, db, uid, acct, merchant("Synthetic Bistro"), withDescription("Synthetic Bistro Catering"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-21)
		})
		mkTxn(t, db, uid, acct, merchant("Synthetic Bistro"), withDescription("Synthetic Bistro Dining"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-22)
		})
		// Same proposed name with different parent roots across unrelated purposes conflicts.
		mkTxn(t, db, uid, acct, merchant("Synthetic Alpha"), func(r *model.Transaction) { r.Amount = decimal.NewFromInt(-23) })
		mkTxn(t, db, uid, acct, merchant("Synthetic Beta"), func(r *model.Transaction) { r.Amount = decimal.NewFromInt(-24) })
		// A generic name offered to both a debit buy and a credit sell is not
		// collapsed into one shared new-category proposal.
		buySec, buyCash := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID, "BOT 1 GENIN @ 10.00", "buy", "buy", 1, -10)
		sellSec, sellCash := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID, "SLD 1 GENOUT @ 11.00", "sell", "sell", -1, 11)
		allBuySell := []int64{buySec.ID, buyCash.ID, sellSec.ID, sellCash.ID}
		stateBefore := investmentCoverageState(t, db, allBuySell)
		start, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || start.PendingPatterns != 6 {
			t.Fatalf("counterexample preview: pending=%d err=%v groups=%+v", start.PendingPatterns, err, start.Groups)
		}
		analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: start.AnalysisKey})
		if err != nil || analyzed.PendingPatterns != 0 || fake.calls != 1 {
			t.Fatalf("counterexample analyze: %+v calls=%d err=%v", analyzed, fake.calls, err)
		}
		if after := investmentCoverageState(t, db, allBuySell); after != stateBefore {
			t.Fatalf("counterexample analysis changed ledger")
		}
		reopened, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || fake.calls != 1 {
			t.Fatalf("counterexample reopen: %+v calls=%d err=%v", reopened, fake.calls, err)
		}
		var bistro []service.PatternGroup
		sharedChild := 0
		conflictGroups := 0
		for _, g := range reopened.Groups {
			if strings.EqualFold(g.Merchant, "Synthetic Bistro") && g.Create {
				bistro = append(bistro, g)
			}
			if g.Create && g.To == "Shared Child" {
				sharedChild++
				if g.Parent != "Dining New" || !g.ParentNew {
					t.Fatalf("same-direction shared child parent wrong: %+v", g)
				}
			}
			if g.Review && !g.ChangesCategory && !g.Create && strings.Contains(g.Reason, "· choose one") {
				conflictGroups++
				if !strings.Contains(g.Reason, "Generic Pot › Food & Dining (credit)") || !strings.Contains(g.Reason, "Generic Pot › Food & Dining (debit)") {
					t.Fatalf("direction conflict reason should distinguish both proposals: %q", g.Reason)
				}
			}
			if g.Create && g.To == "Generic Pot" {
				t.Fatalf("counterexample incorrectly proposed create: %+v", g)
			}
		}
		if len(bistro) != 2 {
			t.Fatalf("distinct bistro purposes = %d, want 2: %+v", len(bistro), reopened.Groups)
		}
		seen := map[string]bool{}
		for _, g := range bistro {
			seen[g.To+"|"+g.Parent] = true
		}
		if !seen["Catering|Catering Root"] || !seen["Dining Out|Dining Root"] {
			t.Fatalf("distinct bistro purposes merged: %+v", bistro)
		}
		if sharedChild != 2 {
			t.Fatalf("merged shared child groups=%d, want 2: %+v", sharedChild, reopened.Groups)
		}
		if conflictGroups != 2 {
			t.Fatalf("cross-direction naming conflicts not kept explicit: %d groups=%+v", conflictGroups, reopened.Groups)
		}
		if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{"stale"}}); !errors.Is(err, service.ErrPatternChanged) {
			t.Fatalf("stale selection accepted: %v", err)
		}
	})
	t.Run("reopened cached proposal reuses an existing matching category", func(t *testing.T) {
		ctx := t.Context()
		_, uid, acct, _, db := newRuleApplySvc(t)
		crypto, err := repository.NewAssetRepository(db).EnsureBySymbolKind(ctx, "SYNTHEXIST", model.AssetKindCrypto, "Synthetic existing proposal unit")
		if err != nil {
			t.Fatal(err)
		}
		var account model.Account
		if err := db.First(&account, acct).Error; err != nil {
			t.Fatal(err)
		}
		catSvc := service.NewCategoryService(repository.NewCategoryRepository(db))
		root, err := catSvc.Create(ctx, uid, service.CreateCategoryInput{Name: "Synthetic Holdings"})
		if err != nil {
			t.Fatal(err)
		}
		existing, err := catSvc.Create(ctx, uid, service.CreateCategoryInput{Name: "Synthetic Buys", ParentID: &root.ID})
		if err != nil {
			t.Fatal(err)
		}
		fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for i, c := range in {
				name := "Synthetic Buys"
				if i > 0 {
					name = "Alternate Equity Purchases"
				}
				out = append(out, categorization.Verdict{Ref: c.Ref, Confidence: .95, Reason: "synthetic existing match", NewName: name, Parent: " synthetic holdings "})
			}
			return out
		}}
		svc, _ := patternsForTest(t, db, uid, fake)
		var rows []*model.Transaction
		for i := range 2 {
			s, c := investmentCoveragePair(t, db, uid, acct, crypto.ID, account.PrimaryQuoteAssetID,
				"DEBIT", "buy", "buy", 1, int64(-40*(i+1)))
			rows = append(rows, s, c)
		}
		start, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || start.PendingPatterns != 2 {
			t.Fatalf("existing preview: %+v err=%v", start, err)
		}
		analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: start.AnalysisKey})
		if err != nil || analyzed.PendingPatterns != 0 || fake.calls != 1 {
			t.Fatalf("existing analyze: %+v calls=%d err=%v", analyzed, fake.calls, err)
		}
		reopened, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || fake.calls != 1 {
			t.Fatalf("existing reopen: %+v calls=%d err=%v", reopened, fake.calls, err)
		}
		var keys []string
		for _, g := range reopened.Groups {
			if g.Create || g.To != "Synthetic Buys" || g.FromID != 0 {
				t.Fatalf("existing category should be suggested without creating: %+v", g)
			}
			keys = append(keys, g.Key)
		}
		if len(keys) != 1 {
			t.Fatalf("existing category suggestion groups=%v all=%+v", keys, reopened.Groups)
		}
		applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: keys})
		if err != nil || applied.RunID == nil || applied.Updated != 4 || fake.calls != 1 {
			t.Fatalf("existing apply: %+v calls=%d err=%v", applied, fake.calls, err)
		}
		for _, row := range rows {
			got := repeatReload(t, db, uid, row.ID)
			if got.CategoryID == nil || *got.CategoryID != existing.ID || valueStr(got.CategorizationMethod) != "ai" {
				t.Fatalf("existing category leg not applied: cat=%d method=%q want=%d: %+v", valueInt64(got.CategoryID), valueStr(got.CategorizationMethod), existing.ID, got)
			}
		}
		if _, err := svc.UndoApply(ctx, uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			got := repeatReload(t, db, uid, row.ID)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
				t.Fatalf("existing undo failed: %+v", got)
			}
		}
		var count int64
		db.Model(&model.Category{}).Where("user_id = ? AND name = ?", uid, "Synthetic Buys").Count(&count)
		if count != 1 {
			t.Fatalf("existing category count=%d", count)
		}
		db.Model(&model.Category{}).Where("user_id = ? AND name = ?", uid, "Alternate Equity Purchases").Count(&count)
		if count != 0 {
			t.Fatalf("unexpected alternate category count=%d", count)
		}
	})
}

func TestOrganizeProposalPriorSummaryCurrentCache(t *testing.T) {
	ctx := t.Context()
	_, uid, acct, _, db := newRuleApplySvc(t)
	now := time.Now().UTC().Truncate(time.Second)
	stalePattern := `{"ref":0,"category_slug":"","confidence":0.9,"new_name":"Stale Old Model","parent":"Synthetic Root"}`
	if err := db.Create(&model.AICategorizationVerdict{UserID: uid, MerchantKey: "old-model-unrelated-cache-key", Pattern: &stalePattern, Provider: "old-provider", Confidence: .9}).Error; err != nil {
		t.Fatal(err)
	}
	fake := &fakeCategorizer{}
	first := true
	fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			name := "Second Batch Child"
			if first {
				name = "First Batch Child"
				first = false
			}
			out = append(out, categorization.Verdict{Ref: c.Ref, Confidence: .94, Reason: "synthetic", NewName: name, Parent: "Synthetic Root"})
		}
		return out
	}
	svc, settings := patternsForTest(t, db, uid, fake)
	svc.WithPatterns(settings, func(*service.ResolvedProvider) (categorization.Categorizer, error) { return fake, nil }, 1)
	for _, name := range []string{"Synthetic First", "Synthetic Second"} {
		mkTxn(t, db, uid, acct, merchant(name), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-17)
			r.TransactionDate = now
		})
	}
	start, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
	if err != nil || start.PendingPatterns != 2 {
		t.Fatalf("prior preview: %+v err=%v", start, err)
	}
	key := start.AnalysisKey
	for {
		step, stepErr := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: key})
		if stepErr != nil || step.Calls != 1 {
			t.Fatalf("prior analyze: %+v err=%v", step, stepErr)
		}
		key = step.AnalysisKey
		if step.PendingPatterns == 0 {
			break
		}
	}
	if len(fake.candidates) != 2 {
		t.Fatalf("prior batches=%d", len(fake.candidates))
	}
	if len(fake.candidates[0][0].PriorProposals) != 0 {
		t.Fatalf("stale unrelated cache leaked into first batch: %+v", fake.candidates[0][0].PriorProposals)
	}
	second := fake.candidates[1][0].PriorProposals
	if len(second) != 1 || second[0].Name != "First Batch Child" || second[0].Parent != "Synthetic Root" {
		t.Fatalf("second batch prior summary=%+v", second)
	}
	if strings.Contains(categorization.BuildCompactPrompt([]categorization.Candidate{fake.candidates[1][0], {Ref: 1, PriorProposals: second}}, nil), "Stale Old Model") {
		t.Fatalf("stale cache reached compact prompt")
	}
}
