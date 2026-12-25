package service

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// Plans need no database: a book is only rows and reports.
type bookBuilder struct {
	t *testing.T
	b *balanceBook
}

func newBookBuilder(t *testing.T, accountType string) *bookBuilder {
	return &bookBuilder{t: t, b: &balanceBook{
		account: &model.Account{AccountType: accountType},
		listed:  map[int64]map[int64]bool{}, exports: map[int64]bool{},
	}}
}

func planDay(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (f *bookBuilder) entry(day, amount string, jobs ...int64) int64 {
	id := int64(len(f.b.rows) + 1)
	f.b.rows = append(f.b.rows, model.Transaction{ID: id, Kind: model.KindFlow, Source: "csv", TransactionDate: planDay(f.t, day), Amount: decimal.RequireFromString(amount)})
	for _, job := range jobs {
		f.b.list(job, id)
	}
	return id
}

func (f *bookBuilder) report(source, day, quantity string, job int64) int64 {
	id := int64(100 + len(f.b.reports))
	o := model.AccountBalanceObservation{ID: id, Source: source, AsOf: planDay(f.t, day), ObservedQuantity: decimal.RequireFromString(quantity)}
	if source == "statement" {
		o.ReportKind = "closing"
	}
	if job > 0 {
		o.ImportJobID = &job
	}
	f.b.reports = append(f.b.reports, o)
	return id
}

func (f *bookBuilder) want(opening, start string, adjustments ...string) {
	f.t.Helper()
	p := f.b.plan()
	if p == nil {
		f.t.Fatal("no plan")
	}
	if !p.opening.amount.Equal(decimal.RequireFromString(opening)) || dayOf(p.opening.day) != start {
		f.t.Errorf("opening = %s on %s, want %s on %s", p.opening.amount, dayOf(p.opening.day), opening, start)
	}
	var got []string
	for _, a := range p.adjustments {
		got = append(got, dayOf(a.day)+" "+a.amount.String())
	}
	if len(got) != len(adjustments) {
		f.t.Fatalf("adjustments = %v, want %v", got, adjustments)
	}
	for i := range got {
		if got[i] != adjustments[i] {
			f.t.Errorf("adjustments = %v, want %v", got, adjustments)
		}
	}
}

func TestBalancePlan(t *testing.T) {
	t.Run("entries that explain two statements need no adjustment", func(t *testing.T) {
		f := newBookBuilder(t, "checking")
		f.entry("2026-10-05", "100", 1)
		f.entry("2026-11-05", "-30", 2)
		f.report("statement", "2026-10-31", "600", 1)
		f.report("statement", "2026-11-30", "570", 2)
		f.want("500", "2026-10-05")
	})
	t.Run("a period with a missing entry gets one adjustment", func(t *testing.T) {
		f := newBookBuilder(t, "checking")
		f.entry("2026-10-05", "100", 1)
		f.report("statement", "2026-10-31", "600", 1)
		f.report("statement", "2026-11-30", "570", 2)
		f.report("statement", "2026-12-31", "570", 3)
		f.want("500", "2026-10-05", "2026-11-30 -30")
	})
	t.Run("an entry on its way moves to the next statement", func(t *testing.T) {
		f := newBookBuilder(t, "checking")
		f.entry("2026-10-05", "100", 1)
		f.entry("2026-10-30", "-20", 2)
		f.entry("2026-11-05", "-30", 2)
		f.report("statement", "2026-10-31", "600", 1)
		f.report("statement", "2026-11-30", "550", 2)
		f.want("500", "2026-10-05")
	})
	t.Run("between equal readings an unlisted entry counts, and the balance is the statement's", func(t *testing.T) {
		f := newBookBuilder(t, "checking")
		f.entry("2026-10-05", "100", 1)
		f.report("statement", "2026-10-31", "600", 1)
		f.entry("2026-11-22", "-30", 2)
		f.report("statement", "2026-11-30", "550", 2)
		f.want("500", "2026-10-05", "2026-11-30 -20")
		f.entry("2026-11-24", "-10")
		f.want("500", "2026-10-05", "2026-11-30 -10")
		f.entry("2026-11-25", "5")
		f.want("500", "2026-10-05", "2026-11-30 -15")
	})
	t.Run("a file that goes on after the close shows that the entry waits", func(t *testing.T) {
		f := newBookBuilder(t, "checking")
		f.entry("2026-10-05", "100", 1)
		f.entry("2026-10-30", "-20", 3)
		f.report("statement", "2026-10-31", "600", 1)
		f.want("520", "2026-10-05")
		f.entry("2026-11-05", "-3", 3)
		f.want("500", "2026-10-05")
	})
	t.Run("a card purchase counts from its posting day", func(t *testing.T) {
		f := newBookBuilder(t, "credit_card")
		f.entry("2026-10-05", "-100", 1)
		f.entry("2026-10-29", "-20", 2)
		posted := planDay(t, "2026-11-02")
		f.b.rows[1].PostedDate = &posted
		f.report("statement", "2026-10-31", "-100", 1)
		f.report("statement", "2026-11-30", "-120", 2)
		f.want("0", "2026-10-05")
	})
	t.Run("the first bank report still decides today's total", func(t *testing.T) {
		f := newBookBuilder(t, "checking")
		bank := f.report("plaid", "2026-12-20", "900", 0)
		f.b.anchor = &model.BalanceAnchor{ObservationID: bank, Day: planDay(t, "2026-12-20"), Quantity: decimal.NewFromInt(900), Starts: planDay(t, "2026-12-01")}
		f.entry("2026-12-05", "50")
		f.entry("2026-10-05", "100", 1)
		f.want("750", "2026-10-05")
		f.report("statement", "2026-10-31", "600", 1)
		f.want("500", "2026-10-05", "2026-12-20 250")
		// Once a later statement closes, it says what the account holds.
		f.report("statement", "2026-12-31", "910", 2)
		f.want("500", "2026-10-05", "2026-12-31 260")
	})
	t.Run("an earlier bank report keeps the opening", func(t *testing.T) {
		f := newBookBuilder(t, "checking")
		bank := f.report("plaid", "2026-09-01", "400", 0)
		f.b.anchor = &model.BalanceAnchor{ObservationID: bank, Day: planDay(t, "2026-09-01"), Quantity: decimal.NewFromInt(400), Starts: planDay(t, "2026-09-01")}
		f.entry("2026-10-05", "100", 1)
		f.report("statement", "2026-10-31", "600", 1)
		f.want("400", "2026-09-01", "2026-10-31 100")
	})
	t.Run("a statement beats an export of the same day", func(t *testing.T) {
		f := newBookBuilder(t, "checking")
		f.b.exports[2] = true
		f.report("statement", "2026-10-31", "600", 1)
		f.report("statement", "2026-10-31", "590", 2)
		f.want("600", "2026-10-31")
	})
	t.Run("an old confirmed correction gives way to the statement", func(t *testing.T) {
		f := newBookBuilder(t, "checking")
		f.report("statement", "2026-10-31", "600", 1)
		f.entry("2026-11-10", "7")
		f.b.rows[0].Kind, f.b.rows[0].Source = model.KindAdjustment, "system"
		f.want("600", "2026-10-31")
		if f.b.derived()(f.b.rows[0]) {
			t.Error("the correction gave way before a statement closed its period")
		}
		f.report("statement", "2026-11-30", "605", 2)
		f.want("600", "2026-10-31", "2026-11-30 5")
	})
	t.Run("nothing stated, nothing planned", func(t *testing.T) {
		f := newBookBuilder(t, "checking")
		f.entry("2026-10-05", "100")
		f.report("plaid", "2026-10-31", "600", 0)
		if p := f.b.plan(); p != nil {
			t.Errorf("plan = %+v", p)
		}
	})
}
