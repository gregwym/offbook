package service_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func productionShapeVerdict(c categorization.Candidate, flowNewName string) categorization.Verdict {
	v := categorization.Verdict{Ref: c.Ref, Confidence: .95, Reason: "synthetic production shape"}
	switch strings.ToLower(c.BankKind + ":" + c.BankSubtype) {
	case "sell:sell":
		v.CategorySlug, v.NewName, v.Parent = "", "Investment Sale", "Investments"
	case "buy:buy":
		v.CategorySlug, v.NewName, v.Parent = "", "Investment Purchases", "Investments"
	default:
		if flowNewName == "Income" {
			v.NewName, v.Parent = "Income", "Investments"
		} else {
			v.NewName, v.Parent = flowNewName, "Investments"
		}
	}
	return v
}

func seedProductionShapeLedger(t *testing.T, g *gorm.DB, uid, acct int64, pairs int) (tradeLegs int, flowIDs []int64) {
	t.Helper()
	ctx := t.Context()
	usd := testutil.LookupUSDAssetID(t, g)
	account := &model.Account{}
	if err := g.First(account, acct).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Model(account).Update("primary_quote_asset_id", usd).Error; err != nil {
		t.Fatal(err)
	}
	security, err := repository.NewAssetRepository(g).EnsureBySymbolKind(ctx, "P4INV", model.AssetKindCrypto, "Production shape investment")
	if err != nil {
		t.Fatal(err)
	}
	txs := repository.NewTransactionRepository(g)
	day := time.Date(2026, time.May, 12, 0, 0, 0, 0, time.UTC)
	makePair := func(i int, desc, typ string, secAmt, cashAmt int64) {
		base := fmt.Sprintf("p4-%s-%d-%d", typ, uid, i)
		sec := &model.Transaction{
			UserID: uid, AccountID: acct, AssetID: security.ID, Kind: model.KindTradeLeg,
			Amount: decimal.NewFromInt(secAmt), Description: new(desc),
			TransactionDate: day.AddDate(0, 0, i%28), Source: "plaid",
			ExternalID: new(base + ":sec"), PlaidTransactionID: new(base),
		}
		cash := &model.Transaction{
			UserID: uid, AccountID: acct, AssetID: usd, Kind: model.KindTradeLeg,
			Amount: decimal.NewFromInt(cashAmt), Description: new(desc),
			TransactionDate: day.AddDate(0, 0, i%28), Source: "plaid",
			ExternalID: new(base + ":cash"), PlaidTransactionID: new(base + ":cash"),
		}
		if err := txs.CreateTradePair(ctx, sec, cash); err != nil {
			t.Fatalf("pair %s: %v", base, err)
		}
		sourceFor(t, g, sec, "investment", fmt.Sprintf(`{"type":%q,"subtype":%q}`, typ, typ))
		tradeLegs += 2
	}
	for i := range pairs {
		makePair(i, "CREDIT", "sell", -1, int64(100+i))
		makePair(i, "DEBIT", "buy", 1, -int64(100+i))
	}
	reviewedAt := time.Date(2026, time.December, 18, 11, 0, 0, 0, time.UTC)
	for i, desc := range []string{"Credit card reward", "Interest", "Incentive reward", "Staking reward", "Subscription rebate", "CREDIT"} {
		row := mkTxn(t, g, uid, acct, withDescription(desc), func(r *model.Transaction) {
			r.AssetID = usd
			r.Amount = decimal.NewFromInt(int64(10 + i))
			r.ReviewedAt = &reviewedAt
		})
		sourceFor(t, g, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
		flowIDs = append(flowIDs, row.ID)
	}
	row := mkTxn(t, g, uid, acct, withDescription("DEBIT"), func(r *model.Transaction) {
		r.AssetID = usd
		r.Amount = decimal.NewFromInt(-10)
		r.ReviewedAt = &reviewedAt
	})
	sourceFor(t, g, row, "investment", `{"type":"transfer","subtype":"transfer"}`)
	flowIDs = append(flowIDs, row.ID)
	return tradeLegs, flowIDs
}

func analyzeAll(t *testing.T, svc *service.CategorizationRuleService, uid int64) *time.Time {
	t.Helper()
	ctx := t.Context()
	start, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.ReanalyzeSince == nil {
		t.Fatalf("start reanalysis: %+v %v", start, err)
	}
	since := start.ReanalyzeSince
	last := start
	for last.PendingPatterns > 0 {
		step, stepErr := svc.Organize(ctx, uid, true, service.PatternRequest{
			Reanalyze: true, Since: since, Analyze: true, AnalysisKey: last.AnalysisKey,
		})
		if stepErr != nil {
			t.Fatalf("analyze: %+v err=%v", step, stepErr)
		}
		last = step
	}
	return since
}

// TestOrganizeProductionShapeDefaultApply covers the reported production
// shape: unmerged trade pairs propose new investment categories, reviewed
// cash flows stay decisions, and default-selected Apply succeeds. Consecutive
// previews must also return identical group keys, order and content.
func TestOrganizeProductionShapeDefaultApply(t *testing.T) {
	ctx := t.Context()
	_, uid, acct, _, db := newRuleApplySvc(t)
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, productionShapeVerdict(c, "Income"))
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	tradeLegs, flowIDs := seedProductionShapeLedger(t, db, uid, acct, 4)
	since := analyzeAll(t, svc, uid)

	preview, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	again, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if err != nil {
		t.Fatalf("second preview: %v", err)
	}
	p1, _ := json.Marshal(preview.Groups)
	p2, _ := json.Marshal(again.Groups)
	if string(p1) != string(p2) {
		t.Fatalf("consecutive previews changed keys/order/content:\n%s\n%s", p1, p2)
	}
	var selected []string
	creates := map[string]service.PatternCategory{}
	for _, g := range preview.Groups {
		if g.Create {
			if !g.Review || !g.Reliable || g.Parent != "Investments" || !g.ParentNew ||
				(g.To != "Investment Sale" && g.To != "Investment Purchases") {
				t.Fatalf("trade proposal wrong: %+v", g)
			}
		} else if g.Merchant != "CREDIT" && g.Merchant != "DEBIT" {
			if g.Reliable || !g.Review {
				t.Fatalf("reviewed flow must stay a decision, not a proposal: %+v", g)
			}
		}
		// Default-selected groups follow the client's ready rule.
		if !g.Review || (g.Create && g.Reliable) {
			selected = append(selected, g.Key)
			if g.Create {
				creates[g.Key] = service.PatternCategory{Name: g.To, ParentName: g.Parent}
			}
		}
	}
	if len(selected) != tradeLegs/2 || len(creates) != tradeLegs/2 {
		t.Fatalf("default selection = %d groups (%d creates), want %d trade pairs", len(selected), len(creates), tradeLegs/2)
	}
	res, err := svc.Organize(ctx, uid, false, service.PatternRequest{
		Reanalyze: true, Since: since, Selected: selected, Creates: creates,
	})
	if err != nil || res.RunID == nil || res.Updated != tradeLegs {
		t.Fatalf("default-selected apply failed: result=%+v err=%v", res, err)
	}
	var roots, saleCats, purchaseCats int64
	db.Model(&model.Category{}).Where("user_id = ? AND name = ? AND parent_id IS NULL", uid, "Investments").Count(&roots)
	db.Model(&model.Category{}).Where("user_id = ? AND name = ?", uid, "Investment Sale").Count(&saleCats)
	db.Model(&model.Category{}).Where("user_id = ? AND name = ?", uid, "Investment Purchases").Count(&purchaseCats)
	if roots != 1 || saleCats != 1 || purchaseCats != 1 {
		t.Fatalf("created categories = roots %d sale %d purchases %d, want 1 each", roots, saleCats, purchaseCats)
	}
	for _, id := range flowIDs {
		got := repeatReload(t, db, uid, id)
		if got.CategoryID != nil || got.ReviewedAt == nil || valueStr(got.CategorizationMethod) != "" {
			t.Fatalf("default apply touched reviewed flow row %d: %+v", id, got)
		}
	}
}

