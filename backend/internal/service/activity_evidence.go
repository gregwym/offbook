package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

type ImportReview struct {
	Preview bool   `json:"preview"`
	Version string `json:"version"`
	// Zero means defer. A negative value explicitly declares another occurrence.
	Matches     map[int]int64 `json:"matches,omitempty"`
	Excluded    []int         `json:"not_covered,omitempty"`
	Related     []int64       `json:"related,omitempty"`
	Independent []int64       `json:"independent,omitempty"`
	Derive      bool          `json:"derive,omitempty"`
	Complete    bool          `json:"complete,omitempty"`
	// AbsentSold says a holdings export is the whole account, so a holding it
	// leaves out is reported as zero.
	AbsentSold bool `json:"absent_sold,omitempty"`
	// LeaveOut are the entries that a card statement does not list and that
	// should stop counting. Without it the suggestion of the preview applies.
	LeaveOut []int64 `json:"leave_out,omitzero"`
	// Symbols maps a symbol or stock name printed on a statement to the
	// symbol the owner confirmed in the preview.
	Symbols map[string]string `json:"symbols,omitempty"`
}

func (s TransactionService) Reviewing(r ImportReview) *TransactionService {
	s.review = r
	return &s
}

// ActivityEvidence is a source record as the ledger reads it: which entry it
// belongs to, and which ones it could belong to.
type ActivityEvidence struct {
	model.SourceRecord `gorm:"embedded"`
	Original           ingestion.ParsedRow `json:"original" gorm:"serializer:json"`
	Candidates         []Candidate         `json:"candidates,omitempty" gorm:"-"`
	Version            string              `json:"version,omitempty" gorm:"-"`
}

type Candidate struct {
	ID          int64   `json:"id"`
	Source      string  `json:"source"`
	Description *string `json:"description"`
	Pending     bool    `json:"pending"`
	// Day and Total are set when the entry was found by the shares of a whole
	// day, and Entries when those are several.
	Day     string           `json:"day,omitempty"`
	Total   *decimal.Decimal `json:"total,omitempty"`
	Entries []int64          `json:"entries,omitempty"`
}

func checksum(v ...any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (e ActivityEvidence) compatible(r model.Transaction) bool {
	day := e.BookedDate
	return r.AssetID == e.AssetID && (r.Kind == model.KindFlow || r.Kind == model.KindTradeLeg) && r.Amount.Equal(e.Amount) &&
		(r.TransactionDate.Format(time.DateOnly) == day || r.PostedDate != nil && r.PostedDate.Format(time.DateOnly) == day)
}

func (e ActivityEvidence) candidates(rows []model.Transaction) []Candidate {
	var out []Candidate
	for _, r := range rows {
		if !e.compatible(r) || (e.Source == "plaid" && r.Source == "plaid") {
			continue
		}
		out = append(out, Candidate{ID: r.ID, Source: r.Source, Description: r.Description, Pending: r.Pending})
	}
	return out
}

func descriptionTokens(description string) map[string]struct{} {
	out := map[string]struct{}{}
	var token []rune
	flush := func() {
		if len(token) >= 3 {
			out[string(token)] = struct{}{}
		}
		token = token[:0]
	}
	for _, r := range strings.ToLower(description) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			token = append(token, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// likeness compares two descriptions: 2 for the same text, up to 1 for shared
// words and 0 for none.
func likeness(a, b string) float64 {
	if strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) {
		return 2
	}
	left, right := descriptionTokens(a), descriptionTokens(b)
	shared := 0
	for word := range right {
		if _, ok := left[word]; ok {
			shared++
		}
	}
	if shared == 0 {
		return 0
	}
	return 2 * float64(shared) / float64(len(left)+len(right))
}

// pairByName gives each description at most one of its candidates, and each
// candidate to one description. The closest names go first, whatever their
// order. What is left still pairs up, oldest first, because sources word one
// purchase differently. An id is 0 where nothing is left.
func pairByName(descriptions []string, candidates [][]Candidate) []int64 {
	type pair struct {
		line  int
		id    int64
		score float64
	}
	var pairs []pair
	for i, list := range candidates {
		for _, c := range list {
			pairs = append(pairs, pair{i, c.ID, likeness(descriptions[i], value(c.Description))})
		}
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.line, b.line), cmp.Compare(a.id, b.id))
	})
	out := make([]int64, len(descriptions))
	taken := map[int64]bool{}
	for _, p := range pairs {
		if out[p.line] == 0 && !taken[p.id] {
			out[p.line], taken[p.id] = p.id, true
		}
	}
	return out
}

