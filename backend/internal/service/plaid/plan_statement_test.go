package plaid_test

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/planstatement"
)

// planBook is an account at a bank that holds what the statement closes with.
type planBook struct {
	*shareBook
	statement *planstatement.Statement
	model     *planstatement.Model
	extractor ingestion.Extractor
	reported  []map[string]any
	closing   map[int64]string // by asset
	// soldOut left the account before the bank first reported it, so the ledger
	// has no opening of it that the statement can correct.
	soldOut string
	now     time.Time
}

// newPlanBook opens the account. The bank has a ticker for each holding of the
// statement, and reports shares that arrived as one movement of each day.
func newPlanBook(t *testing.T, s *planstatement.Statement, bankFirst bool, tickers ...string) *planBook {
	t.Helper()
	b := &planBook{statement: s, now: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), closing: map[int64]string{}}
	b.model = &planstatement.Model{Statement: s}
	server := httptest.NewServer(b.model)
	t.Cleanup(server.Close)
	extractor, err := ai.NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Endpoint: server.URL, Model: "invented"})
	if err != nil {
		t.Fatal(err)
	}
	b.extractor = extractor
	var securities, holdings []map[string]any
	hold := func(id, symbol, kind, name, quantity string) {
		security := portfolioSecurity(id, symbol, kind)
		security["name"] = name
		held := portfolioHolding("sharetotal-account", id, 0, 1, 0)
		held["quantity"], held["institution_value"] = json.Number(quantity), json.Number(quantity)
		securities, holdings = append(securities, security), append(holdings, held)
	}
	for i, p := range s.Positions {
		kind := p["asset_kind"].(string)
		if kind == "fund" {
			kind = "mutual fund"
		}
		hold(fmt.Sprintf("st-%d", i), tickers[i], kind, cmp.Or(s.HeldAs, p["name"].(string)), p["quantity"].(string))
	}
	hold("st-cash", "USD", "cash", "US dollar", s.Cash[1])
	for i, d := range s.Bank {
		b.reported = append(b.reported, map[string]any{
			"investment_transaction_id": fmt.Sprintf("bank-%d", i), "account_id": "sharetotal-account", "security_id": "st-0",
			"date": d.Day.Format(time.DateOnly), "name": "Distribution", "type": "transfer", "subtype": "transfer",
			"quantity": d.Shares, "amount": 0, "price": 0, "fees": 0, "iso_currency_code": "USD",
		})
	}
	var first []map[string]any
	if bankFirst {
		first = b.reported
	}
	b.shareBook = newShareBookOf(t, b.now, securities, holdings, first...)
	for i, p := range s.Positions {
		if p["quantity"] == "0" {
			b.soldOut = tickers[i]
			continue
		}
		b.closing[assetID(t, b.db, tickers[i])] = p["quantity"].(string)
	}
	b.closing[assetID(t, b.db, "USD")] = s.Cash[1]
	return b
}

// read uploads the statement and has it read.
func (b *planBook) read(again bool) (*service.ImportJobView, error) {
	b.t.Helper()
	ctx, doc, consent := b.t.Context(), b.statement.Document(), b.now
	view, _, err := b.svc.StartStatementExtraction(ctx, b.uid, b.account.ID, 0, doc, &consent, "v1", again)
	if err != nil {
		return nil, err
	}
	if _, err := b.svc.CompleteExtraction(ctx, b.uid, view.ID, doc, b.extractor); err != nil {
		b.t.Fatal(err)
	}
	if view, err = b.svc.GetImportJob(ctx, b.uid, view.ID); err != nil {
		b.t.Fatal(err)
	}
	return view, nil
}

// asks fails when the preview needs anything from the owner.
func (b *planBook) asks(p *service.ImportResult) {
	b.t.Helper()
	if p.ErrorCount > 0 || p.ReviewCount > 0 {
		b.t.Errorf("preview has %d errors and %d rows to review", p.ErrorCount, p.ReviewCount)
	}
	for _, r := range p.Rows {
		if r.Status == service.ImportReviewRow || r.Status == service.ImportError || r.Early {
			b.t.Errorf("line %d (%s %s %s) is %s, early %t: %s", r.Line, r.Date.Format(time.DateOnly), r.Description, r.Amount, r.Status, r.Early, r.Error)
		}
	}
	for _, c := range p.Changes {
		if c.Blocked != "" {
			b.t.Errorf("opening of asset %d is blocked: %s", c.AssetID, c.Blocked)
		}
	}
	for _, a := range p.Assets {
		if a.NeedsConfirmation {
			b.t.Errorf("asks for the ticker of %s", a.Name)
		}
	}
	for _, h := range p.Positions {
		if h.Symbol == b.soldOut && h.Effect != nil && h.Effect.Kind == "pending" {
			continue // a difference for the owner, as before
		}
		if h.Error != "" || h.Effect == nil || h.Effect.Kind != "" {
			b.t.Errorf("holding %s %s: error %q, effect %+v, changes %+v", h.Symbol, h.Quantity, h.Error, h.Effect, p.Changes)
		}
	}
	var notices []string
	for _, i := range p.Statement.Issues {
		notices = append(notices, i.Message)
	}
	if !slices.Equal(notices, b.statement.Notices) {
		b.t.Errorf("notices = %q, want %q", notices, b.statement.Notices)
	}
}

