package service_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestCategoryRenameReporting(t *testing.T) {
	ctx := context.Background()
	g := openTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	usd := testutil.LookupUSDAssetID(t, g)
	stamp := time.Now().UnixNano()
	mkUser := func(label string, admin bool) int64 {
		u := model.User{
			Email: fmt.Sprintf("rename-%s-%d@example.test", label, stamp), PasswordHash: "x", IsAdmin: admin,
			PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
		}
		check(g.Create(&u).Error)
		return u.ID
	}
	admin, member := mkUser("admin", true), mkUser("member", false)
	catRepo := repository.NewCategoryRepository(g)
	catSvc := service.NewCategoryService(catRepo).WithDB(g)
	mustCat := func(name string, parent *int64) *model.Category {
		t.Helper()
		c, err := catSvc.Create(ctx, admin, service.CreateCategoryInput{Name: name, ParentID: parent})
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		return c
	}
	parent := mustCat("Wellness", nil)
	otherParent := mustCat("Lifestyle", nil)
	gym := mustCat("Gym", &parent.ID)
	target := mustCat("Movement", nil)

	acct := model.Account{UserID: member, Name: "Rename Checking", InstitutionSlug: "fixture", AccountType: "checking", PrimaryQuoteAssetID: usd, IsActive: true}
	check(g.Create(&acct).Error)
	day := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	mkTx := func(amount int64, desc string, category *int64) *model.Transaction {
		t.Helper()
		method := "manual"
		row := &model.Transaction{
			UserID: member, AccountID: acct.ID, AssetID: usd, CategoryID: category,
			CategorizationMethod: &method,
			Amount:               decimal.NewFromInt(amount), Description: &desc, Source: "manual", TransactionDate: day,
		}
		check(g.Create(row).Error)
		return row
	}
	gymTx := mkTx(-20, "Gym monthly", &gym.ID)
	_ = gymTx
	splitTx := mkTx(-40, "Split purchase", &gym.ID)
	check(g.Create(&model.TransactionSplit{TransactionID: splitTx.ID, UserID: member, CategoryID: &gym.ID, Amount: decimal.NewFromInt(-25)}).Error)
	check(g.Create(&model.TransactionSplit{TransactionID: splitTx.ID, UserID: member, CategoryID: &target.ID, Amount: decimal.NewFromInt(-15)}).Error)
	targetTx := mkTx(-20, "Movement class", &target.ID)
	rule := model.CategorizationRule{UserID: member, Pattern: "GYM", MatchType: "contains", CategoryID: &gym.ID, IsActive: true}
	check(g.Create(&rule).Error)
	mkBudget := func(owner repository.PlanOwner, cat int64, amount int64, history map[string]int64) *model.Budget {
		t.Helper()
		b := &model.Budget{UserID: owner.UserID, HouseholdID: owner.HouseholdID, CategoryID: cat, Period: "monthly",
			Amount: decimal.NewFromInt(amount), IsActive: true}
		check(g.Create(b).Error)
		for date, amt := range history {
			d, err := time.Parse(time.DateOnly, date)
			check(err)
			check(g.Create(&model.BudgetAmount{BudgetID: b.ID, EffectiveFrom: d, Amount: decimal.NewFromInt(amt)}).Error)
		}
		return b
	}
	gymBudget := mkBudget(repository.UserOwner(member), gym.ID, 50, map[string]int64{"2026-04-01": 40, "2026-05-01": 50})
	targetBudget := mkBudget(repository.UserOwner(member), target.ID, 30, map[string]int64{"2026-04-01": 20, "2026-05-01": 30})
	hh := model.Household{Name: fmt.Sprintf("Rename House %d", stamp)}
	check(g.Create(&hh).Error)
	check(g.Create(&model.HouseholdMember{HouseholdID: hh.ID, UserID: member, Role: model.RoleOwner, JoinedAt: time.Now()}).Error)
	hhGymBudget := mkBudget(repository.HouseholdOwner(hh.ID), gym.ID, 100, map[string]int64{"2026-05-01": 100})
	hhTargetBudget := mkBudget(repository.HouseholdOwner(hh.ID), target.ID, 200, map[string]int64{"2026-05-01": 200})

	patternJSON := func(slug string) string {
		return fmt.Sprintf(`{"ref":0,"category_slug":%q,"confidence":0.9,"reason":"synthetic"}`, slug)
	}
	check(g.Create(&model.AICategorizationVerdict{
		UserID: member, MerchantKey: "gym-cache", Pattern: new(patternJSON(gym.Slug)),
		CategoryID: gym.ID, Confidence: .9, Provider: "test",
	}).Error)
	summary := fmt.Sprintf(`[{"action":"rename","category_id":%d,"category_slug":%q,"category":"Gym","parent_id":%d,"proposed_name":"Fitness","reason":"synthetic","usage":{"transactions":1},"confidence":0.9}]`,
		gym.ID, gym.Slug, parent.ID)
	job := &model.ClassificationAnalysisJob{
		UserID: member, State: "completed", Reanalyze: true, AnalysisKey: fmt.Sprintf("rename-job-%d", stamp),
		SummaryState: "completed", SummaryResult: &summary, RoundTracked: true,
	}
	check(g.Create(job).Error)
	check(g.Create(&model.ClassificationAnalysisVerdict{
		JobID: job.ID, UserID: member, MerchantKey: "round-gym", Pattern: new(patternJSON(gym.Slug)),
		CategoryID: gym.ID, Confidence: .9, Provider: "test",
	}).Error)
	const pfcPrimary, pfcDetailed = "RENAMETEST_PRIMARY", "RENAMETEST_PRIMARY_DETAIL"
	check(g.Exec(`INSERT INTO plaid_category_map (plaid_primary, plaid_detailed, category_id) VALUES (?, ?, ?)`,
		pfcPrimary, pfcDetailed, gym.ID).Error)
	mapper, err := plaidsvc.NewCategoryMapper(ctx, repository.NewPlaidCategoryMapRepository(g))
	check(err)
	if got, ok := mapper.MapPlaidCategory(pfcPrimary, pfcDetailed); !ok || got != gym.ID {
		t.Fatalf("mapper before rename=%d ok=%v want %d", got, ok, gym.ID)
	}

	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	dash := service.NewDashboardService(
		repository.NewDashboardRepository(g), repository.NewTransactionRepository(g), repository.NewUserRepository(g),
		valuation.NewService(repository.NewPositionRepository(g), repository.NewPriceRepository(g), repository.NewAssetRepository(g), repository.NewAccountRepository(g)),
	)
	dash.SetClock(func() time.Time { return now })
	budgetSvc := service.NewBudgetService(repository.NewBudgetRepository(g), catRepo).WithNow(func() time.Time { return now })
	reports := func() map[int64]string {
		t.Helper()
		items, err := dash.SpendByCategory(ctx, member, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatalf("SpendByCategory: %v", err)
		}
		out := map[int64]string{}
		for _, it := range items {
			if it.CategoryID != nil {
				out[*it.CategoryID] = it.Name + "=" + it.Amount
			}
		}
		return out
	}
	beforeReports := reports()
	beforeGymSpend, err := budgetSvc.SpendOn(ctx, member, gymBudget.ID, now)
	check(err)

	// 1. Rename + move: slug and IDs stay, reports/budgets/rules/transactions follow.
	renamed, err := catSvc.Rename(ctx, admin, gym.ID, "Fitness")
	check(err)
	if renamed.ID != gym.ID || renamed.Slug != gym.Slug || renamed.Name != "Fitness" {
		t.Fatalf("rename=%+v", renamed)
	}
	if _, ok := beforeReports[gym.ID]; !ok {
		t.Fatal("gym missing from initial report")
	}
	if got := reports()[gym.ID]; !strings.HasPrefix(got, "Fitness=") {
		t.Fatalf("report after rename=%q", got)
	}
	check(g.First(&job, job.ID).Error)
	if job.SummaryState != "" || job.SummaryResult != nil {
		t.Fatalf("stale global suggestion survived rename: %+v", job)
	}
	moved, err := catSvc.Update(ctx, admin, gym.ID, service.UpdateCategoryInput{SetParent: true, ParentID: &otherParent.ID})
	check(err)
	if moved.ParentID == nil || *moved.ParentID != otherParent.ID {
		t.Fatalf("moved parent=%v", moved.ParentID)
	}
	gotC := model.Category{}
	check(g.First(&gotC, gym.ID).Error)
	if gotC.Name != "Fitness" || gotC.ParentID == nil || *gotC.ParentID != otherParent.ID || gotC.Slug != gym.Slug {
		t.Fatalf("moved category=%+v", gotC)
	}
	var reloadRule model.CategorizationRule
	check(g.First(&reloadRule, rule.ID).Error)
	if reloadRule.CategoryID == nil || *reloadRule.CategoryID != gym.ID {
		t.Fatalf("rule category changed by rename/move: %+v", reloadRule)
	}
	check(g.First(&gymTx, gymTx.ID).Error)
	if gymTx.CategoryID == nil || *gymTx.CategoryID != gym.ID {
		t.Fatalf("transaction category changed by rename/move: %+v", gymTx)
	}
	hist, err := budgetSvc.LimitHistory(ctx, repository.UserOwner(member), gymBudget.ID)
	check(err)
	if len(hist) != 2 || !hist[0].Amount.Equal(decimal.NewFromInt(40)) || !hist[1].Amount.Equal(decimal.NewFromInt(50)) {
		t.Fatalf("limit history changed by rename/move: %+v", hist)
	}
	afterMoveSpend, err := budgetSvc.SpendOn(ctx, member, gymBudget.ID, now)
	check(err)
	if !afterMoveSpend.Spent.Equal(beforeGymSpend.Spent) || !afterMoveSpend.Limit.Equal(beforeGymSpend.Limit) {
		t.Fatalf("budget spend changed by rename/move: %+v -> %+v", beforeGymSpend, afterMoveSpend)
	}
	// Rules-page Undo still works after the category was renamed and moved.
	txUndo := mkTx(-11, "Undo renamed", &gym.ID)
	run1 := model.RuleApplyRun{UserID: member, Scope: repository.CategorizationScopeOrganize}
	check(g.Create(&run1).Error)
	check(g.Create(&model.RuleApplyChange{RunID: run1.ID, TransactionID: txUndo.ID, AppliedUpdatedAt: txUndo.UpdatedAt}).Error)
	rulesSvc := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(g), catRepo).
		WithBulkApply(repository.NewTransactionRepository(g), g)
	undone1, err := rulesSvc.UndoApply(ctx, member, run1.ID)
	check(err)
	if undone1.UndoneAt == nil {
		t.Fatal("rename/move undo not marked done")
	}
	check(g.First(&txUndo, txUndo.ID).Error)
	if txUndo.CategoryID != nil {
		t.Fatalf("undo after rename/move did not restore prior category: %+v", txUndo)
	}

	// 2. Merge Gym/Fitness into Movement: every reference moves; no orphan.
	txMergeUndo := mkTx(-12, "Merge undo target", &target.ID)
	run2 := model.RuleApplyRun{UserID: member, Scope: repository.CategorizationScopeOrganize, CreatedCategories: pq.Int64Array{gym.ID}}
	check(g.Create(&run2).Error)
	check(g.Create(&model.RuleApplyChange{RunID: run2.ID, TransactionID: txMergeUndo.ID, PrevCategoryID: &gym.ID, AppliedUpdatedAt: txMergeUndo.UpdatedAt}).Error)
	targetSpendBefore, err := budgetSvc.SpendOn(ctx, member, targetBudget.ID, now)
	check(err)
	preMergeReports := reports()
	movedUsage, err := catSvc.Delete(ctx, admin, gym.ID, &target.ID)
	check(err)
	if movedUsage.Transactions == 0 {
		t.Fatal("merge usage was zero")
	}
	check(g.First(&gymTx, gymTx.ID).Error)
	if gymTx.CategoryID == nil || *gymTx.CategoryID != target.ID || gymTx.CategorizationMethod == nil || *gymTx.CategorizationMethod != "manual" {
		t.Fatalf("merged transaction=%+v", gymTx)
	}
	var splitCats []*int64
	check(g.Model(&model.TransactionSplit{}).Where("transaction_id = ?", splitTx.ID).Order("amount").Pluck("category_id", &splitCats).Error)
	if len(splitCats) != 2 || splitCats[0] == nil || *splitCats[0] != target.ID || splitCats[1] == nil || *splitCats[1] != target.ID {
		t.Fatalf("merged split categories=%v", splitCats)
	}
	check(g.First(&reloadRule, rule.ID).Error)
	if reloadRule.CategoryID == nil || *reloadRule.CategoryID != target.ID || !reloadRule.IsActive {
		t.Fatalf("merged rule=%+v", reloadRule)
	}
	var sourceBudget, mergedTargetBudget model.Budget
	check(g.Unscoped().First(&sourceBudget, gymBudget.ID).Error)
	if !sourceBudget.DeletedAt.Valid {
		t.Fatal("source budget not retired")
	}
	check(g.First(&mergedTargetBudget, targetBudget.ID).Error)
	if !mergedTargetBudget.Amount.Equal(decimal.NewFromInt(80)) {
		t.Fatalf("merged personal budget amount=%s want 80", mergedTargetBudget.Amount)
	}
	targetHist, err := budgetSvc.LimitHistory(ctx, repository.UserOwner(member), targetBudget.ID)
	check(err)
	if len(targetHist) != 2 || !targetHist[0].Amount.Equal(decimal.NewFromInt(70)) || !targetHist[1].Amount.Equal(decimal.NewFromInt(80)) {
		t.Fatalf("merged target limit history=%+v", targetHist)
	}
	targetSpendAfter, err := budgetSvc.SpendOn(ctx, member, targetBudget.ID, now)
	check(err)
	if !targetSpendAfter.Spent.Equal(beforeGymSpend.Spent.Add(targetSpendBefore.Spent)) {
		t.Fatalf("merged budget spent=%s want %s+%s", targetSpendAfter.Spent, beforeGymSpend.Spent, targetSpendBefore.Spent)
	}
	var sourceHH, targetHH model.Budget
	check(g.Unscoped().First(&sourceHH, hhGymBudget.ID).Error)
	check(g.First(&targetHH, hhTargetBudget.ID).Error)
	if sourceHH.DeletedAt.Valid == false || !targetHH.Amount.Equal(decimal.NewFromInt(300)) {
		t.Fatalf("household merge source deleted=%v target=%s", sourceHH.DeletedAt.Valid, targetHH.Amount)
	}
	var ai model.AICategorizationVerdict
	check(g.Where("user_id = ? AND merchant_key = ?", member, "gym-cache").First(&ai).Error)
	if ai.CategoryID != target.ID || ai.Pattern == nil || !strings.Contains(*ai.Pattern, target.Slug) || strings.Contains(*ai.Pattern, gym.Slug) {
		t.Fatalf("merged AI cache=%+v pattern=%v", ai, ai.Pattern)
	}
	var round model.ClassificationAnalysisVerdict
	check(g.Where("job_id = ? AND merchant_key = ?", job.ID, "round-gym").First(&round).Error)
	if round.CategoryID != target.ID || round.Pattern == nil || !strings.Contains(*round.Pattern, target.Slug) {
		t.Fatalf("merged round verdict=%+v pattern=%v", round, round.Pattern)
	}
	var mapped int64
	check(g.Raw("SELECT category_id FROM plaid_category_map WHERE plaid_primary = ? AND plaid_detailed = ?", pfcPrimary, pfcDetailed).Scan(&mapped).Error)
	if mapped != target.ID {
		t.Fatalf("merged plaid map=%d want %d", mapped, target.ID)
	}
	if got, ok := mapper.MapPlaidCategory(pfcPrimary, pfcDetailed); !ok || got != target.ID {
		t.Fatalf("mapper after merge=%d ok=%v want %d", got, ok, target.ID)
	}
	amount := decimal.NewFromInt(5)
	plaidTx, err := plaidsvc.MapPlaidTransaction(plaidsvc.PlaidTransaction{
		PlaidTransactionID: "merged-sync", PlaidAccountID: "acct", Amount: &amount, Date: "2026-05-10",
		PFCPrimary: pfcPrimary, PFCDetailed: pfcDetailed,
	}, member, acct.ID, usd, mapper, nil)
	if err != nil || plaidTx.CategoryID == nil || *plaidTx.CategoryID != target.ID || plaidTx.CategorizationMethod == nil || *plaidTx.CategorizationMethod != plaidsvc.CategorizationMethodPlaidDefault {
		t.Fatalf("new sync mapping=%+v err=%v", plaidTx, err)
	}
	var changed model.RuleApplyChange
	check(g.Where("run_id = ? AND transaction_id = ?", run2.ID, txMergeUndo.ID).First(&changed).Error)
	if changed.PrevCategoryID == nil || *changed.PrevCategoryID != target.ID {
		t.Fatalf("rule apply prev reference=%v want %d", changed.PrevCategoryID, target.ID)
	}
	check(g.First(&run2, run2.ID).Error)
	if len(run2.CreatedCategories) != 0 {
		t.Fatalf("created_categories still references merged category: %v", run2.CreatedCategories)
	}
	// Undo after merge restores to the replacement, never to a soft-deleted id.
	undone2, err := rulesSvc.UndoApply(ctx, member, run2.ID)
	check(err)
	if undone2.UndoneAt == nil {
		t.Fatal("merge undo not marked done")
	}
	check(g.First(&txMergeUndo, txMergeUndo.ID).Error)
	if txMergeUndo.CategoryID == nil || *txMergeUndo.CategoryID != target.ID {
		t.Fatalf("undo after merge category=%v want %d", txMergeUndo.CategoryID, target.ID)
	}
	// Report total is preserved and now shows the target with combined spend.
	afterMergeReports := reports()
	beforeTotal, afterTotal := decimal.Zero, decimal.Zero
	for _, r := range preMergeReports {
		v, err := decimal.NewFromString(strings.SplitN(r, "=", 2)[1])
		check(err)
		beforeTotal = beforeTotal.Add(v)
	}
	for _, r := range afterMergeReports {
		v, err := decimal.NewFromString(strings.SplitN(r, "=", 2)[1])
		check(err)
		afterTotal = afterTotal.Add(v)
	}
	if !beforeTotal.Equal(afterTotal) {
		t.Fatalf("report total changed by merge: %s -> %s", beforeTotal, afterTotal)
	}
	if _, ok := afterMergeReports[gym.ID]; ok {
		t.Fatal("deleted category still in report")
	}
	if !strings.HasPrefix(afterMergeReports[target.ID], "Movement=") {
		t.Fatalf("target report=%q", afterMergeReports[target.ID])
	}
	if _, err := catRepo.GetVisible(ctx, &member, gym.ID); err == nil {
		t.Fatal("merged category still visible")
	}

	// 3. Delete to Uncategorized with every reference type; old ids stop
	// working for new imports/sync while history and amounts stay.
	delFrom := mustCat("Delete Me", nil)
	delTarget := mustCat("Delete Target", nil)
	check(g.First(&targetTx, targetTx.ID).Error)
	txDel := mkTx(-15, "Delete source", &delFrom.ID)
	splitDel := mkTx(-10, "Delete split", &delFrom.ID)
	check(g.Create(&model.TransactionSplit{TransactionID: splitDel.ID, UserID: member, CategoryID: &delFrom.ID, Amount: decimal.NewFromInt(-10)}).Error)
	ruleOnly := model.CategorizationRule{UserID: member, Pattern: "DELONLY", MatchType: "contains", CategoryID: &delFrom.ID, IsActive: true}
	ruleTag := model.CategorizationRule{UserID: member, Pattern: "DELTAG", MatchType: "contains", CategoryID: &delFrom.ID, IsActive: true, AddTags: model.Tags{"keep"}}
	check(g.Create(&ruleOnly).Error)
	check(g.Create(&ruleTag).Error)
	delBudget := mkBudget(repository.UserOwner(member), delFrom.ID, 25, map[string]int64{"2026-05-01": 25})
	check(g.Create(&model.AICategorizationVerdict{
		UserID: member, MerchantKey: "del-cache", Pattern: new(patternJSON(delFrom.Slug)),
		CategoryID: delFrom.ID, Confidence: .8, Provider: "test",
	}).Error)
	delSummary := fmt.Sprintf(`[{"action":"merge","category_id":%d,"category_slug":%q,"category":"Delete Me","target_id":%d,"reason":"synthetic","usage":{},"confidence":0.8}]`, delFrom.ID, delFrom.Slug, delTarget.ID)
	delJob := &model.ClassificationAnalysisJob{UserID: member, State: "completed", Reanalyze: true, AnalysisKey: fmt.Sprintf("delete-job-%d", stamp), SummaryState: "completed", SummaryResult: &delSummary, RoundTracked: true}
	check(g.Create(delJob).Error)
	check(g.Create(&model.ClassificationAnalysisVerdict{
		JobID: delJob.ID, UserID: member, MerchantKey: "round-del", Pattern: new(patternJSON(delFrom.Slug)),
		CategoryID: delFrom.ID, Confidence: .8, Provider: "test",
	}).Error)
	const delPrimary, delDetailed = "DELETETEST_PRIMARY", "DELETETEST_PRIMARY_DETAIL"
	check(g.Exec(`INSERT INTO plaid_category_map (plaid_primary, plaid_detailed, category_id) VALUES (?, ?, ?)`, delPrimary, delDetailed, delFrom.ID).Error)
	mapperDel, err := plaidsvc.NewCategoryMapper(ctx, repository.NewPlaidCategoryMapRepository(g))
	check(err)
	if got, ok := mapperDel.MapPlaidCategory(delPrimary, delDetailed); !ok || got != delFrom.ID {
		t.Fatalf("mapper before delete=%d ok=%v", got, ok)
	}
	delRun := model.RuleApplyRun{UserID: member, Scope: repository.CategorizationScopeOrganize, CreatedCategories: pq.Int64Array{delFrom.ID}}
	check(g.Create(&delRun).Error)
	check(g.Create(&model.RuleApplyChange{RunID: delRun.ID, TransactionID: targetTx.ID, PrevCategoryID: &delFrom.ID, AppliedUpdatedAt: targetTx.UpdatedAt}).Error)
	if _, err := catSvc.Delete(ctx, admin, delFrom.ID, nil); err != nil {
		t.Fatalf("delete to uncategorized: %v", err)
	}
	check(g.First(&txDel, txDel.ID).Error)
	if txDel.CategoryID != nil || txDel.CategorizationMethod != nil || txDel.CategorizationRuleID != nil {
		t.Fatalf("deleted category transaction=%+v", txDel)
	}
	var splitRow model.TransactionSplit
	check(g.Where("transaction_id = ?", splitDel.ID).First(&splitRow).Error)
	if splitRow.CategoryID != nil {
		t.Fatalf("deleted category split=%v", *splitRow.CategoryID)
	}
	check(g.First(&ruleOnly, ruleOnly.ID).Error)
	check(g.First(&ruleTag, ruleTag.ID).Error)
	if ruleOnly.CategoryID != nil || ruleOnly.IsActive {
		t.Fatalf("category-only rule after delete=%+v", ruleOnly)
	}
	if ruleTag.CategoryID != nil || !ruleTag.IsActive {
		t.Fatalf("tag rule after delete=%+v", ruleTag)
	}
	check(g.Unscoped().First(&delBudget, delBudget.ID).Error)
	if !delBudget.DeletedAt.Valid {
		t.Fatal("deleted category budget still live")
	}
	var histCount int64
	check(g.Model(&model.BudgetAmount{}).Where("budget_id = ?", delBudget.ID).Count(&histCount).Error)
	if histCount != 1 {
		t.Fatalf("deleted category budget history rows=%d want 1", histCount)
	}
	check(g.Model(&model.AICategorizationVerdict{}).Where("user_id = ? AND merchant_key = ?", member, "del-cache").Count(&histCount).Error)
	if histCount != 0 {
		t.Fatalf("deleted category AI verdict rows=%d", histCount)
	}
	check(g.Model(&model.ClassificationAnalysisVerdict{}).Where("job_id = ? AND merchant_key = ?", delJob.ID, "round-del").Count(&histCount).Error)
	if histCount != 0 {
		t.Fatalf("deleted category round verdict rows=%d", histCount)
	}
	check(g.First(&delJob, delJob.ID).Error)
	if delJob.SummaryState != "" || delJob.SummaryResult != nil {
		t.Fatalf("stale suggestion survived delete: %+v", delJob)
	}
	var delMappings int64
	check(g.Table("plaid_category_map").Where("category_id = ?", delFrom.ID).Count(&delMappings).Error)
	if delMappings != 0 {
		t.Fatalf("deleted category plaid mappings=%d", delMappings)
	}
	if _, ok := mapperDel.MapPlaidCategory(delPrimary, delDetailed); ok {
		t.Fatal("mapper still resolves deleted category")
	}
	changed = model.RuleApplyChange{}
	check(g.Where("run_id = ? AND transaction_id = ?", delRun.ID, targetTx.ID).First(&changed).Error)
	if changed.PrevCategoryID != nil {
		t.Fatalf("deleted category prev reference=%v want nil", changed.PrevCategoryID)
	}
	check(g.First(&delRun, delRun.ID).Error)
	if len(delRun.CreatedCategories) != 0 {
		t.Fatalf("deleted category still in created_categories: %v", delRun.CreatedCategories)
	}
	if _, err := catRepo.GetVisible(ctx, &member, delFrom.ID); err == nil {
		t.Fatal("deleted category still visible")
	}
	// Nonexistent replacement and protected roles are rejected without changes.
	if _, err := catSvc.Delete(ctx, admin, delTarget.ID, new(int64(9_999_999))); err != service.ErrInvalidReplacement {
		t.Fatalf("invalid replacement err=%v", err)
	}
	var roleID int64
	check(g.Raw("SELECT id FROM categories WHERE slug = 'income' AND deleted_at IS NULL").Scan(&roleID).Error)
	if _, err := catSvc.Delete(ctx, admin, roleID, &delTarget.ID); err != service.ErrCategoryRoleProtected {
		t.Fatalf("role delete err=%v", err)
	}
}
