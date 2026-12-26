package service_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// statementBook is a bank account that files alone keep up to date.
type statementBook struct {
	*testing.T
	db       *gorm.DB
	svc      *service.TransactionService
	uid, aid int64
	asset    int64
}

func newStatementBook(t *testing.T) *statementBook {
	t.Helper()
	svc, uid, aid, g := newAutoLinkSvc(t)
	b := &statementBook{T: t, db: g, svc: svc, uid: uid, aid: aid, asset: usdID(t, g, aid)}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", aid).Delete(&model.Position{})
		g.Unscoped().Where("account_id = ?", aid).Delete(&model.Transaction{})
		g.Where("account_id = ?", aid).Delete(&model.BalanceAnchor{})
		g.Where("account_id = ?", aid).Delete(&model.AccountBalanceObservation{})
	})
	return b
}

func (b *statementBook) ok(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

type statementFile struct {
	name, closing, day string
	rows               []string // "2026-03-05 -10 Coffee"
}

func (f statementFile) extraction() *ingestion.Extraction {
	ext := &ingestion.Extraction{Source: "pdf"}
	for i, line := range f.rows {
		part := strings.SplitN(line, " ", 3)
		ext.Rows = append(ext.Rows, ingestion.NewRow(i+1, part[0], part[1], part[2], 1))
	}
	if closing, at, ok := ingestion.ParseClosingBalance(f.closing, f.day); ok {
		ext.ClosingBalance, ext.ClosingBalanceAt = &closing, &at
	}
	return ext
}

// add imports a file the way the page does, and checks that the preview told
// what happened.
func (b *statementBook) add(name string, ext *ingestion.Extraction) *service.ImportResult {
	b.Helper()
	before := b.total()
	preview, done := previewAndCommitAutoLink(b.T, b.svc, b.uid, b.aid, name, ext, service.ImportReview{})
	if p := preview.Balance; p == nil || !p.Before.Equal(before) || !p.After.Equal(b.total()) {
		b.Errorf("%s: the preview says %+v, the ledger went from %s to %s", name, p, before, b.total())
	}
	b.consistent()
	return done
}

func (b *statementBook) total() decimal.Decimal {
	b.Helper()
	var sum decimal.Decimal
	b.ok(b.db.Raw("SELECT COALESCE(SUM(amount), 0) FROM transactions WHERE account_id = ? AND deleted_at IS NULL AND NOT pending", b.aid).Scan(&sum).Error)
	return sum
}

// consistent checks what holds after every step: the position is the sum of
// the ledger, and two statements have at most one adjustment between them.
func (b *statementBook) consistent() {
	b.Helper()
	var p model.Position
	b.ok(b.db.Where("account_id = ? AND asset_id = ?", b.aid, b.asset).Limit(1).Find(&p).Error)
	if !p.Quantity.Equal(b.total()) {
		b.Errorf("position %s, ledger %s", p.Quantity, b.total())
	}
	var crowded int64
	b.ok(b.db.Raw(`SELECT count(*) FROM (SELECT t.day FROM (
			SELECT (SELECT min(o.as_of::date) FROM account_balance_observations o WHERE o.account_id = t.account_id AND o.source = 'statement' AND o.report_kind <> 'opening' AND o.as_of::date >= t.transaction_date::date) AS day
			FROM transactions t WHERE t.account_id = ? AND t.kind = 'adjustment' AND t.deleted_at IS NULL) t
		GROUP BY t.day HAVING count(*) > 1) x`, b.aid).Scan(&crowded).Error)
	if crowded != 0 {
		b.Errorf("%d periods have more than one adjustment", crowded)
	}
}

// ledger shows what the system wrote and the total.
func (b *statementBook) ledger() string {
	b.Helper()
	var rows []model.Transaction
	b.ok(b.db.Where("account_id = ? AND kind IN ('opening_balance', 'adjustment')", b.aid).Order("transaction_date, kind DESC, id").Find(&rows).Error)
	var out []string
	for _, r := range rows {
		kind := "adjusted"
		if r.Kind == model.KindOpeningBalance {
			kind = "opening"
		}
		out = append(out, fmt.Sprintf("%s %s %s", kind, r.TransactionDate.Format("01-02"), r.Amount))
	}
	return strings.Join(append(out, "total "+b.total().String()), ", ")
}

func (b *statementBook) is(want string) {
	b.Helper()
	if got := b.ledger(); got != want {
		b.Errorf("ledger\n got %s\nwant %s", got, want)
	}
}

func permutations(n int) [][]int {
	if n == 0 {
		return [][]int{nil}
	}
	var out [][]int
	for _, p := range permutations(n - 1) {
		for i := range n {
			q := append(append(append([]int{}, p[:i]...), n-1), p[i:]...)
			out = append(out, q)
		}
	}
	return out
}

func TestStatementBalances_AnyOrder(t *testing.T) {
	files := []statementFile{
		{"march", "1000", "2026-03-31", []string{"2026-03-05 -50 Food", "2026-03-20 200 Pay"}},
		{"april", "1100", "2026-04-30", []string{"2026-04-03 -100 Food", "2026-04-20 200 Pay"}},
		{"may", "1050", "2026-05-31", []string{"2026-05-09 -30 Food"}}, // 20 is missing
	}
	const want = "opening 03-05 850, adjusted 05-31 -20, total 1050"
	for _, order := range permutations(len(files)) {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			b := newStatementBook(t)
			var jobs []int64
			for _, i := range order {
				jobs = append(jobs, *b.add(files[i].name, files[i].extraction()).JobID)
			}
			b.is(want)
			// The same file again changes nothing.
			b.add(files[order[0]].name, files[order[0]].extraction())
			b.is(want)
			for _, id := range jobs {
				_, err := b.svc.UndoImport(t.Context(), b.uid, id)
				b.ok(err)
				b.consistent()
			}
		})
	}
}

