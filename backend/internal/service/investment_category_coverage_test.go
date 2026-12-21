package service_test

import (
	"encoding/json"
	"errors"
	"fmt"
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

// investmentCoverageLedger captures only cash-flow and holding facts, never
// categorization metadata. Moving an uncategorized inflow to Income must not
// alter it.
func investmentCoverageLedger(t *testing.T, db *gorm.DB, ids []int64) string {
	t.Helper()
	var txJSON, spendJSON string
	if err := db.Raw(`
		SELECT COALESCE(json_agg(ROW(id, amount, asset_id, kind, account_id, transaction_date,
			is_transfer, pending) ORDER BY id)::text, '[]')
		FROM transactions WHERE id IN ?`, ids).Scan(&txJSON).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw(`
		SELECT COALESCE(json_agg(ROW(t.id, t.amount, t.kind, t.asset_id, t.account_id,
			t.transaction_date, s.is_transfer, s.is_refund, s.amount) ORDER BY t.id)::text, '[]')
		FROM transactions t LEFT JOIN spend_lines s ON s.id = t.id
		WHERE t.id IN ? AND t.kind = 'flow'`, ids).Scan(&spendJSON).Error; err != nil {
		t.Fatal(err)
	}
	return txJSON + "|" + spendJSON
}

// investmentCoverageState also includes category, provenance, review and
// update timestamps for zero-write preview assertions.
func investmentCoverageState(t *testing.T, db *gorm.DB, ids []int64) string {
	t.Helper()
	var state string
	if err := db.Raw(`
		SELECT COALESCE(json_agg(ROW(id, category_id, categorization_method,
			categorization_rule_id, reviewed_at, updated_at, amount, asset_id, kind,
			account_id, is_transfer, transfer_pair_id, pending, hidden_at,
			restored_after_user_delete_at) ORDER BY id)::text, '[]')
		FROM transactions WHERE id IN ?`, ids).Scan(&state).Error; err != nil {
		t.Fatal(err)
	}
	return state + "|" + investmentCoverageLedger(t, db, ids)
}

func investmentCoverageGroup(t *testing.T, groups []service.PatternGroup, merchant string) service.PatternGroup {
	t.Helper()
	var matches []service.PatternGroup
	for _, g := range groups {
		if strings.EqualFold(g.Merchant, merchant) {
			matches = append(matches, g)
		}
	}
	if len(matches) != 1 {
		t.Fatalf("merchant %q groups = %d, want 1 (all=%+v)", merchant, len(matches), groups)
	}
	return matches[0]
}

func investmentCoverageAddAccount(t *testing.T, db *gorm.DB, uid, quoteAssetID int64) int64 {
	t.Helper()
	acc := &model.Account{
		UserID:              uid,
		Name:                fmt.Sprintf("investment-extra-%d", time.Now().UnixNano()),
		InstitutionSlug:     "fixture",
		AccountType:         "investment",
		PrimaryQuoteAssetID: quoteAssetID,
		IsActive:            true,
	}
	if err := db.Create(acc).Error; err != nil {
		t.Fatalf("seed extra account: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&model.Account{}, acc.ID) })
	t.Cleanup(func() { db.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.Transaction{}) })
	return acc.ID
}

func investmentCoveragePair(t *testing.T, db *gorm.DB, uid, acct, securityAssetID, quoteAssetID int64, desc, typ, subtype string, secAmount, cashAmount int64) (*model.Transaction, *model.Transaction) {
	t.Helper()
	day := time.Date(2026, time.May, 12, 0, 0, 0, 0, time.UTC)
	base := fmt.Sprintf("inv-%d-%s-%s-%d", time.Now().UnixNano(), strings.ToLower(typ), strings.ToLower(desc), acct)
	sec := &model.Transaction{
		UserID: uid, AccountID: acct, AssetID: securityAssetID, Kind: model.KindTradeLeg,
		Amount: decimal.NewFromInt(secAmount), Description: new(desc), TransactionDate: day,
		Source: "plaid", ExternalID: new(base + ":sec"), PlaidTransactionID: new(base),
	}
	cash := &model.Transaction{
		UserID: uid, AccountID: acct, AssetID: quoteAssetID, Kind: model.KindTradeLeg,
		Amount: decimal.NewFromInt(cashAmount), Description: new(desc), TransactionDate: day,
		Source: "plaid", ExternalID: new(base + ":cash"), PlaidTransactionID: new(base + ":cash"),
	}
	if err := repository.NewTransactionRepository(db).CreateTradePair(t.Context(), sec, cash); err != nil {
		t.Fatalf("create trade pair: %v", err)
	}
	raw := fmt.Sprintf(`{"type":%q,"subtype":%q}`, typ, subtype)
	sourceFor(t, db, sec, "investment", raw)
	return sec, cash
}

func investmentCoverageRewardRow(t *testing.T, f *mpFixture, assetID int64, desc string, amount int64, reviewedAt time.Time) *model.Transaction {
	t.Helper()
	row := mkTxn(t, f.db, f.uid, f.acct, withDescription(desc), repeatAmount(amount), func(r *model.Transaction) {
		r.AssetID = assetID
		r.ReviewedAt = &reviewedAt
	})
	sourceFor(t, f.db, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
	return row
}

func TestInvestmentCategoryCoverage(t *testing.T) {
	t.Run("automatic evidence guards resync and visibility", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := t.Context()
		asset, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "SYNCINV", model.AssetKindCrypto, "Synthetic yield")
		if err != nil {
			t.Fatal(err)
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "income", Confidence: .98, Reason: "synthetic income evidence"})
			}
			return out
		}
		reviewedAt := time.Date(2026, time.December, 18, 10, 0, 0, 0, time.UTC)
		positive := []string{"Membership reward", "Membership reward", "Yield interest", "Quarterly dividend", "Staking Reward", "Interest paid"}
		negative := []string{"CREDIT", "Wallet transfer", "Reward transfer", "Interest reversal", "Dividend refund", "Account fee", "Dividend reinvestment", "No interest", "DEBIT", "Dividend reversal"}
		var ids []int64
		var supportedRows, unsupportedRows []*model.Transaction
		for i, desc := range positive {
			row := mkTxn(t, f.db, f.uid, f.acct, withDescription(desc), repeatAmount(int64(10+i)), func(r *model.Transaction) {
				r.AssetID = asset.ID
				r.ReviewedAt = &reviewedAt
			})
			sourceFor(t, f.db, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
			ids = append(ids, row.ID)
			supportedRows = append(supportedRows, row)
		}
		for i, desc := range negative {
			amount := int64(30 + i)
			if desc == "DEBIT" || desc == "Dividend reversal" {
				amount = -amount
			}
			row := mkTxn(t, f.db, f.uid, f.acct, withDescription(desc), repeatAmount(amount), func(r *model.Transaction) {
				r.AssetID = asset.ID
				r.ReviewedAt = &reviewedAt
			})
			sourceFor(t, f.db, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
			ids = append(ids, row.ID)
			unsupportedRows = append(unsupportedRows, row)
		}
		ledgerBefore := investmentCoverageLedger(t, f.db, ids)
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, ids, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		res := f.run(t)
		if f.fake.calls != 1 || res.Calls != 1 || res.Applied != len(positive) {
			t.Fatalf("automatic income result=%+v calls=%d", res, f.fake.calls)
		}
		incomeID := f.categoryID(t, "income")
		for _, row := range supportedRows {
			got := f.reload(t, row.ID)
			if got.CategoryID == nil || *got.CategoryID != incomeID || valueStr(got.CategorizationMethod) != "ai" || got.ReviewedAt == nil {
				t.Fatalf("supported %q not classified as income: %+v", valueStr(got.Description), got)
			}
		}
		for _, row := range unsupportedRows {
			got := f.reload(t, row.ID)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("unsupported %q was guessed or lost review state: %+v", valueStr(got.Description), got)
			}
		}
		if ledgerAfter := investmentCoverageLedger(t, f.db, ids); ledgerAfter != ledgerBefore {
			t.Fatalf("automatic income changed cash flow or holdings:\nbefore=%s\nafter=%s", ledgerBefore, ledgerAfter)
		}
		// Re-syncing an already classified row makes no new call or write.
		calls := f.fake.calls
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{supportedRows[0].ID}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if again := f.run(t); again.Calls != 0 || again.Applied != 0 || f.fake.calls != calls {
			t.Fatalf("repeat sync re-classified: %+v calls=%d", again, f.fake.calls)
		}
		// A manually chosen category survives another sync and stays out of Organize.
		shoppingID := f.categoryID(t, "shopping")
		if err := f.db.Model(&model.Transaction{}).Where("id = ?", supportedRows[1].ID).Updates(map[string]any{
			"category_id": shoppingID, "categorization_method": "manual", "reviewed_at": time.Now().UTC(),
		}).Error; err != nil {
			t.Fatal(err)
		}
		calls = f.fake.calls
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, []int64{supportedRows[1].ID}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if again := f.run(t); again.Calls != 0 || again.Applied != 0 || f.fake.calls != calls {
			t.Fatalf("manual choice was re-classified: %+v calls=%d", again, f.fake.calls)
		}
		if got := f.reload(t, supportedRows[1].ID); got.CategoryID == nil || *got.CategoryID != shoppingID || valueStr(got.CategorizationMethod) != "manual" {
			t.Fatalf("manual choice overwritten: %+v", got)
		}
		// Unapplied auto work is still visible in the ordinary Organize preview
		// with no model call and no write, so it can be confirmed explicitly.
		state := investmentCoverageState(t, f.db, ids)
		preview, err := f.organizer.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		if f.fake.calls != calls {
			t.Fatalf("ordinary preview called model: calls=%d want=%d", f.fake.calls, calls)
		}
		if after := investmentCoverageState(t, f.db, ids); after != state {
			t.Fatalf("ordinary preview wrote rows:\nbefore=%s\nafter=%s", state, after)
		}
		for _, row := range unsupportedRows {
			g := investmentCoverageGroup(t, preview.Groups, valueStr(row.Description))
			if !g.Review || g.ReviewOnly || g.FromID != 0 {
				t.Fatalf("unapplied %q not available for explicit confirmation: %+v", valueStr(row.Description), g)
			}
		}
		wallet := investmentCoverageGroup(t, preview.Groups, "Wallet transfer")
		ledgerBeforeConfirm := investmentCoverageLedger(t, f.db, ids)
		transferID := categorySlugID(t, f.db, "transfer")
		applied, err := f.organizer.Organize(ctx, f.uid, false, service.PatternRequest{
			Selected: []string{wallet.Key}, Choices: map[string]int64{wallet.Key: transferID},
		})
		if err != nil || applied.RunID == nil {
			t.Fatalf("confirm uncertain transfer: %+v err=%v", applied, err)
		}
		walletRow := unsupportedRows[1]
		if got := f.reload(t, walletRow.ID); got.CategoryID == nil || *got.CategoryID != transferID || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
			t.Fatalf("confirmed transfer wrong: %+v", got)
		}
		if _, err := f.organizer.UndoApply(ctx, f.uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		if got := f.reload(t, walletRow.ID); got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
			t.Fatalf("undo did not restore confirmed transfer: %+v", got)
		}
		if ledgerAfter := investmentCoverageLedger(t, f.db, ids); ledgerAfter != ledgerBeforeConfirm {
			t.Fatalf("confirmation undo changed cash flow or holdings:\nbefore=%s\nafter=%s", ledgerBeforeConfirm, ledgerAfter)
		}
	})

	t.Run("explicit provider income distinguishes neutral labels from contradictions", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := t.Context()
		asset, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "PAYINV", model.AssetKindCrypto, "Synthetic income labels")
		if err != nil {
			t.Fatal(err)
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "income", Confidence: .98, Reason: "synthetic income evidence"})
			}
			return out
		}
		reviewedAt := time.Date(2026, time.December, 18, 10, 30, 0, 0, time.UTC)
		type spec struct{ desc, kind, subtype string }
		supported := []spec{
			{"Dividend payment", "cash", "dividend"},
			{"Interest payment", "cash", "interest"},
			{"Capital gain payment", "cash", "long-term capital gain"},
			{"Dividend deposit", "cash", "dividend"},
			{"Interest on deposits", "cash", "interest"},
			{"Capital gain on sale", "cash", "short-term capital gain"},
		}
		protected := []spec{
			{"Dividend deposit reversal", "cash", "dividend"},
			{"Interest payment cancelled", "cash", "interest"},
			{"Dividend fee", "cash", "dividend"},
			{"No interest", "cash", "interest"},
			{"Dividend correction", "cash", "dividend"},
			{"Dividend deposit", "transfer", "transfer"},
			{"Interest payment", "transfer", "transfer"},
			{"Dividend reversal", "cash", "dividend"},
			{"Interest refund", "cash", "interest"},
			{"Dividend reinvestment", "cash", "dividend"},
		}
		var ids []int64
		var supportedIDs, protectedIDs []int64
		for i, s := range supported {
			row := mkTxn(t, f.db, f.uid, f.acct, withDescription(s.desc), repeatAmount(int64(20+i)), func(r *model.Transaction) {
				r.AssetID = asset.ID
				r.ReviewedAt = &reviewedAt
			})
			sourceFor(t, f.db, row, "investment", fmt.Sprintf(`{"type":%q,"subtype":%q}`, s.kind, s.subtype))
			ids = append(ids, row.ID)
			supportedIDs = append(supportedIDs, row.ID)
		}
		for i, s := range protected {
			row := mkTxn(t, f.db, f.uid, f.acct, withDescription(s.desc), repeatAmount(int64(40+i)), func(r *model.Transaction) {
				r.AssetID = asset.ID
				r.ReviewedAt = &reviewedAt
			})
			sourceFor(t, f.db, row, "investment", fmt.Sprintf(`{"type":%q,"subtype":%q}`, s.kind, s.subtype))
			ids = append(ids, row.ID)
			protectedIDs = append(protectedIDs, row.ID)
		}
		ledger := investmentCoverageLedger(t, f.db, ids)
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, ids, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		res := f.run(t)
		if res.Calls != 1 || res.Applied != len(supported) || f.fake.calls != 1 {
			t.Fatalf("explicit provider income result=%+v calls=%d", res, f.fake.calls)
		}
		incomeID := f.categoryID(t, "income")
		for _, id := range supportedIDs {
			got := f.reload(t, id)
			if got.CategoryID == nil || *got.CategoryID != incomeID || valueStr(got.CategorizationMethod) != "ai" {
				t.Fatalf("explicit provider income %q not classified: %+v", valueStr(got.Description), got)
			}
		}
		for _, id := range protectedIDs {
			got := f.reload(t, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
				t.Fatalf("protected provider income %q was guessed: %+v", valueStr(got.Description), got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != ledger {
			t.Fatalf("explicit provider income changed cash flow or holdings")
		}
	})

	t.Run("already categorized investment inflow keeps income choice", func(t *testing.T) {
		f := newMPFixture(t)
		ctx := t.Context()
		var account model.Account
		if err := f.db.First(&account, f.acct).Error; err != nil {
			t.Fatal(err)
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "income", Confidence: .98, Reason: "synthetic income evidence"})
			}
			return out
		}
		incomeID := categorySlugID(t, f.db, "income")
		shoppingID := categorySlugID(t, f.db, "shopping")
		reviewedAt := time.Date(2026, time.December, 18, 11, 30, 0, 0, time.UTC)
		asset, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "SECINV", model.AssetKindCrypto, "Synthetic security")
		if err != nil {
			t.Fatal(err)
		}
		seed := func(desc string, cat, assetID int64) *model.Transaction {
			row := mkTxn(t, f.db, f.uid, f.acct, withDescription(desc), repeatAmount(25), func(r *model.Transaction) {
				r.AssetID = assetID
				r.CategoryID = &cat
				r.CategorizationMethod = new("manual")
				r.ReviewedAt = &reviewedAt
			})
			sourceFor(t, f.db, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
			return row
		}
		alreadyIncome := seed("Wallet transfer", incomeID, account.PrimaryQuoteAssetID)
		moveToIncome := seed("Reward transfer", shoppingID, account.PrimaryQuoteAssetID)
		security := seed("Security reward", shoppingID, asset.ID)

		ordinary, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range ordinary.Groups {
			if strings.EqualFold(g.Merchant, "WALLET TRANSFER") && (g.Limitation != "" || g.Review) {
				t.Fatalf("already Income investment row got limited in ordinary preview: %+v", g)
			}
		}

		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.ReanalyzeSince == nil || f.fake.calls != 0 {
			t.Fatalf("reanalyze start: %+v err=%v calls=%d", start, err, f.fake.calls)
		}
		key := start.AnalysisKey
		for {
			step, stepErr := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
				Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: key,
			})
			if stepErr != nil {
				t.Fatalf("reanalyze analyze: %+v err=%v", step, stepErr)
			}
			key = step.AnalysisKey
			if step.PendingPatterns == 0 {
				break
			}
			if step.Calls == 0 {
				t.Fatalf("reanalyze stalled: %+v", step)
			}
		}
		preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range preview.Groups {
			if strings.EqualFold(g.Merchant, "WALLET TRANSFER") {
				if g.Limitation != "" || g.Review || g.To != "Income" {
					t.Fatalf("already Income investment row got limited in re-analysis: %+v", g)
				}
			}
		}
		target := investmentCoverageGroup(t, preview.Groups, "REWARD TRANSFER")
		if target.To != "Income" || !target.Review || target.Limitation != "" {
			t.Fatalf("explicitly choosing Income on categorized investment inflow is blocked: %+v", target)
		}
		movement := investmentCoverageGroup(t, preview.Groups, "SECURITY REWARD")
		if movement.To != "Income" || !movement.Review || movement.Limitation != "" {
			t.Fatalf("security movement must require a choice and allow Income: %+v", movement)
		}
		if got := repeatReload(t, f.db, f.uid, security.ID); got.CategoryID == nil || *got.CategoryID != shoppingID {
			t.Fatal("preview changed the owner's security category")
		}
		applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Selected: []string{target.Key, movement.Key},
		})
		if err != nil || applied.RunID == nil {
			t.Fatalf("apply explicit Income choice: %+v err=%v", applied, err)
		}
		if got := repeatReload(t, f.db, f.uid, security.ID); got.CategoryID == nil || *got.CategoryID != incomeID || valueStr(got.CategorizationMethod) != "manual" {
			t.Fatalf("explicit security Income choice not applied: %+v", got)
		}
		if got := repeatReload(t, f.db, f.uid, moveToIncome.ID); got.CategoryID == nil || *got.CategoryID != incomeID || valueStr(got.CategorizationMethod) != "manual" {
			t.Fatalf("explicit Income choice not applied: %+v", got)
		}
		if got := repeatReload(t, f.db, f.uid, alreadyIncome.ID); got.CategoryID == nil || *got.CategoryID != incomeID || valueStr(got.CategorizationMethod) != "manual" {
			t.Fatalf("already Income row changed unexpectedly: %+v", got)
		}
	})

	t.Run("historic preview apply undo", func(t *testing.T) {
		f := newMPFixture(t)
		ctx := t.Context()
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "income", Confidence: .98, Reason: "synthetic income evidence"})
			}
			return out
		}
		asset, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "HISTINV", model.AssetKindCrypto, "Synthetic historic yield")
		if err != nil {
			t.Fatal(err)
		}
		reviewedAt := time.Date(2026, time.December, 18, 11, 0, 0, 0, time.UTC)
		rewardA := investmentCoverageRewardRow(t, f, asset.ID, "Membership reward", 10, reviewedAt)
		rewardB := investmentCoverageRewardRow(t, f, asset.ID, "Membership reward", 11, reviewedAt)
		interest := investmentCoverageRewardRow(t, f, asset.ID, "Yield interest", 12, reviewedAt)
		wallet := investmentCoverageRewardRow(t, f, asset.ID, "Wallet transfer", 13, reviewedAt)
		reversal := investmentCoverageRewardRow(t, f, asset.ID, "Interest reversal", 14, reviewedAt)
		credit := investmentCoverageRewardRow(t, f, asset.ID, "CREDIT", 15, reviewedAt)
		ids := []int64{rewardA.ID, rewardB.ID, interest.ID, wallet.ID, reversal.ID, credit.ID}
		ledger := investmentCoverageLedger(t, f.db, ids)
		state := investmentCoverageState(t, f.db, ids)

		// Ordinary preview already exposes the reviewed uncategorized history
		// as one decision per purpose, writes nothing and makes no call.
		preview, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil || f.fake.calls != 0 {
			t.Fatalf("preview calls=%d err=%v", f.fake.calls, err)
		}
		if after := investmentCoverageState(t, f.db, ids); after != state {
			t.Fatalf("preview wrote rows:\nbefore=%s\nafter=%s", state, after)
		}
		rewards := investmentCoverageGroup(t, preview.Groups, "MEMBERSHIP REWARD")
		if rewards.Count != 2 || !rewards.Review || rewards.ChangesCategory {
			t.Fatalf("reviewed history group must cover both rows once: %+v", rewards)
		}
		// Explicit selection can classify that group without any model call.
		incomeID := categorySlugID(t, f.db, "income")
		manual, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{
			Selected: []string{rewards.Key}, Choices: map[string]int64{rewards.Key: incomeID},
		})
		if err != nil || manual.RunID == nil || manual.Updated != 2 || f.fake.calls != 0 {
			t.Fatalf("manual historic income: %+v err=%v calls=%d", manual, err, f.fake.calls)
		}
		for _, row := range []*model.Transaction{rewardA, rewardB} {
			got := repeatReload(t, f.db, f.uid, row.ID)
			if got.CategoryID == nil || *got.CategoryID != incomeID || valueStr(got.CategorizationMethod) != "manual" ||
				got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("manual historic row wrong: %+v", got)
			}
		}
		if got := repeatReload(t, f.db, f.uid, interest.ID); got.CategoryID != nil {
			t.Fatalf("unselected historic row changed: %+v", got)
		}
		if _, err := f.svc.UndoApply(ctx, f.uid, *manual.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("undo did not restore historic row: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != ledger {
			t.Fatalf("manual history changed cash flow or holdings")
		}
		// Full re-analysis presents supported evidence as a safe Income
		// suggestion and keeps ambiguous or reversal rows as explicit decisions.
		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.ReanalyzeSince == nil || f.fake.calls != 0 {
			t.Fatalf("reanalyze start: %+v err=%v calls=%d", start, err, f.fake.calls)
		}
		analyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		})
		if err != nil || f.fake.calls != 1 || analyzed.PendingPatterns != 0 {
			t.Fatalf("reanalyze analyze: %+v err=%v calls=%d", analyzed, err, f.fake.calls)
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != ledger {
			t.Fatalf("reanalyze preview changed cash flow or holdings")
		}
		reanalyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || f.fake.calls != 1 {
			t.Fatalf("cached preview: %v calls=%d", err, f.fake.calls)
		}
		rewardGroup := investmentCoverageGroup(t, reanalyzed.Groups, "MEMBERSHIP REWARD")
		if rewardGroup.To != "Income" || rewardGroup.Limitation != "" || rewardGroup.Review || rewardGroup.Count != 2 {
			t.Fatalf("supported reward suggestion wrong: %+v", rewardGroup)
		}
		interestGroup := investmentCoverageGroup(t, reanalyzed.Groups, "YIELD INTEREST")
		if interestGroup.To != "Income" || interestGroup.Limitation != "" || interestGroup.Review {
			t.Fatalf("supported interest suggestion wrong: %+v", interestGroup)
		}
		for _, name := range []string{"WALLET TRANSFER", "INTEREST REVERSAL", "CREDIT"} {
			g := investmentCoverageGroup(t, reanalyzed.Groups, name)
			if !g.Review || g.Limitation == "" || g.To != "Income" {
				t.Fatalf("unsupported %s must stay an explicit limited decision: %+v", name, g)
			}
		}
		selected := []string{rewardGroup.Key, interestGroup.Key}
		applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Selected: selected,
		})
		if err != nil || applied.RunID == nil || f.fake.calls != 1 || applied.Updated != 3 {
			t.Fatalf("apply historic income: %+v err=%v calls=%d", applied, err, f.fake.calls)
		}
		for i, id := range []int64{rewardA.ID, rewardB.ID, interest.ID} {
			if got := repeatReload(t, f.db, f.uid, id); got.CategoryID == nil || *got.CategoryID != incomeID {
				t.Fatalf("historic income row %d not applied: %+v", i, got)
			}
		}
		for _, id := range []int64{wallet.ID, reversal.ID, credit.ID} {
			if got := repeatReload(t, f.db, f.uid, id); got.CategoryID != nil {
				t.Fatalf("unselected unsafe row changed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != ledger {
			t.Fatalf("historic income changed cash flow or holdings")
		}
		if _, err := f.svc.UndoApply(ctx, f.uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("undo historic income failed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != ledger {
			t.Fatalf("undo changed cash flow or holdings")
		}
	})

	t.Run("buy sell proposals across accounts and undo", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := t.Context()
		var first model.Account
		if err := f.db.First(&first, f.acct).Error; err != nil {
			t.Fatal(err)
		}
		second := investmentCoverageAddAccount(t, f.db, f.uid, first.PrimaryQuoteAssetID)
		crypto, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "BUYINV", model.AssetKindCrypto, "Synthetic buy unit")
		if err != nil {
			t.Fatal(err)
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				v := categorization.Verdict{Ref: c.Ref, Confidence: .95, Reason: "synthetic investment activity"}
				switch strings.ToLower(c.BankKind + ":" + c.BankSubtype) {
				case "buy:buy":
					v.CategorySlug, v.NewName, v.Parent = "shopping", "Buy", "Investments"
				case "sell:sell":
					v.CategorySlug, v.NewName, v.Parent = "shopping", "Sell", "Investments"
				case "buy:dividend reinvestment":
					v.CategorySlug, v.NewName, v.Parent = "shopping", "Dividend Reinvestment", "Investments"
				default:
					v.CategorySlug = "groceries"
				}
				out = append(out, v)
			}
			return out
		}
		type pair struct{ sec, cash *model.Transaction }
		pairs := []pair{
			func() pair {
				s, c := investmentCoveragePair(t, f.db, f.uid, f.acct, crypto.ID, first.PrimaryQuoteAssetID, "DEBIT", "buy", "buy", 3, -1500)
				return pair{s, c}
			}(),
			func() pair {
				s, c := investmentCoveragePair(t, f.db, f.uid, second, crypto.ID, first.PrimaryQuoteAssetID, "DEBIT", "buy", "buy", 2, -900)
				return pair{s, c}
			}(),
			func() pair {
				s, c := investmentCoveragePair(t, f.db, f.uid, f.acct, crypto.ID, first.PrimaryQuoteAssetID, "CREDIT", "sell", "sell", -1, 500)
				return pair{s, c}
			}(),
			func() pair {
				s, c := investmentCoveragePair(t, f.db, f.uid, second, crypto.ID, first.PrimaryQuoteAssetID, "CREDIT", "sell", "sell", -2, 1100)
				return pair{s, c}
			}(),
			func() pair {
				s, c := investmentCoveragePair(t, f.db, f.uid, f.acct, crypto.ID, first.PrimaryQuoteAssetID, "Dividend Reinvestment", "buy", "dividend reinvestment", 1, -250)
				return pair{s, c}
			}(),
		}
		var ids []int64
		for _, p := range pairs {
			ids = append(ids, p.sec.ID, p.cash.ID)
		}
		ledger := investmentCoverageLedger(t, f.db, ids)
		start, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != 5 || f.fake.calls != 0 {
			t.Fatalf("start: %+v err=%v calls=%d", start, err, f.fake.calls)
		}
		saved := 0
		calls := 0
		key := start.AnalysisKey
		for {
			step, stepErr := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{
				Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: key,
			})
			if stepErr != nil {
				t.Fatalf("analyze: %+v err=%v", step, stepErr)
			}
			saved += step.SavedPatterns
			calls += step.Calls
			key = step.AnalysisKey
			if step.PendingPatterns == 0 {
				break
			}
			if step.Calls == 0 || calls > 4 {
				t.Fatalf("analyze stalled: %+v calls=%d", step, calls)
			}
		}
		if saved != 5 || calls != 2 || f.fake.calls != 2 {
			t.Fatalf("analyze saved=%d calls=%d fake=%d", saved, calls, f.fake.calls)
		}
		totalCandidates := 0
		reinvestCandidates := 0
		for _, batch := range f.fake.candidates {
			totalCandidates += len(batch)
			for _, c := range batch {
				if c.Count != 1 || c.TransactionName != "DEBIT" && c.TransactionName != "CREDIT" && c.TransactionName != "Dividend Reinvestment" || c.BankKind != "buy" && c.BankKind != "sell" {
					t.Fatalf("buy/sell candidate wrong: %+v", c)
				}
				if c.BankKind == "buy" && c.BankSubtype == "dividend reinvestment" {
					reinvestCandidates++
				}
			}
		}
		if totalCandidates != 5 || reinvestCandidates != 1 {
			t.Fatalf("candidate total=%d reinvest=%d want 5/1: %+v", totalCandidates, reinvestCandidates, f.fake.candidates)
		}
		preview, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || len(preview.Groups) != 3 || f.fake.calls != calls {
			t.Fatalf("preview: %+v err=%v calls=%d", preview, err, f.fake.calls)
		}
		var keys []string
		for _, g := range preview.Groups {
			wantCount := 1
			if g.Merchant == "DEBIT" || g.Merchant == "CREDIT" {
				wantCount = 2
			}
			if !g.Create || g.Parent != "Investments" || !g.ParentNew || g.Count != wantCount || g.Review == false {
				t.Fatalf("new investment category proposal wrong: %+v", g)
			}
			keys = append(keys, g.Key)
		}
		var beforeCategories int64
		if err := f.db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", f.uid, []string{"Investments", "Buy", "Sell"}).Count(&beforeCategories).Error; err != nil || beforeCategories != 0 {
			t.Fatalf("preview created categories: %d err=%v", beforeCategories, err)
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != ledger {
			t.Fatalf("preview changed ledger")
		}
		applied, err := f.organizer.Organize(ctx, f.uid, false, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Selected: keys,
		})
		if err != nil || applied.RunID == nil || applied.Updated != 10 || f.fake.calls != calls {
			t.Fatalf("apply proposals: %+v err=%v calls=%d", applied, err, f.fake.calls)
		}
		var parent model.Category
		if err := f.db.Where("user_id = ? AND name = ?", f.uid, "Investments").First(&parent).Error; err != nil || parent.ParentID != nil {
			t.Fatalf("parent category: %+v err=%v", parent, err)
		}
		var buyCat, sellCat, reinvestCat model.Category
		if err := f.db.Where("user_id = ? AND name = ? AND parent_id = ?", f.uid, "Buy", parent.ID).First(&buyCat).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Where("user_id = ? AND name = ? AND parent_id = ?", f.uid, "Sell", parent.ID).First(&sellCat).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Where("user_id = ? AND name = ? AND parent_id = ?", f.uid, "Dividend Reinvestment", parent.ID).First(&reinvestCat).Error; err != nil {
			t.Fatal(err)
		}
		var parents, buys, sells, reinvests int64
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Investments").Count(&parents)
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Buy").Count(&buys)
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Sell").Count(&sells)
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Dividend Reinvestment").Count(&reinvests)
		if parents != 1 || buys != 1 || sells != 1 || reinvests != 1 {
			t.Fatalf("categories created multiple times: parent=%d buy=%d sell=%d reinvest=%d", parents, buys, sells, reinvests)
		}
		for i, p := range pairs {
			want := buyCat.ID
			switch i {
			case 2, 3:
				want = sellCat.ID
			case 4:
				want = reinvestCat.ID
			}
			for _, row := range []*model.Transaction{p.sec, p.cash} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID == nil || *got.CategoryID != want || valueStr(got.CategorizationMethod) != "manual" || got.ReviewedAt == nil {
					t.Fatalf("pair %d leg %d wrong: %+v", i, row.ID, got)
				}
				if got.TransferPairID == nil || (row == p.sec && *got.TransferPairID != p.cash.ID) || (row == p.cash && *got.TransferPairID != p.sec.ID) {
					t.Fatalf("pair link changed: %+v", got)
				}
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != ledger {
			t.Fatalf("apply changed cash flow or holdings")
		}
		if _, err := f.organizer.UndoApply(ctx, f.uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
				t.Fatalf("undo left leg changed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != ledger {
			t.Fatalf("undo changed cash flow or holdings")
		}
		if err := f.db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", f.uid, []string{"Investments", "Buy", "Sell", "Dividend Reinvestment"}).Count(&beforeCategories).Error; err != nil || beforeCategories != 0 {
			t.Fatalf("undo kept categories: %d err=%v", beforeCategories, err)
		}
	})

	t.Run("ordinary preview keeps reviewed trade pairs and separates ambiguous flows", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := t.Context()
		var account model.Account
		if err := f.db.First(&account, f.acct).Error; err != nil {
			t.Fatal(err)
		}
		crypto, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "ORDINV", model.AssetKindCrypto, "Synthetic ordinary investment unit")
		if err != nil {
			t.Fatal(err)
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .95, Reason: "must not be called"})
			}
			return out
		}
		txs := repository.NewTransactionRepository(f.db)
		day := time.Date(2026, time.May, 12, 0, 0, 0, 0, time.UTC)
		reviewedAt := time.Date(2026, time.December, 18, 12, 0, 0, 0, time.UTC)
		base := fmt.Sprintf("ord-%d", time.Now().UnixNano())
		type pair struct{ sec, cash *model.Transaction }
		makePair := func(acct int64, name, desc, typ, subtype string, secAmount, cashAmount int64, d time.Time) pair {
			t.Helper()
			id := base + "-" + name
			sec := &model.Transaction{
				UserID: f.uid, AccountID: acct, AssetID: crypto.ID, Kind: model.KindTradeLeg,
				Amount: decimal.NewFromInt(secAmount), Description: new(desc), TransactionDate: d,
				ReviewedAt: &reviewedAt, Source: "plaid", ExternalID: new(id + ":sec"), PlaidTransactionID: new(id),
			}
			cash := &model.Transaction{
				UserID: f.uid, AccountID: acct, AssetID: account.PrimaryQuoteAssetID, Kind: model.KindTradeLeg,
				Amount: decimal.NewFromInt(cashAmount), Description: new(desc), TransactionDate: d,
				ReviewedAt: &reviewedAt, Source: "plaid", ExternalID: new(id + ":cash"), PlaidTransactionID: new(id + ":cash"),
			}
			if err := txs.CreateTradePair(ctx, sec, cash); err != nil {
				t.Fatalf("create trade pair %s: %v", name, err)
			}
			sourceFor(t, f.db, sec, "investment", fmt.Sprintf(`{"type":%q,"subtype":%q}`, typ, subtype))
			return pair{sec: sec, cash: cash}
		}
		var ids []int64
		var buys, sells []pair
		for i := range 48 {
			typ, desc, n := "buy", "DEBIT", int64(1)
			if i >= 24 {
				typ, desc, n = "sell", "CREDIT", int64(-1)
			}
			p := makePair(f.acct, fmt.Sprintf("%d", i), desc, typ, typ, n, -32*n, day.AddDate(0, 0, -(i%400)))
			ids = append(ids, p.sec.ID, p.cash.ID)
			if i < 24 {
				buys = append(buys, p)
			} else {
				sells = append(sells, p)
			}
		}
		var beforeCategories int64
		if err := f.db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", f.uid, []string{"Investments", "Buy", "Sell"}).Count(&beforeCategories).Error; err != nil || beforeCategories != 0 {
			t.Fatalf("prebuilt investment categories: count=%d err=%v", beforeCategories, err)
		}
		state := investmentCoverageState(t, f.db, ids)
		ordinary, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil {
			t.Fatalf("ordinary preview: %v", err)
		}
		if f.fake.calls != 0 || ordinary.Calls != 0 || ordinary.PendingPatterns != 0 || ordinary.SavedPatterns != 0 {
			t.Fatalf("ordinary preview called model: fake=%d result=%+v", f.fake.calls, ordinary)
		}
		if after := investmentCoverageState(t, f.db, ids); after != state {
			t.Fatalf("ordinary preview wrote rows:\nbefore=%s\nafter=%s", state, after)
		}
		collectTrades := func(groups []service.PatternGroup) (buyKeys, sellKeys, flowKeys []string, tradeTotal, flowTotal int) {
			t.Helper()
			for _, g := range groups {
				switch g.Evidence {
				case "buy buy":
					if g.Count != 24 || g.Amount.String() != "-768" || !g.Review || g.ReviewOnly || g.FromID != 0 || g.To != "Uncategorized" || g.Create {
						t.Fatalf("ordinary buy proposal wrong: %+v", g)
					}
					buyKeys = append(buyKeys, g.Key)
					tradeTotal += g.Count
				case "sell sell":
					if g.Count != 24 || g.Amount.String() != "768" || !g.Review || g.ReviewOnly || g.FromID != 0 || g.To != "Uncategorized" || g.Create {
						t.Fatalf("ordinary sell proposal wrong: %+v", g)
					}
					sellKeys = append(sellKeys, g.Key)
					tradeTotal += g.Count
				case "transfer transfer":
					if g.Count != 4 || g.ReviewOnly {
						t.Fatalf("ordinary ambiguous flow group wrong: %+v", g)
					}
					flowKeys = append(flowKeys, g.Key)
					flowTotal += g.Count
				default:
					t.Fatalf("unexpected ordinary group: %+v", g)
				}
			}
			return
		}
		buyKeys, sellKeys, flowKeys, tradeTotal, flowTotal := collectTrades(ordinary.Groups)
		if len(ordinary.Groups) != 2 || len(buyKeys) != 1 || len(sellKeys) != 1 || tradeTotal != 48 || len(flowKeys) != 0 || flowTotal != 0 {
			t.Fatalf("ordinary groups=%d buys=%d sells=%d tradeTotal=%d flows=%d flowTotal=%d", len(ordinary.Groups), len(buyKeys), len(sellKeys), tradeTotal, len(flowKeys), flowTotal)
		}

		// Distinct-name ambiguous transfer flows stay separate from the trade pairs.
		var flowIDs []int64
		for i := range 8 {
			desc, n := "DEBIT FLOW", int64(-1)
			if i >= 4 {
				desc, n = "CREDIT FLOW", int64(1)
			}
			row := mkTxn(t, f.db, f.uid, f.acct, withDescription(desc), func(r *model.Transaction) {
				r.Amount = decimal.NewFromInt(n)
				r.AssetID = crypto.ID
				r.ReviewedAt = &reviewedAt
			})
			sourceFor(t, f.db, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
			flowIDs = append(flowIDs, row.ID)
		}
		ids = append(ids, flowIDs...)
		allLedger := investmentCoverageLedger(t, f.db, ids)
		allState := investmentCoverageState(t, f.db, ids)
		mixed, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil {
			t.Fatalf("mixed ordinary preview: %v", err)
		}
		if f.fake.calls != 0 || mixed.Calls != 0 || mixed.PendingPatterns != 2 || mixed.SavedPatterns != 0 {
			t.Fatalf("mixed ordinary preview called model: fake=%d result=%+v", f.fake.calls, mixed)
		}
		if after := investmentCoverageState(t, f.db, ids); after != allState {
			t.Fatalf("mixed ordinary preview wrote rows")
		}
		buyKeys, sellKeys, flowKeys, tradeTotal, flowTotal = collectTrades(mixed.Groups)
		if len(mixed.Groups) != 4 || len(buyKeys) != 1 || len(sellKeys) != 1 || tradeTotal != 48 || len(flowKeys) != 2 || flowTotal != 8 {
			t.Fatalf("mixed ordinary groups=%d buys=%d sells=%d tradeTotal=%d flows=%d flowTotal=%d", len(mixed.Groups), len(buyKeys), len(sellKeys), tradeTotal, len(flowKeys), flowTotal)
		}
		checkPair := func(p pair, want int64, desc string) {
			t.Helper()
			for _, row := range []*model.Transaction{p.sec, p.cash} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID == nil || *got.CategoryID != want || valueStr(got.CategorizationMethod) != "manual" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
					t.Fatalf("%s leg %d wrong: %+v", desc, row.ID, got)
				}
				if got.TransferPairID == nil || (row == p.sec && *got.TransferPairID != p.cash.ID) || (row == p.cash && *got.TransferPairID != p.sec.ID) {
					t.Fatalf("%s pair link changed: %+v", desc, got)
				}
			}
		}

		// One selection and one creation cover all 24 buy pairs (48 legs) without
		// touching the unselected sells or same-name ambiguous flows.
		buyOnly, err := f.organizer.Organize(ctx, f.uid, false, service.PatternRequest{
			Selected: []string{buyKeys[0]},
			Creates:  map[string]service.PatternCategory{buyKeys[0]: {Name: "Buy", ParentName: "Investments"}},
		})
		if err != nil || buyOnly.RunID == nil || buyOnly.Updated != 48 || f.fake.calls != 0 {
			t.Fatalf("ordinary buy-only apply: %+v err=%v calls=%d", buyOnly, err, f.fake.calls)
		}
		var buyOnlyParent, buyOnlyCat model.Category
		if err := f.db.Where("user_id = ? AND name = ?", f.uid, "Investments").First(&buyOnlyParent).Error; err != nil || buyOnlyParent.ParentID != nil {
			t.Fatalf("buy-only parent category: %+v err=%v", buyOnlyParent, err)
		}
		if err := f.db.Where("user_id = ? AND name = ? AND parent_id = ?", f.uid, "Buy", buyOnlyParent.ID).First(&buyOnlyCat).Error; err != nil {
			t.Fatal(err)
		}
		var buyOnlyParents, buyOnlyBuys, buyOnlySells int64
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Investments").Count(&buyOnlyParents)
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Buy").Count(&buyOnlyBuys)
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Sell").Count(&buyOnlySells)
		if buyOnlyParents != 1 || buyOnlyBuys != 1 || buyOnlySells != 0 {
			t.Fatalf("buy-only categories wrong: parent=%d buy=%d sell=%d", buyOnlyParents, buyOnlyBuys, buyOnlySells)
		}
		for i, p := range buys {
			checkPair(p, buyOnlyCat.ID, fmt.Sprintf("buy-only-%d", i))
		}
		for i, p := range sells {
			for _, row := range []*model.Transaction{p.sec, p.cash} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
					t.Fatalf("unselected sell-%d leg changed by buy-only apply: %+v", i, got)
				}
			}
		}
		for _, id := range flowIDs {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("unselected ambiguous flow changed by buy-only apply: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != allLedger {
			t.Fatalf("buy-only apply changed cash flow or holdings")
		}
		if _, err := f.organizer.UndoApply(ctx, f.uid, *buyOnly.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("buy-only undo left row changed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != allLedger {
			t.Fatalf("buy-only undo changed cash flow or holdings")
		}
		if err := f.db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", f.uid, []string{"Investments", "Buy", "Sell"}).Count(&beforeCategories).Error; err != nil || beforeCategories != 0 {
			t.Fatalf("buy-only undo kept categories: count=%d err=%v", beforeCategories, err)
		}
		stateAfterUndo := investmentCoverageState(t, f.db, ids)
		staleCreates := map[string]service.PatternCategory{
			buyKeys[0]:  {Name: "Buy", ParentName: "Investments"},
			sellKeys[0]: {Name: "Sell", ParentName: "Investments"},
		}
		if _, err := f.organizer.Organize(ctx, f.uid, false, service.PatternRequest{
			Selected: []string{buyKeys[0], sellKeys[0]}, Creates: staleCreates,
		}); !errors.Is(err, service.ErrPatternChanged) || f.fake.calls != 0 {
			t.Fatalf("stale ordinary keys after undo: err=%v calls=%d", err, f.fake.calls)
		}
		if after := investmentCoverageState(t, f.db, ids); after != stateAfterUndo {
			t.Fatalf("stale ordinary apply wrote rows")
		}
		refreshed, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || f.fake.calls != 0 || refreshed.Calls != 0 || refreshed.PendingPatterns != 2 {
			t.Fatalf("refreshed ordinary preview: %+v err=%v calls=%d", refreshed, err, f.fake.calls)
		}
		if after := investmentCoverageState(t, f.db, ids); after != stateAfterUndo {
			t.Fatalf("refreshed ordinary preview wrote rows")
		}
		buyKeys, sellKeys, flowKeys, tradeTotal, flowTotal = collectTrades(refreshed.Groups)
		if len(refreshed.Groups) != 4 || len(buyKeys) != 1 || len(sellKeys) != 1 || tradeTotal != 48 || len(flowKeys) != 2 || flowTotal != 8 {
			t.Fatalf("refreshed ordinary groups=%d buys=%d sells=%d tradeTotal=%d flows=%d flowTotal=%d", len(refreshed.Groups), len(buyKeys), len(sellKeys), tradeTotal, len(flowKeys), flowTotal)
		}

		// Selecting both grouped proposals covers all 96 legs and creates each category once.
		creates := map[string]service.PatternCategory{
			buyKeys[0]:  {Name: "Buy", ParentName: "Investments"},
			sellKeys[0]: {Name: "Sell", ParentName: "Investments"},
		}
		selected := []string{buyKeys[0], sellKeys[0]}
		applied, err := f.organizer.Organize(ctx, f.uid, false, service.PatternRequest{Selected: selected, Creates: creates})
		if err != nil || applied.RunID == nil || applied.Updated != 96 || f.fake.calls != 0 {
			t.Fatalf("ordinary apply trades: %+v err=%v calls=%d", applied, err, f.fake.calls)
		}
		var parent model.Category
		if err := f.db.Where("user_id = ? AND name = ?", f.uid, "Investments").First(&parent).Error; err != nil || parent.ParentID != nil {
			t.Fatalf("parent category: %+v err=%v", parent, err)
		}
		var buyCat, sellCat model.Category
		if err := f.db.Where("user_id = ? AND name = ? AND parent_id = ?", f.uid, "Buy", parent.ID).First(&buyCat).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Where("user_id = ? AND name = ? AND parent_id = ?", f.uid, "Sell", parent.ID).First(&sellCat).Error; err != nil {
			t.Fatal(err)
		}
		var parents, buyCount, sellCount int64
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Investments").Count(&parents)
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Buy").Count(&buyCount)
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Sell").Count(&sellCount)
		if parents != 1 || buyCount != 1 || sellCount != 1 {
			t.Fatalf("ordinary categories duplicated: parent=%d buy=%d sell=%d", parents, buyCount, sellCount)
		}
		for i, p := range buys {
			checkPair(p, buyCat.ID, fmt.Sprintf("buy-%d", i))
		}
		for i, p := range sells {
			checkPair(p, sellCat.ID, fmt.Sprintf("sell-%d", i))
		}
		for _, id := range flowIDs {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("unselected ambiguous flow changed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != allLedger {
			t.Fatalf("ordinary apply changed cash flow or holdings")
		}
		if _, err := f.organizer.UndoApply(ctx, f.uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("ordinary undo left row changed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != allLedger {
			t.Fatalf("ordinary undo changed cash flow or holdings")
		}
		if err := f.db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", f.uid, []string{"Investments", "Buy", "Sell"}).Count(&beforeCategories).Error; err != nil || beforeCategories != 0 {
			t.Fatalf("ordinary undo kept categories: count=%d err=%v", beforeCategories, err)
		}

		// A provider buy with dividend reinvestment subtype stays its own
		// group, distinct from ordinary buys and sells even with the same name.
		reinvest := makePair(f.acct, "reinvest", "DIVIDEND REINVESTMENT", "buy", "dividend reinvestment", 2, -64, day)
		ids = append(ids, reinvest.sec.ID, reinvest.cash.ID)
		reinvestLedger := investmentCoverageLedger(t, f.db, ids)
		reinvestPreview, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || f.fake.calls != 0 || reinvestPreview.Calls != 0 || reinvestPreview.PendingPatterns != 2 {
			t.Fatalf("reinvest ordinary preview: %+v err=%v calls=%d", reinvestPreview, err, f.fake.calls)
		}
		var reinvestGroup *service.PatternGroup
		for i := range reinvestPreview.Groups {
			g := &reinvestPreview.Groups[i]
			if g.Evidence == "buy dividend reinvestment" {
				if reinvestGroup != nil {
					t.Fatalf("duplicate reinvest group: %+v", g)
				}
				reinvestGroup = g
			}
		}
		if reinvestGroup == nil || reinvestGroup.Count != 1 || !reinvestGroup.Review || reinvestGroup.ReviewOnly || reinvestGroup.Create || reinvestGroup.FromID != 0 {
			t.Fatalf("dividend reinvestment group missing or wrong: %+v", reinvestGroup)
		}
		appliedReinvest, err := f.organizer.Organize(ctx, f.uid, false, service.PatternRequest{
			Selected: []string{reinvestGroup.Key},
			Creates: map[string]service.PatternCategory{
				reinvestGroup.Key: {Name: "Dividend Reinvestment", ParentName: "Investments"},
			},
		})
		if err != nil || appliedReinvest.RunID == nil || appliedReinvest.Updated != 2 {
			t.Fatalf("apply dividend reinvestment: %+v err=%v", appliedReinvest, err)
		}
		var reinvestCat model.Category
		if err := f.db.Where("user_id = ? AND name = ?", f.uid, "Dividend Reinvestment").First(&reinvestCat).Error; err != nil {
			t.Fatal(err)
		}
		for _, row := range []*model.Transaction{reinvest.sec, reinvest.cash} {
			got := repeatReload(t, f.db, f.uid, row.ID)
			if got.CategoryID == nil || *got.CategoryID != reinvestCat.ID || valueStr(got.CategorizationMethod) != "manual" {
				t.Fatalf("dividend reinvestment leg wrong: %+v", got)
			}
		}
		for _, id := range ids[:len(ids)-2] {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
				t.Fatalf("unselected row changed by reinvest apply: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != reinvestLedger {
			t.Fatalf("dividend reinvestment apply changed cash flow or holdings")
		}
		if _, err := f.organizer.UndoApply(ctx, f.uid, *appliedReinvest.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("dividend reinvestment undo failed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != reinvestLedger {
			t.Fatalf("dividend reinvestment undo changed cash flow or holdings")
		}

		// Same-purpose reviewed trades merge across accounts in ordinary Organize.
		secondAccount := investmentCoverageAddAccount(t, f.db, f.uid, account.PrimaryQuoteAssetID)
		makePair(secondAccount, "other-account", "DEBIT", "buy", "buy", 1, -32, day)
		crossPreview, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || f.fake.calls != 0 || crossPreview.Calls != 0 || crossPreview.PendingPatterns != 2 {
			t.Fatalf("cross-account ordinary preview: %+v err=%v calls=%d", crossPreview, err, f.fake.calls)
		}
		buyGroups := 0
		buyPairCount := 0
		for _, g := range crossPreview.Groups {
			if g.Evidence == "buy buy" {
				buyGroups++
				buyPairCount += g.Count
			}
		}
		if buyGroups != 1 || buyPairCount != 25 {
			t.Fatalf("cross-account ordinary buys not merged: groups=%d count=%d all=%+v", buyGroups, buyPairCount, crossPreview.Groups)
		}
	})

	t.Run("ordinary preview groups unreviewed trades with pending analysis", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := t.Context()
		var account model.Account
		if err := f.db.First(&account, f.acct).Error; err != nil {
			t.Fatal(err)
		}
		crypto, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "ORDUNREV", model.AssetKindCrypto, "Synthetic unreviewed ordinary investment unit")
		if err != nil {
			t.Fatal(err)
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				slug, reason := "transportation", "synthetic extra merchant"
				switch strings.ToLower(c.BankKind) {
				case "buy":
					slug, reason = "groceries", "synthetic buy"
				case "sell":
					slug, reason = "shopping", "synthetic sell"
				}
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .95, Reason: reason})
			}
			return out
		}
		txs := repository.NewTransactionRepository(f.db)
		day := time.Date(2026, time.May, 12, 0, 0, 0, 0, time.UTC)
		reviewedAt := time.Date(2026, time.December, 18, 12, 0, 0, 0, time.UTC)
		base := fmt.Sprintf("ord-unrev-%d", time.Now().UnixNano())
		type pair struct{ sec, cash *model.Transaction }
		makePair := func(acct int64, name, desc, typ, subtype string, secAmount, cashAmount int64, d time.Time) pair {
			t.Helper()
			id := base + "-" + name
			sec := &model.Transaction{
				UserID: f.uid, AccountID: acct, AssetID: crypto.ID, Kind: model.KindTradeLeg,
				Amount: decimal.NewFromInt(secAmount), Description: new(desc), TransactionDate: d,
				Source: "plaid", ExternalID: new(id + ":sec"), PlaidTransactionID: new(id),
			}
			cash := &model.Transaction{
				UserID: f.uid, AccountID: acct, AssetID: account.PrimaryQuoteAssetID, Kind: model.KindTradeLeg,
				Amount: decimal.NewFromInt(cashAmount), Description: new(desc), TransactionDate: d,
				Source: "plaid", ExternalID: new(id + ":cash"), PlaidTransactionID: new(id + ":cash"),
			}
			if err := txs.CreateTradePair(ctx, sec, cash); err != nil {
				t.Fatalf("create unreviewed trade pair %s: %v", name, err)
			}
			sourceFor(t, f.db, sec, "investment", fmt.Sprintf(`{"type":%q,"subtype":%q}`, typ, subtype))
			return pair{sec: sec, cash: cash}
		}
		var ids []int64
		var buys, sells []pair
		for i := range 48 {
			typ, desc, n := "buy", "DEBIT", int64(1)
			if i >= 24 {
				typ, desc, n = "sell", "CREDIT", int64(-1)
			}
			p := makePair(f.acct, fmt.Sprintf("%d", i), desc, typ, typ, n, -32*n, day.AddDate(0, 0, -(i%400)))
			ids = append(ids, p.sec.ID, p.cash.ID)
			if i < 24 {
				buys = append(buys, p)
			} else {
				sells = append(sells, p)
			}
		}
		// A separate unreviewed bank merchant keeps ordinary pending analysis
		// non-empty and must stay out of the trade groups.
		extra := mkTxn(t, f.db, f.uid, f.acct, withDescription("Synthetic Extra Merchant"), func(r *model.Transaction) {
			r.MerchantName = new("Synthetic Extra Merchant")
			r.Amount = decimal.NewFromInt(-12)
			r.AssetID = account.PrimaryQuoteAssetID
		})
		sourceFor(t, f.db, extra, "bank", weakBank)
		ids = append(ids, extra.ID)
		for _, p := range append(append([]pair(nil), buys...), sells...) {
			for _, row := range []*model.Transaction{p.sec, p.cash} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.ReviewedAt != nil || got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
					t.Fatalf("seeded unreviewed leg lost its state: %+v", got)
				}
			}
		}
		var beforeCategories int64
		if err := f.db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", f.uid, []string{"Investments", "Buy", "Sell"}).Count(&beforeCategories).Error; err != nil || beforeCategories != 0 {
			t.Fatalf("prebuilt investment categories: count=%d err=%v", beforeCategories, err)
		}
		state := investmentCoverageState(t, f.db, ids)
		ordinary, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil {
			t.Fatalf("unreviewed ordinary preview: %v", err)
		}
		if f.fake.calls != 0 || ordinary.Calls != 0 || ordinary.PendingPatterns != 49 || ordinary.SavedPatterns != 0 {
			t.Fatalf("unreviewed ordinary preview called model or changed pending: fake=%d result=%+v", f.fake.calls, ordinary)
		}
		if after := investmentCoverageState(t, f.db, ids); after != state {
			t.Fatalf("unreviewed ordinary preview wrote rows:\nbefore=%s\nafter=%s", state, after)
		}
		collectTrades := func(groups []service.PatternGroup) (buyKeys, sellKeys, flowKeys []string, tradeTotal, flowTotal int) {
			t.Helper()
			for _, g := range groups {
				switch g.Evidence {
				case "buy buy":
					if g.Count != 24 || g.Amount.String() != "-768" || !g.Review || g.ReviewOnly || g.FromID != 0 || g.To != "Uncategorized" || g.Create || g.Unreviewed != 0 || strings.Contains(g.Reason, "Reviewed") {
						t.Fatalf("unreviewed buy proposal wrong: %+v", g)
					}
					buyKeys = append(buyKeys, g.Key)
					tradeTotal += g.Count
				case "sell sell":
					if g.Count != 24 || g.Amount.String() != "768" || !g.Review || g.ReviewOnly || g.FromID != 0 || g.To != "Uncategorized" || g.Create || g.Unreviewed != 0 || strings.Contains(g.Reason, "Reviewed") {
						t.Fatalf("unreviewed sell proposal wrong: %+v", g)
					}
					sellKeys = append(sellKeys, g.Key)
					tradeTotal += g.Count
				case "transfer transfer":
					if g.Count != 4 || g.ReviewOnly {
						t.Fatalf("ordinary ambiguous flow group wrong: %+v", g)
					}
					flowKeys = append(flowKeys, g.Key)
					flowTotal += g.Count
				default:
					if g.Merchant != "Synthetic Extra Merchant" && g.Count != 1 {
						t.Fatalf("unexpected ordinary group: %+v", g)
					}
				}
			}
			return
		}
		buyKeys, sellKeys, flowKeys, tradeTotal, flowTotal := collectTrades(ordinary.Groups)
		if len(ordinary.Groups) != 3 || len(buyKeys) != 1 || len(sellKeys) != 1 || tradeTotal != 48 || len(flowKeys) != 0 || flowTotal != 0 {
			t.Fatalf("unreviewed ordinary groups=%d buys=%d sells=%d tradeTotal=%d flows=%d flowTotal=%d", len(ordinary.Groups), len(buyKeys), len(sellKeys), tradeTotal, len(flowKeys), flowTotal)
		}
		// Distinct-name ambiguous reviewed flows stay separate from the unreviewed trades.
		var flowIDs []int64
		for i := range 8 {
			desc, n := "DEBIT FLOW", int64(-1)
			if i >= 4 {
				desc, n = "CREDIT FLOW", int64(1)
			}
			row := mkTxn(t, f.db, f.uid, f.acct, withDescription(desc), func(r *model.Transaction) {
				r.Amount = decimal.NewFromInt(n)
				r.AssetID = crypto.ID
				r.ReviewedAt = &reviewedAt
			})
			sourceFor(t, f.db, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
			flowIDs = append(flowIDs, row.ID)
		}
		ids = append(ids, flowIDs...)
		allLedger := investmentCoverageLedger(t, f.db, ids)
		allState := investmentCoverageState(t, f.db, ids)
		mixed, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil {
			t.Fatalf("mixed unreviewed ordinary preview: %v", err)
		}
		if f.fake.calls != 0 || mixed.Calls != 0 || mixed.PendingPatterns != 51 || mixed.SavedPatterns != 0 {
			t.Fatalf("mixed unreviewed ordinary preview called model: fake=%d result=%+v", f.fake.calls, mixed)
		}
		if after := investmentCoverageState(t, f.db, ids); after != allState {
			t.Fatalf("mixed unreviewed ordinary preview wrote rows")
		}
		buyKeys, sellKeys, flowKeys, tradeTotal, flowTotal = collectTrades(mixed.Groups)
		if len(mixed.Groups) != 5 || len(buyKeys) != 1 || len(sellKeys) != 1 || tradeTotal != 48 || len(flowKeys) != 2 || flowTotal != 8 {
			t.Fatalf("mixed unreviewed ordinary groups=%d buys=%d sells=%d tradeTotal=%d flows=%d flowTotal=%d", len(mixed.Groups), len(buyKeys), len(sellKeys), tradeTotal, len(flowKeys), flowTotal)
		}
		checkUnreviewedPair := func(p pair, want int64, desc string) {
			t.Helper()
			for _, row := range []*model.Transaction{p.sec, p.cash} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID == nil || *got.CategoryID != want || valueStr(got.CategorizationMethod) != "manual" || got.ReviewedAt == nil {
					t.Fatalf("%s leg %d wrong: %+v", desc, row.ID, got)
				}
				if got.TransferPairID == nil || (row == p.sec && *got.TransferPairID != p.cash.ID) || (row == p.cash && *got.TransferPairID != p.sec.ID) {
					t.Fatalf("%s pair link changed: %+v", desc, got)
				}
			}
		}
		// One ordinary selection covers all 24 unreviewed buy pairs (48 legs)
		// without sending an analyze request or touching unselected rows.
		buyOnly, err := f.organizer.Organize(ctx, f.uid, false, service.PatternRequest{
			Selected: []string{buyKeys[0]},
			Creates:  map[string]service.PatternCategory{buyKeys[0]: {Name: "Buy", ParentName: "Investments"}},
		})
		if err != nil || buyOnly.RunID == nil || buyOnly.Updated != 48 || f.fake.calls != 0 {
			t.Fatalf("unreviewed ordinary buy-only apply: %+v err=%v calls=%d", buyOnly, err, f.fake.calls)
		}
		var buyOnlyParent, buyOnlyCat model.Category
		if err := f.db.Where("user_id = ? AND name = ?", f.uid, "Investments").First(&buyOnlyParent).Error; err != nil || buyOnlyParent.ParentID != nil {
			t.Fatalf("buy-only parent category: %+v err=%v", buyOnlyParent, err)
		}
		if err := f.db.Where("user_id = ? AND name = ? AND parent_id = ?", f.uid, "Buy", buyOnlyParent.ID).First(&buyOnlyCat).Error; err != nil {
			t.Fatal(err)
		}
		var buyOnlyParents, buyOnlyBuys, buyOnlySells int64
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Investments").Count(&buyOnlyParents)
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Buy").Count(&buyOnlyBuys)
		f.db.Model(&model.Category{}).Where("user_id = ? AND name = ?", f.uid, "Sell").Count(&buyOnlySells)
		if buyOnlyParents != 1 || buyOnlyBuys != 1 || buyOnlySells != 0 {
			t.Fatalf("unreviewed buy-only categories wrong: parent=%d buy=%d sell=%d", buyOnlyParents, buyOnlyBuys, buyOnlySells)
		}
		for i, p := range buys {
			checkUnreviewedPair(p, buyOnlyCat.ID, fmt.Sprintf("unreviewed-buy-only-%d", i))
		}
		for i, p := range sells {
			for _, row := range []*model.Transaction{p.sec, p.cash} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
					t.Fatalf("unselected unreviewed sell-%d leg changed by buy-only apply: %+v", i, got)
				}
			}
		}
		for _, id := range flowIDs {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("unselected ambiguous flow changed by buy-only apply: %+v", got)
			}
		}
		if got := repeatReload(t, f.db, f.uid, extra.ID); got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
			t.Fatalf("unselected pending merchant changed by buy-only apply: %+v", got)
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != allLedger {
			t.Fatalf("unreviewed buy-only apply changed cash flow or holdings")
		}
		if _, err := f.organizer.UndoApply(ctx, f.uid, *buyOnly.RunID); err != nil {
			t.Fatal(err)
		}
		for i, p := range buys {
			for _, row := range []*model.Transaction{p.sec, p.cash} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
					t.Fatalf("unreviewed buy-only undo left buy-%d leg changed: %+v", i, got)
				}
				if got.TransferPairID == nil || (row == p.sec && *got.TransferPairID != p.cash.ID) || (row == p.cash && *got.TransferPairID != p.sec.ID) {
					t.Fatalf("unreviewed buy-only undo changed pair link: %+v", got)
				}
			}
		}
		for i, p := range sells {
			for _, row := range []*model.Transaction{p.sec, p.cash} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
					t.Fatalf("unreviewed buy-only undo left sell-%d leg changed: %+v", i, got)
				}
			}
		}
		for _, id := range flowIDs {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
				t.Fatalf("unreviewed buy-only undo left flow changed: %+v", got)
			}
		}
		if got := repeatReload(t, f.db, f.uid, extra.ID); got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
			t.Fatalf("unreviewed buy-only undo left extra merchant changed: %+v", got)
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != allLedger {
			t.Fatalf("unreviewed buy-only undo changed cash flow or holdings")
		}
		if err := f.db.Model(&model.Category{}).Where("user_id = ? AND name IN ?", f.uid, []string{"Investments", "Buy", "Sell"}).Count(&beforeCategories).Error; err != nil || beforeCategories != 0 {
			t.Fatalf("unreviewed buy-only undo kept categories: count=%d err=%v", beforeCategories, err)
		}
		stateAfterUndo := investmentCoverageState(t, f.db, ids)
		staleCreates := map[string]service.PatternCategory{
			buyKeys[0]:  {Name: "Buy", ParentName: "Investments"},
			sellKeys[0]: {Name: "Sell", ParentName: "Investments"},
		}
		if _, err := f.organizer.Organize(ctx, f.uid, false, service.PatternRequest{
			Selected: []string{buyKeys[0], sellKeys[0]}, Creates: staleCreates,
		}); !errors.Is(err, service.ErrPatternChanged) || f.fake.calls != 0 {
			t.Fatalf("stale unreviewed ordinary keys after undo: err=%v calls=%d", err, f.fake.calls)
		}
		if after := investmentCoverageState(t, f.db, ids); after != stateAfterUndo {
			t.Fatalf("stale unreviewed ordinary apply wrote rows")
		}
		// A fresh preview reuses any existing groups and keeps zero writes.
		refreshed, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || f.fake.calls != 0 || refreshed.Calls != 0 || refreshed.PendingPatterns != 51 {
			t.Fatalf("refreshed unreviewed ordinary preview: %+v err=%v calls=%d", refreshed, err, f.fake.calls)
		}
		if after := investmentCoverageState(t, f.db, ids); after != stateAfterUndo {
			t.Fatalf("refreshed unreviewed ordinary preview wrote rows")
		}
		buyKeys, sellKeys, flowKeys, tradeTotal, flowTotal = collectTrades(refreshed.Groups)
		if len(refreshed.Groups) != 5 || len(buyKeys) != 1 || len(sellKeys) != 1 || tradeTotal != 48 || len(flowKeys) != 2 || flowTotal != 8 {
			t.Fatalf("refreshed unreviewed ordinary groups=%d buys=%d sells=%d tradeTotal=%d flows=%d flowTotal=%d", len(refreshed.Groups), len(buyKeys), len(sellKeys), tradeTotal, len(flowKeys), flowTotal)
		}
		// Ordinary Analyze still uses the per-pair analysis evidence; cached
		// suggestions merge only while compatible and split when they conflict.
		analyzed := refreshed
		for analyzed.PendingPatterns > 0 {
			beforeCalls := f.fake.calls
			next, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{Analyze: true, AnalysisKey: analyzed.AnalysisKey})
			if err != nil || f.fake.calls != beforeCalls+1 || next.Calls != 1 || next.PendingPatterns >= analyzed.PendingPatterns {
				t.Fatalf("ordinary analyze batch: next=%+v err=%v fake=%d before=%d", next, err, f.fake.calls, beforeCalls)
			}
			analyzed = next
		}
		if analyzed.PendingPatterns != 0 || f.fake.calls != 3 || len(f.fake.candidates) != 3 {
			t.Fatalf("ordinary analyze did not preserve per-pair analysis tasks: calls=%d batches=%d result=%+v", f.fake.calls, len(f.fake.candidates), analyzed)
		}
		inputCounts := map[string]int{}
		totalInput := 0
		for _, batch := range f.fake.candidates {
			for _, c := range batch {
				totalInput++
				kind := strings.ToLower(c.BankKind)
				if kind == "transfer" {
					// The two reviewed generic transfer groups stay one task each
					// covering all four rows.
					if c.Count != 4 {
						t.Fatalf("reviewed transfer task count=%d candidate=%+v", c.Count, c)
					}
					inputCounts["other"]++
					continue
				}
				if c.Count != 1 {
					t.Fatalf("analysis candidate merged trade pairs: count=%d candidate=%+v", c.Count, c)
				}
				if kind != "buy" && kind != "sell" {
					kind = "other"
				}
				inputCounts[kind]++
			}
		}
		if totalInput != 51 || inputCounts["buy"] != 24 || inputCounts["sell"] != 24 || inputCounts["other"] != 3 {
			t.Fatalf("analysis model inputs changed: total=%d kinds=%v", totalInput, inputCounts)
		}
		if after := investmentCoverageState(t, f.db, ids); after != stateAfterUndo {
			t.Fatalf("ordinary analyze preview wrote transaction rows")
		}
		collectCached := func(groups []service.PatternGroup) map[string]service.PatternGroup {
			t.Helper()
			out := map[string]service.PatternGroup{}
			for _, g := range groups {
				if g.Evidence == "buy buy" || g.Evidence == "sell sell" {
					out[g.Evidence+"|"+g.To] = g
				}
			}
			return out
		}
		cachedGroups := collectCached(analyzed.Groups)
		buySuggestion, buyOK := cachedGroups["buy buy|Groceries"]
		sellSuggestion, sellOK := cachedGroups["sell sell|Shopping"]
		if !buyOK || !sellOK || buySuggestion.Count != 24 || buySuggestion.Amount.String() != "-768" || sellSuggestion.Count != 24 || sellSuggestion.Amount.String() != "768" || buySuggestion.Review || sellSuggestion.Review {
			t.Fatalf("cached trade suggestions wrong: buy=%+v sell=%+v all=%+v", buySuggestion, sellSuggestion, analyzed.Groups)
		}
		beforeCacheCalls := f.fake.calls
		reused, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || f.fake.calls != beforeCacheCalls || reused.Calls != 0 || reused.PendingPatterns != 0 {
			t.Fatalf("cached ordinary preview was not reused: calls=%d want=%d result=%+v err=%v", f.fake.calls, beforeCacheCalls, reused, err)
		}
		var verdict model.AICategorizationVerdict
		groceriesID := categorySlugID(t, f.db, "groceries")
		if err := f.db.Where("user_id = ? AND category_id = ?", f.uid, groceriesID).First(&verdict).Error; err != nil {
			t.Fatalf("find cached buy verdict: %v", err)
		}
		var verdictPattern categorization.Verdict
		if verdict.Pattern == nil || json.Unmarshal([]byte(*verdict.Pattern), &verdictPattern) != nil {
			t.Fatalf("decode cached buy verdict: %+v", verdict)
		}
		verdictPattern.CategorySlug = "shopping"
		encoded, err := json.Marshal(verdictPattern)
		if err != nil {
			t.Fatal(err)
		}
		shoppingID := categorySlugID(t, f.db, "shopping")
		if err := f.db.Model(&model.AICategorizationVerdict{}).Where("id = ?", verdict.ID).Updates(map[string]any{
			"category_id": shoppingID, "pattern": string(encoded),
		}).Error; err != nil {
			t.Fatal(err)
		}
		conflicted, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || f.fake.calls != beforeCacheCalls || conflicted.Calls != 0 || conflicted.PendingPatterns != 0 {
			t.Fatalf("conflicting cached ordinary preview called model: calls=%d result=%+v err=%v", f.fake.calls, conflicted, err)
		}
		var buyOne, buyRest *service.PatternGroup
		for i := range conflicted.Groups {
			g := &conflicted.Groups[i]
			if g.Evidence != "buy buy" {
				continue
			}
			switch g.To {
			case "Shopping":
				buyOne = g
			case "Groceries":
				buyRest = g
			default:
				t.Fatalf("unexpected conflicted buy suggestion: %+v", g)
			}
		}
		if buyOne == nil || buyRest == nil || buyOne.Count != 1 || buyOne.Amount.String() != "-32" || buyRest.Count != 23 || buyRest.Amount.String() != "-736" {
			t.Fatalf("conflicting trade suggestions were not kept separate: one=%+v rest=%+v all=%+v", buyOne, buyRest, conflicted.Groups)
		}
		// Reinvest, another account and an existing manual decision stay separate.
		makePair(f.acct, "unreviewed-reinvest", "DIVIDEND REINVESTMENT", "buy", "dividend reinvestment", 2, -64, day)
		secondAccount := investmentCoverageAddAccount(t, f.db, f.uid, account.PrimaryQuoteAssetID)
		makePair(secondAccount, "unreviewed-other-account", "DEBIT", "buy", "buy", 1, -32, day)
		decided := makePair(f.acct, "existing-decision", "DEBIT", "buy", "buy", 1, -32, day)
		groceriesCat := categorySlugID(t, f.db, "groceries")
		for _, row := range []*model.Transaction{decided.sec, decided.cash} {
			if err := f.db.Model(&model.Transaction{}).Where("id = ?", row.ID).Updates(map[string]any{
				"category_id": groceriesCat, "categorization_method": "manual", "reviewed_at": reviewedAt,
			}).Error; err != nil {
				t.Fatal(err)
			}
		}
		beforeSeparatedCalls := f.fake.calls
		separated, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || f.fake.calls != beforeSeparatedCalls || separated.Calls != 0 {
			t.Fatalf("separated unreviewed preview called model: calls=%d want=%d result=%+v err=%v", f.fake.calls, beforeSeparatedCalls, separated, err)
		}
		var reinvestGroup, otherGroup *service.PatternGroup
		buyCount, buyAmount := 0, decimal.Zero
		for i := range separated.Groups {
			g := &separated.Groups[i]
			switch {
			case g.Evidence == "buy dividend reinvestment":
				reinvestGroup = g
			case g.Evidence == "buy buy" && g.AccountID == secondAccount:
				otherGroup = g
			case g.Evidence == "buy buy":
				buyCount += g.Count
				buyAmount = buyAmount.Add(g.Amount)
			}
		}
		if reinvestGroup == nil || reinvestGroup.Count != 1 || reinvestGroup.AccountID != f.acct ||
			otherGroup == nil || otherGroup.Count != 1 || otherGroup.AccountID != secondAccount ||
			buyCount != 24 || buyAmount.String() != "-768" || separated.PendingPatterns != 2 {
			t.Fatalf("unreviewed separation wrong: reinvest=%+v other=%+v buys=%d amount=%s pending=%d all=%+v",
				reinvestGroup, otherGroup, buyCount, buyAmount, separated.PendingPatterns, separated.Groups)
		}
	})

	t.Run("later same purpose auto reuses confirmed category", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := t.Context()
		var first model.Account
		if err := f.db.First(&first, f.acct).Error; err != nil {
			t.Fatal(err)
		}
		second := investmentCoverageAddAccount(t, f.db, f.uid, first.PrimaryQuoteAssetID)
		crypto, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "REUSEINV", model.AssetKindCrypto, "Synthetic reuse unit")
		if err != nil {
			t.Fatal(err)
		}
		catSvc := service.NewCategoryService(repository.NewCategoryRepository(f.db))
		parent, err := catSvc.Create(ctx, f.uid, service.CreateCategoryInput{Name: "Investments"})
		if err != nil {
			t.Fatal(err)
		}
		buyCat, err := catSvc.Create(ctx, f.uid, service.CreateCategoryInput{Name: "Buy", ParentID: &parent.ID})
		if err != nil {
			t.Fatal(err)
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: buyCat.Slug, Confidence: .96, Reason: "same investment purpose"})
			}
			return out
		}
		a1, b1 := investmentCoveragePair(t, f.db, f.uid, f.acct, crypto.ID, first.PrimaryQuoteAssetID, "DEBIT", "buy", "buy", 1, -300)
		a2, b2 := investmentCoveragePair(t, f.db, f.uid, second, crypto.ID, first.PrimaryQuoteAssetID, "DEBIT", "buy", "buy", 1, -400)
		ids := []int64{a1.ID, b1.ID, a2.ID, b2.ID}
		ledger := investmentCoverageLedger(t, f.db, ids)
		if _, err := repository.EnqueueClassificationTransactions(ctx, f.db, f.uid, ids, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		res := f.run(t)
		if res.Calls != 2 || res.Applied != 4 || f.fake.calls != 2 {
			t.Fatalf("auto reuse result=%+v calls=%d", res, f.fake.calls)
		}
		for _, batch := range f.fake.candidates {
			for _, c := range batch {
				if c.Count != 1 || c.BankKind != "buy" || c.TransactionName != "DEBIT" {
					t.Fatalf("auto reuse candidate wrong: %+v", c)
				}
			}
		}
		for _, id := range ids {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID == nil || *got.CategoryID != buyCat.ID || valueStr(got.CategorizationMethod) != "ai" || got.ReviewedAt == nil || got.TransferPairID == nil {
				t.Fatalf("auto reuse leg wrong: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != ledger {
			t.Fatalf("auto reuse changed cash flow or holdings")
		}
		run, err := f.organizer.LatestApplyRun(ctx, f.uid)
		if err != nil || run.Scope != "auto" || run.RowsChanged != 4 {
			t.Fatalf("auto run=%+v err=%v", run, err)
		}
		if _, err := f.organizer.UndoApply(ctx, f.uid, run.ID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
				t.Fatalf("auto undo failed: %+v", got)
			}
		}
		var still int64
		if err := f.db.Model(&model.Category{}).Where("user_id = ? AND id IN ?", f.uid, []int64{parent.ID, buyCat.ID}).Count(&still).Error; err != nil || still != 2 {
			t.Fatalf("auto undo removed owner categories: %d err=%v", still, err)
		}
	})

	t.Run("no cross user reuse", func(t *testing.T) {
		fA := newMPFixture(t)
		fB := newMPFixture(t)
		ctx := t.Context()
		assetA, err := repository.NewAssetRepository(fA.db).EnsureBySymbolKind(ctx, "USERAINV", model.AssetKindCrypto, "Synthetic user A")
		if err != nil {
			t.Fatal(err)
		}
		assetB, err := repository.NewAssetRepository(fB.db).EnsureBySymbolKind(ctx, "USERBINV", model.AssetKindCrypto, "Synthetic user B")
		if err != nil {
			t.Fatal(err)
		}
		reviewedAt := time.Date(2026, time.December, 18, 12, 0, 0, 0, time.UTC)
		for _, fx := range []*mpFixture{fA, fB} {
			fx.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
				out := make([]categorization.Verdict, 0, len(in))
				for _, c := range in {
					out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "income", Confidence: .98, Reason: "synthetic income evidence"})
				}
				return out
			}
		}
		rowA := investmentCoverageRewardRow(t, fA, assetA.ID, "Membership reward", 10, reviewedAt)
		rowB := investmentCoverageRewardRow(t, fB, assetB.ID, "Membership reward", 10, reviewedAt)
		incomeA := categorySlugID(t, fA.db, "income")
		incomeB := categorySlugID(t, fB.db, "income")
		startA, err := fA.svc.Organize(ctx, fA.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fA.svc.Organize(ctx, fA.uid, true, service.PatternRequest{Reanalyze: true, Since: startA.ReanalyzeSince, Analyze: true, AnalysisKey: startA.AnalysisKey}); err != nil {
			t.Fatal(err)
		}
		pA, err := fA.svc.Organize(ctx, fA.uid, true, service.PatternRequest{Reanalyze: true, Since: startA.ReanalyzeSince})
		if err != nil {
			t.Fatal(err)
		}
		gA := investmentCoverageGroup(t, pA.Groups, "MEMBERSHIP REWARD")
		appliedA, err := fA.svc.Organize(ctx, fA.uid, false, service.PatternRequest{Reanalyze: true, Since: startA.ReanalyzeSince, Selected: []string{gA.Key}})
		if err != nil || appliedA.RunID == nil {
			t.Fatalf("apply A: %+v %v", appliedA, err)
		}
		if got := repeatReload(t, fA.db, fA.uid, rowA.ID); got.CategoryID == nil || *got.CategoryID != incomeA {
			t.Fatalf("A row not classified: %+v", got)
		}
		if got := repeatReload(t, fB.db, fB.uid, rowB.ID); got.CategoryID != nil || fB.fake.calls != 0 {
			t.Fatalf("B row changed or called model: %+v calls=%d", got, fB.fake.calls)
		}
		previewB, err := fB.svc.Preview(ctx, fB.uid, "organize")
		if err != nil || len(previewB.Groups) != 1 || !strings.EqualFold(previewB.Groups[0].Merchant, "MEMBERSHIP REWARD") {
			t.Fatalf("B preview leaked or missed rows: %+v err=%v", previewB, err)
		}
		appliedB, err := fB.svc.Organize(ctx, fB.uid, false, service.PatternRequest{
			Selected: []string{previewB.Groups[0].Key}, Choices: map[string]int64{previewB.Groups[0].Key: incomeB},
		})
		if err != nil || appliedB.RunID == nil {
			t.Fatalf("apply B: %+v %v", appliedB, err)
		}
		if got := repeatReload(t, fB.db, fB.uid, rowB.ID); got.CategoryID == nil || *got.CategoryID != incomeB || fA.fake.calls != 1 {
			t.Fatalf("B independent classification failed: %+v calls=%d", got, fA.fake.calls)
		}
		if got := repeatReload(t, fA.db, fA.uid, rowA.ID); got.CategoryID == nil || *got.CategoryID != incomeA {
			t.Fatalf("A row changed by B: %+v", got)
		}
	})

	t.Run("ordinary preview groups broker quantities and prices by purpose", func(t *testing.T) {
		f := newAutoFixture(t)
		ctx := t.Context()
		var account model.Account
		if err := f.db.First(&account, f.acct).Error; err != nil {
			t.Fatal(err)
		}
		asset, err := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "BROKERQ", model.AssetKindCrypto, "Synthetic broker quantity asset")
		if err != nil {
			t.Fatal(err)
		}
		txs := repository.NewTransactionRepository(f.db)
		day := time.Date(2026, time.May, 12, 0, 0, 0, 0, time.UTC)
		base := fmt.Sprintf("broker-qty-%d", time.Now().UnixNano())
		type pair struct{ sec, cash *model.Transaction }
		makePair := func(key, desc, typ string, secAmount, cashAmount int64, d time.Time) pair {
			t.Helper()
			id := base + "-" + key
			sec := &model.Transaction{
				UserID: f.uid, AccountID: f.acct, AssetID: asset.ID, Kind: model.KindTradeLeg,
				Amount: decimal.NewFromInt(secAmount), Description: new(desc), TransactionDate: d,
				Source: "plaid", ExternalID: new(id + ":sec"), PlaidTransactionID: new(id),
			}
			cash := &model.Transaction{
				UserID: f.uid, AccountID: f.acct, AssetID: account.PrimaryQuoteAssetID, Kind: model.KindTradeLeg,
				Amount: decimal.NewFromInt(cashAmount), Description: new(desc), TransactionDate: d,
				Source: "plaid", ExternalID: new(id + ":cash"), PlaidTransactionID: new(id + ":cash"),
			}
			if err := txs.CreateTradePair(ctx, sec, cash); err != nil {
				t.Fatalf("create broker pair %s: %v", key, err)
			}
			sourceFor(t, f.db, sec, "investment", fmt.Sprintf(`{"type":%q,"subtype":%q}`, typ, typ))
			return pair{sec: sec, cash: cash}
		}
		var buys, sells, other []pair
		var ids []int64
		for i := 0; i < 12; i++ {
			desc := fmt.Sprintf("BOT %d AQTX @ %d.%02d", i+1, 100+i, (i*7)%100)
			p := makePair(fmt.Sprintf("buy-%d", i), desc, "buy", 1, -32, day.AddDate(0, 0, -i))
			buys = append(buys, p)
			ids = append(ids, p.sec.ID, p.cash.ID)
		}
		for i := 0; i < 6; i++ {
			desc := fmt.Sprintf("SLD %d AQTX @ %d.50", i+1, 200+i)
			p := makePair(fmt.Sprintf("sell-%d", i), desc, "sell", -1, 32, day.AddDate(0, 0, -(i+1)))
			sells = append(sells, p)
			ids = append(ids, p.sec.ID, p.cash.ID)
		}
		for i := 0; i < 3; i++ {
			desc := fmt.Sprintf("BOT %d ORBT @ %d.25", i+2, 50+i)
			p := makePair(fmt.Sprintf("other-%d", i), desc, "buy", 1, -32, day.AddDate(0, 0, -(i+2)))
			other = append(other, p)
			ids = append(ids, p.sec.ID, p.cash.ID)
		}
		before := investmentCoverageState(t, f.db, ids)
		ledgerBefore := investmentCoverageLedger(t, f.db, ids)
		preview, err := f.organizer.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil {
			t.Fatalf("broker ordinary preview: %v", err)
		}
		if f.fake.calls != 0 || preview.Calls != 0 || preview.SavedPatterns != 0 {
			t.Fatalf("broker ordinary preview called model: fake=%d result=%+v", f.fake.calls, preview)
		}
		if after := investmentCoverageState(t, f.db, ids); after != before {
			t.Fatalf("broker ordinary preview wrote rows: before=%s after=%s", before, after)
		}
		var buyGroup, sellGroup, otherGroup *service.PatternGroup
		for i := range preview.Groups {
			g := &preview.Groups[i]
			switch {
			case g.Evidence == "buy buy" && g.Count == 12 && g.Amount.String() == "-384":
				buyGroup = g
			case g.Evidence == "sell sell" && g.Count == 6 && g.Amount.String() == "192":
				sellGroup = g
			case g.Evidence == "buy buy" && g.Count == 3 && g.Amount.String() == "-96":
				otherGroup = g
			default:
				t.Fatalf("unexpected broker ordinary group: %+v", g)
			}
		}
		if len(preview.Groups) != 3 || buyGroup == nil || sellGroup == nil || otherGroup == nil {
			t.Fatalf("broker ordinary groups=%d buy=%+v sell=%+v other=%+v", len(preview.Groups), buyGroup, sellGroup, otherGroup)
		}
		if buyGroup.Key == otherGroup.Key || buyGroup.Key == sellGroup.Key {
			t.Fatalf("broker purposes shared keys: buy=%s other=%s sell=%s", buyGroup.Key, otherGroup.Key, sellGroup.Key)
		}
		applied, err := f.organizer.Organize(ctx, f.uid, false, service.PatternRequest{
			Selected: []string{buyGroup.Key},
			Creates:  map[string]service.PatternCategory{buyGroup.Key: {Name: "Buy", ParentName: "Investments"}},
		})
		if err != nil || applied.RunID == nil || applied.Updated != 24 || f.fake.calls != 0 {
			t.Fatalf("broker buy apply=%+v err=%v calls=%d", applied, err, f.fake.calls)
		}
		var buyParent, buyCat model.Category
		if err := f.db.Where("user_id = ? AND name = ?", f.uid, "Investments").First(&buyParent).Error; err != nil {
			t.Fatalf("buy parent: %v", err)
		}
		if err := f.db.Where("user_id = ? AND name = ? AND parent_id = ?", f.uid, "Buy", buyParent.ID).First(&buyCat).Error; err != nil {
			t.Fatalf("buy category: %v", err)
		}
		for i, p := range buys {
			for _, row := range []*model.Transaction{p.sec, p.cash} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID == nil || *got.CategoryID != buyCat.ID || valueStr(got.CategorizationMethod) != "manual" || got.ReviewedAt == nil {
					t.Fatalf("broker buy %d leg wrong: %+v", i, got)
				}
			}
		}
		for _, p := range append(sells, other...) {
			for _, row := range []*model.Transaction{p.sec, p.cash} {
				got := repeatReload(t, f.db, f.uid, row.ID)
				if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
					t.Fatalf("unselected broker leg changed: %+v", got)
				}
			}
		}
		if _, err := f.organizer.UndoApply(ctx, f.uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" || got.ReviewedAt != nil {
				t.Fatalf("broker undo left row changed: %+v", got)
			}
		}
		if after := investmentCoverageLedger(t, f.db, ids); after != ledgerBefore {
			t.Fatalf("broker apply/undo changed cash flow or holdings")
		}
	})
}
