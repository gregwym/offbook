package service_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

type reanalyzeScanWire struct {
	systems               []string
	calls, accepted, rows int
	seen                  map[string]bool
}

func (w *reanalyzeScanWire) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	var body struct {
		Messages []struct{ Role, Content string }
	}
	if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
		return nil, e
	}
	var patterns []categorization.Candidate
	for _, m := range body.Messages {
		if m.Role == "system" {
			w.systems = append(w.systems, m.Content)
		}
		if m.Role == "user" {
			if strings.Contains(m.Content, "transaction_id") || strings.Contains(m.Content, "account_id") {
				return nil, fmt.Errorf("internal fields sent")
			}
			parsed, _, e := categorization.ParseCompactPrompt(m.Content)
			if e != nil {
				return nil, e
			}
			patterns = parsed
		}
	}
	if len(patterns) == 0 {
		return nil, fmt.Errorf("empty request")
	}
	w.calls++
	if w.calls == 5 {
		return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	}
	var vs []map[string]any
	for _, c := range patterns {
		if c.Ref != len(vs) {
			return nil, fmt.Errorf("bad ref")
		}
		vs = append(vs, map[string]any{"ref": c.Ref, "confidence": .96, "category_slug": "groceries", "reason": "synthetic"})
		c.PriorProposals = nil
		c.Ref = 0
		k, _ := json.Marshal(c)
		if w.seen[string(k)] {
			return nil, fmt.Errorf("repeat of a saved candidate")
		}
		w.seen[string(k)] = true
		w.accepted++
		w.rows += c.Count
	}
	answer, _ := json.Marshal(map[string]any{"verdicts": vs})
	raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": string(answer)}}}})
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
}
func TestReanalyzeFullRequestCycle(t *testing.T) {
	ctx := t.Context()
	f := newMPFixture(t)
	svc, settings := patternsForTest(t, f.db, f.uid, f.fake)
	w := &reanalyzeScanWire{seen: map[string]bool{}}
	svc.WithPatterns(settings.source, func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
		return ai.NewPatternCategorizerWithTransport(p, w)
	}, 20)
	ids := map[int64]bool{}
	for i := range 566 {
		row := f.target(t, fmt.Sprintf("Synthetic Vender %03d", i), i%28+1, int64(-13-i%29), repeatHighBank)
		ids[row.ID] = true
	}
	base := sharedReviewedAt()
	a := addSharedPlainRow(t, f, "Dual Example", 2, -17, base)
	b := addSharedReviewedRow(t, f, "Dual Example", 3, -19, base.Add(time.Minute))
	ids[a.ID] = true
	ids[b.ID] = true
	for i := range 8 {
		row := mkTxn(t, f.db, f.uid, f.acct, withDescription(fmt.Sprintf("Synthetic Description %02d", i)), func(r *model.Transaction) { r.Pending = i%2 == 0 })
		sourceFor(t, f.db, row, "bank", repeatHighBank)
		ids[row.ID] = true
	}
	var groups []service.OrganizedGroupForTest
	svc.ObserveOrganizedGroupsForTest(func(g []service.OrganizedGroupForTest) { groups = g })
	res, err := svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || w.calls != 0 {
		t.Fatal(err)
	}
	n := res.PendingPatterns
	since := res.ReanalyzeSince
	t.Logf("start: seeded=%d scanned=%d tasks=%d", len(ids), res.Scanned, n)
	for res.PendingPatterns > 0 {
		if w.calls > 100 {
			t.Fatal("no progress")
		}
		before := res.PendingPatterns
		res, err = svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: since, Analyze: true, AnalysisKey: res.AnalysisKey})
		if w.calls == 5 {
			if err == nil {
				t.Fatal("expected 503")
			}
			res, err = svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: since})
			if err != nil || res.PendingPatterns != before || w.calls != 5 {
				t.Fatal("incorrect resume", err, res.PendingPatterns, before, w.calls)
			}
			t.Logf("saved=%d remaining=%d after interruption", w.accepted, res.PendingPatterns)
			continue
		}
		if err != nil || res.PendingPatterns >= before {
			t.Fatalf("stalled after %d calls: %v remain=%d previous=%d", w.calls, err, res.PendingPatterns, before)
		}
	}
	final, err := svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: since})
	if err != nil || final.PendingPatterns > 0 || w.accepted != n || w.calls != (n+19)/20+1 {
		t.Fatalf("resume incomplete: calls=%d, accepted=%d of %d, %v", w.calls, w.accepted, n, err)
	}
	listed := 0
	for _, g := range groups {
		for _, id := range g.RowIDs {
			if !ids[id] {
				t.Fatal("duplicate or foreign ID")
			}
			delete(ids, id)
			listed++
		}
	}
	t.Logf("complete: requests=%d including 503, tasks=%d, modelInputRows=%d, finalGroupRows=%d, unaccounted=%d", w.calls, w.accepted, w.rows, listed, len(ids))
	if len(ids) > 0 || w.rows != len(ids)+listed {
		t.Error("not all rows covered")
	}
}

