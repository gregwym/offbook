package service

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// A statement says what an account held at the end of its closing day. Between
// two statements the entries explain the change, or one adjustment covers what
// they do not. The opening covers what happened before the first of them. All
// of it follows from the statements and the entries that exist now, so the
// order they arrived in does not matter (ADR 0051).

// transitDays is how long an entry can take to reach a statement.
const transitDays = 10

const adjustmentDescription = "Adjustment to the statement balance"

// balanceBook is what decides the balance of one asset in one account.
type balanceBook struct {
	account *model.Account
	asset   int64
	rows    []model.Transaction
	reports []model.AccountBalanceObservation
	anchor  *model.BalanceAnchor
	// listed names the entries each import's file shows.
	listed map[int64]map[int64]bool
	// exports are the imports of a transaction export. A statement of the same
	// day is worth more.
	exports map[int64]bool
	// plainRows and beforeSum let a preview add up a ledger with only live,
	// ordinary rows without walking it again for every waiting file.
	plainRows bool
	beforeSum decimal.Decimal
}

func statementClosing(o model.AccountBalanceObservation) bool {
	return o.Source == "statement" && o.ReportKind != "opening" && o.ReportKind != "position"
}

func statementOpening(o model.AccountBalanceObservation) bool {
	return o.Source == "statement" && o.ReportKind == "opening"
}

func dayOf(t time.Time) string { return t.UTC().Format(time.DateOnly) }

// countedOn is the day an entry reached the account. A card purchase counts
// from the day it was posted.
func countedOn(t model.Transaction) string {
	day := dayOf(t.TransactionDate)
	if t.PostedDate != nil {
		day = max(day, dayOf(*t.PostedDate))
	}
	return day
}

func readBalanceBook(ctx context.Context, db *gorm.DB, account *model.Account, asset int64) (*balanceBook, error) {
	rows, err := repository.NewTransactionRepository(db).ListByAccountAndAsset(ctx, account.UserID, account.ID, asset)
	if err != nil {
		return nil, err
	}
	return readBalanceBookWithRows(ctx, db, account, asset, rows)
}

func readBalanceBookWithRows(ctx context.Context, db *gorm.DB, account *model.Account, asset int64, rows []model.Transaction) (*balanceBook, error) {
	b := &balanceBook{account: account, asset: asset, listed: map[int64]map[int64]bool{}, exports: map[int64]bool{}, rows: slices.Clone(rows)}
	scope := func() *gorm.DB {
		return db.WithContext(ctx).Where("user_id = ? AND account_id = ?", account.UserID, account.ID)
	}
	var aside []model.Transaction
	if err := scope().Unscoped().Where("asset_id = ? AND deleted_by = ? AND kind = ?", asset, model.DeletedByStatement, model.KindAdjustment).Order("id").Find(&aside).Error; err != nil {
		return nil, err
	}
	b.rows = append(b.rows, aside...)
	if err := scope().Where("asset_id = ?", asset).Order("id").Find(&b.reports).Error; err != nil {
		return nil, err
	}
	var anchors []model.BalanceAnchor
	if err := scope().Where("asset_id = ?", asset).Find(&anchors).Error; err != nil {
		return nil, err
	}
	if len(anchors) > 0 {
		b.anchor = &anchors[0]
	}
	if !slices.ContainsFunc(b.reports, func(o model.AccountBalanceObservation) bool { return o.Source == "statement" }) {
		return b, nil
	}
	var records []model.SourceRecord
	if err := scope().Select("job_id", "transaction_id").
		Where("current AND job_id IS NOT NULL AND transaction_id IS NOT NULL").Find(&records).Error; err != nil {
		return nil, err
	}
	for _, r := range records {
		b.list(*r.JobID, *r.TransactionID)
	}
	var exports []int64
	if err := scope().Model(&model.IngestionJob{}).Where("source = 'csv'").Pluck("id", &exports).Error; err != nil {
		return nil, err
	}
	for _, id := range exports {
		b.exports[id] = true
	}
	b.plainRows = true
	for _, t := range b.rows {
		if t.DeletedAt.Valid || (t.Kind == model.KindAdjustment && t.Source == "system") {
			b.plainRows = false
			break
		}
		b.beforeSum = b.beforeSum.Add(t.Amount)
	}
	return b, nil
}

