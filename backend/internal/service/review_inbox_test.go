package service_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func TestPatternReviewSamePurpose(t *testing.T) {
	_, uid, account, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	food := categorySlugID(t, db, "groceries")
	other := categorySlugID(t, db, "shopping")
	// The model disagrees with the current category, so it stays a decision.
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		var out []categorization.Verdict
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "shopping", Confidence: .91})
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	add := func(detail string, cat int64, refund bool) *model.Transaction {
		row := mkTxn(t, db, uid, account, merchant("Harbor"), withPlaidDefaultCategory(cat), func(r *model.Transaction) {
			r.Tags = model.Tags{"trip"}
			if refund {
				r.Amount = r.Amount.Abs()
			}
		})
		sourceFor(t, db, row, "bank", detail)
		return row
	}
	high := strings.Replace(mediumBank, "MEDIUM", "HIGH", 1)
	// A trusted bank purpose would confirm the current category by itself.
	a := add(mediumBank, food, false)
	add(mediumBank, food, false)
	add(mediumBank, food, false)
	add(weakBank, food, false)
	add(high, food, true)
	add(`{"personal_finance_category":{"primary":"GENERAL_MERCHANDISE","detailed":"GENERAL_MERCHANDISE_ELECTRONICS","confidence_level":"HIGH"}}`, other, false)
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || p.PendingPatterns != 2 {
		t.Fatal(err, p)
	}
	p, err = svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
	if err != nil || len(p.Groups) != 4 || p.Groups[0].Count != 3 || !p.Groups[0].Review || p.Groups[0].Reliable || !p.Groups[0].Amount.Equal(decimal.NewFromInt(-30)) {
		t.Fatalf("want one opt-in decision for three compatible purchases, got %+v %v", p.Groups, err)
	}
	key := p.Groups[0].Key
	apply := func(target int64) service.ApplyResult {
		result, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{key}, Choices: map[string]int64{key: target}})
		if err != nil || result.Updated != 3 || result.MarkedReviewed != 3 || result.RunID == nil {
			t.Fatal(result, err)
		}
		return result
	}
	kept := apply(food)
	txs := repository.NewTransactionRepository(db)
	row, err := txs.GetByID(ctx, uid, a.ID)
	if err != nil || row.ReviewedAt == nil || *row.CategorizationMethod != "plaid_default" || *row.CategoryID != food || len(row.Tags) != 1 || kept.Recategorized != 0 {
		t.Fatal(row, err)
	}
	after, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(after.Groups) != 3 || after.PendingPatterns != 0 || fake.calls != 1 {
		t.Fatal(after, err)
	}
	fresh := func() model.Transaction {
		r := model.Transaction{AccountID: account, AssetID: row.AssetID, Amount: row.Amount, MerchantName: row.MerchantName, Source: "plaid", CategoryID: &food, CategorizationMethod: new("plaid_default")}
		service.ImportOrganizer(ctx, db, uid).FinishBankImport(&r, "FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "LOW")
		return r
	}
	if next := fresh(); next.ReviewedAt != nil || *next.CategoryID != food {
		t.Fatal("review taught a manual choice", next)
	}
	undo, err := svc.UndoApply(ctx, uid, *kept.RunID)
	if err != nil || *undo.RowsRestored != 3 {
		t.Fatal(undo, err)
	}
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{key}, Choices: map[string]int64{key: food}}); err != service.ErrPatternChanged {
		t.Fatal("stale", err)
	}
	p, err = svc.Preview(ctx, uid, "organize")
	if err != nil || len(p.Groups) != 4 || p.Groups[0].Count != 3 {
		t.Fatal(p, err)
	}
	key = p.Groups[0].Key
	changed := apply(other)
	if next := fresh(); next.ReviewedAt == nil || *next.CategoryID != other || *next.CategorizationMethod != "history" || changed.Recategorized != 3 {
		t.Fatal("new import missed explicit correction", next)
	}
	if reopened, err := svc.Preview(ctx, uid, "organize"); err != nil || reopened.Inbox.Total != 3 {
		t.Fatal("manual correction reopened", err, reopened)
	}
	if undo, err := svc.UndoApply(ctx, uid, *changed.RunID); err != nil || *undo.RowsRestored != 3 {
		t.Fatal(undo, err)
	}
}

