package service_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"gorm.io/gorm"
)

func repeatEvidenceFixture(t *testing.T) (svc *service.CategorizationRuleService, settings *service.UserSettingsService, uid, acct, sub, shop int64, db *gorm.DB, fake *fakeCategorizer) {
	t.Helper()
	_, uid, acct, _, db = newRuleApplySvc(t)
	fake = &fakeCategorizer{}
	svc, settings = patternsForTest(t, db, uid, fake)
	sub, shop = categorySlugID(t, db, "subscriptions"), categorySlugID(t, db, "shopping")
	// Consistent prior history for Vault Ledger.
	repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
	good := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2), repeatAmount(-17))
	sourceFor(t, db, good, "bank", repeatBank)
	// Conflicting prior history for Doubt Ledger.
	repeatRow(t, db, uid, acct, sub, "Doubt Ledger", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
	repeatRow(t, db, uid, acct, shop, "Doubt Ledger", "2026-04-02", repeatBank, repeatReviewed(shop, "ai"))
	doubt := mkTxn(t, db, uid, acct, merchant("Doubt Ledger"), repeatDay(5, 2), repeatAmount(-18))
	sourceFor(t, db, doubt, "bank", repeatBank)
	return svc, settings, uid, acct, sub, shop, db, fake
}

func repeatCheckHistoryGroups(t *testing.T, groups []service.PatternGroup, wantReason string) {
	t.Helper()
	res := service.ApplyResult{Groups: groups}
	good := repeatGroup(t, res, "Vault Ledger")
	if !good.Review || good.NoSuggestion || !good.ChangesCategory || good.To != "Subscriptions" ||
		!strings.Contains(good.Reason, wantReason) || strings.Contains(strings.ToLower(good.Reason), "ai") {
		t.Fatalf("consistent history must suggest Subscriptions from history only: %+v", good)
	}
	doubt := repeatGroup(t, res, "Doubt Ledger")
	if !doubt.Review || !doubt.NoSuggestion || doubt.ChangesCategory || doubt.To != "Uncategorized" ||
		!strings.Contains(doubt.Reason, "different categories") {
		t.Fatalf("conflicting old data must stay no usable suggestion: %+v", doubt)
	}
}

