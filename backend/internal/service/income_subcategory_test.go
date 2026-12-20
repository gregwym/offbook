package service_test

import (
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

func createCategoryUnder(t *testing.T, g *gorm.DB, uid int64, name, parentSlug string) *model.Category {
	t.Helper()
	parentID := categorySlugID(t, g, parentSlug)
	c, err := service.NewCategoryService(repository.NewCategoryRepository(g)).Create(t.Context(), uid, service.CreateCategoryInput{Name: name, ParentID: &parentID})
	if err != nil {
		t.Fatalf("create category %q under %s: %v", name, parentSlug, err)
	}
	return c
}

func TestSpendLinesIncomeSubcategoryCountsAsIncome(t *testing.T) {
	ctx := t.Context()
	svc, userID, accountID, g := newDashboardSvc(t)
	incomeID := categorySlugID(t, g, model.IncomeCategorySlug)
	shoppingID := categorySlugID(t, g, "shopping")
	child := createCategoryUnder(t, g, userID, "Investment Income", model.IncomeCategorySlug)
	transferChild := createCategoryUnder(t, g, userID, "Transfer savings bucket", model.TransferCategorySlug)
	day := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	seed := func(catID int64, amount int64, desc string) *model.Transaction {
		t.Helper()
		tx := &model.Transaction{
			UserID: userID, AccountID: accountID, CategoryID: &catID,
			Amount: decimal.NewFromInt(amount), TransactionDate: day, Source: "manual",
		}
		if err := g.Create(tx).Error; err != nil {
			t.Fatalf("seed %s: %v", desc, err)
		}
		return tx
	}
	incomeSub := seed(child.ID, 100, "Investment Income payout")
	incomeRoot := seed(incomeID, 20, "Income root")
	shoppingRefund := seed(shoppingID, 30, "Shopping refund")
	transferMove := seed(transferChild.ID, 50, "Transfer child move")

	type spendLine struct {
		IsTransfer bool
		IsRefund   bool
	}
	readLine := func(tx *model.Transaction) spendLine {
		t.Helper()
		var line spendLine
		if err := g.Raw("SELECT is_transfer, is_refund FROM spend_lines WHERE id = ?", tx.ID).Scan(&line).Error; err != nil {
			t.Fatalf("read spend_lines: %v", err)
		}
		return line
	}
	subLine := readLine(incomeSub)
	incomeLine := readLine(incomeRoot)
	shoppingLine := readLine(shoppingRefund)
	transferLine := readLine(transferMove)
	if subLine.IsRefund || subLine.IsTransfer {
		t.Fatalf("Income subcategory line is_refund=%v is_transfer=%v, want false/false", subLine.IsRefund, subLine.IsTransfer)
	}
	if incomeLine.IsRefund || incomeLine.IsTransfer {
		t.Fatalf("Income line is_refund=%v is_transfer=%v, want unchanged false/false", incomeLine.IsRefund, incomeLine.IsTransfer)
	}
	if !shoppingLine.IsRefund || shoppingLine.IsTransfer {
		t.Fatalf("ordinary refund is_refund=%v is_transfer=%v, want unchanged true/false", shoppingLine.IsRefund, shoppingLine.IsTransfer)
	}
	if !transferLine.IsTransfer || transferLine.IsRefund {
		t.Fatalf("Transfer subcategory is_refund=%v is_transfer=%v, want unchanged false/true", transferLine.IsRefund, transferLine.IsTransfer)
	}

	sum, err := svc.Summarize(ctx, userID, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	// Income subcategory +100 and Income root +20 are income. The shopping
	// refund still nets -30 against spending. The transfer child is excluded.
	if sum.Income != "120" || sum.Spending != "-30" {
		t.Fatalf("summary income=%s spending=%s, want 120/-30", sum.Income, sum.Spending)
	}
	flow, err := svc.CashFlow(ctx, userID, 1)
	if err != nil {
		t.Fatalf("CashFlow: %v", err)
	}
	if len(flow) != 1 || flow[0].Inflow != "120" || flow[0].Outflow != "-30" || flow[0].Net != "150" {
		t.Fatalf("cash flow = %+v, want inflow 120, outflow -30, net 150", flow)
	}
	items, err := svc.SpendByCategory(ctx, userID, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("SpendByCategory: %v", err)
	}
	if len(items) != 1 || items[0].CategoryID == nil || *items[0].CategoryID != shoppingID || items[0].Amount != "-30" {
		t.Fatalf("SpendByCategory = %+v, want only the ordinary shopping refund at -30", items)
	}
}

func TestOrganizeInvestmentIncomeSubcategoryNoReportLimit(t *testing.T) {
	ctx := t.Context()
	f, assetID, reviewedAt := reviewedInvestmentFlowFixture(t)
	child := createCategoryUnder(t, f.db, f.uid, "Investment Income", model.IncomeCategorySlug)
	subRow := investmentCoverageRewardRow(t, f, assetID, "Reward subcategory", 12, reviewedAt)
	rootRow := investmentCoverageRewardRow(t, f, assetID, "Reward income", 12, reviewedAt)
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			slug := model.IncomeCategorySlug
			if strings.Contains(strings.ToLower(c.TransactionName), "subcategory") {
				slug = child.Slug
			}
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .98, Reason: "synthetic reward income"})
		}
		return out
	}
	start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.ReanalyzeSince == nil {
		t.Fatalf("start full analysis: %+v err=%v", start, err)
	}
	analyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
		Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
	})
	if err != nil || analyzed.PendingPatterns != 0 || f.fake.calls != 1 {
		t.Fatalf("full analysis: %+v calls=%d err=%v", analyzed, f.fake.calls, err)
	}
	preview := fullReanalysisPreview(t, f, start.ReanalyzeSince)
	subGroup := investmentCoverageGroup(t, preview.Groups, "Reward subcategory")
	rootGroup := investmentCoverageGroup(t, preview.Groups, "Reward income")
	if subGroup.To != child.Name {
		t.Fatalf("Income subcategory proposal target = %q, want %q: %+v", subGroup.To, child.Name, subGroup)
	}
	if rootGroup.To != "Income" {
		t.Fatalf("Income proposal target = %q, want Income: %+v", rootGroup.To, rootGroup)
	}
	for _, tc := range []struct {
		label string
		g     service.PatternGroup
	}{{"Income subcategory", subGroup}, {"Income", rootGroup}} {
		g := tc.g
		if g.Limitation != "" || g.Review || g.ReviewOnly || g.Create || g.NoSuggestion || !g.ChangesCategory {
			t.Fatalf("%s proposal should have no report limit or review: %+v", tc.label, g)
		}
	}
	if subGroup.Count != rootGroup.Count || subGroup.Reliable != rootGroup.Reliable || subGroup.MarksReviewed != rootGroup.MarksReviewed ||
		subGroup.From != rootGroup.From || subGroup.FromID != rootGroup.FromID || subGroup.ChangesCategory != rootGroup.ChangesCategory ||
		subGroup.Review != rootGroup.Review || subGroup.ChangesTags != rootGroup.ChangesTags || subGroup.BudgetFrom != rootGroup.BudgetFrom ||
		subGroup.BudgetTo != rootGroup.BudgetTo || !subGroup.Amount.Equal(rootGroup.Amount) || subGroup.Symbol != rootGroup.Symbol {
		t.Fatalf("Income subcategory result %+v differs from Income result %+v", subGroup, rootGroup)
	}
	applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{
		Reanalyze: true, Since: start.ReanalyzeSince, Selected: []string{subGroup.Key, rootGroup.Key},
	})
	if err != nil || applied.RunID == nil || applied.Updated != 2 {
		t.Fatalf("apply Income and subcategory proposals: %+v err=%v", applied, err)
	}
	incomeID := categorySlugID(t, f.db, model.IncomeCategorySlug)
	if got := repeatReload(t, f.db, f.uid, subRow.ID); got.CategoryID == nil || *got.CategoryID != child.ID {
		t.Fatalf("subcategory row category = %+v, want %d", got.CategoryID, child.ID)
	}
	if got := repeatReload(t, f.db, f.uid, rootRow.ID); got.CategoryID == nil || *got.CategoryID != incomeID {
		t.Fatalf("Income row category = %+v, want %d", got.CategoryID, incomeID)
	}
}

