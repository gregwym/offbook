package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// A card can report one purchase twice: when it was authorized and when it was
// posted. Only the statement tells such a pair from two purchases, so a card
// statement is compared with the ledger line by line. The owner decides once
// for all entries it does not list, and that decision lives and goes with the
// import (ADR 0052).

// StatementReview lists the ledger entries that a card or deposit statement leaves out.
type StatementReview struct {
	// Verified: the lines read from the statement add up to its own totals.
	// Without that a line may be missing, so nothing is selected.
	Verified bool            `json:"verified"`
	Entries  []UnlistedEntry `json:"entries"`
}

// UnlistedEntry is an entry the statement does not list.
type UnlistedEntry struct {
	ID          int64           `json:"id"`
	Date        time.Time       `json:"date"`
	Amount      decimal.Decimal `json:"amount"`
	Description string          `json:"description"`
	// Like is a line of a statement that this entry repeats.
	Like *ListedLine `json:"like,omitempty"`
	// Open: the entry may still be on a statement that is not here.
	Open bool `json:"open,omitempty"`
	// LeaveOut takes the entry out of the balance and spending.
	LeaveOut bool `json:"leave_out"`
	// suggested is what LeaveOut is before the owner changes it.
	suggested bool
}

type ListedLine struct {
	Date        time.Time `json:"date"`
	Description string    `json:"description"`
}

// StatementPeriod is the days a statement covers. The first one can also be
// the last day of the statement before it.
type StatementPeriod struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// proven: the lines read add up to the statement's own totals. Without
	// that a line may be missing, and then an entry it does not list can still
	// be on it.
	proven bool
	// Deposit: a checking or savings statement, which covers its first day and
	// decides about every entry its period covers.
	Deposit bool `json:"deposit,omitempty"`
	// includesFrom is true when the first day belongs to this statement.
	includesFrom bool
}

func (p StatementPeriod) holds(day time.Time) bool {
	after := day.After(p.From) || p.includesFrom && day.Equal(p.From)
	return after && !day.After(p.To)
}

// statementPeriod is the period of a card or deposit statement, or nil for any
// other file.
func statementPeriod(a *model.Account, ext *ingestion.Extraction) *StatementPeriod {
	switch a.AccountType {
	case "credit_card":
		return cardPeriod(ext)
	case "checking", "savings":
		return depositPeriod(a, ext)
	}
	return nil
}

func cardPeriod(ext *ingestion.Extraction) *StatementPeriod {
	if ext.ClosingBalance == nil || ext.ClosingBalanceAt == nil {
		return nil
	}
	p := &StatementPeriod{To: calendarDay(*ext.ClosingBalanceAt), proven: ingestion.RowsAddUp(ext)}
	p.From = p.To
	if ext.Statement != nil {
		if from, err := time.Parse(time.DateOnly, ext.Statement.PeriodStart); err == nil && !from.After(p.To) {
			p.From = from
			return p
		}
	}
	for _, r := range ext.Rows {
		if day := calendarDay(r.Date); r.Valid() && !r.Report() && day.Before(p.From) {
			p.From = day
		}
	}
	return p
}

// depositPeriod is the period of a checking or savings statement. Its own
// printed opening and closing prove the lines; without them the entries are
// listed but nothing is selected.
func depositPeriod(a *model.Account, ext *ingestion.Extraction) *StatementPeriod {
	if ext.Statement == nil {
		return nil
	}
	toText := cmp.Or(strings.TrimSpace(ext.Statement.PeriodEnd), strings.TrimSpace(ext.Statement.ClosingDate))
	to, err := time.Parse(time.DateOnly, toText)
	if err != nil {
		if ext.ClosingBalanceAt == nil {
			return nil
		}
		to = calendarDay(*ext.ClosingBalanceAt)
	}
	p := &StatementPeriod{To: to, Deposit: true, includesFrom: true}
	if from, err := time.Parse(time.DateOnly, strings.TrimSpace(ext.Statement.PeriodStart)); err == nil && !from.After(to) {
		p.From = from
	} else {
		p.From = p.To
		for _, r := range ext.Rows {
			if day := calendarDay(r.Date); r.Valid() && !r.Report() && day.Before(p.From) {
				p.From = day
			}
		}
	}
	if _, ok := printedDepositOpening(ext, a.AccountType); ok && ingestion.RowsAddUp(ext) {
		p.proven = true
	}
	return p
}

func calendarDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// covered joins the period with those of the proven statements around it.
func (b accountBook) covered(p StatementPeriod) StatementPeriod {
	for grown := true; grown; {
		grown = false
		for _, r := range b.Receipts {
			if r.Undone || r.Covers == nil || r.Covers.From.After(p.To.AddDate(0, 0, 1)) || p.From.After(r.Covers.To.AddDate(0, 0, 1)) {
				continue
			}
			if r.Covers.From.Before(p.From) {
				p.From, grown = r.Covers.From, true
			}
			if r.Covers.To.After(p.To) {
				p.To, grown = r.Covers.To, true
			}
		}
	}
	return p
}

