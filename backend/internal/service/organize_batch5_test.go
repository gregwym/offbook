package service_test

import (
	"encoding/json"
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

func addReviewedInvestmentTransferRows(t *testing.T, f *mpFixture, accountID, assetID int64, desc string, count int, amount int64, reviewedAt time.Time) []*model.Transaction {
	t.Helper()
	rows := make([]*model.Transaction, 0, count)
	for i := range count {
		row := mkTxn(t, f.db, f.uid, accountID, withDescription(desc), func(r *model.Transaction) {
			r.AssetID = assetID
			r.Amount = decimal.NewFromInt(amount + int64(i))
			r.ReviewedAt = &reviewedAt
		})
		sourceFor(t, f.db, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
		rows = append(rows, row)
	}
	return rows
}

// #1031 batch 5 acceptance 9': production-shaped reward/interest groups all
// propose the same new category name, with parent raw strings split between
// "Investment" and "Investments". Same-direction proposals merge into one new
// category and pick the parent with the most row support.
func TestOrganizeInvestmentIncomeProposalMergesParentVariants(t *testing.T) {
	ctx := t.Context()
	f, usdID, reviewedAt := reviewedInvestmentFlowFixture(t)
	secondAccount := investmentCoverageAddAccount(t, f.db, f.uid, usdID)
	type group struct {
		account int64
		desc    string
		rows    int
		parent  string
	}
	groups := []group{
		{f.acct, "INTEREST", 40, "Investment"},
		{f.acct, "INCENTIVE REWARD", 30, "Investment"},
		{f.acct, "STAKING REWARD", 16, "Investment"},
		{secondAccount, "INCENTIVE REWARD", 16, "Investments"},
		{secondAccount, "SUBSCRIPTION REBATE", 12, "Investments"},
	}
	totalRows := 0
	for i, g := range groups {
		addReviewedInvestmentTransferRows(t, f, g.account, usdID, g.desc, g.rows, int64(100+i*1000), reviewedAt)
		totalRows += g.rows
	}
	if totalRows != 114 {
		t.Fatalf("synthetic rows=%d, want 114", totalRows)
	}
	crypto, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "B5INV", model.AssetKindCrypto, "Synthetic batch5 trade unit")
	if err != nil {
		t.Fatal(err)
	}
	const tradePairs = 70
	for i := range 40 {
		investmentCoveragePair(t, f.db, f.uid, f.acct, crypto.ID, usdID, "DEBIT", "buy", "buy", 1, int64(-100*(i+1)))
	}
	for i := range tradePairs - 40 {
		investmentCoveragePair(t, f.db, f.uid, f.acct, crypto.ID, usdID, "CREDIT", "sell", "sell", -1, int64(100*(i+1)))
	}
	parentFor := func(c categorization.Candidate) string {
		if c.AccountID == secondAccount {
			return "Investments"
		}
		return "Investment"
	}
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			v := categorization.Verdict{
				Ref: c.Ref, NewName: "Investment Income", Parent: parentFor(c),
				Confidence: .95, Reason: "synthetic investment income evidence",
			}
			switch strings.ToLower(c.BankKind) {
			case "buy":
				v.NewName, v.Parent, v.Reason = "Investment Purchases", "Investments", "synthetic trade evidence"
			case "sell":
				v.NewName, v.Parent, v.Reason = "Investment Sales", "Investments", "synthetic trade evidence"
			}
			out = append(out, v)
		}
		return out
	}
	start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != len(groups)+tradePairs {
		t.Fatalf("start full analysis: %+v err=%v", start, err)
	}
	var analyzed service.ApplyResult
	key := start.AnalysisKey
	analysisCalls := 0
	for {
		step, stepErr := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: key,
		})
		if stepErr != nil {
			t.Fatalf("full analysis: %+v err=%v", step, stepErr)
		}
		key = step.AnalysisKey
		analyzed = step
		analysisCalls++
		if step.PendingPatterns == 0 {
			break
		}
	}
	if analyzed.PendingPatterns != 0 || analysisCalls == 0 || f.fake.calls != analysisCalls {
		t.Fatalf("full analysis: %+v calls=%d fake=%d want=%d", analyzed, analysisCalls, f.fake.calls, analysisCalls)
	}
	preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
	if err != nil || preview.PendingPatterns != 0 || f.fake.calls != analysisCalls {
		t.Fatalf("ordinary preview: %+v calls=%d err=%v", preview, f.fake.calls, err)
	}
	wantRows := map[string]int{}
	for _, want := range groups {
		wantRows[strings.ToUpper(want.desc)] += want.rows
	}
	total := 0
	tradeGroups := 0
	seen := map[string]int{}
	for _, g := range preview.Groups {
		if g.Create && (g.To == "Investment Purchases" || g.To == "Investment Sales") {
			tradeGroups++
			if g.Parent != "Investments" || !g.ParentNew {
				t.Fatalf("trade proposal parent wrong: %+v", g)
			}
			continue
		}
		if g.To != "Investment Income" {
			continue
		}
		name := strings.ToUpper(g.Merchant)
		seen[name]++
		total += g.Count
		if !g.Create || g.Parent != "Investments" || !g.ParentNew || g.NoSuggestion ||
			strings.Contains(g.Reason, "Conflicting category proposals") || strings.Contains(g.Reason, "choose a category") ||
			!strings.Contains(g.Reason, "synthetic investment income evidence") ||
			strings.Contains(g.Reason, "AI suggested") {
			t.Fatalf("%s proposal wrong: %+v", name, g)
		}
		if g.Count != wantRows[name] {
			t.Fatalf("%s rows=%d, want %d: %+v", name, g.Count, wantRows[name], g)
		}
	}
	for desc := range wantRows {
		if seen[desc] != 1 {
			t.Fatalf("%s groups=%d, want 1: %+v", desc, seen[desc], preview.Groups)
		}
	}
	parentSpellings := map[string]bool{}
	for _, g := range preview.Groups {
		if g.ParentNew {
			parentSpellings[g.Parent] = true
		}
	}
	if total != totalRows {
		t.Fatalf("merged reward proposal rows=%d, want %d", total, totalRows)
	}
	if tradeGroups != 2 {
		t.Fatalf("trade proposal groups=%d, want 2: %+v", tradeGroups, preview.Groups)
	}
	if len(parentSpellings) != 1 || !parentSpellings["Investments"] {
		t.Fatalf("preview new parent spellings=%v, want only Investments: %+v", parentSpellings, preview.Groups)
	}
	var incomeCount int64
	if err := f.db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", f.uid, []string{"Investment", "Investments", "Investment Income"}).Count(&incomeCount).Error; err != nil || incomeCount != 0 {
		t.Fatalf("preview created categories: count=%d err=%v", incomeCount, err)
	}
}