func TestAutoClassificationIncomeSubcategoryAppliedLikeIncome(t *testing.T) {
	ctx := t.Context()
	f := newAutoFixture(t)
	child := createCategoryUnder(t, f.db, f.uid, "Investment Income", model.IncomeCategorySlug)
	asset, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "INCSUB", model.AssetKindCrypto, "Synthetic income child")
	if err != nil {
		t.Fatal(err)
	}
	reviewedAt := time.Date(2026, time.December, 18, 10, 0, 0, 0, time.UTC)
	row := mkTxn(t, f.db, f.uid, f.acct, withDescription("Membership reward"), repeatAmount(25), func(r *model.Transaction) {
		r.AssetID = asset.ID
		r.ReviewedAt = &reviewedAt
	})
	sourceFor(t, f.db, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: child.Slug, Confidence: .98, Reason: "synthetic income child evidence"})
		}
		return out
	}
	if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{row.ID}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	res := f.run(t)
	if f.fake.calls != 1 || res.Calls != 1 || res.Applied != 1 {
		t.Fatalf("automatic income subcategory result=%+v calls=%d", res, f.fake.calls)
	}
	got := f.reload(t, row.ID)
	if got.CategoryID == nil || *got.CategoryID != child.ID || valueStr(got.CategorizationMethod) != "ai" {
		t.Fatalf("automatic income subcategory row wrong: %+v", got)
	}
}