func TestPatternReviewKeepProposal(t *testing.T) {
	svc, uid, account, _, db := newRuleApplySvc(t)
	travel := categorySlugID(t, db, "travel")
	for range 2 {
		row := mkTxn(t, db, uid, account, merchant("Oak"), withPlaidDefaultCategory(travel))
		sourceFor(t, db, row, "bank", `{"personal_finance_category":{"primary":"TRAVEL","detailed":"TRAVEL_LODGING","confidence_level":"HIGH"}}`)
	}
	ctx := t.Context()
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(p.Groups) != 1 || !p.Groups[0].Create {
		t.Fatal(err, p)
	}
	k := p.Groups[0].Key
	result, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{k}, Choices: map[string]int64{k: travel}})
	if err != nil || result.MarkedReviewed != 2 || result.Recategorized != 0 {
		t.Fatal(err, result)
	}
	if next, err := svc.Preview(ctx, uid, "organize"); err != nil || len(next.Groups) != 0 {
		t.Fatal("reopened", err, next)
	}
	if _, err := svc.UndoApply(ctx, uid, *result.RunID); err != nil {
		t.Fatal(err)
	}
	if next, err := svc.Preview(ctx, uid, "organize"); err != nil || len(next.Groups) != 1 || !next.Groups[0].Create {
		t.Fatal("undo", err, next)
	}
}

func TestPatternReviewInbox(t *testing.T) {
	match, uid, a, b, db := newTransferFixture(t)
	tx := repository.NewTransactionRepository(db)
	svc := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(db),
		repository.NewCategoryRepository(db)).WithBulkApply(tx, db).WithAccounts(repository.NewAccountRepository(db))
	ctx := t.Context()
	transfer, food := categorySlugID(t, db, "transfer"), categorySlugID(t, db, "groceries")
	amount := func(n int64) func(*model.Transaction) {
		return func(r *model.Transaction) { r.Amount = decimal.NewFromInt(n) }
	}
	mkTxn(t, db, uid, a, amount(-40), withPlaidDefaultCategory(transfer))
	mkTxn(t, db, uid, b, amount(40), func(r *model.Transaction) { r.ReviewedAt = new(time.Now()) })
	mkTxn(t, db, uid, a, amount(-50), withPlaidDefaultCategory(transfer))
	left := mkTxn(t, db, uid, a, amount(-60))
	right := mkTxn(t, db, uid, b, amount(60))
	if _, _, err := match.Confirm(ctx, uid, left.ID, right.ID); err != nil {
		t.Fatal(err)
	}
	mkTxn(t, db, uid, a, func(r *model.Transaction) { r.Pending = true })
	mkTxn(t, db, uid, a, withManualCategory(food))
	split := mkTxn(t, db, uid, a, withPlaidDefaultCategory(food))
	if err := tx.ReplaceSplits(ctx, uid, split.ID, []model.TransactionSplit{{CategoryID: &food, Amount: decimal.NewFromInt(-4)}, {Amount: decimal.NewFromInt(-6)}}); err != nil {
		t.Fatal(err)
	}
	inv := mkTxn(t, db, uid, a)
	sourceFor(t, db, inv, "investment", `{"type":"cash","subtype":"dividend"}`)
	mkTxn(t, db, uid, a, merchant("Uncertain"))
	pairs, err := match.ProposeMatches(ctx, uid)
	if err != nil || len(pairs) != 1 {
		t.Fatal("fixture pair", pairs, err)
	}
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil {
		t.Fatal(err)
	}
	_, count, err := tx.List(ctx, uid, repository.TransactionFilter{Reviewed: new(false), Limit: 1})
	if err != nil || p.Inbox == nil || count != int64(p.Inbox.Total) || count != 9 {
		t.Fatalf("inbox=%+v, list=%d, err=%v", p.Inbox, count, err)
	}
	// Every Needs review row is in the organizer: pending and split rows are
	// explicit review-only decisions. Rows already filed under Transfer, and
	// the owner's own category, keep their category and start selected.
	var ready []string
	decide, settles := 0, 0
	for _, g := range p.Groups {
		if g.Review {
			decide += g.Count
			continue
		}
		settles += g.Unreviewed
		if g.To != "Transfer" && g.To != "Groceries" || g.ChangesCategory {
			t.Fatalf("unexpected ready group %+v", g)
		}
		ready = append(ready, g.Key)
	}
	if len(ready) != 5 || decide != 4 || settles != 5 {
		t.Fatalf("ready=%d decide=%d groups=%+v", len(ready), decide, p.Groups)
	}
	result, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: ready})
	if err != nil || result.MarkedReviewed != 5 || result.Recategorized != 0 {
		t.Fatal(result, err)
	}
	rows, _, err := tx.List(ctx, uid, repository.TransactionFilter{Reviewed: new(false)})
	if err != nil || len(rows) != 4 {
		t.Fatal("left for review", len(rows), err)
	}
	for _, r := range rows {
		if r.CategoryID != nil && *r.CategoryID == transfer {
			t.Fatal("transfer row left unreviewed", r)
		}
	}
	if after, err := match.ProposeMatches(ctx, uid); err != nil || len(after) != 1 || after[0].A.ID != pairs[0].A.ID || after[0].B.ID != pairs[0].B.ID {
		t.Fatal("possible transfers changed", after, err)
	}
}