func (b *balanceBook) list(job, entry int64) {
	if b.listed[job] == nil {
		b.listed[job] = map[int64]bool{}
	}
	b.listed[job][entry] = true
}

// statements picks one closing balance per day: what the owner confirmed, else
// a statement before an export, else the file that shows more, else the newer.
func (b *balanceBook) statements() map[string]model.AccountBalanceObservation {
	rank := func(o model.AccountBalanceObservation) []int {
		var job int64
		if o.ImportJobID != nil {
			job = *o.ImportJobID
		}
		r := []int{0, 1, len(b.listed[job]), int(o.ID)}
		if o.CardResolution != nil {
			r[0] = 1
		}
		if b.exports[job] {
			r[1] = 0
		}
		return r
	}
	out := map[string]model.AccountBalanceObservation{}
	for _, o := range b.reports {
		if !statementClosing(o) {
			continue
		}
		if held, ok := out[dayOf(o.AsOf)]; !ok || slices.Compare(rank(o), rank(held)) > 0 {
			out[dayOf(o.AsOf)] = o
		}
	}
	return out
}

type checkpoint struct {
	report   int64
	day      string
	quantity decimal.Decimal
	excluded []int64
	job      int64
	opening  bool
}

func (b *balanceBook) checkpoints() []checkpoint {
	var out []checkpoint
	for day, o := range b.statements() {
		c := checkpoint{report: o.ID, day: day, quantity: o.ObservedQuantity}
		if o.CardResolution != nil {
			c.excluded = o.CardResolution.Excluded
		}
		if o.ImportJobID != nil {
			c.job = *o.ImportJobID
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b checkpoint) int { return cmp.Compare(a.day, b.day) })
	// A file can also print the balance before its period. Each printed opening
	// speaks for the close of the day before its period starts.
	var opens []checkpoint
	seen := map[string]bool{}
	for _, o := range b.reports {
		if !statementOpening(o) {
			continue
		}
		day := dayOf(o.AsOf.AddDate(0, 0, -1))
		key := day + "|" + o.ObservedQuantity.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		opens = append(opens, checkpoint{report: o.ID, day: day, quantity: o.ObservedQuantity, opening: true})
	}
	slices.SortFunc(opens, func(a, b checkpoint) int {
		if c := cmp.Compare(a.day, b.day); c != 0 {
			return c
		}
		return cmp.Compare(a.report, b.report)
	})
	if len(opens) > 0 {
		merged := make([]checkpoint, 0, len(out)+len(opens))
		i, j := 0, 0
		for i < len(out) && j < len(opens) {
			if out[i].day <= opens[j].day {
				merged = append(merged, out[i])
				i++
			} else {
				merged = append(merged, opens[j])
				j++
			}
		}
		merged = append(merged, out[i:]...)
		merged = append(merged, opens[j:]...)
		out = merged
	}
	if b.anchor == nil {
		return out
	}
	a := checkpoint{report: b.anchor.ObservationID, day: dayOf(b.anchor.Day), quantity: b.anchor.Quantity}
	switch {
	case len(out) == 0 || a.day < out[0].day:
		return slices.Insert(out, 0, a)
	case a.day <= out[len(out)-1].day:
		return out
	case statementStatus(b.account) != "" && out[len(out)-1].day >= dayOf(b.anchor.Starts):
		// A linked card's live figure proves nothing (ADR 0028), and the bank
		// reported every entry since this statement.
		return out
	}
	return append(out, a)
}

type balanceEntry struct {
	report int64
	day    time.Time
	amount decimal.Decimal
}

// balancePlan is what the statements ask the ledger to hold.
type balancePlan struct {
	opening       balanceEntry
	adjustments   []balanceEntry
	pinnedOpening bool
}

// confirmedOpening reports whether the owner wrote or changed the opening.
// Only a statement that prints its own opening may change it.
func confirmedOpening(o *model.Transaction) bool {
	return o != nil && (o.Source != "system" || o.AcknowledgedAt != nil || o.ImportJobID != nil)
}