func TestReanalyzeTransferContext(t *testing.T) {
	ctx := t.Context()
	f := newMPFixture(t)
	f.fake.respond = groceryAnswer
	asset, e := repository.NewAssetRepository(f.db).EnsureBySymbolKind(ctx, "SYNTHKZ", model.AssetKindCrypto, "Synthetic holding")
	if e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"Membership reward", "Yield interest", "Account transfer", "Securities dividend"} {
		row := mkTxn(t, f.db, f.uid, f.acct, withDescription(s), repeatAmount(15), func(r *model.Transaction) {
			if s == "Membership reward" || s == "Yield interest" {
				r.AssetID = asset.ID
				r.ReviewedAt = new(time.Now().UTC())
			}
		})
		if s == "Account transfer" {
			if e := f.db.Model(row).Update("category_id", categorySlugID(t, f.db, "transfer")).Error; e != nil {
				t.Fatal(e)
			}
		}
		raw := "{\"type\":\"transfer\",\"subtype\":\"transfer\"}"
		if s == "Securities dividend" {
			raw = "{\"type\":\"cash\",\"subtype\":\"dividend\"}"
		}
		sourceFor(t, f.db, row, "investment", raw)
	}
	start, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range res.Groups {
		t.Logf("name=%s to=%s reason=%s", g.Merchant, g.To, g.Reason)
	}
	seen := map[string]bool{}
	for _, batch := range f.fake.candidates {
		for _, c := range batch {
			seen[c.TransactionName] = true
		}
	}
	if len(res.Groups) != 4 {
		t.Errorf("only %d of 4 original activities visible", len(res.Groups))
	}
	if seen["Account transfer"] {
		t.Fatal("filed transfer sent")
	}
	for _, g := range res.Groups {
		if strings.Contains(g.Merchant, "REWARD") || strings.Contains(g.Merchant, "INTEREST") {
			if g.To == "Transfer" || !g.Review || g.Limitation == "" {
				t.Errorf("not proposal-only: %s %s", g.Merchant, g.To)
			}
		}
	}
	t.Logf("sent=%v scanned=%d groups=%d", seen, start.Scanned, len(res.Groups))
	for _, s := range []string{"Membership reward", "Yield interest", "Securities dividend"} {
		if !seen[s] {
			t.Errorf("missing %s", s)
		}
	}
}