func repeatCacheRows(t *testing.T, db *gorm.DB, uid int64) map[string]model.AICategorizationVerdict {
	t.Helper()
	rows, err := repository.PatternVerdicts(context.Background(), db, uid)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// #975: history suggestions are local evidence only. The existing model
// boundary, threshold, cache keys and call counts stay exactly as they were.
func TestOrganizeRepeatCategoryEvidence(t *testing.T) {
	ctx := context.Background()

	t.Run("not requested", func(t *testing.T) {
		svc, _, uid, _, _, _, _, fake := repeatEvidenceFixture(t)
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || p.PendingPatterns != 2 || fake.calls != 0 {
			t.Fatalf("preview without analysis: %+v calls=%d err=%v", p, fake.calls, err)
		}
		repeatCheckHistoryGroups(t, p.Groups, "1 earlier reviewed purchase")
		repeatAssertRequests(t, fake, 0, 0)
	})

	t.Run("complete response omits items", func(t *testing.T) {
		svc, _, uid, _, _, _, db, fake := repeatEvidenceFixture(t)
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || p.PendingPatterns != 2 {
			t.Fatalf("preview: %+v %v", p, err)
		}
		analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
		if err != nil || analyzed.Calls != 1 || analyzed.SavedPatterns != 2 || analyzed.PendingPatterns != 0 {
			t.Fatalf("complete abstention: %+v %v", analyzed, err)
		}
		repeatAssertRequests(t, fake, 1, 2)
		repeatCheckHistoryGroups(t, analyzed.Groups, "1 earlier reviewed purchase")
		cache := repeatCacheRows(t, db, uid)
		if len(cache) != 2 {
			t.Fatalf("cache rows = %d, want 2", len(cache))
		}
		for key, row := range cache {
			if strings.Contains(key, "earlier") || row.Pattern == nil || strings.Contains(*row.Pattern, "Subscriptions") {
				t.Fatalf("history leaked into cache: %s %+v", key, row)
			}
		}
		// Reopening reuses the saved abstention without another call, while
		// the local suggestion is still recomputed from the same history.
		reopened, err := svc.Preview(ctx, uid, "organize")
		if err != nil || reopened.PendingPatterns != 0 || fake.calls != 1 {
			t.Fatalf("reopen: %+v calls=%d %v", reopened, fake.calls, err)
		}
		repeatCheckHistoryGroups(t, reopened.Groups, "1 earlier reviewed purchase")
		if after := repeatCacheRows(t, db, uid); !reflect.DeepEqual(cache, after) {
			t.Fatalf("reopen changed cache")
		}
		// Applying the history suggestion is an owner pick and leaves the
		// model cache untouched.
		good := repeatGroup(t, reopened, "Vault Ledger")
		applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{good.Key}})
		if err != nil || applied.Updated != 1 || fake.calls != 1 {
			t.Fatalf("apply history suggestion: %+v %v calls=%d", applied, err, fake.calls)
		}
		if after := repeatCacheRows(t, db, uid); !reflect.DeepEqual(cache, after) {
			t.Fatalf("history apply changed cache")
		}
	})

	t.Run("truncated response", func(t *testing.T) {
		svc, _, uid, _, _, _, db, fake := repeatEvidenceFixture(t)
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || p.PendingPatterns != 2 {
			t.Fatalf("preview: %+v %v", p, err)
		}
		fake.err = service.AnalysisTruncated
		truncated, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
		if !errors.Is(err, service.AnalysisTruncated) || truncated.SavedPatterns != 0 || truncated.Calls != 1 || fake.calls != 1 {
			t.Fatalf("truncated response: %+v calls=%d err=%v", truncated, fake.calls, err)
		}
		if rows := repeatCacheRows(t, db, uid); len(rows) != 0 {
			t.Fatalf("truncated response saved cache: %+v", rows)
		}
		// The failure is not an abstention: explicit preview still shows only
		// local history, keeps the same pending work and never auto-retries.
		reopened, err := svc.Preview(ctx, uid, "organize")
		if err != nil || reopened.PendingPatterns != 2 || fake.calls != 1 {
			t.Fatalf("after truncation: %+v calls=%d %v", reopened, fake.calls, err)
		}
		repeatCheckHistoryGroups(t, reopened.Groups, "1 earlier reviewed purchase")
	})

	t.Run("low score", func(t *testing.T) {
		svc, _, uid, _, _, _, db, fake := repeatEvidenceFixture(t)
		fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			return repeatVerdicts(in, "shopping", .4)
		}
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || p.PendingPatterns != 2 {
			t.Fatalf("preview: %+v %v", p, err)
		}
		analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
		if err != nil || analyzed.Calls != 1 || analyzed.SavedPatterns != 2 || fake.calls != 1 {
			t.Fatalf("low-score analyze: %+v %v calls=%d", analyzed, err, fake.calls)
		}
		repeatAssertRequests(t, fake, 1, 2)
		// A below-threshold verdict is no usable suggestion; the unchanged
		// threshold still rejects it and history fills only that gap.
		repeatCheckHistoryGroups(t, analyzed.Groups, "1 earlier reviewed purchase")
		cache := repeatCacheRows(t, db, uid)
		reopened, err := svc.Preview(ctx, uid, "organize")
		if err != nil || reopened.PendingPatterns != 0 || fake.calls != 1 {
			t.Fatalf("reopen low score: %+v calls=%d %v", reopened, fake.calls, err)
		}
		repeatCheckHistoryGroups(t, reopened.Groups, "1 earlier reviewed purchase")
		if after := repeatCacheRows(t, db, uid); !reflect.DeepEqual(cache, after) {
			t.Fatalf("reopen changed cache")
		}
	})

	t.Run("valid verdict keeps priority", func(t *testing.T) {
		svc, _, uid, _, _, _, _, fake := repeatEvidenceFixture(t)
		fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			return repeatVerdicts(in, "shopping", .95)
		}
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || p.PendingPatterns != 2 {
			t.Fatalf("preview: %+v %v", p, err)
		}
		analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
		if err != nil || analyzed.Calls != 1 || fake.calls != 1 {
			t.Fatalf("valid verdict analyze: %+v %v", analyzed, err)
		}
		repeatAssertRequests(t, fake, 1, 2)
		good := repeatGroup(t, analyzed, "Vault Ledger")
		if good.Review || good.NoSuggestion || !good.ChangesCategory || good.To != "Shopping" || !strings.HasPrefix(good.Reason, "AI ") {
			t.Fatalf("existing model suggestion must win over history: %+v", good)
		}
	})

	t.Run("corrupt cache", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub, shop := categorySlugID(t, db, "subscriptions"), categorySlugID(t, db, "shopping")
		// Seed targets first so the test helper leaves corrupt rows on the
		// target cache keys; history rows with earlier dates arrive later.
		good := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2), repeatAmount(-17))
		doubt := mkTxn(t, db, uid, acct, merchant("Doubt Ledger"), repeatDay(5, 2), repeatAmount(-18))
		alone := mkTxn(t, db, uid, acct, merchant("Broken Alone"), repeatDay(5, 2), repeatAmount(-19))
		sourceFor(t, db, good, "bank", repeatBank)
		sourceFor(t, db, doubt, "bank", repeatBank)
		sourceFor(t, db, alone, "bank", repeatBank)
		for _, name := range []string{"Vault Ledger", "Doubt Ledger", "Broken Alone"} {
			if err := svc.SaveUnreadableAnalysisForTest(ctx, uid, name); err != nil {
				t.Fatal(err)
			}
		}
		repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
		repeatRow(t, db, uid, acct, sub, "Doubt Ledger", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
		repeatRow(t, db, uid, acct, shop, "Doubt Ledger", "2026-04-02", repeatBank, repeatReviewed(shop, "ai"))
		stored := repeatCacheRows(t, db, uid)
		if len(stored) != 3 {
			t.Fatalf("corrupt cache rows = %d, want 3", len(stored))
		}
		for key, row := range stored {
			if row.Pattern == nil || !strings.Contains(*row.Pattern, "oops") {
				t.Fatalf("fixture cache not unreadable: %s %+v", key, row)
			}
		}
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || p.PendingPatterns != 0 || fake.calls != 0 {
			t.Fatalf("corrupt preview: %+v calls=%d %v", p, fake.calls, err)
		}
		repeatCheckHistoryGroups(t, p.Groups, "1 earlier reviewed purchase")
		broken := repeatGroup(t, p, "Broken Alone")
		if !broken.Review || !broken.NoSuggestion || broken.ChangesCategory || broken.Reason != "No reliable match" {
			t.Fatalf("corrupt-only row must show no usable suggestion: %+v", broken)
		}
		if after := repeatCacheRows(t, db, uid); !reflect.DeepEqual(stored, after) {
			t.Fatalf("preview changed corrupt cache rows")
		}
		// Reopen still counts the unreadable row as a cache hit, makes no
		// paid retry and keeps the same honest states.
		reopened, err := svc.Preview(ctx, uid, "organize")
		if err != nil || reopened.PendingPatterns != 0 || fake.calls != 0 {
			t.Fatalf("reopen corrupt: %+v calls=%d %v", reopened, fake.calls, err)
		}
		repeatCheckHistoryGroups(t, reopened.Groups, "1 earlier reviewed purchase")
		if after := repeatCacheRows(t, db, uid); !reflect.DeepEqual(stored, after) {
			t.Fatalf("reopen changed corrupt cache rows")
		}
	})

	t.Run("model switch depth and reopen cache", func(t *testing.T) {
		svc, settings, uid, _, _, _, db, fake := repeatEvidenceFixture(t)
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || p.PendingPatterns != 2 {
			t.Fatalf("preview: %+v %v", p, err)
		}
		first, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
		if err != nil || first.Calls != 1 || first.SavedPatterns != 2 || fake.calls != 1 {
			t.Fatalf("first model analyze: %+v %v", first, err)
		}
		repeatAssertRequests(t, fake, 1, 2)
		firstCandidates, firstOptions := fake.candidates[0], fake.options
		firstCache := repeatCacheRows(t, db, uid)
		if len(firstCache) != 2 {
			t.Fatalf("first cache rows = %d", len(firstCache))
		}
		repeatCheckHistoryGroups(t, first.Groups, "1 earlier reviewed purchase")

		// Switching model invalidates the cache key for pending work but the
		// history suggestion is recomputed locally and no call happens yet.
		if _, err := settings.Update(ctx, uid, service.UpdateUserSettingsInput{
			PreferredModel: new("gpt-6-luna"), AutoCategorize: new(true), ConfirmCategorization: true, ReasoningEffort: new("low"),
		}); err != nil {
			t.Fatal(err)
		}
		switched, err := svc.Preview(ctx, uid, "organize")
		if err != nil || switched.PendingPatterns != 2 || fake.calls != 1 {
			t.Fatalf("switched preview: %+v calls=%d %v", switched, fake.calls, err)
		}
		repeatCheckHistoryGroups(t, switched.Groups, "1 earlier reviewed purchase")
		if after := repeatCacheRows(t, db, uid); !reflect.DeepEqual(firstCache, after) {
			t.Fatalf("model switch changed old cache")
		}
		// Explicit analysis sends the same projection and options, one call.
		second, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: switched.AnalysisKey})
		if err != nil || second.Calls != 1 || second.SavedPatterns != 2 || fake.calls != 2 {
			t.Fatalf("switched analyze: %+v %v calls=%d", second, err, fake.calls)
		}
		repeatAssertRequests(t, fake, 2, 2)
		if !reflect.DeepEqual(firstCandidates, fake.candidates[1]) || !reflect.DeepEqual(firstOptions, fake.options) {
			t.Fatalf("request content changed with model/depth/history")
		}
		repeatCheckHistoryGroups(t, second.Groups, "1 earlier reviewed purchase")
		secondCache := repeatCacheRows(t, db, uid)
		if len(secondCache) != 4 {
			t.Fatalf("switched cache rows = %d, want 4", len(secondCache))
		}
		// Reopen uses the new cache; no paid retry and no cache rewrite.
		reopened, err := svc.Preview(ctx, uid, "organize")
		if err != nil || reopened.PendingPatterns != 0 || fake.calls != 2 {
			t.Fatalf("reopen switched: %+v calls=%d %v", reopened, fake.calls, err)
		}
		repeatCheckHistoryGroups(t, reopened.Groups, "1 earlier reviewed purchase")
		if after := repeatCacheRows(t, db, uid); !reflect.DeepEqual(secondCache, after) {
			t.Fatalf("reopen changed switched cache")
		}

		// Effort depth is part of the cache key too.
		if _, err := settings.Update(ctx, uid, service.UpdateUserSettingsInput{ReasoningEffort: new("high")}); err != nil {
			t.Fatal(err)
		}
		deeper, err := svc.Preview(ctx, uid, "organize")
		if err != nil || deeper.PendingPatterns != 2 || fake.calls != 2 {
			t.Fatalf("depth preview: %+v calls=%d %v", deeper, fake.calls, err)
		}
		repeatCheckHistoryGroups(t, deeper.Groups, "1 earlier reviewed purchase")
		third, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: deeper.AnalysisKey})
		if err != nil || third.Calls != 1 || fake.calls != 3 {
			t.Fatalf("depth analyze: %+v %v calls=%d", third, err, fake.calls)
		}
		repeatAssertRequests(t, fake, 3, 2)
		if !reflect.DeepEqual(firstCandidates, fake.candidates[2]) {
			t.Fatalf("depth changed the candidate projection")
		}
		if got := len(repeatCacheRows(t, db, uid)); got != 6 {
			t.Fatalf("depth cache rows = %d, want 6", got)
		}
		// Switching back to the first model reuses its isolated cache entry
		// without another call; history remains local.
		if _, err := settings.Update(ctx, uid, service.UpdateUserSettingsInput{
			PreferredModel: new("fixture-model"), AutoCategorize: new(true), ConfirmCategorization: true,
		}); err != nil {
			t.Fatal(err)
		}
		back, err := svc.Preview(ctx, uid, "organize")
		if err != nil || back.PendingPatterns != 0 || fake.calls != 3 {
			t.Fatalf("switched back: %+v calls=%d %v", back, fake.calls, err)
		}
		repeatCheckHistoryGroups(t, back.Groups, "1 earlier reviewed purchase")
		if got := len(repeatCacheRows(t, db, uid)); got != 6 {
			t.Fatalf("switching back rewrote cache rows: %d", got)
		}
	})
}