func referenceDigest(uid, aid int64, row ingestion.ParsedRow) *string {
	if row.Reference == "" || row.Report() {
		return nil
	}
	return new(checksum(uid, aid, row.Reference))
}

func lockBook(db *gorm.DB, uid int64) error {
	if db == nil {
		return nil
	}
	return repository.LockLedger(db.Statement.Context, db, uid)
}

type accountBook struct {
	Rows []model.Transaction
	// Aside are entries that a statement left out.
	Aside     []model.Transaction
	Links     []ActivityEvidence
	Reports   []model.AccountBalanceObservation
	Receipts  []ImportReceipt
	Decisions []*model.CardResolution
	Protected map[int64]bool
	// Stocks are the assets here that are shares of a company.
	Stocks map[int64]bool `json:"-"`
}

func readBook(ctx context.Context, db *gorm.DB, uid, aid int64, lock bool) (accountBook, error) {
	b := accountBook{Protected: map[int64]bool{}, Stocks: map[int64]bool{}}
	if db == nil {
		return b, nil
	}
	db = db.WithContext(ctx)
	scope := func() *gorm.DB { return db.Where("user_id=? AND account_id=?", uid, aid) }
	q := scope()
	if lock {
		if err := lockBook(db, uid); err != nil {
			return b, err
		}
		if err := db.Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).Where("user_id=? AND id=?", uid, aid).First(&model.Account{}).Error; err != nil {
			return b, err
		}
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Order("id").Find(&b.Rows).Error; err != nil {
		return b, err
	}
	if err := scope().Unscoped().Where("deleted_by = ? AND kind = ?", model.DeletedByStatement, model.KindFlow).Order("id").Find(&b.Aside).Error; err != nil {
		return b, err
	}
	if err := scope().Order("as_of,id").Find(&b.Reports).Error; err != nil {
		return b, err
	}
	// When a record was seen changes on every sync. It must not make a preview
	// out of date.
	if err := scope().Omit("first_seen_at", "last_seen_at", "replay_seen_at").Where("current").Order("id").Find(&b.Links).Error; err != nil {
		return b, err
	}
	var jobs []model.IngestionJob
	if err := scope().Select("id,reconciliation,undone_at").Where("reconciliation IS NOT NULL").Order("id").Find(&jobs).Error; err != nil {
		return b, err
	}
	for _, j := range jobs {
		var receipt ImportReceipt
		if err := json.Unmarshal(j.Reconciliation, &receipt); err != nil {
			return b, err
		}
		receipt.JobID = j.ID
		receipt.Undone = j.UndoneAt != nil
		b.Receipts = append(b.Receipts, receipt)
	}
	var protected []int64
	if err := db.Raw(`SELECT DISTINCT t.asset_id FROM transactions t WHERE t.user_id=? AND t.account_id=?
 AND t.kind='opening_balance' AND t.acknowledged_at IS NOT NULL`, uid, aid).Scan(&protected).Error; err != nil {
		return b, err
	}
	for _, id := range protected {
		b.Protected[id] = true
	}
	var stocks []int64
	if err := db.Raw(`SELECT id FROM assets WHERE kind=? AND id IN (SELECT asset_id FROM transactions WHERE user_id=? AND account_id=?)`, model.AssetKindEquity, uid, aid).Scan(&stocks).Error; err != nil {
		return b, err
	}
	for _, id := range stocks {
		b.Stocks[id] = true
	}
	for _, o := range b.Reports {
		b.Decisions = append(b.Decisions, o.CardResolution)
		if o.CardResolution != nil && o.CardResolution.Action == "opening" {
			b.Protected[o.AssetID] = true
		}
	}
	for _, r := range b.Receipts {
		if !r.Undone {
			for _, v := range r.Changes {
				if v.Proof != "" {
					b.Protected[v.AssetID] = true
				}
			}
		}
	}
	return b, nil
}

func (b accountBook) row(id int64) *model.Transaction {
	i, ok := slices.BinarySearchFunc(b.Rows, id, func(t model.Transaction, id int64) int { return int(t.ID - id) })
	if !ok {
		return nil
	}
	return &b.Rows[i]
}

func (b accountBook) link(source, key string) *ActivityEvidence {
	for i := range b.Links {
		e := &b.Links[i]
		if e.Source == source && e.SourceKey == key {
			return e
		}
	}
	return nil
}

