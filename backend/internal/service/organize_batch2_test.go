package service_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func TestOrganizePendingAnalysis(t *testing.T) {
	ctx := t.Context()
	for _, sample := range []struct {
		name, merchant, description string
	}{
		{"different names one", "nebula-tools.example", "Orbit Editor"},
		{"different names two", "cinderbooks.example", "Cinder Books"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			_, uid, acct, _, db := newRuleApplySvc(t)
			groceries := categorySlugID(t, db, "groceries")
			shopping := categorySlugID(t, db, "shopping")
			fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
				out := make([]categorization.Verdict, 0, len(in))
				for _, c := range in {
					out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .93, Reason: "known merchant"})
				}
				return out
			}}
			svc, _ := patternsForTest(t, db, uid, fake)
			row := mkTxn(t, db, uid, acct, merchant(sample.merchant), withDescription(sample.description), func(r *model.Transaction) {
				r.Pending = true
				r.Amount = decimal.NewFromInt(-23)
				r.TransactionDate = time.Now().UTC()
			})
			sourceFor(t, db, row, "bank", `{"personal_finance_category":{"primary":"GENERAL_SERVICES","detailed":"GENERAL_SERVICES_OTHER_GENERAL_SERVICES","confidence_level":"LOW"}}`)
			needsReview := func() int64 {
				_, total, err := repository.NewTransactionRepository(db).List(ctx, uid, repository.TransactionFilter{Reviewed: new(false), Limit: 50})
				if err != nil {
					t.Fatal(err)
				}
				return total
			}
			if got := needsReview(); got != 1 {
				t.Fatalf("Needs review before = %d, want 1", got)
			}
			before := repeatReload(t, db, uid, row.ID)
			preview, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
			if err != nil || preview.Inbox == nil || preview.Inbox.Total != 1 || preview.PendingPatterns != 1 ||
				len(preview.Groups) != 1 || preview.Groups[0].ReviewOnly || preview.Groups[0].FromID != 0 || fake.calls != 0 {
				t.Fatalf("pending preview %+v err=%v calls=%d", preview, err, fake.calls)
			}
			analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
			if err != nil || analyzed.Calls != 1 || analyzed.SavedPatterns != 1 || fake.calls != 1 || len(fake.candidates) != 1 || len(fake.candidates[0]) != 1 {
				t.Fatalf("analyze %+v calls=%d err=%v candidates=%+v", analyzed, fake.calls, err, fake.candidates)
			}
			cand := fake.candidates[0][0]
			if cand.MerchantName == nil || *cand.MerchantName != sample.merchant || cand.TransactionName != sample.description || cand.AmountSign != categorization.AmountSignDebit {
				t.Fatalf("pending candidate missing merchant/transaction name: %+v", cand)
			}
			if raw, _ := jsonMarshal(cand); strings.Contains(raw, `"account_id"`) || strings.Contains(raw, "user_id") || strings.Contains(raw, "transaction_id") {
				t.Fatalf("candidate leaked local identifiers: %s", raw)
			}
			if got := needsReview(); got != 1 {
				t.Fatalf("analysis preview wrote review state: %d", got)
			}
			if got := repeatReload(t, db, uid, row.ID); !got.UpdatedAt.Equal(before.UpdatedAt) || got.CategoryID != nil || got.ReviewedAt != nil {
				t.Fatalf("preview/analyze changed pending row: %+v", got)
			}
			group := analyzed.Groups[0]
			if group.Review || group.To != "Groceries" || !group.ChangesCategory || !group.MarksReviewed || !group.Pending {
				t.Fatalf("analyzed pending group %+v", group)
			}
			applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{group.Key}})
			if err != nil || applied.Updated != 1 || applied.Recategorized != 1 || applied.RunID == nil {
				t.Fatalf("apply pending %+v err=%v", applied, err)
			}
			got := repeatReload(t, db, uid, row.ID)
			if got.CategoryID == nil || *got.CategoryID != groceries || got.ReviewedAt == nil || !got.Pending {
				t.Fatalf("pending apply result %+v", got)
			}
			if got := needsReview(); got != 0 {
				t.Fatalf("Needs review after apply = %d", got)
			}
			if _, err := svc.UndoApply(ctx, uid, *applied.RunID); err != nil {
				t.Fatal(err)
			}
			got = repeatReload(t, db, uid, row.ID)
			if got.CategoryID != nil || got.ReviewedAt != nil || !got.Pending || got.CategorizationMethod != nil {
				t.Fatalf("undo did not restore pending row: %+v", got)
			}
			if got := needsReview(); got != 1 {
				t.Fatalf("Needs review after undo = %d", got)
			}

			// A pending-to-posted change after the preview must reject stale apply.
			preview2, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Exec("UPDATE transactions SET pending = false WHERE id = ?", row.ID).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{preview2.Groups[0].Key}}); !errors.Is(err, service.ErrPatternChanged) {
				t.Fatalf("stale pending key accepted: %v", err)
			}
			posted := repeatReload(t, db, uid, row.ID)
			if posted.Pending || posted.CategoryID != nil || posted.ReviewedAt != nil {
				t.Fatalf("stale apply changed posted row: %+v", posted)
			}

			// No suggestion must not mark the pending purchase reviewed.
			t.Run("no suggestion and inactive paths", func(t *testing.T) {
				_, uid2, acct2, _, db2 := newRuleApplySvc(t)
				silent := &fakeCategorizer{}
				svc2, _ := patternsForTest(t, db2, uid2, silent)
				row2 := mkTxn(t, db2, uid2, acct2, merchant("Silent Market"), withDescription("Silent Market"), func(r *model.Transaction) {
					r.Pending = true
					r.Amount = decimal.NewFromInt(-19)
					r.TransactionDate = time.Now().UTC()
				})
				sourceFor(t, db2, row2, "bank", `{"personal_finance_category":{"primary":"GENERAL_SERVICES","detailed":"GENERAL_SERVICES_OTHER_GENERAL_SERVICES","confidence_level":"LOW"}}`)
				p, err := svc2.Organize(ctx, uid2, true, service.PatternRequest{})
				if err != nil {
					t.Fatal(err)
				}
				a, err := svc2.Organize(ctx, uid2, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
				if err != nil || len(a.Groups) != 1 || !a.Groups[0].Review || !a.Groups[0].NoSuggestion || a.Groups[0].ChangesCategory {
					t.Fatalf("silent verdict changed pending group: %+v err=%v", a, err)
				}
				if _, err := svc2.Organize(ctx, uid2, false, service.PatternRequest{Selected: []string{}}); err != nil {
					t.Fatal(err)
				}
				if got := repeatReload(t, db2, uid2, row2.ID); got.ReviewedAt != nil || got.CategoryID != nil || !got.Pending {
					t.Fatalf("unselected silent pending row changed: %+v", got)
				}
				// Daily and import never send pending or investment rows.
				beforeCalls := silent.calls
				if _, err := svc2.Daily(ctx, uid2, new(5)); err != nil || silent.calls != beforeCalls {
					t.Fatalf("daily sent pending row: calls=%d err=%v", silent.calls, err)
				}
				org := service.ImportOrganizer(ctx, db2, uid2)
				imported := model.Transaction{AccountID: acct2, MerchantName: new("Fresh Pending"), Amount: decimal.NewFromInt(-5), Pending: true, Source: "plaid", TransactionDate: time.Now().UTC()}
				org.FinishBankImport(&imported, "GENERAL_SERVICES", "GENERAL_SERVICES_OTHER_GENERAL_SERVICES", "LOW")
				if imported.CategoryID != nil || imported.ReviewedAt != nil || silent.calls != beforeCalls {
					t.Fatalf("import processed pending row: %+v calls=%d", imported, silent.calls)
				}
				// A separated posted acknowledgement enters active analysis.
				_ = shopping
				_ = groceries
			})
		})
	}

	t.Run("organizer acknowledged posted row enters active analysis", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{respond: groceryAnswer}
		svc, _ := patternsForTest(t, db, uid, fake)
		row := mkTxn(t, db, uid, acct, merchant("Posted Ack Market"), func(r *model.Transaction) {
			r.Source = "plaid"
			r.Amount = decimal.NewFromInt(-21)
			r.ReviewedAt = new(time.Now().UTC())
		})
		sourceFor(t, db, row, "bank", repeatBank)
		run := model.RuleApplyRun{UserID: uid, Scope: repository.CategorizationScopeOrganize}
		if err := db.Create(&run).Error; err != nil {
			t.Fatal(err)
		}
		change := model.RuleApplyChange{RunID: run.ID, TransactionID: row.ID, PrevTags: model.Tags{}, AppliedUpdatedAt: row.UpdatedAt}
		if err := db.Create(&change).Error; err != nil {
			t.Fatal(err)
		}
		p, err := svc.Organize(ctx, uid, true, service.PatternRequest{})
		if err != nil || p.PendingPatterns != 1 || len(p.Groups) != 1 || p.Groups[0].ReviewOnly {
			t.Fatalf("posted acknowledgement preview %+v err=%v", p, err)
		}
		a, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
		if err != nil || fake.calls != 1 || len(fake.candidates) != 1 || len(fake.candidates[0]) != 1 {
			t.Fatalf("posted acknowledgement analysis %+v calls=%d cands=%+v err=%v", a, fake.calls, fake.candidates, err)
		}
		beforeApply := repeatReload(t, db, uid, row.ID)
		if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{a.Groups[0].Key}}); err != nil {
			t.Fatal(err)
		}
		got := repeatReload(t, db, uid, row.ID)
		if got.CategoryID == nil || got.CategorizationMethod == nil || *got.CategorizationMethod == "" || got.ReviewedAt == nil ||
			beforeApply.ReviewedAt == nil || !got.ReviewedAt.Equal(*beforeApply.ReviewedAt) {
			t.Fatalf("posted acknowledgement apply %+v", got)
		}
	})
}