// Existing category names compare with the same trailing-plural tolerance, so
// a proposal naming the singular parent reuses the existing plural root.
func TestOrganizeExistingCategoryNameMatchesPluralParent(t *testing.T) {
	ctx := t.Context()
	f, usdID, reviewedAt := reviewedInvestmentFlowFixture(t)
	catSvc := service.NewCategoryService(repository.NewCategoryRepository(f.db))
	root, err := catSvc.Create(ctx, f.uid, service.CreateCategoryInput{Name: "Investments"})
	if err != nil {
		t.Fatal(err)
	}
	addReviewedInvestmentTransferRows(t, f, f.acct, usdID, "Interest", 2, 15, reviewedAt)
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{
				Ref: c.Ref, NewName: "Investment Income", Parent: "Investment",
				Confidence: .95, Reason: "synthetic existing parent evidence",
			})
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
	if err != nil || analyzed.PendingPatterns != 0 {
		t.Fatalf("full analysis: %+v err=%v", analyzed, err)
	}
	preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
	if err != nil {
		t.Fatalf("ordinary preview: %v", err)
	}
	g := investmentCoverageGroup(t, preview.Groups, "INTEREST")
	if !g.Create || g.To != "Investment Income" || g.Parent != root.Name || g.ParentNew || g.NoSuggestion {
		t.Fatalf("existing plural parent not reused: %+v", g)
	}
	var count int64
	if err := f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Investment").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("singular duplicate parent created: count=%d err=%v", count, err)
	}
}

