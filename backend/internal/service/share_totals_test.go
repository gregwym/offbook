package service_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

func eqDay(month time.Month, day int) time.Time {
	return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC)
}

// eqBankShares books what a bank connection reported.
func eqBankShares(t *testing.T, g *gorm.DB, uid, aid, asset int64, key string, day time.Time, shares int64) int64 {
	t.Helper()
	name := "Distribution"
	entry := model.Transaction{UserID: uid, AccountID: aid, AssetID: asset, Kind: model.KindFlow, Amount: decimal.NewFromInt(shares), TransactionDate: day, Source: model.SourcePlaid, Description: &name}
	if err := g.Create(&entry).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Create(&model.SourceRecord{
		UserID: uid, AccountID: &aid, Source: model.SourcePlaid, Product: "investment", Event: "added", SourceKey: key, Digest: key,
		BookedDate: day.Format(time.DateOnly), AssetID: asset, Amount: entry.Amount, Outcome: model.SourceBooked, Current: true, TransactionID: &entry.ID,
	}).Error; err != nil {
		t.Fatal(err)
	}
	return entry.ID
}

type eqBank struct {
	day    time.Time
	shares int64
}

// eqMoves leaves out the opening and closing lines.
func eqMoves(r *service.ImportResult) []service.ImportRowResult {
	return slices.DeleteFunc(slices.Clone(r.Rows), func(r service.ImportRowResult) bool { return r.Status == service.ImportReport })
}

// A statement prints one line for each grant and for withheld shares. The bank
// reports the day in its own way. What adds up is the same event.
func TestEquityStatementTotals(t *testing.T) {
	grants := [][]eqMove{
		{{"10-Mar-2026", "Release (RB1)", 10}, {"10-Mar-2026", "Release (RB2)", 6}},
		{{"10-Mar-2026", "Release (RB3)", 4}},
	}
	withheld := [][]eqMove{{{"10-Mar-2026", "Release (RB1)", 10}, {"10-Mar-2026", "Release (RB2)", 6}, {"10-Mar-2026", "Shares Withheld", -5}}}
	for _, tc := range []struct {
		name  string
		plans [][]eqMove
		bank  []eqBank
		// want is the status of each line, then the shares after the import.
		want   []service.ImportRowStatus
		shares int64
	}{
		{"grants and one total", grants, []eqBank{{eqDay(3, 10), 20}}, []service.ImportRowStatus{"duplicate", "duplicate", "duplicate"}, 165},
		{"one line and several bank entries", [][]eqMove{{{"10-Mar-2026", "Release (RB1)", 20}}}, []eqBank{{eqDay(3, 10), 12}, {eqDay(3, 10), 8}}, []service.ImportRowStatus{"new"}, 185},
		{"net of withheld shares", withheld, []eqBank{{eqDay(3, 10), 11}}, []service.ImportRowStatus{"duplicate", "duplicate", "duplicate"}, 156},
		{"bank leaves out withheld shares", withheld, []eqBank{{eqDay(3, 10), 16}}, []service.ImportRowStatus{"duplicate", "duplicate", "new"}, 156},
		{"one arrival, posted a day later", [][]eqMove{{{"10-Mar-2026", "Release (RB1)", 16}, {"10-Mar-2026", "Shares Withheld", -5}}}, []eqBank{{eqDay(3, 11), 16}}, []service.ImportRowStatus{"duplicate", "new"}, 156},
		{"each day has its own entry", [][]eqMove{{{"10-Mar-2026", "Release (RB1)", 16}, {"11-Mar-2026", "Release (RB2)", 16}}}, []eqBank{{eqDay(3, 11), 16}}, []service.ImportRowStatus{"new", "duplicate"}, 177},
		{"posted two days later", grants, []eqBank{{eqDay(3, 12), 20}}, []service.ImportRowStatus{"duplicate", "duplicate", "duplicate"}, 165},
		{"posted three days later", grants, []eqBank{{eqDay(3, 13), 20}}, []service.ImportRowStatus{"new", "new", "new"}, 185},
		{"two days could fit", grants, []eqBank{{eqDay(3, 9), 20}, {eqDay(3, 11), 20}}, []service.ImportRowStatus{"review", "review", "review"}, 185},
		{"the same day wins", grants, []eqBank{{eqDay(3, 10), 20}, {eqDay(3, 11), 20}}, []service.ImportRowStatus{"duplicate", "duplicate", "duplicate"}, 185},
		{"another total", grants, []eqBank{{eqDay(3, 10), 19}}, []service.ImportRowStatus{"new", "new", "new"}, 184},
		{"a total and one like a line", grants, []eqBank{{eqDay(3, 10), 20}, {eqDay(3, 10), 4}}, []service.ImportRowStatus{"duplicate", "duplicate", "duplicate"}, 169},
		{"every entry has its line", [][]eqMove{{{"10-Mar-2026", "Release (RB1)", 16}, {"10-Mar-2026", "Release (RB2)", 4}}}, []eqBank{{eqDay(3, 10), 4}, {eqDay(3, 10), 16}, {eqDay(3, 10), 20}}, []service.ImportRowStatus{"duplicate", "duplicate"}, 185},
		{"part of the day", grants, []eqBank{{eqDay(3, 10), 16}}, []service.ImportRowStatus{"new", "new", "new"}, 181},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, uid, aid, g, acme := newEquityImportSvc(t)
			var bank []int64
			for i, b := range tc.bank {
				bank = append(bank, eqBankShares(t, g, uid, aid, acme, string(rune('a'+i)), b.day, b.shares))
			}
			before := eqSvcFold(t, g, uid, aid, acme)
			pages := eqTotalsStatement(145, tc.plans...)
			statement := func() *service.ImportJobView {
				return eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "totals"), false)
			}
			check := func(when string, res *service.ImportResult) {
				t.Helper()
				var got []service.ImportRowStatus
				for _, r := range eqMoves(res) {
					got = append(got, r.Status)
					if r.Status == service.ImportDuplicate && !slices.Contains(bank, r.Match) {
						t.Errorf("%s: line %d matches #%d, want one of %v", when, r.Line, r.Match, bank)
					}
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("%s: lines are %v, want %v", when, got, tc.want)
				}
				if got := eqSvcFold(t, g, uid, aid, acme); !got.Equal(decimal.NewFromInt(tc.shares)) {
					t.Errorf("%s: shares = %s, want %d", when, got, tc.shares)
				}
			}
			view := statement()
			check("import", eqSvcCommit(t, svc, uid, view))
			var records int64
			if err := g.Model(&model.SourceRecord{}).Where("job_id = ? AND current AND outcome <> ?", view.ID, model.SourceReport).Count(&records).Error; err != nil || int(records) != len(tc.want) {
				t.Errorf("kept %d originals, err %v, want %d", records, err, len(tc.want))
			}

			eqSvcUndo(t, svc, uid, view.ID)
			if got := eqSvcFold(t, g, uid, aid, acme); !got.Equal(before) {
				t.Errorf("after undo: shares = %s, want %s", got, before)
			}
			var kept int64
			if err := g.Model(&model.Transaction{}).Where("id IN ?", bank).Count(&kept).Error; err != nil || int(kept) != len(bank) {
				t.Errorf("after undo: %d bank entries, err %v, want %d", kept, err, len(bank))
			}
			check("import again", eqSvcCommit(t, svc, uid, statement()))
		})
	}
}