// Check a printed transaction ID before looking for similar amounts.
// Zero with known=true means the identity is already under review.
func (b accountBook) reference(uid, aid int64, ref string) (int64, bool) {
	if ref == "" {
		return 0, false
	}
	var id int64
	known := false
	digest := checksum(uid, aid, ref)
	for _, e := range b.Links {
		switch {
		case e.Source == model.SourcePlaid && e.SourceKey == ref && e.Outcome == model.SourceBooked:
			if e.TransactionID == nil || b.row(*e.TransactionID) == nil {
				continue // deleted
			}
		case e.ReferenceDigest == nil || *e.ReferenceDigest != digest:
			continue
		}
		// An unlinked document can block a new posting, but has no
		// posting of its own to contradict a known ledger identity.
		known = true
		if e.TransactionID == nil {
			continue
		}
		if id != 0 && *e.TransactionID != id {
			return 0, true
		}
		id = *e.TransactionID
	}
	return id, known
}

// Arrival is a provider record of the same day and amount that the same sync
// still has to book.
type Arrival struct {
	ID          string
	PendingID   string
	Description string
}

// unbooked drops the arrivals that already have an entry or a link. They do
// not look for one again.
func unbooked(db *gorm.DB, uid, aid int64, arrivals []Arrival) ([]Arrival, error) {
	if len(arrivals) == 0 {
		return nil, nil
	}
	var ids, known []string
	for _, a := range arrivals {
		ids = append(ids, a.ID, a.PendingID)
	}
	if err := db.Model(&model.SourceRecord{}).
		Where("user_id = ? AND account_id = ? AND source = 'plaid' AND current AND source_key IN ?", uid, aid, ids).
		Pluck("source_key", &known).Error; err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(arrivals), func(a Arrival) bool {
		return slices.Contains(known, a.ID) || a.PendingID != "" && slices.Contains(known, a.PendingID)
	}), nil
}

func arrivalRow(rec *model.SourceRecord, row, cash *model.Transaction) ingestion.ParsedRow {
	input := ingestion.ParsedRow{Reference: rec.SourceKey, Date: row.TransactionDate, Amount: row.Amount, Description: value(row.Description), Confidence: 1}
	if cash != nil {
		input.Cash = &cash.Amount
	}
	return input
}

// hold keeps an arrival as a record that is not booked. entry is the one it
// stands behind.
func (a ShareArrival) hold(input ingestion.ParsedRow, outcome, reason string, entry *model.Transaction) {
	rec, row := a.Record, a.Entry
	if row.Pending {
		outcome, reason = model.SourceReview, model.SourcePending
	}
	rec.Current, rec.Outcome, rec.Reason = true, outcome, reason
	rec.AssetID, rec.Amount, rec.ReferenceDigest = row.AssetID, row.Amount, referenceDigest(row.UserID, row.AccountID, input)
	if entry != nil {
		rec.TransactionID = &entry.ID
		if entry.Kind == model.KindTradeLeg {
			rec.CashTransactionID = entry.TransferPairID
		}
	}
}