func TestReanalyzeWholePlan(t *testing.T) {
	ctx := t.Context()
	_, uid, acct, own, db := newRuleApplySvc(t)
	groceries := categorySlugID(t, db, "groceries")
	shopping := categorySlugID(t, db, "shopping")
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			name := ""
			if c.MerchantName != nil {
				name = strings.ToUpper(*c.MerchantName)
			}
			v := categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .92, Reason: "synthetic plan"}
			switch name {
			case "ALPHA MARKET":
				v.NewName, v.Parent = "Rewards", "Investments"
			case "BETA MARKET":
				v.NewName, v.Parent = "Dividends", "Investments"
			case "GAMMA RULES":
				v.CategorySlug = "groceries"
			}
			out = append(out, v)
		}
		return out
	}}
	// Batch size 1 makes each group a separate batch; prior proposal
	// summaries and next keys must remain stable.
	svc, settings := patternsForTest(t, db, uid, fake)
	svc.WithPatterns(settings, func(*service.ResolvedProvider) (categorization.Categorizer, error) { return fake, nil }, 1)

	// Manual and rule rows from history plus a fresh row.
	manual := mkTxn(t, db, uid, acct, merchant("Alpha Market"), withDescription("Alpha Market"), withManualCategory(groceries), func(r *model.Transaction) {
		r.ReviewedAt = new(time.Now().UTC())
	})
	rule := model.CategorizationRule{UserID: uid, Pattern: "Gamma Rules", MatchType: "contains", CategoryID: &shopping, IsActive: true}
	if err := db.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&rule) })
	ruled := mkTxn(t, db, uid, acct, merchant("Gamma Rules"), withDescription("Gamma Rules"), func(r *model.Transaction) {
		r.CategoryID, r.CategorizationMethod, r.CategorizationRuleID = &shopping, new("rule"), &rule.ID
		r.ReviewedAt = new(time.Now().UTC())
	})
	fresh := mkTxn(t, db, uid, acct, merchant("Beta Market"), withDescription("Beta Market"))
	_ = own
	_ = fresh

	start, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != 3 || start.Estimate == nil || start.Estimate.Patterns != 3 {
		t.Fatalf("whole plan start %+v err=%v", start, err)
	}
	since := start.ReanalyzeSince
	key := start.AnalysisKey
	first, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since, Analyze: true, AnalysisKey: key})
	if err != nil || first.Calls != 1 || first.PendingPatterns != 2 || len(fake.candidates) != 1 || len(fake.candidates[0]) != 1 {
		t.Fatalf("batch1 %+v err=%v calls=%d candidates=%+v", first, err, fake.calls, fake.candidates)
	}
	if fake.candidates[0][0].TransactionName != "Alpha Market" && fake.candidates[0][0].TransactionName != "Beta Market" && fake.candidates[0][0].TransactionName != "Gamma Rules" {
		t.Fatalf("first batch missing description context: %+v", fake.candidates[0][0])
	}
	// The returned key must be accepted by the next batch even though prior
	// proposals changed the cross-batch context.
	second, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since, Analyze: true, AnalysisKey: first.AnalysisKey})
	if err != nil || second.Calls != 1 || second.PendingPatterns != 1 || len(fake.candidates) != 2 {
		t.Fatalf("batch2 %+v err=%v calls=%d cands=%+v", second, err, fake.calls, fake.candidates)
	}
	if len(fake.candidates[1][0].PriorProposals) == 0 {
		t.Fatalf("second batch missing prior proposal summary: %+v", fake.candidates[1][0])
	}
	third, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since, Analyze: true, AnalysisKey: second.AnalysisKey})
	if err != nil || third.Calls != 1 || third.PendingPatterns != 0 {
		t.Fatalf("batch3 %+v err=%v calls=%d", third, err, fake.calls)
	}
	preview, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if err != nil || preview.PendingPatterns != 0 || len(preview.Groups) != 3 {
		t.Fatalf("whole plan preview %+v err=%v", preview, err)
	}
	proposed := map[string]service.PatternGroup{}
	for _, g := range preview.Groups {
		if g.Create {
			proposed[g.Merchant] = g
			if !g.ParentNew || g.Parent != "Investments" || g.FromID == 0 && g.To == "" {
				t.Fatalf("missing-parent proposal wrong: %+v", g)
			}
		} else if g.Merchant == "GAMMA RULES" {
			if !g.Review || g.To != "Groceries" || !strings.HasPrefix(g.Reason, "AI suggests Groceries instead of") {
				t.Fatalf("rule challenge suggestion wrong: %+v", g)
			}
		}
	}
	if len(proposed) != 2 || proposed["ALPHA MARKET"].To != "Rewards" || proposed["BETA MARKET"].To != "Dividends" {
		t.Fatalf("cross-batch proposals not coherent: %+v", preview.Groups)
	}
	for _, g := range preview.Groups {
		if g.Merchant == "ALPHA MARKET" && g.Reliable {
			t.Fatalf("manual proposal preselected: %+v", g)
		}
	}
	selected := []string{proposed["ALPHA MARKET"].Key, proposed["BETA MARKET"].Key}
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Reanalyze: true, Since: since, Selected: selected})
	if err != nil || applied.RunID == nil {
		t.Fatalf("apply whole plan %+v err=%v", applied, err)
	}
	var parent model.Category
	if err := db.Where("user_id=? AND name=?", uid, "Investments").First(&parent).Error; err != nil || parent.ParentID != nil {
		t.Fatalf("missing parent not created: %+v %v", parent, err)
	}
	var child model.Category
	if err := db.Where("user_id=? AND name=?", uid, "Rewards").First(&child).Error; err != nil || child.ParentID == nil || *child.ParentID != parent.ID {
		t.Fatalf("child hierarchy wrong: %+v %v", child, err)
	}
	var createdCount int64
	if err := db.Model(&model.Category{}).Where("user_id=? AND name=?", uid, "Investments").Count(&createdCount).Error; err != nil || createdCount != 1 {
		t.Fatalf("parent created %d times: %v", createdCount, err)
	}
	_ = manual
	_ = ruled
	if _, err := svc.UndoApply(ctx, uid, *applied.RunID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Investments", "Rewards", "Dividends"} {
		var n int64
		if err := db.Model(&model.Category{}).Where("user_id=? AND name=?", uid, name).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("undo kept category %s: %d %v", name, n, err)
		}
	}

	// Conflicting parents for the same child across batches are not proposed.
	fake2 := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			parent := "Investments"
			if c.MerchantName != nil && strings.EqualFold(*c.MerchantName, "Conflict West") {
				parent = "Another Root"
			}
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .9, NewName: "Shared Child", Parent: parent})
		}
		return out
	}}
	_, uid3, acct3, _, db3 := newRuleApplySvc(t)
	svc3, settings3 := patternsForTest(t, db3, uid3, fake2)
	svc3.WithPatterns(settings3, func(*service.ResolvedProvider) (categorization.Categorizer, error) { return fake2, nil }, 20)
	mkTxn(t, db3, uid3, acct3, merchant("Conflict East"))
	mkTxn(t, db3, uid3, acct3, merchant("Conflict West"))
	start3, err := svc3.Organize(ctx, uid3, true, service.PatternRequest{Reanalyze: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc3.Organize(ctx, uid3, true, service.PatternRequest{Reanalyze: true, Since: start3.ReanalyzeSince, Analyze: true, AnalysisKey: start3.AnalysisKey}); err != nil {
		t.Fatal(err)
	}
	p3, err := svc3.Organize(ctx, uid3, true, service.PatternRequest{Reanalyze: true, Since: start3.ReanalyzeSince})
	if err != nil {
		t.Fatal(err)
	}
	conflicts := 0
	for _, g := range p3.Groups {
		if g.Create {
			t.Fatalf("conflicting parent proposal still offered: %+v", g)
		}
		if g.Review && !g.ChangesCategory && strings.Contains(g.Reason, "AI suggested Shared Child · choose one") &&
			!strings.Contains(g.Reason, "choose a category") {
			conflicts++
		}
	}
	if conflicts != 2 {
		t.Fatalf("conflicting parent proposals not visibly explained: %+v", p3.Groups)
	}
}

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func TestOrganizeInvestmentProposals(t *testing.T) {
	ctx := t.Context()
	_, uid, acct, _, db := newRuleApplySvc(t)
	crypto, err := repository.NewAssetRepository(db).EnsureBySymbolKind(ctx, "UNITINV", model.AssetKindCrypto, "Synthetic investment unit")
	if err != nil {
		t.Fatal(err)
	}
	var account model.Account
	if err := db.First(&account, acct).Error; err != nil {
		t.Fatal(err)
	}
	transfer := categorySlugID(t, db, "transfer")
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			v := categorization.Verdict{Ref: c.Ref, Confidence: .94, Reason: "investment activity evidence"}
			switch strings.ToLower(c.BankKind + ":" + c.BankSubtype) {
			case "buy:buy":
				v.CategorySlug, v.NewName, v.Parent = "shopping", "Buy", "Investments"
			case "sell:sell":
				v.CategorySlug, v.NewName, v.Parent = "shopping", "Sell", "Investments"
			case "fee:account fee":
				v.CategorySlug, v.NewName, v.Parent = "fees-and-charges", "Fees", "Investments"
			case "cash:dividend":
				v.CategorySlug, v.NewName, v.Parent = "income", "Dividends", "Investments"
			case "cash:staking_reward":
				v.CategorySlug, v.NewName, v.Parent = "income", "Rewards", "Investments"
			default:
				v.CategorySlug = "groceries"
			}
			out = append(out, v)
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	txs := repository.NewTransactionRepository(db)
	day := time.Date(2026, time.May, 12, 0, 0, 0, 0, time.UTC)
	makePair := func(base, desc, typ, subtype string, secAmount, cashAmount int64, d time.Time) (*model.Transaction, *model.Transaction) {
		t.Helper()
		sec := &model.Transaction{
			UserID: uid, AccountID: acct, AssetID: crypto.ID, Kind: model.KindTradeLeg,
			Amount: decimal.NewFromInt(secAmount), Description: new(desc), TransactionDate: d,
			Source: "plaid", ExternalID: new(base + ":sec"), PlaidTransactionID: new(base),
		}
		cash := &model.Transaction{
			UserID: uid, AccountID: acct, AssetID: account.PrimaryQuoteAssetID, Kind: model.KindTradeLeg,
			Amount: decimal.NewFromInt(cashAmount), Description: new(desc), TransactionDate: d,
			Source: "plaid", ExternalID: new(base + ":cash"), PlaidTransactionID: new(base + ":cash"),
		}
		if err := txs.CreateTradePair(ctx, sec, cash); err != nil {
			t.Fatal(err)
		}
		raw := fmt.Sprintf(`{"type":%q,"subtype":%q}`, typ, subtype)
		sourceFor(t, db, sec, "investment", raw)
		return sec, cash
	}
	buySec, buyCash := makePair("inv-buy-1", "BUY UNITINV", "buy", "buy", 3, -1500, day)
	sellSec, sellCash := makePair("inv-sell-1", "SELL UNITINV", "sell", "sell", -1, 500, day.AddDate(0, 0, 1))
	t.Cleanup(func() {
		db.Unscoped().Where("user_id=? AND account_id=?", uid, acct).Delete(&model.Transaction{})
	})
	dividend := mkTxn(t, db, uid, acct, withDescription("Dividend UNITINV"), func(r *model.Transaction) {
		r.Amount = decimal.NewFromInt(25)
		r.TransactionDate = day.AddDate(0, 0, 2)
	})
	sourceFor(t, db, dividend, "investment", `{"type":"cash","subtype":"dividend"}`)
	reward := mkTxn(t, db, uid, acct, withDescription("Staking Reward UNITINV"), func(r *model.Transaction) {
		r.AssetID = crypto.ID
		r.Amount = decimal.RequireFromString("0.5")
		r.TransactionDate = day.AddDate(0, 0, 3)
	})
	sourceFor(t, db, reward, "investment", `{"type":"cash","subtype":"staking_reward"}`)
	fee := mkTxn(t, db, uid, acct, withDescription("Account Fee"), func(r *model.Transaction) {
		r.Amount = decimal.NewFromInt(-3)
		r.TransactionDate = day.AddDate(0, 0, 4)
	})
	sourceFor(t, db, fee, "investment", `{"type":"fee","subtype":"account fee"}`)
	trueTransfer := mkTxn(t, db, uid, acct, withDescription("Transfer to cash"), withPlaidDefaultCategory(transfer), func(r *model.Transaction) {
		r.Amount = decimal.NewFromInt(100)
		r.TransactionDate = day.AddDate(0, 0, 5)
	})
	sourceFor(t, db, trueTransfer, "investment", `{"type":"transfer","subtype":"transfer"}`)
	beforeTransfer := repeatReload(t, db, uid, trueTransfer.ID)

	start, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != 5 || start.Estimate == nil || start.Estimate.Patterns != 5 {
		t.Fatalf("investment start %+v err=%v", start, err)
	}
	analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey})
	if err != nil || analyzed.PendingPatterns != 0 || analyzed.SavedPatterns != 5 || fake.calls != 1 {
		t.Fatalf("investment analyze %+v calls=%d err=%v", analyzed, fake.calls, err)
	}
	if len(analyzed.ScanRows) != 8 || len(start.ScanRows) != 0 {
		t.Fatalf("incomplete final result %+v", analyzed.ScanRows)
	}
	rowsByID := map[int64]service.ScanRow{}
	for _, row := range analyzed.ScanRows {
		rowsByID[row.ID] = row
	}
	if rowsByID[trueTransfer.ID].Model != nil {
		t.Fatal("transfer sent")
	}
	for _, pair := range [][2]int64{{buySec.ID, buyCash.ID}, {sellSec.ID, sellCash.ID}} {
		x, y := rowsByID[pair[0]], rowsByID[pair[1]]
		if x.Pair == nil || *x.Pair != y.ID || y.Pair == nil || *y.Pair != x.ID || x.Model == nil || y.Model == nil || *x.Model != *y.Model || x.Proposed != y.Proposed {
			t.Fatalf("incomplete pair %+v %+v", x, y)
		}
	}
	if len(fake.candidates) != 1 || len(fake.candidates[0]) != 5 {
		t.Fatalf("investment candidates = %+v", fake.candidates)
	}
	seenTypes := map[string]int{}
	for _, c := range fake.candidates[0] {
		seenTypes[strings.ToLower(c.BankKind+":"+c.BankSubtype)]++
		if c.TransactionName == "" || c.BankKind == "" || c.BankSubtype == "" {
			t.Fatalf("investment candidate missing activity context: %+v", c)
		}
		if strings.Contains(strings.ToLower(c.TransactionName), "transfer to cash") {
			t.Fatalf("true transfer sent to model: %+v", c)
		}
	}
	if seenTypes["buy:buy"] != 1 || seenTypes["sell:sell"] != 1 || seenTypes["cash:dividend"] != 1 || seenTypes["cash:staking_reward"] != 1 || seenTypes["fee:account fee"] != 1 {
		t.Fatalf("trade legs not grouped once: %+v", seenTypes)
	}
	preview, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
	if err != nil {
		t.Fatalf("investment preview err=%v", err)
	}
	byMerchant := map[string]service.PatternGroup{}
	createdGroups := 0
	for _, g := range preview.Groups {
		byMerchant[g.Merchant] = g
		if g.Merchant == "TRANSFER TO CASH" {
			if g.Create || g.ChangesCategory {
				t.Fatalf("true transfer proposed a change: %+v", g)
			}
			continue
		}
		createdGroups++
		if !g.Create || g.Parent != "Investments" || !g.ParentNew {
			t.Fatalf("investment proposal wrong: %+v", g)
		}
	}
	if createdGroups != 5 {
		t.Fatalf("investment proposals = %d, want 5: %+v", createdGroups, preview.Groups)
	}
	buyGroup := byMerchant["BUY UNITINV"]
	if buyGroup.Count != 1 || buyGroup.Limitation != "" {
		t.Fatalf("buy group should count one safe transaction: %+v", buyGroup)
	}
	dividendGroup := byMerchant["DIVIDEND UNITINV"]
	if dividendGroup.Limitation == "" || !strings.Contains(dividendGroup.Reason, "reports") || dividendGroup.Reliable {
		t.Fatalf("dividend proposal must show report limitation: %+v", dividendGroup)
	}
	rewardGroup := byMerchant["STAKING REWARD UNITINV"]
	if rewardGroup.Limitation == "" || !strings.Contains(rewardGroup.Reason, "reports") || rewardGroup.Reliable {
		t.Fatalf("security reward proposal must show report limitation: %+v", rewardGroup)
	}
	if got := repeatReload(t, db, uid, trueTransfer.ID); *got.CategoryID != *beforeTransfer.CategoryID || got.CategorizationMethod == nil || *got.CategorizationMethod != *beforeTransfer.CategorizationMethod {
		t.Fatalf("true transfer changed: %+v", got)
	}
	// Applying a report-limited proposal is refused and preserves the ledger.
	dividendBefore := repeatReload(t, db, uid, dividend.ID)
	var limited *service.OrganizeSelectionError
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince, Selected: []string{dividendGroup.Key}}); !errors.As(err, &limited) || !strings.Contains(limited.Error(), "DIVIDEND UNITINV") || !strings.Contains(limited.Error(), "reports") {
		t.Fatalf("report-limited investment proposal must be a selection error, got: %v", err)
	}
	var createdDividends int64
	if err := db.Model(&model.Category{}).Where("user_id=? AND name=?", uid, "Dividends").Count(&createdDividends).Error; err != nil || createdDividends != 0 {
		t.Fatalf("refused proposal created category: %d %v", createdDividends, err)
	}
	if got := repeatReload(t, db, uid, dividend.ID); valueInt64(got.CategoryID) != valueInt64(dividendBefore.CategoryID) || got.CategorizationMethod != nil && dividendBefore.CategorizationMethod == nil {
		t.Fatalf("refused proposal changed dividend: %+v", got)
	}
	// Selecting safe trade and fee proposals creates the shared parent once
	// and updates both legs atomically; undo restores and removes proposals.
	beforeSpend, err := txs.SpendTotal(ctx, uid, repository.TransactionFilter{})
	if err != nil {
		t.Fatal(err)
	}
	selected := []string{buyGroup.Key, byMerchant["SELL UNITINV"].Key, byMerchant["ACCOUNT FEE"].Key}
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince, Selected: selected})
	if err != nil || applied.RunID == nil {
		t.Fatalf("apply investment proposals %+v err=%v", applied, err)
	}
	afterSpend, err := txs.SpendTotal(ctx, uid, repository.TransactionFilter{})
	if err != nil || !afterSpend.Equal(beforeSpend) {
		t.Fatalf("investment classification changed spend: before=%s after=%s err=%v", beforeSpend, afterSpend, err)
	}
	var parent model.Category
	if err := db.Where("user_id=? AND name=?", uid, "Investments").First(&parent).Error; err != nil || parent.ParentID != nil {
		t.Fatalf("shared investment parent: %+v %v", parent, err)
	}
	var parentCount int64
	if err := db.Model(&model.Category{}).Where("user_id=? AND name=?", uid, "Investments").Count(&parentCount).Error; err != nil || parentCount != 1 {
		t.Fatalf("parent count=%d err=%v", parentCount, err)
	}
	for _, pair := range [][2]*model.Transaction{{buySec, buyCash}, {sellSec, sellCash}} {
		for _, row := range pair {
			got := repeatReload(t, db, uid, row.ID)
			if got.CategoryID == nil || *got.CategoryID != parent.ID && got.CategoryID == nil {
				t.Fatalf("pair leg not updated: %+v", got)
			}
			var child model.Category
			if err := db.First(&child, *got.CategoryID).Error; err != nil || child.ParentID == nil || *child.ParentID != parent.ID {
				t.Fatalf("pair leg category not under shared parent: %+v %v", child, err)
			}
		}
	}
	feeRow := repeatReload(t, db, uid, fee.ID)
	if feeRow.CategoryID == nil {
		t.Fatalf("fee not categorized: %+v", feeRow)
	}
	var feeCat model.Category
	if err := db.First(&feeCat, *feeRow.CategoryID).Error; err != nil || feeCat.Name != "Fees" || feeCat.ParentID == nil || *feeCat.ParentID != parent.ID {
		t.Fatalf("fee category wrong: %+v %v", feeCat, err)
	}
	if _, err := svc.UndoApply(ctx, uid, *applied.RunID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Investments", "Buy", "Sell", "Fees"} {
		var n int64
		if err := db.Model(&model.Category{}).Where("user_id=? AND name=?", uid, name).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("undo kept investment category %s: %d %v", name, n, err)
		}
	}
	for _, row := range []*model.Transaction{buySec, buyCash, sellSec, sellCash, fee} {
		got := repeatReload(t, db, uid, row.ID)
		if row == fee {
			if got.CategoryID != nil || got.CategorizationMethod != nil {
				t.Fatalf("fee undo did not restore original row: %+v", got)
			}
		} else if got.CategoryID != nil {
			t.Fatalf("trade leg category not restored on undo: %+v", got)
		}
	}
}