func (b *planBook) save(job int64, p *service.ImportResult) *service.ImportResult {
	b.t.Helper()
	res, err := b.svc.Reviewing(service.ImportReview{Version: p.Version}).CommitJob(b.t.Context(), b.uid, job, nil)
	if err != nil {
		b.t.Fatalf("save: %v", err)
	}
	return res
}

func (b *planBook) sync() {
	b.t.Helper()
	if err := b.f.sync(b.now); err != nil {
		b.t.Fatal(err)
	}
}

// settled checks that the account agrees with the statement and the bank.
func (b *planBook) settled(when string) {
	b.t.Helper()
	for asset, want := range b.closing {
		fold, err := b.transactions.FoldQuantity(b.t.Context(), b.uid, b.account.ID, asset)
		if err != nil || !fold.Equal(decimal.RequireFromString(want)) {
			b.t.Errorf("%s: asset %d = %s, err %v, want %s", when, asset, fold, err, want)
		}
	}
	for asset, d := range reconciliationDifferences(b.t, b.db, b.uid, b.account.ID) {
		if _, held := b.closing[asset]; held && !d.IsZero() {
			b.t.Errorf("%s: asset %d differs by %s", when, asset, d)
		}
	}
	var waiting int64
	if err := b.db.Model(&model.SourceRecord{}).Where("account_id = ? AND current AND outcome = ?", b.account.ID, model.SourceReview).Count(&waiting).Error; err != nil || waiting > 0 {
		b.t.Errorf("%s: %d records wait for an answer, err %v", when, waiting, err)
	}
}

// twinGrants is a day on which two grants released 10 shares each and kept 2
// back for tax. The 8 that the second left were sold at once and paid out.
func twinGrants(bank int64) *planstatement.Statement {
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	row := func(kind, quantity, text string) planstatement.Row {
		r := planstatement.Row{"page": 1, "date": day.Format(time.DateOnly), "activity": kind, "symbol": "TWNG", "quantity": quantity, "description": text, "source_text": text, "confidence": 0.98}
		if kind == "sell" {
			r["amount"] = "80.00"
		}
		return r
	}
	return &planstatement.Statement{
		Style: planstatement.Style{Company: "Twin Grant Labs"},
		Start: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC),
		Pages: [][]string{{"Details of 10-Mar-2026", "Released 10", "Withheld (2)", "Released 10", "Withheld (2)", "Sold (8)", "Paid out $80.00"}},
		Rows: map[int][]planstatement.Row{1: {
			row("transfer", "10", "Released 10"), row("transfer", "-2", "Withheld (2)"),
			row("transfer", "10", "Released 10"), row("transfer", "-2", "Withheld (2)"), row("sell", "-8", "Sold (8)"),
			{"page": 1, "date": day.Format(time.DateOnly), "activity": "withdrawal", "amount": "-80.00", "description": "Paid out", "source_text": "Paid out $80.00", "confidence": 0.98},
		}},
		Positions: []planstatement.Row{{"symbol": "TWNG", "name": "Twin Grant Labs", "asset_kind": "equity", "quantity": "8", "opening": "0"}},
		Facts:     planstatement.Row{"account_type": "brokerage", "currency": "USD"},
		Cash:      [2]string{"0.00", "0.00"},
		Notices:   []string{"Line 6 needs a source check: no dated source line could be matched. Line 6: 2026-03-10, -80.00, page 1. Compare the date and amount of each line with the same line on the statement."},
		Bank:      []planstatement.Bank{{Day: day, Shares: bank}},
	}
}