func TestOrganizeInvestmentRewardRetargetUnderIncome(t *testing.T) {
	ctx := t.Context()
	f, assetID, reviewedAt := reviewedInvestmentFlowFixture(t)
	incomeID := categorySlugID(t, f.db, model.IncomeCategorySlug)
	row := investmentCoverageRewardRow(t, f, assetID, "Membership reward", 12, reviewedAt)
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{
				Ref: c.Ref, NewName: "Investment Income", Parent: "Investments",
				Confidence: .95, Reason: "synthetic reward income",
			})
		}
		return out
	}
	first, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
	if err != nil || first.PendingPatterns != 1 || f.fake.calls != 0 {
		t.Fatalf("first preview: %+v err=%v calls=%d", first, err, f.fake.calls)
	}
	analyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Analyze: true, AnalysisKey: first.AnalysisKey})
	if err != nil || analyzed.PendingPatterns != 0 || f.fake.calls != 1 {
		t.Fatalf("analysis: %+v err=%v calls=%d", analyzed, err, f.fake.calls)
	}
	preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
	if err != nil || f.fake.calls != 1 {
		t.Fatalf("cached preview: %v calls=%d", err, f.fake.calls)
	}
	g := investmentCoverageGroup(t, preview.Groups, "Membership reward")
	if !g.Create || g.To != "Investment Income" || g.Parent != "Investments" || !g.ParentNew {
		t.Fatalf("proposal before choosing Income wrong: %+v", g)
	}
	applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{
		Selected: []string{g.Key},
		Creates:  map[string]service.PatternCategory{g.Key: {Name: g.To, ParentName: "Income"}},
	})
	if err != nil || applied.RunID == nil || applied.Updated != 1 {
		t.Fatalf("apply reward under Income: %+v err=%v", applied, err)
	}
	var run model.RuleApplyRun
	if err := f.db.First(&run, *applied.RunID).Error; err != nil || len(run.CreatedCategories) != 1 {
		t.Fatalf("created categories=%v err=%v", run.CreatedCategories, err)
	}
	createdID := int64(run.CreatedCategories[0])
	var created model.Category
	if err := f.db.First(&created, createdID).Error; err != nil {
		t.Fatalf("load created category: %v", err)
	}
	if created.Name != "Investment Income" || created.ParentID == nil || *created.ParentID != incomeID {
		t.Fatalf("created category = %+v, want Investment Income with parent %d", created, incomeID)
	}
	got := repeatReload(t, f.db, f.uid, row.ID)
	if got.CategoryID == nil || *got.CategoryID != createdID {
		t.Fatalf("row category = %+v, want %d", got.CategoryID, createdID)
	}
}

func TestOrganizeProposalUnderIncome(t *testing.T) {
	ctx := t.Context()
	f := newMPFixture(t)
	incomeID := categorySlugID(t, f.db, model.IncomeCategorySlug)
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, NewName: "Investment Income", Parent: "income", Confidence: .95, Reason: "synthetic parent choice"})
		}
		return out
	}
	var rows []*model.Transaction
	for i := range 2 {
		row := mkTxn(t, f.db, f.uid, f.acct, merchant("Broker Payout"), withDescription("Broker Payout"), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(int64(-25 - i))
			r.TransactionDate = time.Now().UTC()
		})
		rows = append(rows, row)
	}
	first, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
	if err != nil || first.PendingPatterns != 1 || f.fake.calls != 0 {
		t.Fatalf("first preview: %+v err=%v calls=%d", first, err, f.fake.calls)
	}
	analyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Analyze: true, AnalysisKey: first.AnalysisKey})
	if err != nil || analyzed.PendingPatterns != 0 || f.fake.calls != 1 {
		t.Fatalf("analysis: %+v err=%v calls=%d", analyzed, err, f.fake.calls)
	}
	preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
	if err != nil || f.fake.calls != 1 {
		t.Fatalf("cached preview: %v calls=%d", err, f.fake.calls)
	}
	g := investmentCoverageGroup(t, preview.Groups, "Broker Payout")
	if !g.Create || g.To != "Investment Income" || g.Parent != "Income" || g.ParentNew || !g.Review {
		t.Fatalf("proposal under Income wrong: %+v", g)
	}
	applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{
		Selected: []string{g.Key},
		Creates:  map[string]service.PatternCategory{g.Key: {Name: g.To, ParentName: g.Parent}},
	})
	if err != nil || applied.RunID == nil || applied.Updated != 2 {
		t.Fatalf("apply proposal under Income: %+v err=%v", applied, err)
	}
	var run model.RuleApplyRun
	if err := f.db.First(&run, *applied.RunID).Error; err != nil || len(run.CreatedCategories) != 1 {
		t.Fatalf("created categories=%v err=%v", run.CreatedCategories, err)
	}
	createdID := int64(run.CreatedCategories[0])
	var created model.Category
	if err := f.db.First(&created, createdID).Error; err != nil {
		t.Fatalf("load created category: %v", err)
	}
	if created.Name != "Investment Income" || created.ParentID == nil || *created.ParentID != incomeID {
		t.Fatalf("created category = %+v, want Investment Income with parent %d", created, incomeID)
	}
	for _, row := range rows {
		got := repeatReload(t, f.db, f.uid, row.ID)
		if got.CategoryID == nil || *got.CategoryID != createdID {
			t.Fatalf("row category = %+v, want %d", got.CategoryID, createdID)
		}
	}
}