// decided reports whether every statement that could list an entry of this day
// is here and complete. An entry can take transitDays to reach one.
func (p StatementPeriod) decided(day time.Time) bool {
	return p.proven && !p.open(day)
}

func (p StatementPeriod) open(day time.Time) bool {
	return !p.holds(day) || day.AddDate(0, 0, transitDays).After(p.To)
}

func bankDay(t model.Transaction) time.Time {
	day := calendarDay(t.TransactionDate)
	if t.PostedDate != nil && t.PostedDate.After(day) {
		day = calendarDay(*t.PostedDate)
	}
	return day
}

// daysApart is the smallest distance between the days that two records of a
// purchase give. A zero day is unknown.
func daysApart(a, b []time.Time) int {
	best := transitDays + 1
	for _, x := range a {
		for _, y := range b {
			if !x.IsZero() && !y.IsZero() {
				best = min(best, int(calendarDay(x).Sub(calendarDay(y)).Abs().Hours()/24))
			}
		}
	}
	return best
}

func entryDays(t model.Transaction) []time.Time {
	days := []time.Time{t.TransactionDate}
	if t.PostedDate != nil {
		days = append(days, *t.PostedDate)
	}
	return days
}

func lineDays(r ingestion.ParsedRow) []time.Time { return []time.Time{r.Date, r.PostedDate} }

// onFiles are the entries that a file already lists. A deposit statement
// judges the CSV flows too, so a CSV record does not count as listing them.
func (b accountBook) onFiles(skipCSV bool) map[int64]bool {
	out := map[int64]bool{}
	for _, e := range b.Links {
		if e.Source == model.SourcePlaid || skipCSV && e.Source == "csv" {
			continue
		}
		for _, id := range []*int64{e.TransactionID, e.CashTransactionID} {
			if id != nil {
				out[*id] = true
			}
		}
	}
	return out
}

// merchantMatch keeps short words: two stations can share "Fuel" but
// differ in just their two-letter names. Prefer an exact match, then one
// where only one description includes the numeric store number.
func merchantMatch(a, b string) int {
	words := func(s string) []string {
		return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
	}
	left, right := words(a), words(b)
	if len(left) > len(right) {
		left, right = right, left
	}
	if len(left) == 0 || !strings.ContainsFunc(a, unicode.IsLetter) || !strings.ContainsFunc(b, unicode.IsLetter) {
		return 0
	}
	if slices.Equal(left, right) {
		return 2
	}
	if len(right) == len(left)+1 && slices.Equal(left, right[:len(left)]) && !strings.ContainsFunc(right[len(left)], unicode.IsLetter) {
		return 1
	}
	return 0
}

// nearby finds the entries a statement line can stand for although their days
// differ. Unless every statement around it is here, an entry can belong to
// another one, and then the name has to agree as well.
func (b accountBook) nearby(l *importLine, period StatementPeriod, taken func(int64) bool) []model.Transaction {
	return b.nearbyPrepared(l, period, taken, b.covered(period), b.onFiles(period.Deposit))
}

func (b accountBook) nearbyPrepared(l *importLine, period StatementPeriod, taken func(int64) bool, covered StatementPeriod, listed map[int64]bool) []model.Transaction {
	lineD := lineDays(l.row)
	lineAmount := l.row.Amount.String()
	var out []model.Transaction
	check := func(t model.Transaction, day time.Time, named bool) {
		if day.After(period.To) || daysApart(lineD, entryDays(t)) > transitDays {
			return
		}
		if named && merchantMatch(l.row.Description, value(t.Description)) == 0 {
			return
		}
		out = append(out, t)
	}
	rowIndexes, ok := b.rowByAmount[lineAmount]
	useIndex := ok && b.rowByAmount != nil
	if useIndex {
		for _, i := range rowIndexes {
			t := b.Rows[i]
			if t.Kind != model.KindFlow || t.Pending || t.AssetID != l.asset || listed[t.ID] || taken(t.ID) {
				continue
			}
			day := bankDay(t)
			if len(b.rowBankDays) == len(b.Rows) {
				day = b.rowBankDays[i]
			}
			check(t, day, !covered.decided(day))
		}
	} else if b.rowByAmount == nil {
		for i, t := range b.Rows {
			if t.Kind != model.KindFlow || t.Pending || t.AssetID != l.asset || listed[t.ID] || taken(t.ID) || !amountEqual(t.Amount, l.row.Amount) {
				continue
			}
			day := bankDay(t)
			if len(b.rowBankDays) == len(b.Rows) {
				day = b.rowBankDays[i]
			}
			check(t, day, !covered.decided(day))
		}
	}
	asideIndexes, ok := b.asideByAmount[lineAmount]
	if ok && b.asideByAmount != nil {
		for _, i := range asideIndexes {
			t := b.Aside[i]
			if t.Kind != model.KindFlow || t.Pending || t.AssetID != l.asset || listed[t.ID] || taken(t.ID) {
				continue
			}
			day := bankDay(t)
			if len(b.asideBankDays) == len(b.Aside) {
				day = b.asideBankDays[i]
			}
			check(t, day, true)
		}
	} else if b.asideByAmount == nil {
		for i, t := range b.Aside {
			if t.Kind != model.KindFlow || t.Pending || t.AssetID != l.asset || listed[t.ID] || taken(t.ID) || !amountEqual(t.Amount, l.row.Amount) {
				continue
			}
			day := bankDay(t)
			if len(b.asideBankDays) == len(b.Aside) {
				day = b.asideBankDays[i]
			}
			check(t, day, true)
		}
	}
	return out
}