// Shares that were sold for tax leave the account. Without their money they are
// neither a trade nor income or spending, and need no category.
func TestSharesSoldForTaxAreNotSpending(t *testing.T) {
	b := newPlanBook(t, planstatement.Scattered(), false, "TSGS")
	view, err := b.read(false)
	if err != nil {
		t.Fatal(err)
	}
	b.save(view.ID, view.Preview)
	book, sold := repository.PersonalBook(b.uid), decimal.Zero
	for _, day := range []time.Time{
		time.Date(2025, 5, 15, 0, 0, 0, 0, time.UTC), time.Date(2025, 8, 15, 0, 0, 0, 0, time.UTC), time.Date(2025, 11, 14, 0, 0, 0, 0, time.UTC),
	} {
		var entries []model.Transaction
		if err := b.db.Where("account_id = ? AND transaction_date = ? AND amount < 0", b.account.ID, day).Find(&entries).Error; err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			sold = sold.Add(entry.Amount)
			if entry.TransferPairID != nil || entry.Unsettled() {
				t.Errorf("%s: %+v, want units alone, with a category", day.Format(time.DateOnly), entry)
			}
		}
		if flows, err := repository.NewDashboardRepository(b.db).CashFlowByDay(t.Context(), book, day, day.AddDate(0, 0, 1)); err != nil || len(flows) > 0 {
			t.Errorf("%s: income and spending = %+v, err %v, want none", day.Format(time.DateOnly), flows, err)
		}
	}
	if sold.String() != "-94" {
		t.Errorf("sold for tax = %s, want -94", sold)
	}
}

// Saving a statement also saves which lines repeat others. So the same file adds
// nothing when it is read again and only one of the two readings could compare
// the lines, also when a line that stays still waits for the owner. An undo takes
// back all of it.
func TestReadingAgainWithoutTheComparison(t *testing.T) {
	const notCompared = "The lines could not be compared with each other. Check the statement for an event printed twice before importing; it may be listed twice."
	failed := func(string) string { return "No answer." }
	for _, tc := range []struct {
		name          string
		first, second func(string) string
		booked, lines int
		own           bool // the owner has an entry like a line that stays
	}{
		{"compared first", nil, failed, 48, 55, false},
		{"compared first and one line waits", nil, failed, 48, 55, true},
		{"compared later", failed, nil, 55, 48, false},
		{"never compared", failed, failed, 55, 55, false},
	} {
		for _, bankFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, bank first %t", tc.name, bankFirst), func(t *testing.T) {
				b := newPlanBook(t, planstatement.Scattered(), bankFirst, "TSGS")
				if tc.own {
					if err := b.db.Create(&model.Transaction{UserID: b.uid, AccountID: b.account.ID, AssetID: b.stock.ID, Amount: decimal.NewFromInt(-29), TransactionDate: time.Date(2026, 2, 13, 0, 0, 0, 0, time.UTC), Source: "manual", Kind: model.KindFlow}).Error; err != nil {
						t.Fatal(err)
					}
				}
				settled := func(when string) {
					t.Helper()
					if !tc.own {
						b.settled(when)
					}
				}
				// ledger lists the entries without their IDs.
				ledger := func() (out string) {
					t.Helper()
					if err := b.db.Raw(`SELECT string_agg(concat_ws(' ', transaction_date, kind, asset_id, amount, source), E'\n' ORDER BY transaction_date, kind, asset_id, amount, source)
						FROM transactions WHERE account_id = ? AND deleted_at IS NULL`, b.account.ID).Scan(&out).Error; err != nil {
						t.Fatal(err)
					}
					return out
				}
				repeats := func(when string, want int64) {
					t.Helper()
					var got int64
					if err := b.db.Model(&model.SourceRecord{}).Where("account_id = ? AND current AND outcome = 'skipped' AND reason = ? AND transaction_id IS NULL", b.account.ID, model.SourceRepeat).Count(&got).Error; err != nil || got != want {
						t.Errorf("%s: %d repeats are kept, err %v, want %d", when, got, err, want)
					}
				}
				read := func(again bool, compare func(string) string) *service.ImportJobView {
					t.Helper()
					b.model.Comparer = compare
					view, err := b.read(again)
					if err != nil {
						t.Fatal(err)
					}
					return view
				}
				kept := int64(0)
				if tc.first == nil {
					kept = 7
				}

				view := read(false, tc.first)
				if len(view.Preview.Rows) != tc.booked {
					t.Fatalf("%d lines, want %d", len(view.Preview.Rows), tc.booked)
				}
				b.save(view.ID, view.Preview)
				repeats("saved", kept)
				if !bankFirst {
					b.f.setTransactions(b.reported...)
					b.sync()
				}
				if tc.first == nil {
					settled("saved")
				}
				saved, booked := b.state(), ledger()
				// The owner has nothing to decide about a repeat, and finds it in
				// the list of what is not booked.
				choices, err := b.svc.Evidence(t.Context(), b.uid, b.account.ID)
				if err != nil || slices.ContainsFunc(choices, func(e service.ActivityEvidence) bool { return e.Reason == model.SourceRepeat }) {
					t.Errorf("a repeat asks for a choice, err %v", err)
				}
				unbooked, _, err := sources.New(b.db).List(t.Context(), b.uid, b.account.ID, sources.Filter{Unbooked: true, Limit: 100})
				unbooked = slices.DeleteFunc(unbooked, func(r sources.Listed) bool { return r.Reason != model.SourceRepeat || r.Description == "" })
				if err != nil || len(unbooked) != int(kept) {
					t.Errorf("the source list has %d repeats, err %v, want %d", len(unbooked), err, kept)
				}
				history, err := b.svc.ListImportHistory(t.Context(), b.uid, b.account.ID)
				if err != nil || len(history) != 1 || history[0].RowsTotal != tc.booked || history[0].RowsDuplicate != view.Preview.DuplicateCount {
					t.Errorf("history = %+v, err %v", history, err)
				}

				again := read(true, tc.second)
				if n := len(again.Preview.Rows); n != tc.lines || again.Preview.DuplicateCount != n {
					t.Errorf("again: %d of %d lines are known, want %d", again.Preview.DuplicateCount, n, tc.lines)
				}
				for _, r := range again.Preview.Rows {
					if r.Status != service.ImportDuplicate {
						t.Errorf("again: line %d (%s) is %s: %s", r.Line, r.Description, r.Status, r.Error)
					}
				}
				if shown := slices.ContainsFunc(again.Preview.Statement.Issues, func(i ingestion.StatementIssue) bool { return i.Message == notCompared }); shown != (tc.second != nil) {
					t.Errorf("again: says that the lines were not compared: %t", shown)
				}
				if res := b.save(again.ID, again.Preview); res.InsertedCount > 0 {
					t.Errorf("again: %d new entries", res.InsertedCount)
				}
				if got := b.state(); got != saved {
					t.Errorf("again changed the ledger from\n%s\nto\n%s", saved, got)
				}
				if tc.first != nil {
					return
				}
				settled("again")
				b.sync()
				settled("after another sync")

				b.undo(again.ID)
				b.undo(view.ID)
				repeats("undone", 0)
				third := read(true, nil)
				if !tc.own {
					b.asks(third.Preview)
				}
				b.save(third.ID, third.Preview)
				repeats("saved after the undo", kept)
				settled("saved after the undo")
				if got := ledger(); got != booked {
					t.Errorf("after the undo the ledger has\n%s\nnot\n%s", got, booked)
				}
			})
		}
	}
}