// ReviewProviderActivity looks for an entry of a file that a new bank record
// is about. It fills in what becomes of rec and returns the record in
// Offbook's terms, or nil when the record is an entry of its own. An entry
// whose name is closer to one of the waiting arrivals is left for it.
func ReviewProviderActivity(ctx context.Context, tx *gorm.DB, rec *model.SourceRecord, row, cash *model.Transaction, waiting []Arrival) (*ingestion.ParsedRow, error) {
	uid, aid := row.UserID, row.AccountID
	input := arrivalRow(rec, row, cash)
	e := ActivityEvidence{SourceRecord: model.SourceRecord{Source: model.SourcePlaid, BookedDate: row.TransactionDate.Format(time.DateOnly), AssetID: row.AssetID, Amount: row.Amount}}
	held := func(outcome, reason string, entry *model.Transaction) (*ingestion.ParsedRow, error) {
		ShareArrival{rec, row}.hold(input, outcome, reason, entry)
		return &input, nil
	}
	q := tx.WithContext(ctx)
	var b accountBook
	if err := q.Where("user_id=? AND account_id=? AND current AND ((source='plaid' AND source_key=?) OR reference_digest=?)", uid, aid, rec.SourceKey, checksum(uid, aid, rec.SourceKey)).Find(&b.Links).Error; err != nil {
		return nil, err
	}
	if prior := b.link(e.Source, rec.SourceKey); prior != nil {
		var linked *model.Transaction
		if prior.TransactionID != nil {
			var entries []model.Transaction
			if err := q.Where("user_id=? AND id=?", uid, *prior.TransactionID).Find(&entries).Error; err != nil {
				return nil, err
			}
			if len(entries) > 0 {
				linked = &entries[0]
			}
		}
		switch {
		case prior.AssetID == row.AssetID && (prior.Reason == model.SourcePending) == row.Pending && checksum(prior.Original) == checksum(input):
			return held(prior.Outcome, prior.Reason, linked)
		case prior.Reason == model.SourceTotal && linked != nil && prior.AssetID == row.AssetID && prior.Amount.Equal(row.Amount) && prior.BookedDate == e.BookedDate:
			return held(model.SourceLinked, model.SourceTotal, linked)
		case cash == nil && linked != nil && e.compatible(*linked):
			return held(model.SourceLinked, "", linked)
		}
		return held(model.SourceReview, model.SourceConflict, linked)
	}
	if len(b.Links) > 0 {
		// Compare the exact reference, including the cash leg, before
		// considering similar postings.
		id, _ := b.reference(uid, aid, rec.SourceKey)
		if err := q.Where("user_id=? AND account_id=? AND (id=? OR transfer_pair_id=?)", uid, aid, id, id).Order("id").Find(&b.Rows).Error; err != nil {
			return nil, err
		}
		t := b.row(id)
		if t == nil || t.Pending || !e.compatible(*t) || !sameTrade(b, t, input.Cash) {
			return held(model.SourceReview, model.SourceConflict, nil)
		}
		return held(model.SourceLinked, "", t)
	}
	// An entry this connection already reported is another purchase.
	claimed := q.Model(&model.SourceRecord{}).Select("transaction_id").
		Where("user_id=? AND account_id=? AND source='plaid' AND current AND transaction_id IS NOT NULL AND plaid_item_id=?", uid, aid, rec.PlaidItemID)
	var candidates []model.Transaction
	if err := q.Where("user_id=? AND account_id=? AND asset_id=? AND source<>'plaid' AND amount=? AND (transaction_date=? OR posted_date=?) AND id NOT IN (?)", uid, aid, row.AssetID, row.Amount, row.TransactionDate, row.TransactionDate, claimed).
		Order("id").Find(&candidates).Error; err != nil {
		return nil, err
	}
	if row.Pending || cash != nil {
		if len(e.candidates(candidates)) == 0 {
			return nil, nil
		}
		return held(model.SourceReview, model.SourceOverlap, nil)
	}
	candidates = slices.DeleteFunc(candidates, func(c model.Transaction) bool {
		return c.Pending || !e.compatible(c) || !sameTrade(b, &c, nil)
	})
	// One that a total of this connection already stands for is claimed too.
	if len(candidates) > 0 {
		var totals int64
		if err := q.Model(&model.SourceRecord{}).Where("user_id=? AND account_id=? AND source='plaid' AND current AND reason=? AND asset_id=?", uid, aid, model.SourceTotal, row.AssetID).Count(&totals).Error; err != nil {
			return nil, err
		}
		if totals > 0 {
			book, err := readBook(ctx, tx, uid, aid, false)
			if err != nil {
				return nil, err
			}
			counted := book.bankTotals(rec.PlaidItemID)
			candidates = slices.DeleteFunc(candidates, func(c model.Transaction) bool { return counted[c.ID] })
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	waiting, err := unbooked(q, uid, aid, waiting)
	if err != nil {
		return nil, err
	}
	names, lists := []string{input.Description}, [][]Candidate{e.candidates(candidates)}
	for _, a := range waiting {
		names, lists = append(names, a.Description), append(lists, lists[0])
	}
	id := pairByName(names, lists)[0]
	for i := range candidates {
		if candidates[i].ID == id {
			return held(model.SourceLinked, "", &candidates[i])
		}
	}
	return nil, nil
}

// HasSupportingEvidence reports whether a file also shows an entry. Then a
// bank that takes it back or changes it does not decide alone.
func HasSupportingEvidence(tx *gorm.DB, uid, id int64) (bool, error) {
	var n int64
	err := tx.Model(&model.SourceRecord{}).Where("user_id=? AND transaction_id=? AND source<>'plaid' AND current", uid, id).Count(&n).Error
	if err != nil || n > 0 {
		return n > 0, err
	}
	// A line can be the total of several entries and name only one of them.
	var accounts []int64
	if err := tx.Model(&model.SourceRecord{}).Where("user_id=? AND source<>'plaid' AND current AND reason=? AND account_id=(SELECT account_id FROM transactions WHERE id=?)", uid, model.SourceTotal, id).
		Limit(1).Pluck("account_id", &accounts).Error; err != nil || len(accounts) == 0 {
		return false, err
	}
	b, err := readBook(tx.Statement.Context, tx, uid, accounts[0], false)
	if err != nil {
		return false, err
	}
	return b.fileTotals()[id], nil
}

// WithdrawProviderEvidence drops what a bank record that is gone matched, or
// waited for.
func WithdrawProviderEvidence(tx *gorm.DB, uid int64, accounts []int64, providerID string) error {
	return tx.Model(&model.SourceRecord{}).
		Where("user_id=? AND account_id IN ? AND source='plaid' AND source_key=? AND current AND outcome IN ('linked','pending_review')", uid, accounts, providerID).
		Update("current", false).Error
}

func (s *TransactionService) Evidence(ctx context.Context, uid, aid int64) ([]ActivityEvidence, error) {
	if _, err := s.fetchOwnedAccount(ctx, uid, aid); err != nil {
		return nil, err
	}
	b, err := readBook(ctx, s.db, uid, aid, false)
	if err != nil {
		return nil, err
	}
	version := checksum(b.Rows)
	out := make([]ActivityEvidence, 0, len(b.Links))
	for _, e := range b.Links {
		if e.Source == model.SourcePlaid && e.Outcome != model.SourceLinked && e.Outcome != model.SourceReview {
			continue // booked, nothing to decide
		}
		e.describe(b, version)
		out = append(out, e)
	}
	return out, nil
}

// describe adds the entries this record could belong to, and the version a
// later choice has to match.
func (e *ActivityEvidence) describe(b accountBook, version string) {
	if e.Outcome == model.SourceLinked || e.Outcome == model.SourceReview && e.Reason != model.SourcePending {
		e.Candidates = e.candidates(b.Rows)
		_, totals := b.waitingTotal(*e)
		e.Candidates = append(e.Candidates, totals...)
		// A card statement can give another day than the entry it belongs to,
		// and a total another amount.
		if e.TransactionID != nil && !slices.ContainsFunc(e.Candidates, func(c Candidate) bool { return c.ID == *e.TransactionID }) {
			if t := b.row(*e.TransactionID); t != nil && (e.JobID != nil || e.Reason == model.SourceTotal) {
				e.Candidates = append(e.Candidates, Candidate{ID: t.ID, Source: t.Source, Description: t.Description, Pending: t.Pending})
			}
		}
	}
	e.Version = checksum(e.ID, e.Digest, e.TransactionID, e.Outcome, e.Reason, e.Candidates, version)
}

// decidable: the owner can say which entry this record belongs to.
func (e *ActivityEvidence) decidable() bool {
	return e.Outcome == model.SourceLinked || e.Outcome == model.SourceReview && e.Reason == model.SourceOverlap
}

type EvidenceChoice struct {
	ID      int64  `json:"id"`
	Match   int64  `json:"match"`
	Version string `json:"version"`
}

func (s *TransactionService) ChooseEvidence(ctx context.Context, uid, aid int64, in EvidenceChoice) error {
	return s.inTx(ctx, func(ts *TransactionService) error {
		a, err := ts.fetchOwnedAccount(ctx, uid, aid)
		if err != nil {
			return err
		}
		b, err := readBook(ctx, ts.db, uid, aid, true)
		if err != nil {
			return err
		}
		for _, e := range b.Links {
			if e.ID != in.ID {
				continue
			}
			e.describe(b, checksum(b.Rows))
			if in.Version != e.Version || !e.decidable() || in.Match == 0 {
				return ErrDifferenceChanged
			}
			records := []int64{e.ID}
			// What adds up to a total is decided together.
			together := map[int64]bool{}
			if i := slices.IndexFunc(e.Candidates, func(c Candidate) bool { return c.Total != nil && (in.Match < 0 || c.ID == in.Match) }); i >= 0 {
				together, _ = b.waitingTotal(e)
			}
			if in.Match > 0 {
				match := b.row(in.Match)
				if !sameTrade(b, match, e.Original.Cash) || !slices.ContainsFunc(e.Candidates, func(c Candidate) bool { return c.ID == in.Match && !c.Pending }) {
					return ErrDifferenceChanged
				}
				for _, x := range b.Links {
					if together[x.ID] && x.ID != e.ID {
						records = append(records, x.ID)
						continue
					}
					if x.ID != e.ID && x.TransactionID != nil && *x.TransactionID == in.Match && x.Source == e.Source && (x.JobID == nil || (e.JobID != nil && *x.JobID == *e.JobID)) {
						return ErrDifferenceChanged
					}
				}
				e.TransactionID, e.CashTransactionID = &in.Match, nil
				if match.Kind == model.KindTradeLeg {
					e.CashTransactionID = match.TransferPairID
				}
				e.Outcome, e.Reason = model.SourceLinked, ""
				if len(together) > 0 {
					e.Reason = model.SourceTotal
				}
				if err := ts.db.Model(&model.SourceRecord{}).Where("id IN ?", records).Updates(map[string]any{
					"transaction_id": e.TransactionID, "cash_transaction_id": e.CashTransactionID, "outcome": e.Outcome, "reason": e.Reason,
				}).Error; err != nil {
					return err
				}
			} else {
				if e.TransactionID != nil || in.Match != -1 {
					return ErrDifferenceChanged
				}
				for _, x := range b.Links {
					if together[x.ID] && x.ID != e.ID {
						if err := ts.recordSeparately(ctx, a, b, &x); err != nil {
							return err
						}
					}
				}
				if err := ts.recordSeparately(ctx, a, b, &e); err != nil {
					return err
				}
			}
			// A statement now shows another entry.
			if _, err := settleAside(ctx, ts.db, uid, aid, b.Receipts); err != nil {
				return err
			}
			return ts.refreshPosition(ctx, uid, aid, e.AssetID)
		}
		return ErrDifferenceChanged
	})
}

// recordSeparately books a waiting record as an entry of its own.
func (ts *TransactionService) recordSeparately(ctx context.Context, a *model.Account, b accountBook, e *ActivityEvidence) error {
	uid, aid := a.UserID, a.ID
	assets := []int64{e.AssetID}
	if e.Original.Cash != nil {
		assets = append(assets, a.PrimaryQuoteAssetID)
	}
	settled := !model.IsPortfolioAccountType(a.AccountType)
	for _, asset := range assets {
		if settled {
			if err := NoteBalance(ctx, ts.db, uid, aid, asset); err != nil {
				return err
			}
			continue
		}
		if o, anchor, protected := b.opening(asset); (o != nil && !beforeDay(anchor, e.Original.Date)) || (o == nil && protected) {
			return ErrDifferenceChanged
		}
	}
	t := buildImportTxn(uid, a, e.Source, e.Original, e.JobID)
	t.AssetID = e.AssetID
	filer, err := ts.filer(ctx, uid)
	if err != nil {
		return err
	}
	if e.Original.Cash == nil {
		filer.File(&t, repository.BankCategory{})
	} else {
		filer.Rule(&t).SetActions(&t)
	}
	entries, err := ts.createActivity(ctx, a.PrimaryQuoteAssetID, &t, e.Original.Cash)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ts.refreshPosition(ctx, uid, aid, entry.AssetID); err != nil {
			return err
		}
	}
	if e.JobID != nil {
		for i := range b.Receipts {
			receipt := &b.Receipts[i]
			if receipt.JobID != *e.JobID || receipt.Undone {
				continue
			}
			for _, entry := range entries {
				receipt.Booked = append(receipt.Booked, BookedEntry{ID: entry.ID, Updated: entry.UpdatedAt})
			}
			data, err := json.Marshal(receipt)
			if err != nil {
				return err
			}
			if err := ts.db.Model(&model.IngestionJob{}).Where("id=? AND user_id=? AND account_id=?", *e.JobID, uid, aid).Update("reconciliation", string(data)).Error; err != nil {
				return err
			}
		}
	}
	e.TransactionID, e.CashTransactionID = &t.ID, t.TransferPairID
	e.Outcome, e.Reason = model.SourceBooked, ""
	return ts.db.Model(&model.SourceRecord{}).Where("id = ?", e.ID).Updates(map[string]any{
		"transaction_id": e.TransactionID, "cash_transaction_id": e.CashTransactionID, "outcome": e.Outcome, "reason": e.Reason,
	}).Error
}