// written reports whether settling wrote this adjustment. The others are the
// owner's: each was confirmed.
func (b *balanceBook) written(t model.Transaction) bool {
	return t.Kind == model.KindAdjustment && t.Source == "system" && t.Description != nil && *t.Description == adjustmentDescription
}

// standing finds the confirmed adjustments that are what the plan asks for.
// They stay, and settling writes none next to them.
func (b *balanceBook) standing(p *balancePlan) map[int64]balanceEntry {
	out := map[int64]balanceEntry{}
	if p == nil {
		return out
	}
	derived := b.derived()
	for _, e := range p.adjustments {
		for _, t := range b.rows {
			if derived(t) && !b.written(t) && dayOf(t.TransactionDate) == dayOf(e.day) && t.Amount.Equal(e.amount) {
				out[t.ID] = e
				break
			}
		}
	}
	return out
}

// derived reports whether the plan takes the place of an adjustment: one that
// settling wrote, or one the owner confirmed inside a period that a statement
// now closes. The latter is set aside, and counts again when the statement goes.
func (b *balanceBook) derived() func(t model.Transaction) bool {
	points := b.checkpoints()
	return func(t model.Transaction) bool {
		if t.Kind != model.KindAdjustment || t.Source != "system" {
			return false
		}
		day := dayOf(t.TransactionDate)
		return b.written(t) || len(points) > 0 && points[0].day < day && day <= points[len(points)-1].day
	}
}

func (b *balanceBook) opening() *model.Transaction {
	for i := range b.rows {
		if b.rows[i].Kind == model.KindOpeningBalance {
			return &b.rows[i]
		}
	}
	return nil
}

