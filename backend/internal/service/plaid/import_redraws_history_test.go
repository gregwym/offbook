package plaid_test

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

// redrawBook is an account whose bank reports trades but no deposits, so the
// opening holds all the cash that ever came in: 650, for 600 of purchases and
// the 50 that are left on 10 May.
type redrawBook struct {
	*shareBook
	now   time.Time
	worth int64
}

func may2026(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }

// The bank reports this many shares, 60 of which it has the purchases for.
func newRedrawBook(t *testing.T, shares int) redrawBook {
	t.Helper()
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	trade := func(id, day string, units, cash int) map[string]any {
		return map[string]any{"investment_transaction_id": id, "account_id": "sharetotal-account", "security_id": "st-stock", "date": day, "name": "Buy",
			"type": "buy", "subtype": "buy", "quantity": units, "amount": cash, "price": 10, "fees": 0, "iso_currency_code": "USD"}
	}
	return redrawBook{newShareBookOf(t, now,
		[]map[string]any{portfolioSecurity("st-stock", "STKTOTAL", "equity"), portfolioSecurity("st-cash", "USD", "cash")},
		[]map[string]any{portfolioHolding("sharetotal-account", "st-stock", shares, 10, shares*10), portfolioHolding("sharetotal-account", "st-cash", 50, 1, 50)},
		trade("b1", "2026-02-01", 10, 100), trade("b2", "2026-03-10", 30, 300), trade("b3", "2026-04-10", 20, 200)), now, int64(shares)*10 + 50}
}

func deposit(line int, day time.Time, amount int64) ingestion.ParsedRow {
	return ingestion.ParsedRow{Line: line, Date: day, Amount: decimal.NewFromInt(amount), Currency: "USD", Activity: "transfer", Description: "Deposit from bank", Confidence: 1}
}

func purchase(line int, day time.Time, units, cash int64) ingestion.ParsedRow {
	paid := decimal.NewFromInt(-cash)
	return ingestion.ParsedRow{Line: line, Date: day, Amount: decimal.NewFromInt(units), Cash: &paid, Symbol: "STKTOTAL", AssetKind: model.AssetKindEquity, Activity: "buy", Description: "Buy", Confidence: 1}
}