func TestStatementBalances_AdjustmentFollowsTheEntries(t *testing.T) {
	b := newStatementBook(t)
	b.add("april", statementFile{"", "1000", "2026-04-30", []string{"2026-04-03 -100 Food"}}.extraction())
	b.add("may", statementFile{"", "950", "2026-05-31", []string{"2026-05-09 -30 Food"}}.extraction())
	b.is("opening 04-03 1100, adjusted 05-31 -20, total 950")
	day, _ := time.Parse(time.DateOnly, "2026-05-12")
	missing, err := b.svc.Create(t.Context(), b.uid, service.CreateTransactionInput{AccountID: b.aid, Amount: decimal.NewFromInt(-20), TransactionDate: day})
	b.ok(err)
	b.is("opening 04-03 1100, total 950")
	b.ok(b.svc.SoftDelete(t.Context(), b.uid, missing.ID))
	b.is("opening 04-03 1100, adjusted 05-31 -20, total 950")
	// A payment after the last statement counts in full.
	day = day.AddDate(0, 1, 0)
	_, err = b.svc.Create(t.Context(), b.uid, service.CreateTransactionInput{AccountID: b.aid, Amount: decimal.NewFromInt(-7), TransactionDate: day})
	b.ok(err)
	b.is("opening 04-03 1100, adjusted 05-31 -20, total 943")
}

// An entry added late in a period that needs an adjustment either way makes it
// smaller. The balance stays what the statement says.
func TestStatementBalances_LateEntryShrinksTheAdjustment(t *testing.T) {
	b := newStatementBook(t)
	b.add("april", statementFile{"", "1000", "2026-04-30", []string{"2026-04-03 -100 Food"}}.extraction())
	b.add("may", statementFile{"", "950", "2026-05-31", []string{"2026-05-22 -30 Food"}}.extraction())
	b.is("opening 04-03 1100, adjusted 05-31 -20, total 950")
	day, _ := time.Parse(time.DateOnly, "2026-05-24")
	_, err := b.svc.Create(t.Context(), b.uid, service.CreateTransactionInput{AccountID: b.aid, Amount: decimal.NewFromInt(-10), TransactionDate: day})
	b.ok(err)
	b.is("opening 04-03 1100, adjusted 05-31 -10, total 950")
	b.consistent()
}