// plan returns nil when no statement speaks about this asset.
func (b *balanceBook) plan() *balancePlan {
	points := b.checkpoints()
	if len(points) == 0 {
		return nil
	}
	derived, opening := b.derived(), b.opening()
	type entry struct {
		id     int64
		day    string
		amount decimal.Decimal
	}
	var entries []entry
	entryDays := map[int64]string{}
	first, _ := time.Parse(time.DateOnly, points[0].day)
	start := first
	if b.anchor != nil && b.anchor.Starts.Before(start) {
		start = b.anchor.Starts
	}
	for i := range b.rows {
		t := &b.rows[i]
		if t.Pending || t == opening || derived(*t) {
			continue
		}
		if t.Kind == model.KindOpeningBalance {
			entries = append(entries, entry{t.ID, "", t.Amount})
			entryDays[t.ID] = ""
			continue
		}
		day := countedOn(*t)
		entries = append(entries, entry{t.ID, day, t.Amount})
		entryDays[t.ID] = day
		if t.TransactionDate.Before(start) {
			start = t.TransactionDate
		}
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return cmp.Compare(a.day, b.day) })

	// What the entries leave open at each statement. An entry just before the
	// close that the statement does not show may belong to the next one, so
	// there are two readings: counted, and still on its way.
	// Between two equal readings, an entry waits only if a file that goes on
	// after the close shows it.
	offsets := make([][2]decimal.Decimal, len(points))
	against := make([][2]int, len(points))
	reach := map[int64]string{}
	for job, listed := range b.listed {
		for id := range listed {
			if day, ok := entryDays[id]; ok {
				reach[job] = max(reach[job], day)
			}
		}
	}
	for _, p := range points {
		if p.job != 0 {
			reach[p.job] = max(reach[p.job], p.day)
		}
	}
	shownLater := func(id int64, day string) bool {
		for job, listed := range b.listed {
			if listed[id] && reach[job] > day {
				return true
			}
		}
		return false
	}
	sum, seen := decimal.Zero, 0
	for k, p := range points {
		for ; seen < len(entries) && entries[seen].day <= p.day; seen++ {
			sum = sum.Add(entries[seen].amount)
		}
		open := p.quantity.Sub(sum)
		listed := b.listed[p.job]
		from := ""
		for _, e := range entries[:seen] {
			if slices.Contains(p.excluded, e.id) {
				open = open.Add(e.amount)
			}
			if from == "" && listed[e.id] {
				from = e.day
			}
		}
		waiting, later := decimal.Zero, 0
		if from != "" {
			closed, _ := time.Parse(time.DateOnly, p.day)
			from = max(from, dayOf(closed.AddDate(0, 0, -transitDays)))
			for i := seen - 1; i >= 0 && entries[i].day >= from; i-- {
				if !listed[entries[i].id] && !slices.Contains(p.excluded, entries[i].id) {
					waiting = waiting.Add(entries[i].amount)
					if !shownLater(entries[i].id, p.day) {
						later = 1
					}
				}
			}
		}
		against[k] = [2]int{1 - later, later}
		offsets[k] = [2]decimal.Decimal{open, open.Add(waiting)}
	}
	// Take the readings that need the fewest adjustments.
	adjustment := len(points) + 1
	cost := make([][2]int, len(points))
	from := make([][2]int, len(points))
	cost[0] = against[0]
	for k := 1; k < len(points); k++ {
		for c := range 2 {
			best := math.MaxInt
			for p := range 2 {
				n := cost[k-1][p] + against[k][c]
				if !offsets[k][c].Equal(offsets[k-1][p]) {
					n += adjustment
				}
				if n < best {
					best, from[k][c] = n, p
				}
			}
			cost[k][c] = best
		}
	}
	last := len(points) - 1
	c := 0
	if cost[last][1] < cost[last][0] {
		c = 1
	}
	chosen := make([]decimal.Decimal, len(points))
	for k := last; k >= 0; k-- {
		chosen[k] = offsets[k][c]
		c = from[k][c]
	}

	out := &balancePlan{}
	var firstGap decimal.Decimal
	o := b.opening()
	switch {
	case points[0].opening:
		// A printed opening fixes the balance before its period. The account
		// opening is what that leaves after the entries before it.
		out.opening = balanceEntry{report: points[0].report, day: start, amount: chosen[0]}
		if b.anchor != nil {
			out.opening.report = b.anchor.ObservationID
		}
		out.pinnedOpening = true
	case confirmedOpening(o) && depositAccountType(b.account.AccountType):
		out.opening = balanceEntry{day: o.TransactionDate, amount: o.Amount}
		if o.CausedByObservationID != nil {
			out.opening.report = *o.CausedByObservationID
		}
		firstGap = chosen[0].Sub(o.Amount)
	default:
		out.opening = balanceEntry{report: points[0].report, day: start, amount: chosen[0]}
		if b.anchor != nil {
			out.opening.report = b.anchor.ObservationID
		}
	}
	if !firstGap.IsZero() {
		day, _ := time.Parse(time.DateOnly, points[0].day)
		out.adjustments = append(out.adjustments, balanceEntry{report: points[0].report, day: day, amount: firstGap})
	}
	for k := 1; k < len(points); k++ {
		if gap := chosen[k].Sub(chosen[k-1]); !gap.IsZero() {
			day, _ := time.Parse(time.DateOnly, points[k].day)
			out.adjustments = append(out.adjustments, balanceEntry{report: points[k].report, day: day, amount: gap})
		}
	}
	return out
}