// pairEntries gives each free line the closest entry that is left: by name,
// then by day. So an entry of the same day and amount with another name does
// not take the line from the purchase it names. An entry that was left out
// before comes last. sameDay has the entries of the line's own day.
func (b accountBook) pairEntries(lines []importLine, free []int, sameDay [][]Candidate, period StatementPeriod, taken func(int64) bool) {
	type pair struct {
		line  int
		entry model.Transaction
		score int
		days  int
	}
	var pairs []pair
	covered, listed := b.covered(period), b.onFiles(period.Deposit)
	for n, i := range free {
		l := &lines[i]
		add := func(t model.Transaction, days int) {
			pairs = append(pairs, pair{i, t, merchantMatch(l.row.Description, value(t.Description)), days})
		}
		for _, c := range sameDay[n] {
			add(*b.row(c.ID), 0)
		}
		for _, t := range b.nearbyPrepared(l, period, taken, covered, listed) {
			if !slices.ContainsFunc(sameDay[n], func(c Candidate) bool { return c.ID == t.ID }) {
				add(t, daysApart(lineDays(l.row), entryDays(t)))
			}
		}
	}
	aside := func(p pair) int {
		if p.entry.DeletedAt.Valid {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(pairs, func(a, b pair) int {
		return cmp.Or(cmp.Compare(aside(a), aside(b)), cmp.Compare(b.score, a.score), cmp.Compare(a.days, b.days), cmp.Compare(a.line, b.line), cmp.Compare(a.entry.ID, b.entry.ID))
	})
	used := map[int64]bool{}
	for _, p := range pairs {
		l := &lines[p.line]
		if l.result.Match != 0 || used[p.entry.ID] {
			continue
		}
		used[p.entry.ID] = true
		l.matchEntry(p.entry)
	}
}

// matchEntry links the line to an entry of the ledger.
func (l *importLine) matchEntry(t model.Transaction) {
	l.result.Status, l.result.Match = ImportDuplicate, t.ID
	l.evidence.TransactionID = &l.result.Match
	if t.DeletedAt.Valid {
		l.result.Restored = true
		l.tx = t
		l.tx.DeletedAt, l.tx.DeletedBy = gorm.DeletedAt{}, nil
	}
	if !slices.ContainsFunc(l.result.Candidates, func(c Candidate) bool { return c.ID == t.ID }) {
		l.result.Candidates = append(l.result.Candidates, Candidate{ID: t.ID, Source: t.Source, Description: t.Description, Pending: t.Pending})
	}
}

// reviewStatement lists the entries that a card or deposit statement leaves out. chosen
// is what the owner wants left out, or nil to take the suggestion.
func (b accountBook) reviewStatement(period StatementPeriod, asset int64, lines []importLine, chosen []int64) (*StatementReview, error) {
	covered, before := b.covered(period), b.onFiles(period.Deposit)
	listed := maps.Clone(before)
	type line struct {
		ListedLine
		amount decimal.Decimal
		days   []time.Time
	}
	var known []line
	for i := range lines {
		l := &lines[i]
		if l.result.Match != 0 {
			listed[l.result.Match] = true
		}
		if l.asset == asset && l.row.Valid() && !l.row.Report() {
			known = append(known, line{ListedLine{l.row.Date, l.row.Description}, l.row.Amount, lineDays(l.row)})
		}
	}
	for _, t := range b.Rows {
		if before[t.ID] && t.AssetID == asset {
			known = append(known, line{ListedLine{t.TransactionDate, value(t.Description)}, t.Amount, entryDays(t)})
		}
	}
	kept := map[int64]bool{}
	for _, r := range b.Receipts {
		if !r.Undone {
			for _, id := range r.Kept {
				kept[id] = true
			}
		}
	}
	// Entries around the period are this statement's business too: it can be
	// the one that was missing to decide about them.
	from, to := period.From.AddDate(0, 0, -transitDays), period.To.AddDate(0, 0, transitDays)
	out := &StatementReview{Verified: period.proven}
	for _, t := range b.Rows {
		day := bankDay(t)
		if t.Kind != model.KindFlow || t.Pending || t.AssetID != asset || listed[t.ID] || kept[t.ID] ||
			day.Before(from) || day.After(to) || day.Before(covered.From) || day.After(covered.To) {
			continue
		}
		e := UnlistedEntry{ID: t.ID, Date: t.TransactionDate, Amount: t.Amount, Description: value(t.Description), Open: covered.open(day)}
		best := 0
		nearest := transitDays + 1
		for _, l := range known {
			if !amountEqual(l.amount, t.Amount) {
				continue
			}
			score, days := merchantMatch(e.Description, l.Description), daysApart(entryDays(t), l.days)
			if score == 0 || days > transitDays {
				continue
			}
			if score > best || score == best && days < nearest {
				best, nearest, e.Like = score, days, new(l.ListedLine)
			}
		}
		if e.Open && e.Like == nil && !period.Deposit {
			continue
		}
		e.suggested = covered.decided(day) && (period.Deposit || e.Like != nil)
		e.LeaveOut = e.suggested
		if chosen != nil {
			e.LeaveOut = slices.Contains(chosen, t.ID)
		}
		out.Entries = append(out.Entries, e)
	}
	for _, id := range chosen {
		if !slices.ContainsFunc(out.Entries, func(e UnlistedEntry) bool { return e.ID == id }) {
			return nil, ErrDifferenceChanged
		}
	}
	if len(out.Entries) == 0 {
		return nil, nil
	}
	slices.SortStableFunc(out.Entries, func(a, b UnlistedEntry) int { return a.Date.Compare(b.Date) })
	return out, nil
}

// settleAside brings the ledger in line with the decisions that stand. An
// entry is left out while a receipt says so and no file lists it. It returns
// the assets it touched.
func settleAside(ctx context.Context, tx *gorm.DB, uid, aid int64, receipts []ImportReceipt) ([]int64, error) {
	left := map[int64]bool{}
	depositLeft := map[int64]bool{}
	for _, r := range receipts {
		if r.Undone {
			continue
		}
		for _, id := range r.LeftOut {
			left[id] = true
			if r.Covers != nil && r.Covers.Deposit {
				depositLeft[id] = true
			}
		}
	}
	db := func() *gorm.DB {
		return tx.WithContext(ctx).Unscoped().Model(&model.Transaction{}).Where("user_id = ? AND account_id = ? AND kind = ?", uid, aid, model.KindFlow)
	}
	var shown []model.SourceRecord
	if err := tx.WithContext(ctx).Model(&model.SourceRecord{}).
		Select("source", "transaction_id").
		Where("user_id = ? AND account_id = ? AND source <> ? AND current AND transaction_id IS NOT NULL", uid, aid, model.SourcePlaid).
		Find(&shown).Error; err != nil {
		return nil, err
	}
	for _, rec := range shown {
		if rec.TransactionID == nil {
			continue
		}
		if rec.Source == "csv" && depositLeft[*rec.TransactionID] {
			continue
		}
		delete(left, *rec.TransactionID)
	}
	ids := make([]int64, 0, len(left))
	for id := range left {
		ids = append(ids, id)
	}
	var assets []int64
	// The entry itself did not change, so its time of change stays.
	move := func(scope func() *gorm.DB, to map[string]any) error {
		var touched []int64
		if err := scope().Distinct().Pluck("asset_id", &touched).Error; err != nil {
			return err
		}
		if len(touched) == 0 {
			return nil
		}
		assets = append(assets, touched...)
		return scope().UpdateColumns(to).Error
	}
	if err := move(func() *gorm.DB {
		return db().Where("deleted_by = ? AND id NOT IN ?", model.DeletedByStatement, append(ids, 0))
	},
		map[string]any{"deleted_at": nil, "deleted_by": nil}); err != nil {
		return nil, fmt.Errorf("bring back entries: %w", err)
	}
	if err := move(func() *gorm.DB { return db().Where("deleted_at IS NULL AND NOT pending AND id IN ?", append(ids, 0)) },
		map[string]any{"deleted_at": time.Now().UTC(), "deleted_by": model.DeletedByStatement}); err != nil {
		return nil, fmt.Errorf("leave out entries: %w", err)
	}
	return assets, nil
}