// An adjustment the owner confirmed gives way to a statement and comes back,
// the same entry, when that statement goes.
func TestStatementBalances_ConfirmedAdjustmentComesBack(t *testing.T) {
	b := newStatementBook(t)
	b.add("january", statementFile{"", "1000", "2026-01-31", []string{"2026-01-05 -100 Food"}}.extraction())
	day, _ := time.Parse(time.DateOnly, "2026-02-15")
	o := model.AccountBalanceObservation{UserID: b.uid, AccountID: b.aid, AssetID: b.asset, AsOf: day, ObservedQuantity: decimal.NewFromInt(1050), Source: "manual"}
	b.ok(b.db.Create(&o).Error)
	fifty, current := decimal.NewFromInt(50), b.total()
	owner := service.NewAccountService(b.db, repository.NewAccountRepository(b.db), repository.NewAssetRepository(b.db), repository.NewPositionRepository(b.db))
	kept, err := owner.ConfirmDifference(t.Context(), b.uid, b.aid, service.DifferencePreview{AssetID: b.asset, ObservationID: o.ID, Difference: &fifty, Current: &current})
	b.ok(err)
	const before = "opening 01-05 1100, adjusted 02-15 50, total 1050"
	b.is(before)
	february := b.add("february", statementFile{"", "1050", "2026-02-28", nil}.extraction())
	b.is("opening 01-05 1100, adjusted 02-28 50, total 1050")
	_, err = b.svc.UndoImport(t.Context(), b.uid, *february.JobID)
	b.ok(err)
	b.is(before)
	b.consistent()
	var row model.Transaction
	b.ok(b.db.First(&row, kept.ID).Error)
	if row.AcknowledgedAt == nil || row.DeletedBy != nil {
		t.Errorf("the entry came back as %+v", row)
	}
}

// An earlier version asked the owner to confirm the adjustment of a statement.
// It stays as it is while it fits, gives way to a fuller statement of the same
// day, and is the same entry again when that one goes.
func TestStatementBalances_ConfirmedForAStatement(t *testing.T) {
	b := newStatementBook(t)
	b.add("april", statementFile{"", "1000", "2026-04-30", []string{"2026-04-03 -100 Food"}}.extraction())
	may := b.add("may", statementFile{"", "950", "2026-05-31", []string{"2026-05-09 -30 Food"}}.extraction())
	const before = "opening 04-03 1100, adjusted 05-31 -20, total 950"
	b.is(before)
	var kept model.Transaction
	find := func() (row model.Transaction) {
		b.ok(b.db.Unscoped().Where("account_id = ? AND description = 'Confirmed statement adjustment'", b.aid).First(&row).Error)
		return row
	}
	b.ok(b.db.Exec("UPDATE transactions SET description = 'Confirmed statement adjustment' WHERE account_id = ? AND kind = 'adjustment'", b.aid).Error)
	kept = find()
	b.ok(service.SettleStatements(t.Context(), b.db))
	b.is(before)
	if row := find(); row.DeletedAt.Valid || !row.UpdatedAt.Equal(kept.UpdatedAt) {
		t.Errorf("the start touched the confirmed entry: %+v", row)
	}
	fuller := b.add("may again", statementFile{"", "940", "2026-05-31", []string{"2026-05-09 -30 Food", "2026-05-12 -5 Tea"}}.extraction())
	b.is("opening 04-03 1100, adjusted 05-31 -25, total 940")
	_, err := b.svc.UndoImport(t.Context(), b.uid, *fuller.JobID)
	b.ok(err)
	b.is(before)
	b.consistent()
	if row := find(); row.ID != kept.ID || row.DeletedAt.Valid || row.DeletedBy != nil || row.AcknowledgedAt == nil {
		t.Errorf("the confirmed entry came back as %+v", row)
	}
	// Without its statement it goes, and the history keeps it.
	_, err = b.svc.UndoImport(t.Context(), b.uid, *may.JobID)
	b.ok(err)
	b.is("opening 04-03 1100, total 1000")
	if row := find(); row.DeletedBy == nil || *row.DeletedBy != model.DeletedByImportUndo {
		t.Errorf("the withdrawn entry is %+v", row)
	}
}