// note finds what the bank or the owner said the account held, before a
// statement moves the opening that came from it. The report is nil when a
// statement is the first to say anything.
func (b *balanceBook) note() (*model.BalanceAnchor, *model.AccountBalanceObservation) {
	opening := b.opening()
	var first *model.AccountBalanceObservation
	switch {
	case opening == nil:
		if len(b.reports) == 0 || b.reports[0].Source == "statement" {
			return nil, nil
		}
		first = &b.reports[0]
	case opening.CausedByObservationID != nil:
		if i := slices.IndexFunc(b.reports, func(o model.AccountBalanceObservation) bool { return o.ID == *opening.CausedByObservationID }); i >= 0 {
			if first = &b.reports[i]; first.Source == "statement" {
				return nil, nil
			}
		}
	}
	a := &model.BalanceAnchor{UserID: b.account.UserID, AccountID: b.account.ID, AssetID: b.asset}
	if first != nil {
		a.ObservationID = first.ID
		a.Day, _ = time.Parse(time.DateOnly, dayOf(first.AsOf))
	} else {
		// The owner wrote this opening without a report.
		a.Day = opening.TransactionDate.AddDate(0, 0, -1)
	}
	a.Starts = a.Day
	for _, t := range b.rows {
		if t.Pending || t.DeletedAt.Valid || t.Kind != model.KindOpeningBalance && countedOn(t) > dayOf(a.Day) {
			continue
		}
		a.Quantity = a.Quantity.Add(t.Amount)
		if t.TransactionDate.Before(a.Starts) {
			a.Starts = t.TransactionDate
		}
	}
	if opening != nil {
		a.Starts = opening.TransactionDate
	}
	if first == nil {
		first = &model.AccountBalanceObservation{UserID: a.UserID, AccountID: a.AccountID, AssetID: a.AssetID, AsOf: a.Day, ObservedQuantity: a.Quantity, Source: "manual", ReportKind: "opening"}
	}
	return a, first
}

// saveNote stores the note, in place of an older one if replaces names it.
func (b *balanceBook) saveNote(ctx context.Context, db *gorm.DB, replaces ...int64) error {
	a, report := b.note()
	if a == nil {
		return nil
	}
	if a.ObservationID == 0 {
		if err := repository.NewBalanceObservationRepository(db).Insert(ctx, report); err != nil {
			return err
		}
		a.ObservationID = report.ID
	}
	for _, id := range replaces {
		a.ID = id
	}
	if err := db.WithContext(ctx).Save(a).Error; err != nil {
		return fmt.Errorf("note the balance before statements: %w", err)
	}
	b.anchor = a
	return nil
}

// write brings the ledger to the plan. It touches only what differs.
func (b *balanceBook) write(ctx context.Context, db *gorm.DB, p *balancePlan) error {
	db = db.WithContext(ctx)
	put := func(t *model.Transaction, e balanceEntry) error {
		if t.Amount.Equal(e.amount) && dayOf(t.TransactionDate) == dayOf(e.day) {
			return nil
		}
		updates := map[string]any{"amount": e.amount, "transaction_date": e.day}
		if !t.Amount.Equal(e.amount) {
			// A cost filled for the old quantity no longer describes this batch.
			updates["total_cost"] = nil
		}
		return db.Model(&model.Transaction{}).Where("id = ? AND user_id = ?", t.ID, t.UserID).
			Updates(updates).Error
	}
	add := func(e balanceEntry, kind, description string) error {
		t := model.Transaction{
			UserID: b.account.UserID, AccountID: b.account.ID, AssetID: b.asset, Source: "system", Kind: kind,
			Amount: e.amount, TransactionDate: e.day, Description: &description,
		}
		if e.report != 0 {
			t.CausedByObservationID = &e.report
		}
		if kind == model.KindAdjustment {
			t.AcknowledgedAt = new(time.Now().UTC())
		}
		return repository.NewTransactionRepository(db).Create(ctx, &t)
	}
	drop := func(t *model.Transaction) error {
		return db.Unscoped().Where("id = ? AND user_id = ?", t.ID, t.UserID).Delete(&model.Transaction{}).Error
	}
	var err error
	switch o := b.opening(); {
	case o == nil && !p.opening.amount.IsZero():
		err = add(p.opening, model.KindOpeningBalance, "Opening balance")
	case o != nil && p.opening.amount.IsZero() && b.anchor == nil:
		err = drop(o)
	case o != nil:
		err = put(o, p.opening)
		if err == nil && p.pinnedOpening {
			var cause any
			if p.opening.report != 0 {
				cause = p.opening.report
			}
			err = db.Model(&model.Transaction{}).Where("id = ? AND user_id = ?", o.ID, o.UserID).
				Updates(map[string]any{"caused_by_observation_id": cause, "acknowledged_at": nil, "acknowledged_note": nil}).Error
		}
	}
	if err != nil {
		return fmt.Errorf("settle opening: %w", err)
	}
	wanted := map[int64]balanceEntry{}
	for _, e := range p.adjustments {
		wanted[e.report] = e
	}
	for _, e := range b.standing(p) {
		delete(wanted, e.report)
	}
	for i := range b.rows {
		t := &b.rows[i]
		if !b.written(*t) {
			continue
		}
		var cause int64
		if t.CausedByObservationID != nil {
			cause = *t.CausedByObservationID
		}
		if e, ok := wanted[cause]; ok {
			delete(wanted, e.report)
			err = put(t, e)
		} else {
			err = drop(t)
		}
		if err != nil {
			return fmt.Errorf("settle adjustment: %w", err)
		}
	}
	for _, e := range p.adjustments {
		if _, missing := wanted[e.report]; missing {
			if err := add(e, model.KindAdjustment, adjustmentDescription); err != nil {
				return fmt.Errorf("settle adjustment: %w", err)
			}
		}
	}
	return nil
}

