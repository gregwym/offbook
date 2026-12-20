package service_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// #1031 batch 4 acceptance 9: distinct investment transfer purposes that the
// model proposes as the same new category (same direction and parent) merge
// into one new-category proposal instead of becoming a conflict. Confidence
// still decides whether the proposal starts selected.
func TestOrganizeMergesSameNameInvestmentTransferProposals(t *testing.T) {
	t.Run("same name and parent merge across investment purpose pools", func(t *testing.T) {
		ctx := t.Context()
		f, assetID, reviewedAt := reviewedInvestmentFlowFixture(t)
		rows := []struct {
			desc   string
			amount int64
			conf   float64
		}{
			{"Interest", 18, .96},
			{"Credit card reward", 12, .94},
			{"Staking reward", 7, .91},
			{"Subscription rebate", 5, .30},
		}
		ids := map[string]int64{}
		for _, sample := range rows {
			row := investmentCoverageRewardRow(t, f, assetID, sample.desc, sample.amount, reviewedAt)
			ids[sample.desc] = row.ID
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				conf := .95
				if c.TransactionName == "Subscription rebate" {
					conf = .30
				}
				out = append(out, categorization.Verdict{
					Ref: c.Ref, NewName: "Interest Income", Parent: "Investments",
					Confidence: conf, Reason: "synthetic shared income proposal",
				})
			}
			return out
		}
		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != len(rows) {
			t.Fatalf("start full analysis: %+v err=%v", start, err)
		}
		analyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		})
		if err != nil || analyzed.PendingPatterns != 0 || f.fake.calls != 1 {
			t.Fatalf("full analysis: %+v calls=%d err=%v", analyzed, f.fake.calls, err)
		}
		preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil || f.fake.calls != 1 || preview.Calls != 0 || preview.PendingPatterns != 0 {
			t.Fatalf("ordinary preview: %+v calls=%d err=%v", preview, f.fake.calls, err)
		}
		for _, desc := range []string{"Interest", "Credit card reward", "Staking reward"} {
			g := investmentCoverageGroup(t, preview.Groups, desc)
			if !g.Create || g.To != "Interest Income" || g.Parent != "Investments" || !g.ParentNew || g.NoSuggestion ||
				strings.Contains(g.Reason, "Conflicting category proposals") || strings.Contains(g.Reason, "choose a category") ||
				!strings.Contains(g.Reason, "synthetic shared income proposal") {
				t.Fatalf("%s proposal wrong: %+v", desc, g)
			}
			// Positive investment inflow creations keep the existing report
			// limitation, so they stay unchecked even above the threshold.
			if g.Reliable || g.Limitation == "" || !strings.Contains(g.Reason, "reports") {
				t.Fatalf("%s report limitation wrong: %+v", desc, g)
			}
		}
		low := investmentCoverageGroup(t, preview.Groups, "Subscription rebate")
		if low.Create || low.Reliable || low.To != "Uncategorized" {
			t.Fatalf("below-threshold proposal was preselected: %+v", low)
		}
		for _, rowID := range ids {
			if got := repeatReload(t, f.db, f.uid, rowID); got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
				t.Fatalf("preview/analyze wrote reviewed flow %d: %+v", rowID, got)
			}
		}
	})

	t.Run("true conflicts name the proposed categories", func(t *testing.T) {
		ctx := t.Context()
		f, assetID, reviewedAt := reviewedInvestmentFlowFixture(t)
		for i, desc := range []string{"Interest Income", "Interest-Income"} {
			investmentCoverageRewardRow(t, f, assetID, desc, int64(10+i), reviewedAt)
		}
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				name, parent := "Interest Income", "Investments"
				if c.TransactionName == "Interest-Income" {
					name, parent = "Interest-Income", "Another Root"
				}
				out = append(out, categorization.Verdict{
					Ref: c.Ref, NewName: name, Parent: parent,
					Confidence: .95, Reason: fmt.Sprintf("synthetic conflict for %s", name),
				})
			}
			return out
		}
		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.ReanalyzeSince == nil {
			t.Fatalf("start full analysis: %+v err=%v", start, err)
		}
		if _, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		}); err != nil {
			t.Fatalf("full analysis: %v", err)
		}
		preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil {
			t.Fatalf("ordinary preview: %v", err)
		}
		for _, desc := range []string{"Interest Income", "Interest-Income"} {
			g := investmentCoverageGroup(t, preview.Groups, desc)
			if g.Create || !g.Review || !g.NoSuggestion || g.ChangesCategory {
				t.Fatalf("%s conflict should stay an explicit choice: %+v", desc, g)
			}
			if g.Reason != "AI suggested Interest Income and Interest-Income · choose one" ||
				strings.Contains(g.Reason, "Conflicting category proposals") || strings.Contains(g.Reason, "choose a category") {
				t.Fatalf("%s conflict reason = %q", desc, g.Reason)
			}
		}
	})
}