func TestPatternReviewAcrossPages(t *testing.T) {
	svc, uid, account, _, db := newRuleApplySvc(t)
	travel := categorySlugID(t, db, "travel")
	lodging := `{"personal_finance_category":{"primary":"TRAVEL","detailed":"TRAVEL_LODGING","confidence_level":"HIGH"}}`
	add := func(name, detail string) {
		r := mkTxn(t, db, uid, account, merchant(name), withPlaidDefaultCategory(travel))
		sourceFor(t, db, r, "bank", detail)
	}
	add("Oak", lodging)
	fill := make([]model.Transaction, 1000)
	for i := range fill {
		fill[i] = model.Transaction{UserID: uid, AccountID: account, Source: "manual", Amount: decimal.NewFromInt(-3), TransactionDate: time.Now(), ReviewedAt: new(time.Now())}
		withManualCategory(travel)(&fill[i])
	}
	if err := db.CreateInBatches(fill, 100).Error; err != nil {
		t.Fatal(err)
	}
	add("Oak", strings.Replace(lodging, "HIGH", "VERY_HIGH", 1))
	add("Oak", strings.Replace(lodging, "LODGING", "FLIGHTS", 1))
	add("Elm", lodging)
	add("Elm", lodging)
	ctx := t.Context()
	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(p.Groups) != 3 || p.Groups[0].Count != 2 || !p.Groups[0].Reliable || !p.Groups[0].Create || p.Groups[0].Purpose != "Lodging" || !p.Groups[0].CanKeep {
		t.Fatal(err, p.Groups)
	}
	if err := svc.DismissAllForTest(ctx, uid); err != nil {
		t.Fatal(err)
	}
	next, err := svc.Preview(ctx, uid, "organize")
	if err != nil || len(next.Groups) != 3 || next.Inbox.Total != 5 || !next.Groups[0].Review || next.Groups[0].Reliable {
		t.Fatal(err, next)
	}
}

func TestPatternReviewKeepsEvidenceForOtherMerchants(t *testing.T) {
	svc, uid, account, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	travel := categorySlugID(t, db, "travel")
	for i, name := range []string{"Elm", "Birch", "Oak", "Oak", "Oak"} {
		raw := `{"personal_finance_category":{"primary":"TRAVEL","detailed":"TRAVEL_LODGING","confidence_level":"HIGH"}}`
		switch i {
		case 3:
			raw = strings.Replace(raw, "HIGH", "VERY_HIGH", 1)
		case 4:
			raw = strings.Replace(raw, "LODGING", "FLIGHTS", 1)
		}
		row := mkTxn(t, db, uid, account, merchant(name), withPlaidDefaultCategory(travel))
		sourceFor(t, db, row, "bank", raw)
	}
	check := func(want int) string {
		t.Helper()
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || p.Inbox.Total != want+1 || len(p.Groups) != want {
			t.Fatal(err, p)
		}
		var elm string
		n := 0
		for _, g := range p.Groups {
			if g.Create && g.To == "Lodging" && g.Parent == "Travel" {
				n += g.Count
				if g.Merchant == "ELM" {
					elm = g.Key
				}
			}
		}
		if n != want || (elm != "") != (want == 4) {
			t.Fatalf("expected %d purchases under Travel / Lodging, got %d", want, n)
		}
		return elm
	}
	key := check(4)
	r, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{key}, Choices: map[string]int64{key: travel}})
	if err != nil || r.MarkedReviewed != 1 || r.Recategorized != 0 {
		t.Fatal(err, r)
	}
	check(3)
	if _, err := svc.UndoApply(ctx, uid, *r.RunID); err != nil {
		t.Fatal(err)
	}
	check(4)
}

