package service_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func reviewedInvestmentFlowFixture(t *testing.T) (*mpFixture, int64, time.Time) {
	t.Helper()
	f := newMPFixture(t)
	return f, testutil.LookupUSDAssetID(t, f.db), time.Date(2026, time.December, 18, 11, 0, 0, 0, time.UTC)
}

func fullReanalysisPreview(t *testing.T, f *mpFixture, since *time.Time) service.ApplyResult {
	t.Helper()
	preview, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if err != nil {
		t.Fatalf("reanalysis preview: %v", err)
	}
	return preview
}

// #1031 batch 2 acceptance 5: ordinary Organize reads a saved Income verdict
// for a reviewed uncategorized investment reward flow, and counts a flow with
// no saved verdict as pending analysis instead of silently skipping it.
func TestOrganizeOrdinaryReadsReviewedInvestmentCache(t *testing.T) {
	t.Run("cached income proposal", func(t *testing.T) {
		f, assetID, reviewedAt := reviewedInvestmentFlowFixture(t)
		ctx := t.Context()
		reward := investmentCoverageRewardRow(t, f, assetID, "Membership reward", 12, reviewedAt)
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			out := make([]categorization.Verdict, 0, len(in))
			for _, c := range in {
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "income", Confidence: .97, Reason: "synthetic reward income"})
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
		preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{})
		if err != nil {
			t.Fatalf("ordinary preview: %v", err)
		}
		if f.fake.calls != 1 {
			t.Fatalf("ordinary preview called the model again: calls=%d", f.fake.calls)
		}
		if preview.PendingPatterns != 0 {
			t.Fatalf("cached reviewed investment flow counted pending: %+v", preview)
		}
		g := investmentCoverageGroup(t, preview.Groups, "Membership reward")
		if g.To != "Income" || g.NoSuggestion || g.Limitation != "" || g.Review || !g.ChangesCategory {
			t.Fatalf("cached income proposal wrong: %+v", g)
		}
		if row := repeatReload(t, f.db, f.uid, reward.ID); row.CategoryID != nil || valueStr(row.CategorizationMethod) != "" {
			t.Fatalf("ordinary preview wrote row: %+v", row)
		}
	})

	t.Run("no cached verdict counts pending", func(t *testing.T) {
		f, assetID, reviewedAt := reviewedInvestmentFlowFixture(t)
		investmentCoverageRewardRow(t, f, assetID, "Membership reward", 12, reviewedAt)
		preview, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if f.fake.calls != 0 || preview.PendingPatterns != 1 || preview.AnalysisKey == "" {
			t.Fatalf("uncached reviewed investment flow preview: calls=%d result=%+v", f.fake.calls, preview)
		}
		g := investmentCoverageGroup(t, preview.Groups, "Membership reward")
		if g.To != "Uncategorized" || !g.Review {
			t.Fatalf("uncached reviewed flow should remain a decision: %+v", g)
		}
	})
}