// #1031 batch 4 acceptance 10: reviewed uncategorized investment transfer
// flows with no saved verdict (CREDIT/DEBIT production shape) stay visible as
// pending analysis and count toward Analyze new merchants instead of claiming
// a generic choose-a-category review.
func TestOrganizeReviewedTransferFlowsListPendingAnalysis(t *testing.T) {
	ctx := t.Context()
	f, assetID, reviewedAt := reviewedInvestmentFlowFixture(t)
	ids := map[string]int64{}
	for _, sample := range []struct {
		desc   string
		amount int64
	}{{"CREDIT", 12}, {"DEBIT", -12}} {
		row := investmentCoverageRewardRow(t, f, assetID, sample.desc, sample.amount, reviewedAt)
		ids[sample.desc] = row.ID
	}
	preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
	if err != nil {
		t.Fatalf("ordinary preview: %v", err)
	}
	if f.fake.calls != 0 || preview.Calls != 0 || preview.PendingPatterns != 2 || preview.SavedPatterns != 0 || preview.AnalysisKey == "" {
		t.Fatalf("ordinary preview pending wrong: %+v calls=%d fake=%d", preview, preview.Calls, f.fake.calls)
	}
	for _, desc := range []string{"CREDIT", "DEBIT"} {
		g := investmentCoverageGroup(t, preview.Groups, desc)
		if !g.Review || g.ReviewOnly || g.Create || g.To != "Uncategorized" || g.FromID != 0 {
			t.Fatalf("%s pending group wrong: %+v", desc, g)
		}
		if strings.Contains(g.Reason, "Reviewed investment activity") || strings.Contains(g.Reason, "choose a category") {
			t.Fatalf("%s still shows manual review instead of pending analysis: %q", desc, g.Reason)
		}
		if !strings.Contains(g.Reason, "Pending analysis") || !strings.Contains(g.Reason, "Analyze new merchants") {
			t.Fatalf("%s pending analysis reason = %q", desc, g.Reason)
		}
	}
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{
				Ref: c.Ref, NewName: "Transfer", Confidence: .96, Reason: "synthetic cash movement",
			})
		}
		return out
	}
	analyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
	if err != nil || f.fake.calls != 1 || analyzed.Calls != 1 || analyzed.SavedPatterns != 2 || analyzed.PendingPatterns != 0 {
		t.Fatalf("analyze pending flows: %+v calls=%d fake=%d err=%v", analyzed, analyzed.Calls, f.fake.calls, err)
	}
	for _, desc := range []string{"CREDIT", "DEBIT"} {
		g := investmentCoverageGroup(t, analyzed.Groups, desc)
		if g.To != "Transfer" || g.Create || g.Review || g.NoSuggestion || !strings.Contains(g.Reason, "synthetic cash movement") {
			t.Fatalf("%s analyzed proposal wrong: %+v", desc, g)
		}
	}
	for _, desc := range []string{"CREDIT", "DEBIT"} {
		if got := repeatReload(t, f.db, f.uid, ids[desc]); got.CategoryID != nil || valueStr(got.CategorizationMethod) != "" {
			t.Fatalf("preview/analyze wrote %s: %+v", desc, got)
		}
	}
}