// TestOrganizeNeedsReviewCoverage locks the organizer invariant over every
// row kind it accepts: every Needs review row has exactly one place, the
// decision and preselected totals add up to both inbox counts, and applying
// defaults then deciding each remaining group leaves Needs review at zero.
// Future row kinds extend the fixture table instead of adding a one-off test.
func TestOrganizeNeedsReviewCoverage(t *testing.T) {
	type coverageReviewOnly struct {
		merchant string
		status   string
	}
	type coverageWant struct {
		analyze       []string
		initialReview []string
		reviewOnly    []coverageReviewOnly
		noSuggestion  []string
	}
	type coverageEnv struct {
		db         *gorm.DB
		uid        int64
		accA, accB int64
		match      *service.TransferMatchingService
		svc        *service.CategorizationRuleService
		sent       map[string]bool
	}
	txWithAmount := func(t *testing.T, e *coverageEnv, accountID, amount int64, opts ...func(*model.Transaction)) *model.Transaction {
		t.Helper()
		all := append([]func(*model.Transaction){func(r *model.Transaction) { r.Amount = decimal.NewFromInt(amount) }}, opts...)
		return mkTxn(t, e.db, e.uid, accountID, all...)
	}
	const (
		highBank   = `{"personal_finance_category":{"primary":"FOOD_AND_DRINK","detailed":"FOOD_AND_DRINK_GROCERIES","confidence_level":"HIGH"}}`
		unmapped   = `{"personal_finance_category":{"primary":"GENERAL_MERCHANDISE","detailed":"GENERAL_MERCHANDISE_CONVENIENCE_STORES","confidence_level":"HIGH"}}`
		investment = `{"type":"cash","subtype":"dividend"}`
	)
	cases := []struct {
		name string
		seed func(t *testing.T, e *coverageEnv) coverageWant
	}{
		{
			name: "mixed",
			seed: func(t *testing.T, e *coverageEnv) coverageWant {
				ctx := t.Context()
				txs := repository.NewTransactionRepository(e.db)
				transfer := categorySlugID(t, e.db, "transfer")
				groceries := categorySlugID(t, e.db, "groceries")
				shopping := categorySlugID(t, e.db, "shopping")
				// A group dismissed by the old Skip stays visible but starts as a decision.
				oldSkip := txWithAmount(t, e, e.accA, -14, merchant("Old Skip"))
				sourceFor(t, e.db, oldSkip, "bank", highBank)
				if err := e.svc.DismissAllForTest(ctx, e.uid); err != nil {
					t.Fatalf("seed old Skip: %v", err)
				}
				// Transfer category with a possible pair and without one.
				moveOut := txWithAmount(t, e, e.accA, -41, merchant("Move Out"), withPlaidDefaultCategory(transfer))
				moveIn := txWithAmount(t, e, e.accB, 41, merchant("Move In"), withPlaidDefaultCategory(transfer), func(r *model.Transaction) {
					r.ReviewedAt = new(time.Now().UTC())
				})
				txWithAmount(t, e, e.accA, -53, merchant("Move Solo"), withPlaidDefaultCategory(transfer))
				// Investment cash, owner-confirmed category, and reviewed controls.
				inv := txWithAmount(t, e, e.accA, 125, merchant("Invest Div"))
				sourceFor(t, e.db, inv, "investment", investment)
				txWithAmount(t, e, e.accA, -24, merchant("Owner Pick"), withManualCategory(groceries))
				for range 2 {
					txWithAmount(t, e, e.accA, -35, merchant("Already Done"), withManualCategory(groceries), func(r *model.Transaction) {
						r.ReviewedAt = new(time.Now().UTC())
					})
				}
				// Saved analysis that decodes and one that can no longer be read.
				txWithAmount(t, e, e.accA, -28, merchant("Below Threshold"))
				if err := e.svc.SaveAnalysisBelowThresholdForTest(ctx, e.uid, "BELOW THRESHOLD", "shopping", shopping, .4); err != nil {
					t.Fatalf("seed below-threshold analysis: %v", err)
				}
				txWithAmount(t, e, e.accA, -26, merchant("Broken AI"))
				if err := e.svc.SaveUnreadableAnalysisForTest(ctx, e.uid, "BROKEN AI"); err != nil {
					t.Fatalf("seed unreadable analysis: %v", err)
				}
				// Unmapped trusted bank purpose and no-suggestion current category.
				for range 2 {
					corner := txWithAmount(t, e, e.accA, -18, merchant("Corner Shop"))
					sourceFor(t, e.db, corner, "bank", unmapped)
				}
				noClue := txWithAmount(t, e, e.accA, -22, merchant("No Clue Keep"), withPlaidDefaultCategory(groceries))
				sourceFor(t, e.db, noClue, "bank", weakBank)
				// Pending and split rows stay in Needs review until the organizer covers them.
				txWithAmount(t, e, e.accA, -31, merchant("Pending Row"), func(r *model.Transaction) { r.Pending = true })
				split := txWithAmount(t, e, e.accA, -10, merchant("Split Row"), withPlaidDefaultCategory(groceries))
				if err := txs.ReplaceSplits(ctx, e.uid, split.ID, []model.TransactionSplit{
					{CategoryID: &groceries, Amount: decimal.NewFromInt(-4)},
					{CategoryID: &groceries, Amount: decimal.NewFromInt(-6)},
				}); err != nil {
					t.Fatalf("seed split row: %v", err)
				}
				pairs, err := e.match.ProposeMatches(ctx, e.uid)
				if err != nil {
					t.Fatalf("fixture transfer pair: %v", err)
				}
				paired := slices.ContainsFunc(pairs, func(p repository.TransferCandidate) bool {
					return p.A.ID == moveOut.ID && p.B.ID == moveIn.ID || p.A.ID == moveIn.ID && p.B.ID == moveOut.ID
				})
				if !paired {
					t.Fatalf("fixture transfer category rows with a possible pair were not proposed: %+v", pairs)
				}
				return coverageWant{
					initialReview: []string{"OLD SKIP"},
					reviewOnly:    []coverageReviewOnly{{merchant: "PENDING ROW", status: "Pending"}, {merchant: "SPLIT ROW", status: "Split"}},
					noSuggestion:  []string{"BROKEN AI"},
				}
			},
		},
		{
			name: "old_skip",
			seed: func(t *testing.T, e *coverageEnv) coverageWant {
				ctx := t.Context()
				row := txWithAmount(t, e, e.accA, -19, merchant("Skipped Bank"))
				sourceFor(t, e.db, row, "bank", highBank)
				if err := e.svc.DismissAllForTest(ctx, e.uid); err != nil {
					t.Fatalf("seed old Skip: %v", err)
				}
				return coverageWant{analyze: []string{"SKIPPED BANK"}, initialReview: []string{"SKIPPED BANK"}}
			},
		},
		{
			name: "unmapped",
			seed: func(t *testing.T, e *coverageEnv) coverageWant {
				for range 2 {
					row := txWithAmount(t, e, e.accA, -18, merchant("Corner Shop"))
					sourceFor(t, e.db, row, "bank", unmapped)
				}
				return coverageWant{}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			match, uid, accA, accB, db := newTransferFixture(t)
			sent := map[string]bool{}
			fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
				out := make([]categorization.Verdict, 0, len(in))
				for _, c := range in {
					if c.MerchantName != nil {
						sent[strings.ToUpper(strings.TrimSpace(*c.MerchantName))] = true
					}
					out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .9, Reason: "fixture"})
				}
				return out
			}}
			svc, _ := patternsForTest(t, db, uid, fake)
			env := &coverageEnv{db: db, uid: uid, accA: accA, accB: accB, match: match, svc: svc, sent: sent}
			want := tc.seed(t, env)
			ctx := t.Context()
			txs := repository.NewTransactionRepository(db)
			groceries := categorySlugID(t, db, "groceries")

			var observed []service.OrganizedGroupForTest
			svc.ObserveOrganizedGroupsForTest(func(groups []service.OrganizedGroupForTest) {
				observed = groups
			})
			defer svc.ObserveOrganizedGroupsForTest(nil)
			snapshot := func() []service.OrganizedGroupForTest {
				return append([]service.OrganizedGroupForTest(nil), observed...)
			}

			p, err := svc.Preview(ctx, uid, "organize")
			if err != nil {
				t.Fatalf("%s: preview: %v", tc.name, err)
			}
			groups := snapshot()
			assertOrganizerCoverage(t, tc.name, db, txs, uid, groups, p)
			for _, merchant := range want.initialReview {
				g, ok := coverageGroupByMerchant(groups, merchant)
				if !ok {
					t.Fatalf("%s: group for %q missing from organizer groups: %+v", tc.name, merchant, groups)
				}
				if !g.Review {
					t.Fatalf("%s: group %q (%s) should ask for a decision before analysis, got preselected %+v", tc.name, merchant, g.Key, g)
				}
			}
			for _, wantGroup := range want.reviewOnly {
				g, ok := coverageGroupByMerchant(groups, wantGroup.merchant)
				if !ok {
					t.Fatalf("%s: review-only group for %q missing from organizer groups: %+v", tc.name, wantGroup.merchant, groups)
				}
				if !g.Review || !g.ReviewOnly || g.Status != wantGroup.status || g.ChangesCategory || g.ChangesTags {
					t.Fatalf("%s: %q should be an explicit review-only decision with status %q, got %+v", tc.name, wantGroup.merchant, wantGroup.status, g)
				}
			}
			for _, merchant := range want.noSuggestion {
				g, ok := coverageGroupByMerchant(groups, merchant)
				if !ok {
					t.Fatalf("%s: group for %q missing from organizer groups: %+v", tc.name, merchant, groups)
				}
				if !g.Review || g.ReviewOnly || !g.NoSuggestion || g.ChangesCategory || g.From != "Uncategorized" || g.To != "Uncategorized" {
					t.Fatalf("%s: unreadable saved analysis for %q should be no suggestion with a manual choice, got %+v", tc.name, merchant, g)
				}
				if sent[strings.ToUpper(merchant)] {
					t.Fatalf("%s: unreadable saved analysis for %q was sent for a paid retry", tc.name, merchant)
				}
			}

			currentGroups := groups
			if len(want.analyze) > 0 {
				analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
				if err != nil {
					t.Fatalf("%s: explicit analysis preview: %v", tc.name, err)
				}
				for _, merchant := range want.analyze {
					if !sent[strings.ToUpper(merchant)] {
						t.Fatalf("%s: explicit analysis did not send dismissed group %q to the categorizer; sent=%v pending=%d", tc.name, merchant, sent, analyzed.PendingPatterns)
					}
				}
				currentGroups = snapshot()
				assertOrganizerCoverage(t, tc.name, db, txs, uid, currentGroups, analyzed)
			}

			defaultKeys := make([]string, 0)
			expectedRemaining := map[int64]string{}
			for _, g := range currentGroups {
				if !g.Review {
					defaultKeys = append(defaultKeys, g.Key)
					continue
				}
				for _, id := range g.UnreviewedIDs {
					expectedRemaining[id] = g.Key
				}
			}
			if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: defaultKeys}); err != nil {
				t.Fatalf("%s: apply default selections: %v", tc.name, err)
			}
			assertCoverageRemaining(t, tc.name, "after default selections", db, txs, uid, expectedRemaining)

			steps := 0
			for len(expectedRemaining) > 0 {
				steps++
				if steps > 100 {
					t.Fatalf("%s: deciding remaining groups did not converge; %d rows left", tc.name, len(expectedRemaining))
				}
				next, err := svc.Preview(ctx, uid, "organize")
				if err != nil {
					t.Fatalf("%s: preview before remaining decision: %v", tc.name, err)
				}
				remainingGroups := snapshot()
				assertOrganizerCoverage(t, tc.name, db, txs, uid, remainingGroups, next)
				if next.Inbox == nil || next.Inbox.Total != len(expectedRemaining) {
					t.Fatalf("%s: expected %d unreviewed rows after defaults, Inbox=%+v", tc.name, len(expectedRemaining), next.Inbox)
				}
				if len(remainingGroups) == 0 {
					t.Fatalf("%s: Needs review still has %d rows but preview has no groups", tc.name, len(expectedRemaining))
				}
				for _, g := range remainingGroups {
					if !g.Review {
						t.Fatalf("%s: default group %q (%s) stayed after applying defaults: %+v", tc.name, g.Merchant, g.Key, g)
					}
				}
				g := remainingGroups[0]
				if len(g.UnreviewedIDs) == 0 {
					t.Fatalf("%s: remaining decision group %q (%s) has no unreviewed members", tc.name, g.Merchant, g.Key)
				}
				if g.ReviewOnly {
					// The real review-only control is a checkbox with no
					// category picker, so only the group key is submitted.
					beforeRows := map[int64]model.Transaction{}
					for _, id := range g.UnreviewedIDs {
						row, err := txs.GetByID(ctx, uid, id)
						if err != nil {
							t.Fatalf("%s: load row %d before review-only apply: %v", tc.name, id, err)
						}
						beforeRows[id] = *row
					}
					res, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{g.Key}})
					if err != nil {
						t.Fatalf("%s: review-only group %q (%s): %v", tc.name, g.Merchant, g.Key, err)
					}
					if res.MarkedReviewed != len(g.UnreviewedIDs) || res.Recategorized != 0 || res.Tagged != 0 || res.RunID == nil {
						t.Fatalf("%s: review-only group %q (%s) changed more than review: %+v", tc.name, g.Merchant, g.Key, res)
					}
					for _, id := range g.UnreviewedIDs {
						after, err := txs.GetByID(ctx, uid, id)
						if err != nil {
							t.Fatalf("%s: reload row %d after review-only apply: %v", tc.name, id, err)
						}
						before := beforeRows[id]
						if after.ReviewedAt == nil {
							t.Fatalf("%s: review-only apply left row %d unreviewed", tc.name, id)
						}
						if valueInt64(after.CategoryID) != valueInt64(before.CategoryID) ||
							valueString(after.CategorizationMethod) != valueString(before.CategorizationMethod) ||
							after.Pending != before.Pending || !slices.Equal(after.Tags, before.Tags) ||
							!after.Amount.Equal(before.Amount) || !after.UpdatedAt.After(before.UpdatedAt) {
							t.Fatalf("%s: review-only apply changed row %d fields: before=%+v after=%+v", tc.name, id, before, after)
						}
					}
				} else {
					target := g.FromID
					if target == 0 {
						target = groceries
					}
					if !slices.ContainsFunc(next.Options, func(o service.PatternOption) bool { return o.ID == target }) {
						t.Fatalf("%s: choice %d for group %q (%s) is not an offered option: %+v", tc.name, target, g.Merchant, g.Key, next.Options)
					}
					if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{
						Selected: []string{g.Key},
						Choices:  map[string]int64{g.Key: target},
					}); err != nil {
						t.Fatalf("%s: decide group %q (%s) with choice %d: %v", tc.name, g.Merchant, g.Key, target, err)
					}
				}
				for _, id := range g.UnreviewedIDs {
					if owner, ok := expectedRemaining[id]; !ok || owner != g.Key {
						t.Fatalf("%s: group %q membership changed while deciding; row %d expected group %q", tc.name, g.Key, id, owner)
					}
					delete(expectedRemaining, id)
				}
				assertCoverageRemaining(t, tc.name, "after deciding group "+g.Merchant, db, txs, uid, expectedRemaining)
			}
			final, err := svc.Preview(ctx, uid, "organize")
			if err != nil {
				t.Fatalf("%s: final preview: %v", tc.name, err)
			}
			finalRows, finalTotal, err := txs.List(ctx, uid, repository.TransactionFilter{Reviewed: new(false), Limit: 200})
			if err != nil {
				t.Fatalf("%s: final list: %v", tc.name, err)
			}
			finalGroups := snapshot()
			if len(finalRows) != 0 || finalTotal != 0 || final.Inbox == nil || final.Inbox.Total != 0 || len(final.Groups) != 0 || len(finalGroups) != 0 {
				t.Fatalf("%s: after deciding every group want Needs review and Inbox 0, got list=%d/%d inbox=%+v groups=%+v hook=%+v", tc.name, len(finalRows), finalTotal, final.Inbox, final.Groups, finalGroups)
			}
			if len(want.analyze) == 0 && fake.calls != 0 {
				t.Fatalf("%s: preview and explicit manual choices must not call the categorizer, got %d calls", tc.name, fake.calls)
			}
		})
	}
}