// The preview names the bank entry that already counts the shares, and shows
// by how much the ledger would exceed the statement when it does not add up.
func TestEquityStatementTotalsPreview(t *testing.T) {
	plan := []eqMove{{"10-Mar-2026", "Release (RB1)", 10}, {"10-Mar-2026", "Release (RB2)", 6}, {"10-Mar-2026", "Release (RB3)", 4}}
	preview := func(t *testing.T, bank int64) (*service.ImportResult, int64) {
		svc, uid, aid, g, acme := newEquityImportSvc(t)
		id := eqBankShares(t, g, uid, aid, acme, "total", eqDay(3, 10), bank)
		view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqTotalsStatement(145, plan), "preview"), false)
		return view.Preview, id
	}
	t.Run("adds up", func(t *testing.T) {
		res, id := preview(t, 20)
		moves := eqMoves(res)
		for _, r := range moves {
			if r.Match != id || len(r.Together) != 3 || len(r.Candidates) != 1 || r.Candidates[0].Day != "2026-03-10" || !r.Candidates[0].Total.Equal(decimal.NewFromInt(20)) {
				t.Errorf("line %d = %+v, want three lines together with #%d", r.Line, r, id)
			}
		}
		if p := res.Positions[0]; p.Effect == nil || !p.Effect.Adjustment.IsZero() {
			t.Errorf("holding = %+v, want no difference", p.Effect)
		}
	})
	t.Run("does not add up", func(t *testing.T) {
		res, _ := preview(t, 19)
		if res.NewCount != 3 {
			t.Errorf("new = %d, want 3", res.NewCount)
		}
		if p := res.Positions[0]; p.Effect == nil || p.Effect.Kind != "pending" || !p.Effect.Adjustment.Equal(decimal.NewFromInt(-19)) {
			t.Errorf("holding = %+v, want 19 shares too many", p.Effect)
		}
	})
}