// A payment made just before the close can be on the next statement.
func TestStatementBalances_PaymentOnItsWay(t *testing.T) {
	files := []statementFile{
		{"april", "1000", "2026-04-30", []string{"2026-04-03 -100 Food"}},
		{"may", "960", "2026-05-31", []string{"2026-04-29 -40 Late"}},
	}
	for _, order := range permutations(2) {
		b := newStatementBook(t)
		for _, i := range order {
			b.add(files[i].name, files[i].extraction())
		}
		b.is("opening 04-03 1100, total 960")
	}
}

func TestStatementBalances_ExportWithBalances(t *testing.T) {
	const export = "Date,Description,Amount,Balance\n2026-06-30,Rent,-900,1100\n2026-06-15,Pay,1500,2000\n2026-06-01,Food,-20,500\n"
	// Nothing but the file: no bank connection, no typed balance.
	b := newStatementBook(t)
	b.add("june.csv", mustExtract(t, export))
	b.is("opening 06-01 520, total 1100")

	// The export came in before balances were read. The same file again brings
	// the balance and no second copy of its lines.
	b = newStatementBook(t)
	old := mustExtract(t, export)
	old.ClosingBalance, old.ClosingBalanceAt = nil, nil
	b.add("june.csv", old)
	b.is("total 580")
	again := b.add("june.csv", mustExtract(t, export))
	if again.InsertedCount != 0 {
		t.Errorf("%d lines came in twice", again.InsertedCount)
	}
	b.is("opening 06-01 520, total 1100")

	// A statement of an earlier month, and a later export that overlaps.
	b.add("may", statementFile{"", "530", "2026-05-31", []string{"2026-05-09 -30 Food"}}.extraction())
	b.is("opening 05-09 560, adjusted 06-30 -10, total 1100")
	b.add("july.csv", mustExtract(t, "Date,Description,Amount,Balance\n2026-07-02,Food,-100,1000\n2026-06-30,Rent,-900,1100\n"))
	b.is("opening 05-09 560, adjusted 06-30 -10, total 1000")
}

func TestStatementBalances_CardExport(t *testing.T) {
	b := newStatementBook(t)
	b.ok(b.db.Model(&model.Account{}).Where("id = ?", b.aid).Update("account_type", "credit_card").Error)
	// One line does not show whether 40 is owed. A card says so.
	b.add("card.csv", mustExtract(t, "Date,Description,Amount,Balance\n2026-06-01,Food,-10,40\n"))
	b.is("opening 06-01 -30, total -40")
}

// Statements that an earlier version recorded settle at the first start.
func TestSettleStatements(t *testing.T) {
	b, other := newStatementBook(t), newStatementBook(t)
	for _, book := range []*statementBook{b, other} {
		day, _ := time.Parse(time.DateOnly, "2026-05-09")
		_, err := book.svc.Create(t.Context(), book.uid, service.CreateTransactionInput{AccountID: book.aid, Amount: decimal.NewFromInt(-30), TransactionDate: day})
		book.ok(err)
	}
	day, _ := time.Parse(time.DateOnly, "2026-05-31")
	b.ok(b.db.Create(&model.AccountBalanceObservation{UserID: b.uid, AccountID: b.aid, AssetID: b.asset, AsOf: day, ObservedQuantity: decimal.NewFromInt(500), Source: "statement"}).Error)
	b.is("total -30")
	b.ok(service.SettleStatements(t.Context(), b.db))
	b.is("opening 05-09 530, total 500")
	b.consistent()
	other.is("total -30")
	stamp := func() (at string) {
		b.ok(b.db.Raw("SELECT string_agg(id || ' ' || updated_at, ',' ORDER BY id) FROM transactions WHERE account_id = ?", b.aid).Scan(&at).Error)
		return at
	}
	before := stamp()
	b.ok(service.SettleStatements(t.Context(), b.db))
	if stamp() != before {
		t.Error("a second start wrote to the ledger")
	}
}