func coverageGroupByMerchant(groups []service.OrganizedGroupForTest, merchant string) (service.OrganizedGroupForTest, bool) {
	for _, g := range groups {
		if strings.EqualFold(g.Merchant, merchant) {
			return g, true
		}
	}
	return service.OrganizedGroupForTest{}, false
}

func assertOrganizerCoverage(t *testing.T, sample string, db *gorm.DB, txs repository.TransactionRepository, uid int64, observed []service.OrganizedGroupForTest, res service.ApplyResult) {
	t.Helper()
	ctx := t.Context()
	if len(observed) != len(res.Groups) {
		t.Fatalf("%s: organizer hook saw %d groups but preview reported %d: %+v", sample, len(observed), len(res.Groups), res.Groups)
	}
	for i, public := range res.Groups {
		g := observed[i]
		if g.Key != public.Key || g.Review != public.Review || g.ReviewOnly != public.ReviewOnly || g.Status != public.Status || g.Unreviewed != public.Unreviewed || g.Count != public.Count || g.Merchant != public.Merchant {
			t.Fatalf("%s: group %d hook mismatch: hook=%+v preview=%+v", sample, i, g, public)
		}
		if len(g.RowIDs) != public.Count {
			t.Fatalf("%s: group %q (%s) reports count %d but has members %v", sample, g.Key, g.Merchant, public.Count, g.RowIDs)
		}
		if len(g.UnreviewedIDs) != public.Unreviewed {
			t.Fatalf("%s: group %q (%s) reports %d unreviewed but has unreviewed members %v", sample, g.Key, g.Merchant, public.Unreviewed, g.UnreviewedIDs)
		}
	}
	rows, total, err := txs.List(ctx, uid, repository.TransactionFilter{Reviewed: new(false), Limit: 200})
	if err != nil {
		t.Fatalf("%s: list Needs review rows: %v", sample, err)
	}
	if int64(len(rows)) != total {
		t.Fatalf("%s: list returned %d of %d Needs review rows; fixture expects a complete list", sample, len(rows), total)
	}
	rowByID := make(map[int64]model.Transaction, len(rows))
	for _, r := range rows {
		rowByID[r.ID] = r
	}
	owners := map[int64][]service.OrganizedGroupForTest{}
	for _, g := range observed {
		seen := map[int64]bool{}
		for _, id := range g.RowIDs {
			if seen[id] {
				t.Fatalf("%s: group %q (%s) lists member row %d more than once", sample, g.Key, g.Merchant, id)
			}
			seen[id] = true
		}
		seenUnreviewed := map[int64]bool{}
		for _, id := range g.UnreviewedIDs {
			if seenUnreviewed[id] {
				t.Fatalf("%s: group %q (%s) lists unreviewed row %d more than once", sample, g.Key, g.Merchant, id)
			}
			seenUnreviewed[id] = true
			if !seen[id] {
				t.Fatalf("%s: group %q (%s) counts row %d as unreviewed but it is missing from members %v", sample, g.Key, g.Merchant, id, g.RowIDs)
			}
			owners[id] = append(owners[id], g)
		}
	}
	var missing []string
	for _, r := range rows {
		label := fmt.Sprintf("row=%d merchant=%v account=%d amount=%s", r.ID, valueString(r.MerchantName), r.AccountID, r.Amount.String())
		list := owners[r.ID]
		if len(list) == 0 {
			missing = append(missing, label+" group=<missing>")
			continue
		}
		if len(list) > 1 {
			keys := make([]string, len(list))
			merchants := make([]string, len(list))
			for i, g := range list {
				keys[i] = g.Key
				merchants[i] = g.Merchant
			}
			t.Errorf("%s: %s belongs to %d organizer groups keys=%v merchants=%v", sample, label, len(list), keys, merchants)
			continue
		}
		g := list[0]
		if r.AccountID != g.AccountID {
			t.Errorf("%s: %s assigned to group %q (%s) for account %d", sample, label, g.Key, g.Merchant, g.AccountID)
		}
		if r.Source != g.Source {
			t.Errorf("%s: %s source=%q assigned to group %q (%s) with source %q", sample, label, r.Source, g.Key, g.Merchant, g.Source)
		}
		if name := categorization.NormalizeMerchantKey(r.MerchantName, r.DescriptionClean); name != "" && g.Merchant != fmt.Sprintf("Unidentified #%d", r.ID) && name != g.Merchant {
			t.Errorf("%s: %s merchant=%q assigned to group %q (%s)", sample, label, name, g.Key, g.Merchant)
		}
		direction := categorization.AmountSignCredit
		if r.Amount.IsNegative() {
			direction = categorization.AmountSignDebit
		}
		if g.Direction != direction {
			t.Errorf("%s: %s direction=%q assigned to group %q (%s) for %q", sample, label, direction, g.Key, g.Merchant, g.Direction)
		}
	}
	for id, groups := range owners {
		if _, ok := rowByID[id]; !ok {
			keys := make([]string, len(groups))
			for i, g := range groups {
				keys[i] = g.Key
			}
			t.Errorf("%s: organizer groups %v include unreviewed row %d absent from Needs review list", sample, keys, id)
		}
	}
	decisions, preselected := 0, 0
	for _, g := range observed {
		if g.Review {
			decisions += g.Unreviewed
		} else {
			preselected += g.Unreviewed
		}
	}
	if len(missing) > 0 {
		t.Fatalf("%s: %d Needs review rows missing from organizer groups (list total=%d organizer covers decision=%d preselected=%d groups=%d): %s", sample, len(missing), total, decisions, preselected, len(observed), strings.Join(missing, "; "))
	}
	if res.Inbox == nil {
		t.Fatalf("%s: preview has no inbox total; list total=%d", sample, total)
	}
	if decisions+preselected != res.Inbox.Total || res.Inbox.Total != int(total) || decisions+preselected != int(total) {
		t.Fatalf("%s: decision rows=%d + preselected rows=%d, Inbox.Total=%d, list total=%d, organizer groups=%+v", sample, decisions, preselected, res.Inbox.Total, total, observed)
	}
	if t.Failed() {
		t.FailNow()
	}
}