// setAside takes the adjustments out of the ledger that the plan replaces and
// the owner confirmed, and brings back those it no longer replaces.
func (b *balanceBook) setAside(ctx context.Context, db *gorm.DB, p *balancePlan) error {
	derived, standing := b.derived(), b.standing(p)
	for i := range b.rows {
		t := &b.rows[i]
		_, stands := standing[t.ID]
		aside := derived(*t) && !b.written(*t) && !stands
		if t.DeletedAt.Valid == aside {
			continue
		}
		change := map[string]any{"deleted_at": nil, "deleted_by": nil}
		if aside {
			change = map[string]any{"deleted_at": time.Now().UTC(), "deleted_by": model.DeletedByStatement}
		}
		if err := db.WithContext(ctx).Unscoped().Model(&model.Transaction{}).Where("id = ? AND user_id = ?", t.ID, t.UserID).Updates(change).Error; err != nil {
			return fmt.Errorf("set aside adjustment: %w", err)
		}
	}
	return nil
}

// RefreshBalance brings the opening and the adjustments in line with the
// statements, then the position in line with the ledger (ADR-0017: a position
// is the sum of its entries). Every write to a ledger ends here.
func RefreshBalance(ctx context.Context, tx *gorm.DB, uid, aid, asset int64) error {
	settled, err := Settled(ctx, tx, uid, aid, asset)
	if err != nil {
		return err
	}
	if settled {
		b, err := openBalanceBook(ctx, tx, uid, aid, asset)
		if err != nil {
			return err
		}
		p := b.plan()
		if p != nil {
			if err := b.write(ctx, tx, p); err != nil {
				return err
			}
		}
		if err := b.setAside(ctx, tx, p); err != nil {
			return err
		}
	}
	quantity, err := repository.NewTransactionRepository(tx).FoldQuantity(ctx, uid, aid, asset)
	if err != nil {
		return fmt.Errorf("fold position: %w", err)
	}
	if err := repository.NewPositionRepository(tx).Upsert(ctx, &model.Position{UserID: uid, AccountID: aid, AssetID: asset, Quantity: quantity}); err != nil {
		return fmt.Errorf("refresh position: %w", err)
	}
	return nil
}

// Settled reports whether statements decide this balance. An investment
// account is worth its holdings, so they never do there.
func Settled(ctx context.Context, tx *gorm.DB, uid, aid, asset int64) (bool, error) {
	var settled bool
	err := tx.WithContext(ctx).Raw(`SELECT EXISTS (SELECT FROM accounts a WHERE a.id = @account AND a.user_id = @owner AND a.account_type NOT IN ('investment', 'crypto', 'fixed_asset') AND (
		EXISTS (SELECT FROM account_balance_observations o WHERE o.user_id = a.user_id AND o.account_id = a.id AND o.asset_id = @asset AND o.source = 'statement')
		OR EXISTS (SELECT FROM balance_anchors n WHERE n.user_id = a.user_id AND n.account_id = a.id AND n.asset_id = @asset)
		OR EXISTS (SELECT FROM transactions t WHERE t.user_id = a.user_id AND t.account_id = a.id AND t.asset_id = @asset AND t.deleted_by = @aside)))`,
		map[string]any{"owner": uid, "account": aid, "asset": asset, "aside": model.DeletedByStatement}).Scan(&settled).Error
	return settled, err
}

