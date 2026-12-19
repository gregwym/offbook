package service_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func sharedReviewedAt() time.Time {
	return time.Date(2026, time.May, 2, 9, 0, 0, 0, time.UTC)
}

func addSharedPlainRow(t *testing.T, f *mpFixture, name string, day int, amount int64, at time.Time) *model.Transaction {
	t.Helper()
	row := f.reviewedRow(t, name, day, amount, at)
	sourceFor(t, f.db, row, "bank", mpPurposeRaw(mpOnlineDetail))
	return row
}

func addSharedReviewedRow(t *testing.T, f *mpFixture, name string, day int, amount int64, at time.Time) *model.Transaction {
	t.Helper()
	return f.postedReviewedTarget(t, name, day, amount, mpOnlineDetail, at, at.Add(-2*time.Hour), at.Add(18*time.Hour))
}

func addSharedPair(t *testing.T, f *mpFixture, name string, plainCount, reviewedCount, firstDay int, plainFirst bool) ([]*model.Transaction, []*model.Transaction) {
	t.Helper()
	base := sharedReviewedAt()
	var plain, reviewed []*model.Transaction
	makePlain := func() {
		for i := range plainCount {
			at := base.Add(time.Duration(i) * time.Minute)
			plain = append(plain, addSharedPlainRow(t, f, name, firstDay+i, int64(-20-i), at))
		}
	}
	makeReviewed := func() {
		for i := range reviewedCount {
			at := base.Add(time.Duration(i) * time.Minute)
			reviewed = append(reviewed, addSharedReviewedRow(t, f, name, firstDay+plainCount+i, int64(-40-i), at))
		}
	}
	if plainFirst {
		makePlain()
		makeReviewed()
	} else {
		makeReviewed()
		makePlain()
	}
	return plain, reviewed
}

func addSharedFillers(t *testing.T, f *mpFixture, prefix string, from, to int) {
	t.Helper()
	for i := from; i <= to; i++ {
		f.target(t, fmt.Sprintf("%s %03d", prefix, i), i%28+1, int64(-10-i%70), repeatHighBank)
	}
}

func sharedCandidateNames(f *fakeCategorizer) []string {
	var out []string
	for _, call := range f.candidates {
		for _, c := range call {
			if c.MerchantName == nil {
				out = append(out, "")
			} else {
				out = append(out, *c.MerchantName)
			}
		}
	}
	return out
}

func sharedCandidateFor(t *testing.T, f *fakeCategorizer, name string) (categorization.Candidate, int) {
	t.Helper()
	want := strings.ToUpper(name)
	count, found := 0, categorization.Candidate{}
	for _, call := range f.candidates {
		for _, c := range call {
			if c.MerchantName != nil && strings.ToUpper(*c.MerchantName) == want {
				count++
				found = c
			}
		}
	}
	return found, count
}

func sharedGroupCounts(t *testing.T, res service.ApplyResult, name string) map[int]service.PatternGroup {
	t.Helper()
	groups := mpMerchantGroups(t, res, name)
	out := map[int]service.PatternGroup{}
	for _, g := range groups {
		out[g.Count] = g
	}
	return out
}