func valueString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func valueInt64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func assertCoverageRemaining(t *testing.T, sample, stage string, db *gorm.DB, txs repository.TransactionRepository, uid int64, want map[int64]string) {
	t.Helper()
	rows, total, err := txs.List(t.Context(), uid, repository.TransactionFilter{Reviewed: new(false), Limit: 200})
	if err != nil {
		t.Fatalf("%s %s: list rows: %v", sample, stage, err)
	}
	got := make(map[int64]bool, len(rows))
	for _, r := range rows {
		got[r.ID] = true
	}
	var extra, missing []string
	for _, r := range rows {
		if _, ok := want[r.ID]; !ok {
			extra = append(extra, fmt.Sprintf("row=%d merchant=%v amount=%s", r.ID, valueString(r.MerchantName), r.Amount.String()))
		}
	}
	for id, groupKey := range want {
		if !got[id] {
			missing = append(missing, fmt.Sprintf("row=%d expected group=%s", id, groupKey))
		}
	}
	if len(extra) > 0 || len(missing) > 0 || int(total) != len(want) {
		slices.Sort(extra)
		slices.Sort(missing)
		t.Fatalf("%s %s: want %d unreviewed rows, list total=%d rows=%d extra=%v missing=%v", sample, stage, len(want), total, len(rows), extra, missing)
	}
}