func openBalanceBook(ctx context.Context, tx *gorm.DB, uid, aid, asset int64) (*balanceBook, error) {
	account, err := repository.NewAccountRepository(tx).GetWithHidden(ctx, uid, aid)
	if err != nil {
		return nil, err
	}
	return readBalanceBook(ctx, tx, account, asset)
}

// NoteBalance keeps the balance a cash account has before a file arrives.
func NoteBalance(ctx context.Context, tx *gorm.DB, uid, aid, asset int64) error {
	b, err := openBalanceBook(ctx, tx, uid, aid, asset)
	if err != nil || b.anchor != nil {
		return err
	}
	return b.saveNote(ctx, tx)
}

// renoteBalance keeps an opening that the owner wrote over the noted balance.
func renoteBalance(ctx context.Context, tx *gorm.DB, uid, aid, asset int64) error {
	b, err := openBalanceBook(ctx, tx, uid, aid, asset)
	if err != nil || b.anchor == nil {
		return err
	}
	old := b.anchor
	b.anchor = nil
	if a, _ := b.note(); a == nil {
		return tx.WithContext(ctx).Delete(old).Error
	}
	return b.saveNote(ctx, tx, old.ID)
}

// dropEntries removes what only these reports called for. An adjustment that
// the owner confirmed stays in the history as a deleted entry.
func dropEntries(ctx context.Context, tx *gorm.DB, uid int64, reports []int64, by string) error {
	caused := func() *gorm.DB {
		return tx.WithContext(ctx).Unscoped().Where("user_id = ? AND caused_by_observation_id IN ? AND source = 'system'", uid, reports)
	}
	if err := caused().Where("kind <> ? OR description = ?", model.KindAdjustment, adjustmentDescription).Delete(&model.Transaction{}).Error; err != nil {
		return err
	}
	return caused().Model(&model.Transaction{}).Updates(map[string]any{"deleted_at": time.Now().UTC(), "deleted_by": by}).Error
}

// RemoveReport deletes a balance report and what followed from it alone.
func RemoveReport(ctx context.Context, tx *gorm.DB, uid int64, o model.AccountBalanceObservation) error {
	settled, err := Settled(ctx, tx, uid, o.AccountID, o.AssetID)
	if err != nil {
		return err
	}
	if settled && o.Source == "statement" {
		if err := dropEntries(ctx, tx, uid, []int64{o.ID}, model.DeletedByUser); err != nil {
			return err
		}
	}
	if err := tx.WithContext(ctx).Delete(&o).Error; err != nil {
		return err
	}
	if !settled {
		return nil
	}
	return RefreshBalance(ctx, tx, uid, o.AccountID, o.AssetID)
}

// SettleStatements settles every cash account that has a statement. It runs at
// start, for statements that an earlier version recorded, and changes nothing
// the second time.
func SettleStatements(ctx context.Context, db *gorm.DB) error {
	var stated []struct{ UserID, AccountID, AssetID int64 }
	if err := db.WithContext(ctx).Raw(`SELECT DISTINCT o.user_id, o.account_id, o.asset_id
		FROM account_balance_observations o JOIN accounts a ON a.id = o.account_id AND a.deleted_at IS NULL
		WHERE o.source = 'statement' AND a.account_type NOT IN ('investment', 'crypto', 'fixed_asset') ORDER BY 1, 2, 3`).Scan(&stated).Error; err != nil {
		return err
	}
	for _, k := range stated {
		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := repository.LockLedger(ctx, tx, k.UserID); err != nil {
				return err
			}
			if err := NoteBalance(ctx, tx, k.UserID, k.AccountID, k.AssetID); err != nil {
				return err
			}
			return RefreshBalance(ctx, tx, k.UserID, k.AccountID, k.AssetID)
		}); err != nil {
			return fmt.Errorf("settle account %d: %w", k.AccountID, err)
		}
	}
	return nil
}