func TestReanalyzePurposeBoundaries(t *testing.T) {
	f := newMPFixture(t)
	f.fake.respond = groceryAnswer
	ctx := t.Context()
	for i, s := range []string{"River Music", "Stone Ferry", "Festival Fees", "Synthetic Description 02", "Synthetic Description 03", "Synthetic Description 04"} {
		row := mkTxn(t, f.db, f.uid, f.acct, withDescription(s), func(r *model.Transaction) { r.Pending = i%2 == 0 })
		sourceFor(t, f.db, row, "bank", repeatHighBank)
	}
	req := service.PatternRequest{Reanalyze: true}
	preview, e := f.svc.Organize(ctx, f.uid, true, req)
	if e != nil {
		t.Fatal(e)
	}
	req.Analyze = true
	req.Since = preview.ReanalyzeSince
	req.AnalysisKey = preview.AnalysisKey
	_, e = f.svc.Organize(ctx, f.uid, true, req)
	if e != nil {
		t.Fatal(e)
	}
	for _, batch := range f.fake.candidates {
		for _, p := range batch {
			t.Logf("context count=%d name=%q details=%v", p.Count, p.TransactionName, p.Descriptions)
		}
	}
	t.Logf("tasks=%d", preview.PendingPatterns)
	if preview.PendingPatterns < 4 {
		t.Fatal("merged unrelated inputs")
	}
}

func TestReanalyzePromptCycle(t *testing.T) {
	ctx := t.Context()
	f := newMPFixture(t)
	svc, settings := patternsForTest(t, f.db, f.uid, f.fake)
	w := &reanalyzeScanWire{}
	svc.WithPatterns(settings.source, func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
		return ai.NewPatternCategorizerWithTransport(p, w)
	}, 2)
	for i := range 4 {
		f.target(t, fmt.Sprintf("Synthetic %d", i), i+1, int64(-9-i), repeatHighBank)
	}
	const a = "Choose a child for refunds from the original expense."
	const b = "Distinguish recurring services from hardware."
	if _, err := svc.Organize(ctx, f.uid, true, service.PatternRequest{ClassificationPrompt: a}); err == nil {
		t.Fatal("ordinary prompt accepted")
	}
	base, err := svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || base.DefaultPrompt != categorization.DefaultGuidance || base.Estimate == nil || w.calls != 0 {
		t.Fatal(err, base.PendingPatterns, w.calls)
	}
	since := base.ReanalyzeSince
	for _, prompt := range []string{a, b} {
		w.seen = map[string]bool{}
		pass := service.PatternRequest{Reanalyze: true, Since: since, ClassificationPrompt: prompt}
		r, err := svc.Organize(ctx, f.uid, true, pass)
		if err != nil || r.PendingPatterns != 4 || r.ClassificationPrompt != prompt || r.Estimate.InputTokens != base.Estimate.InputTokens+(r.Estimate.Calls-1)*((len(categorization.SystemPrompt(prompt))+3)/4-categorization.EstimatedPromptTokens) {
			t.Fatal("new estimate", r.PendingPatterns, r.ClassificationPrompt, err)
		}
		stale := pass
		stale.Analyze = true
		stale.AnalysisKey = base.AnalysisKey
		n := w.calls
		if _, err := svc.Organize(ctx, f.uid, true, stale); err != service.ErrPatternChanged || w.calls != n {
			t.Fatal("stale paid", err)
		}
		for i := range 2 {
			req := pass
			req.Analyze = true
			req.AnalysisKey = r.AnalysisKey
			r, err = svc.Organize(ctx, f.uid, true, req)
			if err != nil || w.calls != n+1+i || r.PendingPatterns != 2-2*i || !strings.Contains(w.systems[w.calls-1], prompt) || strings.Contains(w.systems[w.calls-1], categorization.DefaultGuidance) || !strings.Contains(w.systems[w.calls-1], "Return compact CSV rows only") {
				t.Fatal("wrong prompt or batch", err, r.PendingPatterns, w.calls)
			}
			r, err = svc.Organize(ctx, f.uid, true, pass)
			if err != nil || r.PendingPatterns != 2-2*i || w.calls != n+1+i {
				t.Fatal("resume failed", err)
			}
		}
	}
	reset, err := svc.Organize(ctx, f.uid, true, service.PatternRequest{Reanalyze: true, Since: since, ClassificationPrompt: base.DefaultPrompt})
	if err != nil || reset.PendingPatterns != 4 || reset.AnalysisKey != base.AnalysisKey || w.calls != 4 {
		t.Fatal("default polluted", err, reset.PendingPatterns)
	}
}