// When two bank entries could be the total, one choice of the owner settles
// all of its lines, in the preview and after the import.
func TestEquityStatementTotalsChoice(t *testing.T) {
	setup := func(t *testing.T) (*service.TransactionService, int64, int64, *gorm.DB, int64, []int64, *service.ImportJobView) {
		svc, uid, aid, g, acme := newEquityImportSvc(t)
		bank := []int64{
			eqBankShares(t, g, uid, aid, acme, "a", eqDay(3, 9), 20),
			eqBankShares(t, g, uid, aid, acme, "b", eqDay(3, 11), 20),
		}
		view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqTotalsStatement(145,
			[]eqMove{{"10-Mar-2026", "Release (RB1)", 12}, {"10-Mar-2026", "Release (RB2)", 8}}), "choice"), false)
		for _, r := range eqMoves(view.Preview) {
			if r.Status != service.ImportReviewRow || len(r.Candidates) != 2 || r.Error == "" {
				t.Fatalf("line %d = %+v, want a question with both entries", r.Line, r)
			}
		}
		return svc, uid, aid, g, acme, bank, view
	}
	t.Run("in the preview", func(t *testing.T) {
		svc, uid, _, _, _, bank, view := setup(t)
		line := eqMoves(view.Preview)[0].Line
		for _, r := range eqMoves(eqSvcRevisePreview(t, svc, uid, view, service.ImportReview{Matches: map[int]int64{line: bank[1]}, Complete: true})) {
			if r.Status != service.ImportDuplicate || r.Match != bank[1] {
				t.Errorf("line %d = %s #%d, want #%d", r.Line, r.Status, r.Match, bank[1])
			}
		}
	})
	t.Run("as separate entries", func(t *testing.T) {
		svc, uid, _, _, _, _, view := setup(t)
		matches := map[int]int64{}
		for _, r := range eqMoves(view.Preview) {
			matches[r.Line] = -1
		}
		if res := eqSvcRevisePreview(t, svc, uid, view, service.ImportReview{Matches: matches, Complete: true}); res.NewCount != 2 {
			t.Errorf("new = %d, want 2; rows=%+v", res.NewCount, res.Rows)
		}
	})
	t.Run("an entry that does not fit", func(t *testing.T) {
		svc, uid, _, _, _, _, view := setup(t)
		line := eqMoves(view.Preview)[0].Line
		_, err := svc.Reviewing(service.ImportReview{Matches: map[int]int64{line: 1 << 40}, Preview: true, Version: view.Preview.Version}).CommitJob(context.Background(), uid, view.ID, nil)
		if err == nil {
			t.Error("accepted an entry that is not a candidate")
		}
	})
	t.Run("as separate entries after the import", func(t *testing.T) {
		svc, uid, aid, g, acme, _, view := setup(t)
		eqSvcCommit(t, svc, uid, view)
		waiting, err := svc.Evidence(t.Context(), uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(waiting, func(e service.ActivityEvidence) bool { return e.Outcome == model.SourceReview })
		if err := svc.ChooseEvidence(t.Context(), uid, aid, service.EvidenceChoice{ID: waiting[i].ID, Match: -1, Version: waiting[i].Version}); err != nil {
			t.Fatal(err)
		}
		var booked int64
		if err := g.Model(&model.SourceRecord{}).Where("job_id = ? AND current AND outcome = 'booked'", view.ID).Count(&booked).Error; err != nil || booked != 2 {
			t.Errorf("booked %d records, err %v, want both", booked, err)
		}
		if got := eqSvcFold(t, g, uid, aid, acme); !got.Equal(decimal.NewFromInt(205)) {
			t.Errorf("shares = %s, want 205", got)
		}
		eqSvcUndo(t, svc, uid, view.ID)
		if got := eqSvcFold(t, g, uid, aid, acme); !got.Equal(decimal.NewFromInt(185)) {
			t.Errorf("after undo: shares = %s, want 185", got)
		}
	})
	t.Run("after the import", func(t *testing.T) {
		svc, uid, aid, g, acme, bank, view := setup(t)
		eqSvcCommit(t, svc, uid, view)
		waiting, err := svc.Evidence(context.Background(), uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		waiting = slices.DeleteFunc(waiting, func(e service.ActivityEvidence) bool { return e.Outcome != model.SourceReview })
		if len(waiting) != 2 || len(waiting[0].Candidates) != 2 {
			t.Fatalf("waiting = %+v, want two records with both entries", waiting)
		}
		if err := svc.ChooseEvidence(context.Background(), uid, aid, service.EvidenceChoice{ID: waiting[0].ID, Match: bank[0], Version: waiting[0].Version}); err != nil {
			t.Fatal(err)
		}
		var linked int64
		if err := g.Model(&model.SourceRecord{}).Where("job_id = ? AND current AND outcome = 'linked' AND transaction_id = ?", view.ID, bank[0]).Count(&linked).Error; err != nil || linked != 2 {
			t.Errorf("linked %d records, err %v, want both", linked, err)
		}
		if got := eqSvcFold(t, g, uid, aid, acme); !got.Equal(decimal.NewFromInt(185)) {
			t.Errorf("shares = %s, want 185", got)
		}
	})
}

// Only shares are compared as a total. Cash of the same day is not.
func TestEquityStatementTotalsLeaveCashAlone(t *testing.T) {
	svc, uid, aid, g, _ := newEquityImportSvc(t)
	var cash int64
	if err := g.Model(&model.Account{}).Where("id = ?", aid).Pluck("primary_quote_asset_id", &cash).Error; err != nil {
		t.Fatal(err)
	}
	// The statement of 2025 has $90 of net dividends moved in and out.
	eqBankShares(t, g, uid, aid, cash, "cash", time.Date(2025, 3, 11, 0, 0, 0, 0, time.UTC), 90)
	view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqSvcStatement(false), "cash"), false)
	for _, r := range eqMoves(view.Preview) {
		if r.Together != nil || r.Status == service.ImportDuplicate {
			t.Errorf("line %d = %+v, want no match", r.Line, r)
		}
	}
}