// The history of a statement reads as a sum: what it reported, less what the
// transactions add up to by then, is what was recorded for it.
func TestStatementBalances_HistoryAddsUp(t *testing.T) {
	recorded := func(b *statementBook, source string, day int) *service.ReconciliationCheckpoint {
		b.Helper()
		report, err := service.NewReconciliationService(repository.NewTransactionRepository(b.db), repository.NewBalanceObservationRepository(b.db),
			repository.NewAccountRepository(b.db), 0.01).WithDB(b.db).Report(b.Context(), b.uid, b.aid)
		b.ok(err)
		for i, cp := range report.Checkpoints {
			if cp.Source == source && cp.AsOf.Day() == day {
				return &report.Checkpoints[i]
			}
		}
		b.Fatalf("no %s report on day %d: %+v", source, day, report.Checkpoints)
		return nil
	}
	is := func(b *statementBook, cp *service.ReconciliationCheckpoint, kind, reported, transactions, difference string) {
		b.Helper()
		got := []string{cp.Kind, cp.ObservedQuantity.String(), cp.PriorFold.String(), cp.Delta.String()}
		if want := []string{kind, reported, transactions, difference}; !slices.Equal(got, want) {
			b.Errorf("history shows %v, want %v", got, want)
		}
	}
	june := statementFile{name: "june.pdf", closing: "1100", day: "2026-06-30", rows: []string{"2026-06-01 -20 Grocer", "2026-06-15 1500 Payroll", "2026-06-30 -900 Rent"}}
	may := statementFile{name: "may.pdf", closing: "530", day: "2026-05-31", rows: []string{"2026-05-09 -30 Grocer", "2026-05-31 -5 Cafe"}}

	t.Run("a statement opens the account", func(t *testing.T) {
		b := newStatementBook(t)
		b.add(june.name, june.extraction())
		is(b, recorded(b, "statement", 30), model.KindOpeningBalance, "1100", "580", "520")
		// Later entries say nothing about the day of the report.
		b.ok(repository.NewTransactionRepository(b.db).Create(b.Context(), &model.Transaction{UserID: b.uid, AccountID: b.aid, AssetID: b.asset,
			Kind: model.KindFlow, Source: "manual", Amount: decimal.NewFromInt(-7), TransactionDate: time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC)}))
		is(b, recorded(b, "statement", 30), model.KindOpeningBalance, "1100", "580", "520")
	})
	t.Run("an older statement moves the opening", func(t *testing.T) {
		b := newStatementBook(t)
		b.add(june.name, june.extraction())
		b.add(may.name, may.extraction())
		is(b, recorded(b, "statement", 31), "", "530", "530", "0")
		// The opening stays with the report that first called for it. The
		// entries now include May and the 10 that went out unseen.
		is(b, recorded(b, "statement", 30), model.KindOpeningBalance, "1100", "535", "565")
	})
	t.Run("the owner reported a balance before the statement", func(t *testing.T) {
		b := newStatementBook(t)
		at := time.Date(2026, 7, 10, 9, 0, 0, 0, time.UTC)
		_, err := service.ReconcilePosition(b.Context(), repository.NewTransactionRepository(b.db), repository.NewBalanceObservationRepository(b.db),
			b.uid, b.aid, b.asset, decimal.NewFromInt(1100), at, "manual")
		b.ok(err)
		is(b, recorded(b, "manual", 10), model.KindOpeningBalance, "1100", "0", "1100")
		b.add(june.name, june.extraction())
		is(b, recorded(b, "manual", 10), model.KindOpeningBalance, "1100", "580", "520")
	})
	t.Run("the owner reported a past day", func(t *testing.T) {
		b := newStatementBook(t)
		rows, day := repository.NewTransactionRepository(b.db), time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC)
		b.ok(rows.Create(b.Context(), &model.Transaction{UserID: b.uid, AccountID: b.aid, AssetID: b.asset,
			Kind: model.KindFlow, Source: "manual", Amount: decimal.NewFromInt(-40), TransactionDate: day}))
		_, err := service.ReconcilePosition(b.Context(), rows, repository.NewBalanceObservationRepository(b.db),
			b.uid, b.aid, b.asset, decimal.NewFromInt(960), day, "manual")
		b.ok(err)
		is(b, recorded(b, "manual", 10), model.KindOpeningBalance, "960", "-40", "1000")
	})
}