// Parent support counts rows first, then groups, then uses lexical order.
func TestOrganizeSharedProposalParentSupportOrder(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name string
		seed []struct {
			merchant  string
			rows      int
			rowParent string
		}
		want string
	}{
		{
			name: "row tie then lexical parent",
			seed: []struct {
				merchant  string
				rows      int
				rowParent string
			}{
				{"Synthetic Alpha Shop", 1, "Zeta Root"},
				{"Synthetic Beta Shop", 1, "Alpha Root"},
			},
			want: "Alpha Root",
		},
		{
			name: "row tie then group count",
			seed: []struct {
				merchant  string
				rows      int
				rowParent string
			}{
				{"Synthetic Alpha Shop", 2, "Alpha Root"},
				{"Synthetic Beta Shop", 1, "Zeta Root"},
				{"Synthetic Gamma Shop", 1, "Zeta Root"},
			},
			want: "Zeta Root",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMPFixture(t)
			parentByMerchant := map[string]string{}
			for _, sample := range tc.seed {
				parentByMerchant[strings.ToUpper(sample.merchant)] = sample.rowParent
				for range sample.rows {
					mkTxn(t, f.db, f.uid, f.acct, withDescription(sample.merchant), merchant(sample.merchant), func(r *model.Transaction) {
						r.Amount = decimal.NewFromInt(-20)
					})
				}
			}
			f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
				out := make([]categorization.Verdict, 0, len(in))
				for _, c := range in {
					merchant := ""
					if c.MerchantName != nil {
						merchant = strings.ToUpper(*c.MerchantName)
					}
					out = append(out, categorization.Verdict{
						Ref: c.Ref, NewName: "Shared Income", Parent: parentByMerchant[merchant],
						Confidence: .95, Reason: "synthetic shared proposal",
					})
				}
				return out
			}
			analyzeAll(t, f.svc, f.uid)
			preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
			if err != nil {
				t.Fatalf("ordinary preview: %v", err)
			}
			if len(preview.Groups) == 0 {
				t.Fatal("no preview groups")
			}
			seen := map[string]bool{}
			for _, g := range preview.Groups {
				if !g.Create || g.To != "Shared Income" || g.Parent != tc.want {
					t.Fatalf("shared proposal parent wrong: %+v", g)
				}
				seen[g.To+"|"+g.Parent] = true
			}
			if len(seen) != 1 {
				t.Fatalf("proposal variants=%v, want one", seen)
			}
		})
	}
}