func TestDailyClassificationContext(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	fake := &fakeCategorizer{respond: groceryAnswer}
	svc, settings := patternsForTest(t, db, uid, fake)
	var runtimes []service.ResolvedProvider
	svc.WithPatterns(settings, func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
		runtimes = append(runtimes, *p)
		return fake, nil
	}, 20)
	const rawMerchant = "Orbit   Editor"
	row := mkTxn(t, db, uid, acct, merchant(rawMerchant), withDescription("Orbit Editor Monthly contact@example.test"), func(r *model.Transaction) {
		r.Amount = decimal.NewFromInt(-21)
		r.TransactionDate = time.Now().UTC()
	})
	sourceFor(t, db, row, "bank", mediumBank)
	budget := 5
	res, err := svc.Daily(t.Context(), uid, &budget)
	if err != nil || res.Calls != 1 || len(fake.candidates) != 1 || len(fake.candidates[0]) != 1 {
		t.Fatalf("daily res=%+v calls=%d candidates=%+v err=%v", res, fake.calls, fake.candidates, err)
	}
	if len(runtimes) != 1 || runtimes[0].ScanAnalysis || runtimes[0].ClassificationPrompt != "" {
		t.Fatalf("daily runtime = %+v", runtimes)
	}
	cand := fake.candidates[0][0]
	if cand.MerchantName == nil || *cand.MerchantName != "Orbit Editor" || cand.TransactionName != "Orbit Editor Monthly" ||
		len(cand.Descriptions) != 1 || cand.Descriptions[0] != cand.TransactionName ||
		cand.BankPrimary != "FOOD_AND_DRINK" || cand.Bank != "FOOD_AND_DRINK_GROCERIES" ||
		cand.BankConfidence != "MEDIUM" || cand.Currency != "USD" {
		t.Fatalf("missing or unsanitized daily evidence: %+v", cand)
	}
	raw, err := json.Marshal(cand)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"merchant", "transaction_name", "descriptions", "bank", "bank_primary", "bank_confidence", "currency"} {
		if !strings.Contains(string(raw), `"`+key+`":`) {
			t.Fatalf("missing daily field %q: %s", key, raw)
		}
	}
	for _, forbidden := range []string{"contact@example.test", "account_id", "transaction_id", "user_id", "amounts", "asset", "history", "prior_proposals"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("unexpected daily data %q: %s", forbidden, raw)
		}
	}
}