// #1031 batch 2 acceptance 6: each generic one-sided investment transfer flow
// gets its own model proposal (the existing Transfer category), default
// selection follows the threshold, and an explicit model refusal keeps the
// model's reason instead of the generic choose-a-category text.
func TestOrganizeInvestmentTransferFlowsGetOwnProposals(t *testing.T) {
	ctx := t.Context()
	const transferReason = "Moves cash between the brokerage and the funding account"
	f, assetID, reviewedAt := reviewedInvestmentFlowFixture(t)
	descriptions := []string{"Credit card reward", "Interest", "CREDIT", "DEBIT"}
	ids := map[string]int64{}
	for i, desc := range descriptions {
		amount := int64(10 + i)
		if desc == "DEBIT" {
			amount = -amount
		}
		row := investmentCoverageRewardRow(t, f, assetID, desc, amount, reviewedAt)
		ids[desc] = row.ID
	}
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			name := strings.ToLower(strings.TrimSpace(c.TransactionName))
			switch {
			case strings.Contains(name, "reward") || strings.Contains(name, "interest"):
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "income", Confidence: .97, Reason: "synthetic reward income"})
			case name == "credit" || name == "debit":
				out = append(out, categorization.Verdict{Ref: c.Ref, NewName: "Transfer", Confidence: .96, Reason: transferReason})
			default:
				t.Fatalf("unexpected candidate: %+v", c)
			}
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
	for _, desc := range descriptions {
		g := investmentCoverageGroup(t, preview.Groups, desc)
		if desc == "CREDIT" || desc == "DEBIT" {
			if g.To != "Transfer" || !g.ChangesCategory || g.Create || g.NoSuggestion || g.Limitation != "" || g.Review || !strings.Contains(g.Reason, transferReason) {
				t.Fatalf("%s transfer proposal wrong: %+v", desc, g)
			}
			continue
		}
		if g.To != "Income" || g.Create || g.NoSuggestion || g.Review || !strings.Contains(g.Reason, "synthetic reward income") {
			t.Fatalf("%s income proposal wrong: %+v", desc, g)
		}
	}
	rows := map[int64]service.ScanRow{}
	for _, r := range preview.ScanRows {
		rows[r.ID] = r
	}
	for _, desc := range descriptions {
		r, ok := rows[ids[desc]]
		if !ok || r.Model == nil || *r.Model == "" || r.ModelReason == "" {
			t.Fatalf("%s scan row missing model conclusion: %+v", desc, r)
		}
	}
	selected := []string{
		investmentCoverageGroup(t, preview.Groups, "CREDIT").Key,
		investmentCoverageGroup(t, preview.Groups, "DEBIT").Key,
	}
	applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{
		Reanalyze: true, Since: start.ReanalyzeSince, Selected: selected,
	})
	if err != nil || applied.RunID == nil {
		t.Fatalf("apply transfer proposals: %+v err=%v", applied, err)
	}
	transferID := categorySlugID(t, f.db, "transfer")
	for _, desc := range []string{"CREDIT", "DEBIT"} {
		got := repeatReload(t, f.db, f.uid, ids[desc])
		if got.CategoryID == nil || *got.CategoryID != transferID {
			t.Fatalf("%s not applied to Transfer: %+v", desc, got)
		}
	}
	for _, desc := range []string{"Credit card reward", "Interest"} {
		if got := repeatReload(t, f.db, f.uid, ids[desc]); got.CategoryID != nil {
			t.Fatalf("unselected %s changed: %+v", desc, got)
		}
	}
}

func TestOrganizeInvestmentTransferLowConfidenceAndRefusal(t *testing.T) {
	for _, tc := range []struct {
		name    string
		verdict func(categorization.Candidate) categorization.Verdict
	}{
		{
			name: "below threshold keeps model reason",
			verdict: func(c categorization.Candidate) categorization.Verdict {
				return categorization.Verdict{Ref: c.Ref, NewName: "Transfer", Confidence: .3, Reason: "Cash movement match is weak"}
			},
		},
		{
			name: "explicit refusal keeps model reason",
			verdict: func(c categorization.Candidate) categorization.Verdict {
				return categorization.Verdict{Ref: c.Ref, Confidence: .2, Reason: "Counterparty is unknown for this cash movement"}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f, assetID, reviewedAt := reviewedInvestmentFlowFixture(t)
			row := investmentCoverageRewardRow(t, f, assetID, "CREDIT", 12, reviewedAt)
			f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
				out := make([]categorization.Verdict, 0, len(in))
				for _, c := range in {
					out = append(out, tc.verdict(c))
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
			g := investmentCoverageGroup(t, preview.Groups, "CREDIT")
			wantReason := tc.verdict(categorization.Candidate{}).Reason
			if !g.Review || g.ChangesCategory || !g.NoSuggestion || g.To != "Uncategorized" || !strings.Contains(g.Reason, wantReason) || strings.Contains(strings.ToLower(g.Reason), "choose a category") {
				t.Fatalf("refused transfer proposal wrong: %+v", g)
			}
			var scan *service.ScanRow
			for i := range preview.ScanRows {
				if preview.ScanRows[i].ID == row.ID {
					scan = &preview.ScanRows[i]
					break
				}
			}
			if scan == nil || !strings.Contains(scan.ModelReason, wantReason) {
				t.Fatalf("scan row lost model reason: %+v", scan)
			}
		})
	}
}

func TestOrganizeInvestmentTransferDirectTransferNameMatchesExisting(t *testing.T) {
	ctx := t.Context()
	f, assetID, reviewedAt := reviewedInvestmentFlowFixture(t)
	row := investmentCoverageRewardRow(t, f, assetID, "CREDIT", 12, reviewedAt)
	f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
		return []categorization.Verdict{{Ref: 0, NewName: "Transfer", Confidence: .95, Reason: fmt.Sprintf("row %d", row.ID)}}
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
	g := investmentCoverageGroup(t, preview.Groups, "CREDIT")
	if g.To != "Transfer" || g.Create || g.Review || g.NoSuggestion {
		t.Fatalf("ordinary preview did not reuse existing Transfer from cached proposal: %+v", g)
	}
}