// #1031 batch 5 acceptance 10': production-shaped CREDIT/DEBIT transfer flows
// with legacy empty cached refusals become pending analysis, and a new
// analysis saves either a usable Transfer proposal or a fixed refusal reason
// so the group is not sent again.
func TestOrganizeEmptyLegacyVerdictsReenterPendingAnalysis(t *testing.T) {
	ctx := t.Context()
	f, usdID, reviewedAt := reviewedInvestmentFlowFixture(t)
	const wantGroups = 9
	type flowGroup struct {
		account int64
		desc    string
		rows    int
		amount  int64
	}
	var groups []flowGroup
	creditCounts := []int{10, 10, 10, 10}
	debitCounts := []int{10, 9, 9, 9, 8}
	for i, count := range creditCounts {
		account := f.acct
		if i > 0 {
			account = investmentCoverageAddAccount(t, f.db, f.uid, usdID)
		}
		groups = append(groups, flowGroup{account, "CREDIT", count, 25})
	}
	for i, count := range debitCounts {
		account := f.acct
		if i > 0 {
			account = investmentCoverageAddAccount(t, f.db, f.uid, usdID)
		}
		groups = append(groups, flowGroup{account, "DEBIT", count, -25})
	}
	rowsByAccount := map[string][]*model.Transaction{}
	for _, g := range groups {
		rows := addReviewedInvestmentTransferRows(t, f, g.account, usdID, g.desc, g.rows, g.amount, reviewedAt)
		rowsByAccount[fmt.Sprintf("%d|%s", g.account, g.desc)] = rows
	}
	totalRows := 0
	for _, g := range groups {
		totalRows += g.rows
	}
	if len(groups) != wantGroups || totalRows != 85 {
		t.Fatalf("synthetic groups=%d rows=%d, want 9/85", len(groups), totalRows)
	}
	accountSet := map[int64]bool{}
	for _, g := range groups {
		accountSet[g.account] = true
	}
	accountBatches := len(accountSet)
	creditSaved, err := f.svc.SaveEmptyAnalysisForTest(ctx, f.uid, "CREDIT")
	if err != nil {
		t.Fatalf("seed empty CREDIT cache: %v", err)
	}
	debitSaved, err := f.svc.SaveEmptyAnalysisForTest(ctx, f.uid, "DEBIT")
	if err != nil {
		t.Fatalf("seed empty DEBIT cache: %v", err)
	}
	if creditSaved != 4 || debitSaved != 5 {
		t.Fatalf("seeded empty cache rows=%d/%d, want 4/5", creditSaved, debitSaved)
	}
	var emptyRow model.AICategorizationVerdict
	if err := f.db.Where("user_id = ? AND merchant_key NOT LIKE 'skip:%'", f.uid).First(&emptyRow).Error; err != nil ||
		emptyRow.CategoryID != 0 || emptyRow.Pattern == nil || !strings.Contains(*emptyRow.Pattern, `"analyzed_count"`) ||
		emptyRow.Confidence != 0 {
		t.Fatalf("seeded legacy empty row wrong: %+v err=%v", emptyRow, err)
	}
	preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
	if err != nil {
		t.Fatalf("ordinary preview before analysis: %v", err)
	}
	if preview.PendingPatterns != wantGroups || f.fake.calls != 0 || preview.Calls != 0 {
		t.Fatalf("empty legacy cache not pending: pending=%d groups=%d calls=%d fake=%d", preview.PendingPatterns, len(preview.Groups), preview.Calls, f.fake.calls)
	}
	if len(preview.Groups) != 2 {
		t.Fatalf("preview groups=%d, want 2 merged merchant groups: %+v", len(preview.Groups), preview.Groups)
	}
	wantCounts := map[string]int{"CREDIT": 40, "DEBIT": 45}
	for _, g := range preview.Groups {
		if !g.Review || g.ReviewOnly || g.Create || g.To != "Uncategorized" || g.FromID != 0 {
			t.Fatalf("pending flow group wrong: %+v", g)
		}
		if g.Count != wantCounts[g.Merchant] {
			t.Fatalf("merged flow count for %s = %d, want %d", g.Merchant, g.Count, wantCounts[g.Merchant])
		}
		if !strings.HasPrefix(g.Reason, "Pending analysis") || strings.Contains(g.Reason, "Reviewed investment activity") || strings.Contains(g.Reason, "choose a category") {
			t.Fatalf("pending flow reason wrong: %q", g.Reason)
		}
	}
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{
				Ref: c.Ref, NewName: "Transfer", Confidence: .96, Reason: "synthetic one-sided transfer movement",
			})
		}
		return out
	}
	analyzed := preview
	saved, calls := 0, 0
	for analyzed.PendingPatterns > 0 {
		next, stepErr := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Analyze: true, AnalysisKey: analyzed.AnalysisKey})
		if stepErr != nil {
			t.Fatalf("analyze pending flows: %+v err=%v", next, stepErr)
		}
		saved += next.SavedPatterns
		calls += next.Calls
		analyzed = next
	}
	if f.fake.calls != accountBatches || calls != accountBatches || saved != wantGroups || analyzed.PendingPatterns != 0 {
		t.Fatalf("analyze pending flows: %+v calls=%d fake=%d saved=%d err=%v", analyzed, calls, f.fake.calls, saved, err)
	}
	if len(analyzed.Groups) != 2 {
		t.Fatalf("analyzed groups=%d, want 2 merged merchant groups", len(analyzed.Groups))
	}
	for _, g := range analyzed.Groups {
		if g.To != "Transfer" || g.Create || g.Review || g.NoSuggestion || !strings.Contains(g.Reason, "synthetic one-sided transfer movement") {
			t.Fatalf("analyzed transfer proposal wrong: %+v", g)
		}
	}
	reopened, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
	if err != nil || f.fake.calls != accountBatches || reopened.Calls != 0 || reopened.PendingPatterns != 0 || len(reopened.Groups) != 2 {
		t.Fatalf("reopened preview repeated analysis: calls=%d result=%+v err=%v", f.fake.calls, reopened, err)
	}
	for _, g := range reopened.Groups {
		if g.To != "Transfer" || g.Review || strings.HasPrefix(g.Reason, "Pending analysis") || !strings.Contains(g.Reason, "synthetic one-sided transfer movement") {
			t.Fatalf("reopened transfer group wrong: %+v", g)
		}
	}
	for _, rows := range rowsByAccount {
		for _, row := range rows {
			got := repeatReload(t, f.db, f.uid, row.ID)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
				t.Fatalf("analysis preview wrote row %d: %+v", row.ID, got)
			}
		}
	}

	t.Run("model refusal without reason saves fixed reason and does not reenqueue", func(t *testing.T) {
		f, usdID, reviewedAt := reviewedInvestmentFlowFixture(t)
		addReviewedInvestmentTransferRows(t, f, f.acct, usdID, "CREDIT", 3, 20, reviewedAt)
		if n, err := f.svc.SaveEmptyAnalysisForTest(ctx, f.uid, "CREDIT"); err != nil || n != 1 {
			t.Fatalf("seed empty cache: n=%d err=%v", n, err)
		}
		before, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || before.PendingPatterns != 1 {
			t.Fatalf("pending preview: %+v err=%v", before, err)
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref})
			}
			return out
		}
		analyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Analyze: true, AnalysisKey: before.AnalysisKey})
		if err != nil || f.fake.calls != 1 || analyzed.SavedPatterns != 1 || analyzed.PendingPatterns != 0 {
			t.Fatalf("no-reason refusal analysis: %+v calls=%d err=%v", analyzed, f.fake.calls, err)
		}
		verdicts, err := repository.PatternVerdicts(ctx, f.db, f.uid)
		if err != nil || len(verdicts) != 1 {
			t.Fatalf("saved refusal verdicts=%d err=%v", len(verdicts), err)
		}
		for _, v := range verdicts {
			if v.Pattern == nil {
				t.Fatal("saved refusal pattern missing")
			}
			var saved categorization.Verdict
			if err := json.Unmarshal([]byte(*v.Pattern), &saved); err != nil {
				t.Fatalf("decode saved refusal: %v", err)
			}
			if strings.TrimSpace(saved.Reason) != "AI did not suggest a category" {
				t.Fatalf("saved refusal reason=%q, want %q", saved.Reason, "AI did not suggest a category")
			}
		}
		again, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || f.fake.calls != 1 || again.Calls != 0 || again.PendingPatterns != 0 || len(again.Groups) != 1 {
			t.Fatalf("refusal preview repeated analysis: calls=%d result=%+v err=%v", f.fake.calls, again, err)
		}
		g := again.Groups[0]
		if g.To != "Uncategorized" || !g.NoSuggestion || !g.Review || !strings.Contains(g.Reason, "AI did not suggest a category") ||
			strings.Contains(g.Reason, "choose a category") || strings.HasPrefix(g.Reason, "Pending analysis") {
			t.Fatalf("saved refusal group wrong: %+v", g)
		}
	})
}