// bring imports a file the way the preview suggests it.
func (b redrawBook) bring(name string, review service.ImportReview, rows ...ingestion.ParsedRow) *service.ImportResult {
	b.t.Helper()
	doc := ingestion.Document{Filename: name + ".csv", Data: []byte(name)}
	ext := &ingestion.Extraction{Source: "csv", Rows: rows}
	look, err := statementfile.Import(b.t.Context(), b.svc, review, b.uid, b.account.ID, doc, ext, false, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	review.Version = look.Version
	res, err := statementfile.Import(b.t.Context(), b.svc, review, b.uid, b.account.ID, doc, ext, true, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	return res
}

func (b redrawBook) undo(job int64) {
	b.t.Helper()
	look, err := b.svc.Reviewing(service.ImportReview{Preview: true}).UndoImport(b.t.Context(), b.uid, job)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.svc.Reviewing(service.ImportReview{Version: look.Version}).UndoImport(b.t.Context(), b.uid, job); err != nil {
		b.t.Fatal(err)
	}
}

// answerSeparately says of each line that waits that it is an entry of its own.
func (b redrawBook) answerSeparately() {
	b.t.Helper()
	rows, err := b.svc.Evidence(b.t.Context(), b.uid, b.account.ID)
	if err != nil {
		b.t.Fatal(err)
	}
	answered := false
	for _, e := range rows {
		if e.Source == model.SourcePlaid || e.Outcome != model.SourceReview {
			continue
		}
		answered = true
		if err := b.svc.ChooseEvidence(b.t.Context(), b.uid, b.account.ID, service.EvidenceChoice{ID: e.ID, Match: -1, Version: e.Version}); err != nil {
			b.t.Fatal(err)
		}
	}
	if !answered {
		b.t.Fatal("no line waits for the owner")
	}
}

// opening is the day and the amount of the opening of an asset.
func (b redrawBook) opening(asset int64) string {
	b.t.Helper()
	var out string
	if err := b.db.Raw(`SELECT concat_ws(' ', transaction_date::date, trim_scale(amount)) FROM transactions
 WHERE account_id=? AND asset_id=? AND kind='opening_balance' AND deleted_at IS NULL`, b.account.ID, asset).Scan(&out).Error; err != nil {
		b.t.Fatal(err)
	}
	return out
}

func (b redrawBook) entries() int64 {
	b.t.Helper()
	var n int64
	if err := b.db.Model(&model.Transaction{}).Where("account_id=?", b.account.ID).Count(&n).Error; err != nil {
		b.t.Fatal(err)
	}
	return n
}

// want checks the cash opening, what the account is worth now, and that the
// ledger has what the bank reports.
func (b redrawBook) want(when, opening string) {
	b.t.Helper()
	usd := b.account.PrimaryQuoteAssetID
	if got := b.opening(usd); got != opening {
		b.t.Errorf("%s: the opening is %s, want %s", when, got, opening)
	}
	if got := currentAccountBalance(b.t, b.db, b.uid, b.account.ID).Balance; !got.Equal(decimal.NewFromInt(b.worth)) {
		b.t.Errorf("%s: the account is worth %s, want %d", when, got, b.worth)
	}
	for asset, gap := range reconciliationDifferences(b.t, b.db, b.uid, b.account.ID) {
		if !gap.IsZero() {
			b.t.Errorf("%s: the ledger is off by %s of asset %d", when, gap, asset)
		}
	}
}

// curve is the cash of the net worth curve on these days.
func (b redrawBook) curve(days ...time.Time) []string {
	b.t.Helper()
	accounts, assets := repository.NewAccountRepository(b.db), repository.NewAssetRepository(b.db)
	val := valuation.NewService(repository.NewCurrentPositionRepository(b.db), repository.NewPriceRepository(b.db), assets, accounts)
	svc := service.NewDashboardService(repository.NewDashboardRepository(b.db), val)
	points, err := svc.NetWorth(b.t.Context(), repository.PersonalBook(b.uid), service.Span{From: days[0], To: days[len(days)-1].AddDate(0, 0, 1), Every: service.EveryDay})
	if err != nil {
		b.t.Fatal(err)
	}
	cash := map[string]string{}
	for _, p := range points {
		for _, k := range p.ByKind {
			if k.Kind == model.AssetKindFiat {
				cash[p.Date] = k.Value
			}
		}
	}
	out := make([]string, len(days))
	for i, day := range days {
		out[i] = cash[day.Format(time.DateOnly)]
	}
	return out
}

// "I expect the net worth curve to be redrawn once activity is imported."
func TestImport_RedrawsTheDaysBeforeTheConnection(t *testing.T) {
	b := newRedrawBook(t, 60)
	days := []time.Time{may2026(2, 15), may2026(3, 5), may2026(3, 20), may2026(4, 5), may2026(4, 20)}
	curve := func(when string, want ...string) {
		t.Helper()
		for i, got := range b.curve(days...) {
			g, err := decimal.NewFromString(got)
			if err != nil || !g.Equal(decimal.RequireFromString(want[i])) {
				t.Errorf("%s: cash on %s is %s, want %s", when, days[i].Format(time.DateOnly), got, want[i])
			}
		}
	}
	b.want("before", "2026-02-01 650")
	curve("before", "550", "550", "250", "250", "50")
	before := b.entries()

	file := []ingestion.ParsedRow{deposit(2, may2026(3, 1), 300), deposit(3, may2026(4, 1), 200)}
	res := b.bring("deposits", service.ImportReview{}, file...)
	b.want("after the import", "2026-02-01 150")
	curve("after the import", "50", "350", "50", "250", "50")
	if n := b.entries(); n != before+2 {
		t.Errorf("the ledger has %d entries, want %d", n, before+2)
	}

	if err := b.f.sync(b.now.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	b.want("after another sync", "2026-02-01 150")
	again := b.bring("deposits again", service.ImportReview{}, file...)
	if again.InsertedCount != 0 {
		t.Errorf("the same deposits were added again: %+v", again.Rows)
	}
	b.want("after the same deposits again", "2026-02-01 150")

	older := b.bring("older", service.ImportReview{}, deposit(2, may2026(1, 5), 40))
	b.want("after an older deposit", "2026-01-05 110")
	b.undo(*older.JobID)
	b.want("after undoing the older one", "2026-02-01 150")
	b.undo(*again.JobID)
	b.want("while the first file still has them", "2026-02-01 150")
	b.undo(*res.JobID)
	b.want("after undoing all", "2026-02-01 650")
	curve("after undoing all", "550", "550", "250", "250", "50")
	if b.opening(b.stock.ID) != "" {
		t.Errorf("the shares have an opening now: %s", b.opening(b.stock.ID))
	}
}

// Undoing in the other order leaves the same ledger.
func TestImport_RedrawnHistoryUndoneInAnyOrder(t *testing.T) {
	b := newRedrawBook(t, 60)
	first := b.bring("first", service.ImportReview{}, deposit(2, may2026(1, 5), 40), deposit(3, may2026(3, 1), 300))
	second := b.bring("second", service.ImportReview{}, deposit(2, may2026(4, 1), 200))
	b.want("after both", "2026-01-05 110")
	b.undo(*first.JobID)
	b.want("after undoing the first", "2026-02-01 450")
	b.undo(*second.JobID)
	b.want("after undoing both", "2026-02-01 650")
}

// Deposits and withdrawals that add up to nothing leave the opening alone, and
// still belong to it when only one of them goes.
func TestImport_EntriesThatCancelOutBelongToTheOpening(t *testing.T) {
	b := newRedrawBook(t, 60)
	res := b.bring("both ways", service.ImportReview{}, deposit(2, may2026(3, 1), 75), deposit(3, may2026(3, 2), -75))
	b.want("after the import", "2026-02-01 650")
	var kept int64
	if err := b.db.Raw(`SELECT id FROM transactions WHERE account_id=? AND amount=75 AND deleted_at IS NULL`, b.account.ID).Scan(&kept).Error; err != nil {
		t.Fatal(err)
	}
	note := "Mine"
	if _, err := b.svc.Update(t.Context(), b.uid, kept, service.UpdateTransactionInput{Notes: &note}); err != nil {
		t.Fatal(err)
	}
	b.undo(*res.JobID)
	b.want("with one of them kept", "2026-02-01 575")
}

// What the report cannot have in it changes the balance, and what happened on
// its own day is asked about.
func TestImport_EntriesFromTheReportDayOn(t *testing.T) {
	b := newRedrawBook(t, 60)
	res := b.bring("late", service.ImportReview{}, deposit(2, may2026(5, 10), 30), deposit(3, may2026(5, 11), 5))
	if on, after := res.Rows[0], res.Rows[1]; on.Status != service.ImportReviewRow || after.Status != service.ImportNew || after.Early {
		t.Errorf("on the day of the report: %s, after it: %s, early %t", on.Status, after.Status, after.Early)
	}
	if got := b.opening(b.account.PrimaryQuoteAssetID); got != "2026-02-01 650" {
		t.Errorf("the opening is %s, want it unchanged", got)
	}
}

// The owner's own figure stays.
func TestImport_LeavesAConfirmedOpeningAlone(t *testing.T) {
	b := newRedrawBook(t, 60)
	usd := b.account.PrimaryQuoteAssetID
	var id int64
	if err := b.db.Raw(`SELECT id FROM transactions WHERE account_id=? AND asset_id=? AND kind='opening_balance' AND deleted_at IS NULL`, b.account.ID, usd).Scan(&id).Error; err != nil {
		t.Fatal(err)
	}
	own := decimal.NewFromInt(150)
	if _, err := b.svc.Update(t.Context(), b.uid, id, service.UpdateTransactionInput{Amount: &own}); err != nil {
		t.Fatal(err)
	}
	b.bring("deposits", service.ImportReview{}, deposit(2, may2026(3, 1), 300), deposit(3, may2026(4, 1), 200))
	b.want("after the import", "2026-02-01 150")
}

// Shares follow the rule of cash. A purchase that the bank reported already can
// wait for the owner. Saying that it is another one takes both of its sides out
// of the openings.
func TestImport_SharesAndAnswersFollowTheSameRule(t *testing.T) {
	b := newRedrawBook(t, 100)
	shares := func(when, want string) {
		t.Helper()
		if got := b.opening(b.stock.ID); got != want {
			t.Errorf("%s: the shares open with %s, want %s", when, got, want)
		}
	}
	shares("before", "2026-02-01 40")
	in := ingestion.ParsedRow{Line: 4, Date: may2026(3, 15), Amount: decimal.NewFromInt(4), Symbol: "STKTOTAL", AssetKind: model.AssetKindEquity, Activity: "transfer", Description: "Received", Confidence: 1}
	before := b.entries()
	res := b.bring("export", service.ImportReview{Matches: map[int]int64{3: 0}}, deposit(2, may2026(3, 1), 300), purchase(3, may2026(3, 10), 30, 300), in)
	b.want("with the purchase waiting", "2026-02-01 350")
	shares("with the purchase waiting", "2026-02-01 36")
	if n := b.entries(); n != before+2 {
		t.Errorf("the ledger has %d entries, want %d: the purchase is there already", n, before+2)
	}
	b.answerSeparately()
	b.want("with another purchase", "2026-02-01 650")
	shares("with another purchase", "2026-02-01 6")
	b.undo(*res.JobID)
	b.want("after undoing it", "2026-02-01 650")
	shares("after undoing it", "2026-02-01 40")
	if n := b.entries(); n != before {
		t.Errorf("the ledger has %d entries after undoing, want %d", n, before)
	}
}

// The same goes for what the bank reports late, and the bank can still take it
// back.
func TestImport_BankActivityTheOwnerAnswersFor(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	b := redrawBook{newShareBook(t, now), now, 0}
	shares := func(when, opening string) {
		t.Helper()
		if got := b.opening(b.stock.ID); !strings.HasSuffix(got, " "+opening) {
			t.Errorf("%s: the shares open with %s, want %s", when, got, opening)
		}
		if gap := reconciliationDifferences(t, b.db, b.uid, b.account.ID)[b.stock.ID]; !gap.IsZero() {
			t.Errorf("%s: the ledger is off by %s shares", when, gap)
		}
	}
	b.load([]int64{16}, false)
	shares("after the import", "84")
	nine, eleven := b.report("t1", "2026-03-09", 16), b.report("t2", "2026-03-11", 16)
	b.f.setTransactions(nine, eleven)
	if err := b.f.sync(now); err != nil {
		t.Fatal(err)
	}
	shares("while both wait", "84")
	b.answer(model.SourcePlaid, 9, 16, 0, 0)
	shares("with one more arrival", "68")
	b.f.setTransactions(nine, eleven, map[string]any{
		"investment_transaction_id": "t1-cancel", "account_id": b.f.accountID, "security_id": "st-stock", "date": "2026-03-09", "name": "Cancelled",
		"type": "cancel", "subtype": "cancel", "quantity": -16, "amount": 0, "price": 0, "fees": 0, "iso_currency_code": "USD", "cancel_transaction_id": "t1",
	})
	if err := b.f.sync(now); err != nil {
		t.Fatal(err)
	}
	shares("after the bank took it back", "84")
}

// The import with the waiting purchase came first, but the other one moved the
// opening first. Its own day is still the one to go back to.
func TestImport_UndoFindsTheDayAnOpeningHad(t *testing.T) {
	b := newRedrawBook(t, 100)
	first := b.bring("purchase", service.ImportReview{Matches: map[int]int64{2: 0}}, purchase(2, may2026(3, 10), 30, 300))
	second := b.bring("deposit", service.ImportReview{}, deposit(2, may2026(1, 5), 40))
	b.want("after the deposit", "2026-01-05 610")
	b.answerSeparately()
	b.want("with another purchase", "2026-01-05 910")
	b.undo(*second.JobID)
	b.want("after undoing the deposit", "2026-02-01 950")
	b.undo(*first.JobID)
	b.want("after undoing both", "2026-02-01 650")
}

// A purchase of something new has no opening of its own, but its cash does.
func TestImport_BothSidesOfATradeAreCheckedAgainstTheReportDay(t *testing.T) {
	b := newRedrawBook(t, 60)
	fresh := &model.Asset{Symbol: "STKFRESH", Kind: model.AssetKindEquity}
	if err := b.db.Create(fresh).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := b.db.Unscoped().Delete(fresh).Error; err != nil {
			t.Error(err)
		}
	})
	rows := []ingestion.ParsedRow{purchase(2, may2026(5, 9), 5, 25), purchase(3, may2026(5, 10), 5, 25), purchase(4, may2026(5, 11), 5, 25)}
	for i := range rows {
		rows[i].Symbol = fresh.Symbol
	}
	look, err := statementfile.Import(t.Context(), b.svc, service.ImportReview{}, b.uid, b.account.ID, ingestion.Document{Filename: "new.csv", Data: []byte("new")}, &ingestion.Extraction{Source: "csv", Rows: rows}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []service.ImportRowStatus{service.ImportNew, service.ImportReviewRow, service.ImportNew} {
		if got := look.Rows[i]; got.Status != want {
			t.Errorf("a purchase on %s is %s, want %s", got.Date.Format(time.DateOnly), got.Status, want)
		}
	}
	if len(look.Changes) != 1 || !look.Changes[0].After.Equal(decimal.NewFromInt(675)) {
		t.Errorf("the openings change as %+v, want the cash to become 675", look.Changes)
	}
}