func TestStatementMeetsTheBank(t *testing.T) {
	for _, tc := range []struct {
		name      string
		statement func() *planstatement.Statement
		tickers   []string // at the bank
	}{
		{"a stock plan", func() *planstatement.Statement { return planstatement.New(planstatement.Northwind) }, []string{"NWRB"}},
		{"a stock plan that prints only the name", func() *planstatement.Statement { return planstatement.New(planstatement.Halden) }, []string{"HLDN"}},
		{"a stock plan that prints events far apart", planstatement.Scattered, []string{"TSGS"}},
		{"a brokerage account", planstatement.Brokerage, []string{"ALDG", "MPLX", "CDRW", "BRKN", "BIRC"}},
		{"two grants alike, reported before tax", func() *planstatement.Statement { return twinGrants(20) }, []string{"TWNG"}},
		{"two grants alike, reported after tax", func() *planstatement.Statement { return twinGrants(16) }, []string{"TWNG"}},
	} {
		for _, bankFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, bank first %t", tc.name, bankFirst), func(t *testing.T) {
				b := newPlanBook(t, tc.statement(), bankFirst, tc.tickers...)
				before := b.state()
				view, err := b.read(false)
				if err != nil {
					t.Fatal(err)
				}
				b.asks(view.Preview)
				b.save(view.ID, view.Preview)
				if !bankFirst {
					b.settled("before the bank")
					b.f.setTransactions(b.reported...)
					b.sync()
				}
				b.settled("after both")
				b.sync()
				b.settled("after another sync")

				// The same file adds nothing.
				var dup *service.DuplicateStatementError
				if _, err := b.read(false); !errors.As(err, &dup) {
					t.Errorf("the same file again: %v, want it refused", err)
				}
				saved := b.state()
				again, err := b.read(true)
				if err != nil {
					t.Fatal(err)
				}
				if again.Preview.NewCount > 0 {
					t.Errorf("the same file again has %d new entries", again.Preview.NewCount)
				}
				b.asks(again.Preview)
				b.save(again.ID, again.Preview)
				if got := b.state(); got != saved {
					t.Errorf("the same file again changed the ledger from\n%s\nto\n%s", saved, got)
				}

				b.undo(again.ID)
				b.undo(view.ID)
				if bankFirst {
					if got := b.state(); got != before {
						t.Errorf("undo left\n%s\nwant\n%s", got, before)
					}
				}
			})
		}
	}
}