func TestReanalyzeSharedPurpose(t *testing.T) {
	ctx := t.Context()

	t.Run("same batch stores each distinct conclusion once", func(t *testing.T) {
		f := newMPFixture(t)
		f.fake.respond = groceryAnswer
		addSharedFillers(t, f, "Batch Filler", 0, 11)
		plain, reviewed := addSharedPair(t, f, "Shared Batch Market", 1, 1, 2, true)
		if len(plain) != 1 || len(reviewed) != 1 {
			t.Fatal("fixture")
		}
		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != 13 || start.Estimate == nil || start.Estimate.Patterns != 13 || start.Estimate.Calls != 2 {
			t.Fatalf("start %+v err=%v", start, err)
		}
		analyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		})
		if err != nil || analyzed.Calls != 1 || analyzed.SavedPatterns != 13 || analyzed.PendingPatterns != 0 || f.fake.calls != 1 {
			t.Fatalf("analyze %+v calls=%d err=%v", analyzed, f.fake.calls, err)
		}
		if len(f.fake.candidates) != 1 || len(f.fake.candidates[0]) != 13 {
			t.Fatalf("batch candidates = %+v", f.fake.candidates)
		}
		cand, count := sharedCandidateFor(t, f.fake, "Shared Batch Market")
		if count != 1 || cand.Count != 2 {
			t.Fatalf("shared candidate count=%d countfield=%d", count, cand.Count)
		}
		if rows := repeatCacheRows(t, f.db, f.uid); len(rows) != 13 {
			t.Fatalf("cache rows = %d, want 13", len(rows))
		}
		preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || preview.PendingPatterns != 0 {
			t.Fatalf("preview %+v err=%v", preview, err)
		}
		groups := mpMerchantGroups(t, preview, "Shared Batch Market")
		if len(groups) != 2 {
			t.Fatalf("shared display groups = %+v", groups)
		}
		for _, g := range groups {
			if !g.Review || !g.ChangesCategory || g.To != "Groceries" || g.FromID != f.shopping || g.Count != 1 {
				t.Fatalf("shared display group wrong: %+v", g)
			}
		}
		if groups[0].Key == groups[1].Key {
			t.Fatalf("display groups share a key: %+v", groups)
		}
		var written int64
		if err := f.db.Model(&model.Transaction{}).
			Where("user_id=? AND (categorization_method IN ? OR (category_id IS NOT NULL AND category_id<>?))", f.uid, []string{"ai", "manual"}, f.shopping).
			Count(&written).Error; err != nil || written != 0 {
			t.Fatalf("preview/analyze wrote ledger rows: %d %v", written, err)
		}
	})

	t.Run("cross batch full scan with the synthetic many merchants", func(t *testing.T) {
		f := newMPFixture(t)
		f.fake.respond = groceryAnswer
		base := sharedReviewedAt()
		addSharedFillers(t, f, "Full Scan Market", 0, 77)
		addSharedReviewedRow(t, f, "Shared Full Market", 2, -17, base)
		addSharedFillers(t, f, "Full Scan Market", 78, 565)
		addSharedPlainRow(t, f, "Shared Full Market", 3, -19, base.Add(time.Minute))

		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.ReanalyzeSince == nil || start.PendingPatterns != 567 || start.Estimate == nil || start.Estimate.Patterns != 567 || start.Estimate.Calls != 30 {
			t.Fatalf("start pending=%d estimate=%+v err=%v", start.PendingPatterns, start.Estimate, err)
		}
		key := start.AnalysisKey
		res := start
		for i := range 4 {
			res, err = f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
				Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: key,
			})
			if err != nil || res.Calls != 1 || res.SavedPatterns != 20 || res.PendingPatterns != 567-(i+1)*20 {
				t.Fatalf("batch %d: %+v err=%v", i+1, res, err)
			}
			key = res.AnalysisKey
		}
		preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || preview.PendingPatterns != 487 || preview.AnalysisKey != key || preview.Estimate == nil || preview.Estimate.Patterns != 487 || preview.Estimate.Calls != 26 {
			t.Fatalf("preview pending=%d estimate=%+v err=%v", preview.PendingPatterns, preview.Estimate, err)
		}
		calls := 4
		for res.PendingPatterns > 0 {
			res, err = f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
				Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: key,
			})
			if err != nil || res.Calls != 1 {
				t.Fatalf("resume %+v err=%v", res, err)
			}
			calls += res.Calls
			key = res.AnalysisKey
		}
		if calls != 29 || f.fake.calls != 29 || res.SavedPatterns != 7 {
			t.Fatalf("calls=%d fake=%d last=%+v", calls, f.fake.calls, res)
		}
		names := sharedCandidateNames(f.fake)
		if len(names) != 567 {
			t.Fatalf("candidates sent = %d, want 567", len(names))
		}
		seen := map[string]bool{}
		for _, name := range names {
			if seen[name] {
				t.Fatalf("candidate sent twice: %q", name)
			}
			seen[name] = true
		}
		cand, count := sharedCandidateFor(t, f.fake, "Shared Full Market")
		if count != 1 || cand.Count != 2 {
			t.Fatalf("shared candidate count=%d field=%d", count, cand.Count)
		}
		if rows := repeatCacheRows(t, f.db, f.uid); len(rows) != 567 {
			t.Fatalf("cache rows = %d, want 567", len(rows))
		}
		done, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || done.PendingPatterns != 0 {
			t.Fatalf("done preview %+v err=%v", done, err)
		}
		groups := mpMerchantGroups(t, done, "Shared Full Market")
		if len(groups) != 2 {
			t.Fatalf("shared groups = %d, want 2", len(groups))
		}
	})

	t.Run("reverse display order and different counts", func(t *testing.T) {
		for _, plainFirst := range []bool{true, false} {
			name := "reviewed first"
			if plainFirst {
				name = "plain first"
			}
			t.Run(name, func(t *testing.T) {
				f := newMPFixture(t)
				f.fake.respond = groceryAnswer
				if plainFirst {
					addSharedPair(t, f, "Shared Order Market", 2, 3, 2, true)
					addSharedFillers(t, f, "Order Filler", 0, 20)
				} else {
					addSharedFillers(t, f, "Order Filler", 0, 20)
					addSharedPair(t, f, "Shared Order Market", 2, 3, 2, false)
				}
				start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
				if err != nil || start.PendingPatterns != 22 || start.Estimate == nil || start.Estimate.Patterns != 22 || start.Estimate.Calls != 3 {
					t.Fatalf("start %+v err=%v", start, err)
				}
				key := start.AnalysisKey
				res := start
				for res.PendingPatterns > 0 {
					res, err = f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
						Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: key,
					})
					if err != nil {
						t.Fatalf("analyze pending=%d err=%v", res.PendingPatterns, err)
					}
					key = res.AnalysisKey
				}
				if f.fake.calls != 2 {
					t.Fatalf("calls = %d, want 2", f.fake.calls)
				}
				cand, count := sharedCandidateFor(t, f.fake, "Shared Order Market")
				if count != 1 || cand.Count != 5 {
					t.Fatalf("shared candidate count=%d field=%d", count, cand.Count)
				}
				preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
				if err != nil || preview.PendingPatterns != 0 {
					t.Fatalf("preview %+v err=%v", preview, err)
				}
				groups := sharedGroupCounts(t, preview, "Shared Order Market")
				if len(groups) != 2 || groups[2].Key == "" || groups[3].Key == "" {
					t.Fatalf("shared display groups = %+v", groups)
				}
				for _, g := range groups {
					if !g.Review || !g.ChangesCategory || g.To != "Groceries" {
						t.Fatalf("shared display group wrong: %+v", g)
					}
				}
			})
		}
	})

	t.Run("retry after interrupted batch keeps saved verdicts", func(t *testing.T) {
		f := newMPFixture(t)
		f.fake.respond = groceryAnswer
		addSharedFillers(t, f, "Retry Filler", 0, 18)
		addSharedPair(t, f, "Shared Retry Market", 1, 1, 2, true)
		addSharedFillers(t, f, "Retry Filler", 19, 43)
		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.PendingPatterns != 45 || start.Estimate == nil || start.Estimate.Calls != 4 {
			t.Fatalf("start %+v err=%v", start, err)
		}
		first, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		})
		if err != nil || first.Calls != 1 || first.SavedPatterns != 20 || first.PendingPatterns != 25 || f.fake.calls != 1 {
			t.Fatalf("first %+v calls=%d err=%v", first, f.fake.calls, err)
		}
		f.fake.err = service.AnalysisTimeout
		failed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: first.AnalysisKey,
		})
		if !errors.Is(err, service.AnalysisTimeout) || failed.PendingPatterns != 25 || failed.SavedPatterns != 0 || f.fake.calls != 2 {
			t.Fatalf("failed %+v calls=%d err=%v", failed, f.fake.calls, err)
		}
		f.fake.err = nil
		refreshed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || refreshed.PendingPatterns != 25 || refreshed.Estimate == nil || refreshed.Estimate.Patterns != 25 || refreshed.Estimate.Calls != 3 {
			t.Fatalf("refreshed %+v err=%v", refreshed, err)
		}
		if refreshed.AnalysisKey != first.AnalysisKey {
			t.Fatalf("interruption changed remaining key: first=%s refreshed=%s", first.AnalysisKey, refreshed.AnalysisKey)
		}
		if _, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		}); !errors.Is(err, service.ErrPatternChanged) || f.fake.calls != 2 {
			t.Fatalf("stale pre-batch key accepted: calls=%d err=%v", f.fake.calls, err)
		}
		key := refreshed.AnalysisKey
		res := refreshed
		for res.PendingPatterns > 0 {
			res, err = f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
				Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: key,
			})
			if err != nil {
				t.Fatalf("resume %+v err=%v", res.PendingPatterns, err)
			}
			key = res.AnalysisKey
		}
		if f.fake.calls != 4 || res.PendingPatterns != 0 {
			t.Fatalf("final calls=%d res=%+v", f.fake.calls, res)
		}
		// Calls after the first saved batch must contain only remaining tasks.
		saved := map[string]bool{}
		for _, c := range f.fake.candidates[0] {
			if c.MerchantName != nil {
				saved[*c.MerchantName] = true
			}
		}
		if len(saved) != 20 {
			t.Fatalf("first saved batch = %d, want 20", len(saved))
		}
		for _, call := range f.fake.candidates[1:] {
			for _, c := range call {
				if c.MerchantName != nil && saved[*c.MerchantName] {
					t.Fatalf("saved candidate resent: %s", *c.MerchantName)
				}
			}
		}
		cand, count := sharedCandidateFor(t, f.fake, "Shared Retry Market")
		if count != 1 || cand.Count != 2 {
			t.Fatalf("shared candidate count=%d field=%d", count, cand.Count)
		}
		if rows := repeatCacheRows(t, f.db, f.uid); len(rows) != 45 {
			t.Fatalf("cache rows = %d, want 45", len(rows))
		}
	})

	t.Run("partial success saves shared verdicts once and resumes", func(t *testing.T) {
		f := newMPFixture(t)
		addSharedPair(t, f, "Shared Partial Market", 1, 1, 2, true)
		addSharedFillers(t, f, "Partial Filler", 0, 9)
		f.fake.err = service.AnalysisInvalid
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			var out []categorization.Verdict
			for _, c := range in {
				if c.Ref <= 2 {
					out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "groceries", Confidence: .91, Reason: "partial"})
				}
			}
			return out
		}
		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.PendingPatterns != 11 || start.Estimate == nil || start.Estimate.Patterns != 11 {
			t.Fatalf("start %+v err=%v", start, err)
		}
		partial, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		})
		if err != nil || !partial.DryRun || partial.SavedPatterns != 3 || partial.PendingPatterns != 8 || len(partial.FailedTasks) != 8 || partial.AnalysisKey == "" || f.fake.calls != 1 {
			t.Fatalf("partial %+v calls=%d err=%v", partial, f.fake.calls, err)
		}
		// The same run skips tasks whose reply was unusable instead of
		// resending them, so a bad batch cannot block the rest.
		skipped, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: partial.AnalysisKey, Deferred: partial.FailedTasks,
		})
		if err != nil || skipped.Calls != 0 || skipped.PendingPatterns != 8 || f.fake.calls != 1 {
			t.Fatalf("deferred %+v calls=%d err=%v", skipped, f.fake.calls, err)
		}
		if rows := repeatCacheRows(t, f.db, f.uid); len(rows) != 3 {
			t.Fatalf("cache rows after partial = %d, want 3", len(rows))
		}
		groups := mpMerchantGroups(t, partial, "Shared Partial Market")
		if len(groups) != 2 {
			t.Fatalf("partial preview shared groups = %+v", groups)
		}
		fresh, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || fresh.PendingPatterns != 8 || fresh.AnalysisKey != partial.AnalysisKey || fresh.Estimate == nil || fresh.Estimate.Patterns != 8 {
			t.Fatalf("fresh %+v err=%v", fresh, err)
		}
		f.fake.err = nil
		f.fake.respond = groceryAnswer
		rest, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: fresh.AnalysisKey,
		})
		if err != nil || rest.PendingPatterns != 0 || rest.SavedPatterns != 8 || rest.Calls != 1 || f.fake.calls != 2 {
			t.Fatalf("rest %+v calls=%d err=%v", rest, f.fake.calls, err)
		}
		if len(f.fake.candidates) != 2 || len(f.fake.candidates[0]) != 11 || len(f.fake.candidates[1]) != 8 {
			t.Fatalf("candidate calls = %+v", f.fake.candidates)
		}
		for _, c := range f.fake.candidates[1] {
			if c.MerchantName != nil && *c.MerchantName == "Shared Partial Market" {
				t.Fatalf("shared partial verdict requested again: %+v", c)
			}
		}
		if rows := repeatCacheRows(t, f.db, f.uid); len(rows) != 11 {
			t.Fatalf("cache rows = %d, want 11", len(rows))
		}
	})

	t.Run("real changes invalidate the preview key", func(t *testing.T) {
		f := newMPFixture(t)
		f.fake.respond = groceryAnswer
		addSharedPair(t, f, "Shared Conflict Market", 1, 1, 2, true)
		addSharedFillers(t, f, "Conflict Filler", 0, 9)
		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.PendingPatterns != 11 {
			t.Fatalf("start %+v err=%v", start, err)
		}
		// Another row is added before the first batch runs.
		addSharedFillers(t, f, "Conflict Filler", 10, 10)
		if _, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		}); !errors.Is(err, service.ErrPatternChanged) || f.fake.calls != 0 || len(repeatCacheRows(t, f.db, f.uid)) != 0 {
			t.Fatalf("added row not detected: calls=%d err=%v", f.fake.calls, err)
		}
		changed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || changed.PendingPatterns != 12 {
			t.Fatalf("after added row %+v err=%v", changed, err)
		}
		// A new row sharing the same purpose changes the participating count.
		addSharedPlainRow(t, f, "Shared Conflict Market", 4, -22, sharedReviewedAt().Add(2*time.Minute))
		if _, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: changed.AnalysisKey,
		}); !errors.Is(err, service.ErrPatternChanged) || f.fake.calls != 0 {
			t.Fatalf("changed shared count not detected: calls=%d err=%v", f.fake.calls, err)
		}
		final, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || final.PendingPatterns != 12 || final.Estimate == nil || final.Estimate.Patterns != 12 {
			t.Fatalf("final preview %+v err=%v", final, err)
		}
		key := final.AnalysisKey
		res := final
		for res.PendingPatterns > 0 {
			res, err = f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
				Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: key,
			})
			if err != nil {
				t.Fatalf("resume %+v err=%v", res.PendingPatterns, err)
			}
			key = res.AnalysisKey
		}
		if f.fake.calls != 1 {
			t.Fatalf("final calls = %d, want 1", f.fake.calls)
		}
		cand, count := sharedCandidateFor(t, f.fake, "Shared Conflict Market")
		if count != 1 || cand.Count != 3 {
			t.Fatalf("shared candidate count=%d field=%d", count, cand.Count)
		}
	})

	t.Run("saved verdicts are not paid for again", func(t *testing.T) {
		f := newMPFixture(t)
		f.fake.respond = groceryAnswer
		addSharedPair(t, f, "Shared Saved Market", 2, 1, 2, true)
		addSharedFillers(t, f, "Saved Filler", 0, 3)
		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.PendingPatterns != 5 {
			t.Fatalf("start %+v err=%v", start, err)
		}
		analyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		})
		if err != nil || analyzed.PendingPatterns != 0 || analyzed.SavedPatterns != 5 || f.fake.calls != 1 {
			t.Fatalf("analyzed %+v calls=%d err=%v", analyzed, f.fake.calls, err)
		}
		preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || preview.PendingPatterns != 0 || preview.AnalysisKey == "" {
			t.Fatalf("preview %+v err=%v", preview, err)
		}
		replayed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: preview.AnalysisKey,
		})
		if err != nil || replayed.Calls != 0 || replayed.SavedPatterns != 0 || replayed.PendingPatterns != 0 || f.fake.calls != 1 {
			t.Fatalf("replayed %+v calls=%d err=%v", replayed, f.fake.calls, err)
		}
		if _, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		}); !errors.Is(err, service.ErrPatternChanged) || f.fake.calls != 1 {
			t.Fatalf("old key replayed: calls=%d err=%v", f.fake.calls, err)
		}
	})

	t.Run("different model inputs under one normalized purpose are not reused", func(t *testing.T) {
		f := newMPFixture(t)
		f.fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			var out []categorization.Verdict
			for _, c := range in {
				slug := "food-and-dining"
				if c.MerchantName != nil && *c.MerchantName == "Case Shared Market" {
					slug = "groceries"
				}
				out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: .91, Reason: "input"})
			}
			return out
		}
		addSharedPlainRow(t, f, "Case Shared Market", 2, -20, sharedReviewedAt())
		addSharedReviewedRow(t, f, "CASE SHARED MARKET", 3, -40, sharedReviewedAt().Add(time.Minute))
		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.PendingPatterns != 2 || start.Estimate == nil || start.Estimate.Patterns != 2 || start.Estimate.Calls != 2 {
			t.Fatalf("start pending=%d estimate=%+v err=%v", start.PendingPatterns, start.Estimate, err)
		}
		analyzed, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		})
		if err != nil || analyzed.SavedPatterns != 2 || analyzed.PendingPatterns != 0 || f.fake.calls != 1 {
			t.Fatalf("analyze %+v calls=%d err=%v", analyzed, f.fake.calls, err)
		}
		if len(f.fake.candidates) != 1 || len(f.fake.candidates[0]) != 2 {
			t.Fatalf("candidates = %+v", f.fake.candidates)
		}
		if f.fake.candidates[0][0].MerchantName == nil || f.fake.candidates[0][1].MerchantName == nil ||
			*f.fake.candidates[0][0].MerchantName == *f.fake.candidates[0][1].MerchantName {
			t.Fatalf("distinct raw merchant inputs collapsed: %+v", f.fake.candidates[0])
		}
		if rows := repeatCacheRows(t, f.db, f.uid); len(rows) != 2 {
			t.Fatalf("cache rows = %d, want 2", len(rows))
		}
		preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || preview.PendingPatterns != 0 {
			t.Fatalf("preview pending=%d err=%v", preview.PendingPatterns, err)
		}
		groups := mpMerchantGroups(t, preview, "Case Shared Market")
		if len(groups) != 2 {
			t.Fatalf("groups = %+v", groups)
		}
		var other model.Category
		if err := f.db.Where("slug=?", "food-and-dining").First(&other).Error; err != nil {
			t.Fatal(err)
		}
		to := map[string]bool{}
		for _, g := range groups {
			to[g.To] = true
		}
		if !to["Groceries"] || !to[other.Name] {
			t.Fatalf("verdicts reused across different inputs: %+v", groups)
		}
	})

	t.Run("two display groups can be selected independently", func(t *testing.T) {
		f := newMPFixture(t)
		f.fake.respond = groceryAnswer
		plain, reviewed := addSharedPair(t, f, "Shared Choice Market", 2, 1, 2, true)
		start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
		if err != nil || start.PendingPatterns != 1 {
			t.Fatalf("start %+v err=%v", start, err)
		}
		if _, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
		}); err != nil || f.fake.calls != 1 {
			t.Fatalf("analyze err=%v calls=%d", err, f.fake.calls)
		}
		preview, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince})
		if err != nil || preview.PendingPatterns != 0 {
			t.Fatalf("preview %+v err=%v", preview, err)
		}
		groups := sharedGroupCounts(t, preview, "Shared Choice Market")
		if len(groups) != 2 || groups[2].Key == "" || groups[1].Key == "" {
			t.Fatalf("groups = %+v", groups)
		}
		originalPlain := make([]*model.Transaction, len(plain))
		for i, row := range plain {
			originalPlain[i] = repeatReload(t, f.db, f.uid, row.ID)
		}
		originalReviewed := repeatReload(t, f.db, f.uid, reviewed[0].ID)
		if originalReviewed.CategoryID == nil || *originalReviewed.CategoryID != f.shopping {
			t.Fatalf("fixture reviewed row: %+v", originalReviewed)
		}

		applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Selected: []string{groups[2].Key},
		})
		if err != nil || applied.Updated != 2 || applied.RunID == nil {
			t.Fatalf("apply plain %+v err=%v", applied, err)
		}
		for _, row := range originalPlain {
			got := repeatReload(t, f.db, f.uid, row.ID)
			if got.CategoryID == nil || *got.CategoryID != f.groceries || got.CategorizationMethod == nil || *got.CategorizationMethod != "manual" {
				t.Fatalf("plain row not applied: %+v", got)
			}
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, reviewed[0].ID), originalReviewed, "reviewed peer after plain apply")
		if _, err := f.svc.UndoApply(ctx, f.uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		afterUndoPlain := make([]*model.Transaction, len(plain))
		for i, row := range originalPlain {
			got := repeatReload(t, f.db, f.uid, row.ID)
			if got.CategoryID == nil || *got.CategoryID != f.shopping || got.CategorizationMethod == nil || *got.CategorizationMethod != "plaid_default" {
				t.Fatalf("plain row not undone: %+v", got)
			}
			afterUndoPlain[i] = got
		}

		applied, err = f.svc.Organize(ctx, f.uid, false, service.PatternRequest{
			Reanalyze: true, Since: start.ReanalyzeSince, Selected: []string{groups[1].Key},
		})
		if err != nil || applied.Updated != 1 || applied.RunID == nil {
			t.Fatalf("apply reviewed %+v err=%v", applied, err)
		}
		got := repeatReload(t, f.db, f.uid, reviewed[0].ID)
		if got.CategoryID == nil || *got.CategoryID != f.groceries || got.CategorizationMethod == nil || *got.CategorizationMethod != "manual" {
			t.Fatalf("reviewed row not applied: %+v", got)
		}
		for i, row := range afterUndoPlain {
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, plain[i].ID), row, "plain peer after reviewed apply")
		}
		if _, err := f.svc.UndoApply(ctx, f.uid, *applied.RunID); err != nil {
			t.Fatal(err)
		}
		// Undo restores the reviewed row and leaves both display groups open.
		restored := repeatReload(t, f.db, f.uid, reviewed[0].ID)
		if restored.CategoryID == nil || *restored.CategoryID != f.shopping || restored.CategorizationMethod == nil || *restored.CategorizationMethod != "plaid_default" {
			t.Fatalf("reviewed row not undone: %+v", restored)
		}
		if _, err := repository.NewTransactionRepository(f.db).GetByID(ctx, f.uid, plain[0].ID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("daily processes more than one batch without skipping or panicking", func(t *testing.T) {
		f := newMPFixture(t)
		f.fake.respond = groceryAnswer
		const merchants = 30
		for i := range merchants {
			row := mkTxn(t, f.db, f.uid, f.acct, merchant(fmt.Sprintf("Daily Batch Market %02d", i)))
			sourceFor(t, f.db, row, "bank", mediumBank)
			if err := f.db.Model(row).Update("created_at", time.Now().UTC()).Error; err != nil {
				t.Fatal(err)
			}
		}
		budget := 5
		daily, err := f.svc.Daily(ctx, f.uid, &budget)
		if err != nil || daily.SavedPatterns != merchants {
			t.Fatalf("daily: %+v err=%v", daily, err)
		}
		if f.fake.calls != 2 || len(f.fake.candidates) != 2 {
			t.Fatalf("daily calls=%d batches=%d, want 2", f.fake.calls, len(f.fake.candidates))
		}
		seen := map[string]bool{}
		for _, call := range f.fake.candidates {
			for _, c := range call {
				if c.MerchantName == nil || seen[*c.MerchantName] {
					t.Fatalf("daily candidate missing or duplicated: %+v", c)
				}
				seen[*c.MerchantName] = true
			}
		}
		if len(seen) != merchants {
			t.Fatalf("daily candidates=%d, want %d", len(seen), merchants)
		}
	})
}