// TestOrganizeSelectionInvalidError covers the request-error contract: an
// invalid selected group returns OrganizeSelectionError with the group and
// reason, not ErrPatternChanged, and writes nothing.
func TestOrganizeSelectionInvalidError(t *testing.T) {
	ctx := t.Context()
	_, uid, acct, _, db := newRuleApplySvc(t)
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			v := productionShapeVerdict(c, "Income")
			if !strings.EqualFold(c.BankKind, "buy") && !strings.EqualFold(c.BankKind, "sell") {
				if c.AmountSign == categorization.AmountSignCredit {
					v.NewName = "Rewards"
				} else {
					v.NewName = "Debit Activity"
				}
			}
			out = append(out, v)
		}
		return out
	}}
	svc, _ := patternsForTest(t, db, uid, fake)
	seedProductionShapeLedger(t, db, uid, acct, 1)
	since := analyzeAll(t, svc, uid)
	preview, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	var limited *service.PatternGroup
	for i := range preview.Groups {
		g := &preview.Groups[i]
		if g.Create && g.Limitation != "" {
			limited = g
			break
		}
	}
	if limited == nil {
		t.Fatalf("current preview has no limited proposal; groups=%+v", preview.Groups)
	}
	var selection *service.OrganizeSelectionError
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{
		Reanalyze: true, Since: since, Selected: []string{limited.Key},
		Creates: map[string]service.PatternCategory{limited.Key: {Name: limited.To, ParentName: limited.Parent}},
	}); !errors.As(err, &selection) || !strings.Contains(selection.Error(), limited.Merchant) || !strings.Contains(selection.Error(), "reports") || errors.Is(err, service.ErrPatternChanged) {
		t.Fatalf("limited proposal err=%v, want OrganizeSelectionError naming group and reason", err)
	}
	selection = nil
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{
		Reanalyze: true, Since: since, Selected: []string{limited.Key}, Choices: map[string]int64{limited.Key: -999},
	}); !errors.As(err, &selection) || !strings.Contains(selection.Error(), limited.Merchant) || !strings.Contains(selection.Error(), "not available") {
		t.Fatalf("unavailable choice err=%v, want OrganizeSelectionError naming the group", err)
	}
	// Selecting an unknown key stays a stale-preview PATTERN_CHANGED and logs
	// the check name and counts without transaction details or amounts.
	var logs bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldWriter)
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{
		Reanalyze: true, Since: since, Selected: []string{"stale-key"},
	}); !errors.Is(err, service.ErrPatternChanged) {
		t.Fatalf("unknown selected key err=%v, want ErrPatternChanged", err)
	}
	logText := logs.String()
	for _, want := range []string{
		fmt.Sprintf("user=%d", uid),
		"check=selected_keys_missing",
		"missing=1",
		"total_selected=1",
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("pattern-changed log = %q, want %q", logText, want)
		}
	}
	for _, hidden := range []string{"stale-key", "amount"} {
		if strings.Contains(strings.ToLower(logText), strings.ToLower(hidden)) {
			t.Fatalf("pattern-changed log leaked %q: %q", hidden, logText)
		}
	}
}
