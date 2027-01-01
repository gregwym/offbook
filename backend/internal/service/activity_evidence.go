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
	// symbol the owner confirmed in the preview, or that AI says is the same
	// security. A symbol that maps to itself is a security of its own.
	Symbols map[string]string `json:"symbols,omitempty"`
	// AssetKinds maps a symbol whose asset kind neither the file nor an existing
	// asset settled to the kind the owner confirmed in the preview.
	AssetKinds map[string]string `json:"asset_kinds,omitempty"`
	// Activities maps a source line to the transaction activity explained by
	// AI or chosen by the owner in the preview. It only names the meaning; the
	// original date, amounts, quantities and symbols still come from the file.
	Activities map[int]string `json:"activities,omitempty"`
	// FlipSigns counts the amounts of a CSV the other way.
	FlipSigns bool `json:"flip_signs,omitempty"`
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
	// Cash is the other side of a trade.
	Cash *decimal.Decimal `json:"cash,omitempty"`
	// Day and Total are set when the entry was found by the units of a whole
	// day, and Entries when those are several. Cash is then their total too.
	Day     string           `json:"day,omitempty"`
	Total   *decimal.Decimal `json:"total,omitempty"`
	Entries []int64          `json:"entries,omitempty"`
	// dayMatch ranks how many of the line's and entry's days agree: 2 when
	// both are the same, 1 when one day agrees, 0 when none do.
	dayMatch int
}

func checksum(v ...any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (e ActivityEvidence) days() []string {
	var days []string
	if e.BookedDate != "" {
		days = append(days, e.BookedDate)
	}
	if !e.Original.PostedDate.IsZero() {
		if d := e.Original.PostedDate.Format(time.DateOnly); !slices.Contains(days, d) {
			days = append(days, d)
		}
	}
	return days
}

func entryDayNames(r model.Transaction) []string {
	days := []string{r.TransactionDate.Format(time.DateOnly)}
	if r.PostedDate != nil {
		if d := r.PostedDate.Format(time.DateOnly); !slices.Contains(days, d) {
			days = append(days, d)
		}
	}
	return days
}

func dayMatch(line, entry []string) int {
	shared := 0
	for _, d := range line {
		if slices.Contains(entry, d) {
			shared++
		}
	}
	if shared == 0 {
		return 0
	}
	if shared == len(line) && shared == len(entry) {
		return 2
	}
	return 1
}

// listable reports whether a source can list a row as activity. A split that the
// app added itself stands for nothing a source said; when one lists the split
// after all, its own entry takes the place of that row (see SettleSplits).
func listable(r *model.Transaction) bool {
	return r.Source != "system" && (r.Kind == model.KindFlow || r.Kind == model.KindTradeLeg)
}

func (e ActivityEvidence) compatible(r model.Transaction) bool {
	matches := r.Amount.Equal(e.Amount) ||
		(r.LoanPaymentPart != nil && *r.LoanPaymentPart == model.LoanPartReceipt && r.LoanNet.Valid && r.LoanNet.Decimal.Equal(e.Amount))
	return r.AssetID == e.AssetID && listable(&r) && matches &&
		dayMatch(e.days(), entryDayNames(r)) > 0
}

func (e ActivityEvidence) candidates(rows []model.Transaction) []Candidate {
	return e.candidatesWithKeys(rows, nil)
}

func (e ActivityEvidence) candidatesWithKeys(rows []model.Transaction, keys []string) []Candidate {
	var out []Candidate
	candidateDays := e.days()
	want := ""
	if len(keys) == len(rows) {
		want = e.Amount.String()
	}
	for i := range rows {
		r := &rows[i]
		if r.AssetID != e.AssetID || !listable(r) {
			continue
		}
		var matches bool
		if want != "" {
			matches = keys[i] == want
		} else {
			matches = amountEqual(r.Amount, e.Amount)
		}
		if !matches && r.LoanPaymentPart != nil && *r.LoanPaymentPart == model.LoanPartReceipt && r.LoanNet.Valid {
			matches = amountEqual(r.LoanNet.Decimal, e.Amount)
		}
		if !matches || (e.Source == "plaid" && r.Source == "plaid") {
			continue
		}
		dm := dayMatch(candidateDays, entryDayNames(*r))
		if dm == 0 {
			continue
		}
		c := Candidate{ID: r.ID, Source: r.Source, Description: r.Description, Pending: r.Pending, dayMatch: dm}
		if r.Kind == model.KindTradeLeg && r.TransferPairID != nil {
			for j := range rows {
				if rows[j].ID == *r.TransferPairID {
					c.Cash = &rows[j].Amount
				}
			}
		}
		out = append(out, c)
	}
	return out
}

func (b accountBook) candidatesFor(e ActivityEvidence) []Candidate {
	if b.rowByAmount == nil {
		return e.candidatesWithKeys(b.Rows, b.rowAmountKeys)
	}
	want := e.Amount.String()
	indices := b.rowByAmount[want]
	if loan := b.rowByLoanNet[want]; len(loan) > 0 {
		merged := make([]int, 0, len(indices)+len(loan))
		merged = append(merged, indices...)
		merged = append(merged, loan...)
		slices.Sort(merged)
		indices = slices.Compact(merged)
	}
	var out []Candidate
	candidateDays := e.days()
	for _, i := range indices {
		r := &b.Rows[i]
		if r.AssetID != e.AssetID || !listable(r) || (e.Source == "plaid" && r.Source == "plaid") {
			continue
		}
		amountMatches := i < len(b.rowAmountKeys) && b.rowAmountKeys[i] == want
		loanMatches := r.LoanPaymentPart != nil && *r.LoanPaymentPart == model.LoanPartReceipt && r.LoanNet.Valid && r.LoanNet.Decimal.String() == want
		if !amountMatches && !loanMatches {
			continue
		}
		dm := dayMatch(candidateDays, entryDayNames(*r))
		if dm == 0 {
			continue
		}
		c := Candidate{ID: r.ID, Source: r.Source, Description: r.Description, Pending: r.Pending, dayMatch: dm}
		if r.Kind == model.KindTradeLeg && r.TransferPairID != nil {
			if pair := b.row(*r.TransferPairID); pair != nil {
				c.Cash = &pair.Amount
			}
		}
		out = append(out, c)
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
// candidate to one description. The closest names go first, then exact days
// before a single shared day, whatever their order. What is left still pairs
// up, oldest first, because sources word one purchase differently. An id is 0
// where nothing is left.
func pairByName(descriptions []string, candidates [][]Candidate) []int64 {
	type pair struct {
		line  int
		id    int64
		score float64
		day   int
	}
	edges := make([][]pair, len(descriptions))
	var pairs []pair
	for i, list := range candidates {
		seen := map[int64]bool{}
		for _, c := range list {
			if seen[c.ID] {
				continue
			}
			seen[c.ID] = true
			p := pair{i, c.ID, likeness(descriptions[i], value(c.Description)), c.dayMatch}
			edges[i] = append(edges[i], p)
			pairs = append(pairs, p)
		}
		slices.SortFunc(edges[i], func(a, b pair) int {
			return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(b.day, a.day), cmp.Compare(a.id, b.id))
		})
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(b.day, a.day), cmp.Compare(a.line, b.line), cmp.Compare(a.id, b.id))
	})
	out := make([]int64, len(descriptions))
	owner := map[int64]int{}
	for _, p := range pairs {
		if _, taken := owner[p.id]; out[p.line] == 0 && !taken {
			out[p.line], owner[p.id] = p.id, p.line
		}
	}
	// A line that claimed several candidates may have taken the only one an
	// earlier-looking line could use; move it to another candidate when it can.
	var assign func(line int, seen map[int64]bool, visited map[int]bool) bool
	assign = func(line int, seen map[int64]bool, visited map[int]bool) bool {
		if visited[line] {
			return false
		}
		visited[line] = true
		for _, p := range edges[line] {
			if seen[p.id] {
				continue
			}
			seen[p.id] = true
			if prev, taken := owner[p.id]; !taken || assign(prev, seen, visited) {
				out[line], owner[p.id] = p.id, line
				return true
			}
		}
		return false
	}
	for line := range descriptions {
		if out[line] == 0 {
			assign(line, map[int64]bool{}, map[int]bool{})
		}
	}
	return out
}

// transactionID is the ID a row shares with no other entry. Only a column of
// an export has one. What a statement prints next to a line can as well be the
// number of a company, a card or a grant, which many entries share.
func transactionID(source string, row ingestion.ParsedRow) string {
	if source == "pdf" || source == "photo" || row.Report() {
		return ""
	}
	return row.Reference
}

func referenceDigest(uid, aid int64, source string, row ingestion.ParsedRow) *string {
	id := transactionID(source, row)
	if id == "" {
		return nil
	}
	return new(checksum(uid, aid, id))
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
	Stocks  map[int64]bool   `json:"-"`
	Money   map[int64]bool   `json:"-"`
	Symbols map[int64]string `json:"-"`
	// encoded is the JSON this book hashes as for an import preview's version.
	// One request shares it across the previews of an account's waiting files.
	encoded []byte
	// rowAmountKeys and asideAmountKeys are the canonical decimal strings of
	// the rows, made once so matching a line does not compare its amount with
	// every ledger row again.
	rowAmountKeys   []string
	asideAmountKeys []string
	rowBankDays     []time.Time
	asideBankDays   []time.Time
	rowByAmount     map[string][]int
	asideByAmount   map[string][]int
	rowByLoanNet    map[string][]int
	linkByKey       map[string]int
}

func indexAmounts(keys []string) map[string][]int {
	out := make(map[string][]int, len(keys)/2+1)
	for i, key := range keys {
		out[key] = append(out[key], i)
	}
	return out
}

func amountKeys(rows []model.Transaction) []string {
	keys := make([]string, len(rows))
	for i := range rows {
		keys[i] = rows[i].Amount.String()
	}
	return keys
}

func readBook(ctx context.Context, db *gorm.DB, uid, aid int64, lock bool) (accountBook, error) {
	b := accountBook{Protected: map[int64]bool{}, Stocks: map[int64]bool{}, Money: map[int64]bool{}, Symbols: map[int64]string{}}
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
	// A loan payment is one group of rows on the loan account whose net is
	// the principal. Import matching sees that net on the receipt row so a
	// later statement still recognizes the principal it lists (#1247).
	var loanNets []struct {
		LoanPaymentID int64
		Net           string
	}
	if err := db.Raw(`SELECT loan_payment_id, COALESCE(SUM(amount), 0)::text AS net FROM transactions
		WHERE user_id = ? AND account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL
		GROUP BY loan_payment_id`, uid, aid).Scan(&loanNets).Error; err != nil {
		return b, err
	}
	nets := make(map[int64]decimal.Decimal, len(loanNets))
	for _, n := range loanNets {
		if d, err := decimal.NewFromString(n.Net); err == nil {
			nets[n.LoanPaymentID] = d
		}
	}
	for i := range b.Rows {
		r := &b.Rows[i]
		if r.LoanPaymentID != nil && r.LoanPaymentPart != nil && *r.LoanPaymentPart == model.LoanPartReceipt {
			if net, ok := nets[*r.LoanPaymentID]; ok {
				r.LoanNet = decimal.NullDecimal{Decimal: net, Valid: true}
			}
		}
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
	var assets []model.Asset
	if err := db.Raw("SELECT * FROM assets WHERE id IN (SELECT asset_id FROM transactions WHERE user_id=? AND account_id=?)", uid, aid).Scan(&assets).Error; err != nil {
		return b, err
	}
	for _, a := range assets {
		b.Symbols[a.ID] = a.Symbol
		b.Stocks[a.ID], b.Money[a.ID] = a.Kind == model.AssetKindEquity, a.Kind == model.AssetKindFiat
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
	b.rowAmountKeys = amountKeys(b.Rows)
	b.asideAmountKeys = amountKeys(b.Aside)
	b.rowBankDays = make([]time.Time, len(b.Rows))
	for i := range b.Rows {
		b.rowBankDays[i] = bankDay(b.Rows[i])
	}
	b.asideBankDays = make([]time.Time, len(b.Aside))
	for i := range b.Aside {
		b.asideBankDays[i] = bankDay(b.Aside[i])
	}
	b.rowByAmount = indexAmounts(b.rowAmountKeys)
	b.asideByAmount = indexAmounts(b.asideAmountKeys)
	b.rowByLoanNet = map[string][]int{}
	for i := range b.Rows {
		if b.Rows[i].LoanNet.Valid {
			key := b.Rows[i].LoanNet.Decimal.String()
			b.rowByLoanNet[key] = append(b.rowByLoanNet[key], i)
		}
	}
	b.linkByKey = make(map[string]int, len(b.Links))
	for i := range b.Links {
		key := b.Links[i].Source + "\x00" + b.Links[i].SourceKey
		if _, exists := b.linkByKey[key]; !exists {
			b.linkByKey[key] = i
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
	if b.linkByKey != nil {
		if i, ok := b.linkByKey[source+"\x00"+key]; ok {
			return &b.Links[i]
		}
		return nil
	}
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
	rec.AssetID, rec.Amount, rec.ReferenceDigest = row.AssetID, row.Amount, referenceDigest(row.UserID, row.AccountID, rec.Source, input)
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
// whose name is closer to one of the waiting arrivals is left for it. repeated
// says that the same update has another new trade of these units on this day, and
// then different cash can mean the other one.
func ReviewProviderActivity(ctx context.Context, tx *gorm.DB, rec *model.SourceRecord, row, cash *model.Transaction, waiting []Arrival, repeated bool) (*ingestion.ParsedRow, error) {
	uid, aid := row.UserID, row.AccountID
	input := arrivalRow(rec, row, cash)
	e := ActivityEvidence{SourceRecord: model.SourceRecord{BookedDate: row.TransactionDate.Format(time.DateOnly), AssetID: row.AssetID, Amount: row.Amount}}
	if row.PostedDate != nil {
		e.Original.PostedDate = *row.PostedDate
	}
	held := func(outcome, reason string, entry *model.Transaction) (*ingestion.ParsedRow, error) {
		ShareArrival{Record: rec, Entry: row}.hold(input, outcome, reason, entry)
		return &input, nil
	}
	q := tx.WithContext(ctx)
	var b accountBook
	if err := q.Where("user_id=? AND account_id=? AND current AND ((source='plaid' AND source_key=?) OR reference_digest=?)", uid, aid, rec.SourceKey, checksum(uid, aid, rec.SourceKey)).Find(&b.Links).Error; err != nil {
		return nil, err
	}
	if prior := b.link(model.SourcePlaid, rec.SourceKey); prior != nil {
		var linked *model.Transaction
		if prior.TransactionID != nil {
			if err := q.Where("user_id=? AND (id=? OR transfer_pair_id=?)", uid, *prior.TransactionID, *prior.TransactionID).Order("id").Find(&b.Rows).Error; err != nil {
				return nil, err
			}
			linked = b.row(*prior.TransactionID)
		}
		rec.TotalOf = prior.TotalOf
		switch {
		case prior.AssetID == row.AssetID && (prior.Reason == model.SourcePending) == row.Pending && checksum(prior.Original) == checksum(input):
			return held(prior.Outcome, prior.Reason, linked)
		case prior.Reason == model.SourceTotal && linked != nil && prior.AssetID == row.AssetID && prior.Amount.Equal(row.Amount) && prior.BookedDate == e.BookedDate:
			return held(model.SourceLinked, model.SourceTotal, linked)
		case linked != nil && e.compatible(*linked) && (cash == nil || sameTrade(b, linked, input.Cash)):
			rec.TotalOf = nil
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
	// An entry this connection already reported is another purchase, unless
	// it took that back and a file kept the entry.
	reports := func() *gorm.DB {
		return q.Table("source_records AS s").Select("1").Where("s.user_id=? AND s.account_id=? AND s.source='plaid' AND s.current", uid, aid)
	}
	claimed := reports().Where("s.plaid_item_id=? AND s.outcome<>? AND (s.transaction_id=transactions.id OR s.total_of @> to_jsonb(transactions.id))", rec.PlaidItemID, model.SourceCancelled)
	cancelled := reports().Where("s.outcome=? AND s.transaction_id=transactions.id", model.SourceCancelled)
	providerDays := []time.Time{row.TransactionDate}
	if row.PostedDate != nil && row.PostedDate.UTC().Format(time.DateOnly) != row.TransactionDate.UTC().Format(time.DateOnly) {
		providerDays = append(providerDays, *row.PostedDate)
	}
	var candidates []model.Transaction
	if err := q.Where("user_id=? AND account_id=? AND asset_id=? AND amount=? AND (transaction_date IN ? OR posted_date IN ?) AND (source<>'plaid' OR EXISTS (?)) AND NOT EXISTS (?)", uid, aid, row.AssetID, row.Amount, providerDays, providerDays, cancelled, claimed).
		Order("id").Find(&candidates).Error; err != nil {
		return nil, err
	}
	similar := len(e.candidates(candidates)) > 0
	if cash != nil && similar {
		var pairs []int64
		for _, c := range candidates {
			pairs = append(pairs, value(c.TransferPairID))
		}
		if err := q.Where("user_id=? AND account_id=? AND id IN ?", uid, aid, pairs).Order("id").Find(&b.Rows).Error; err != nil {
			return nil, err
		}
	}
	if cash != nil && !row.Pending && !repeated {
		trades := slices.DeleteFunc(slices.Clone(candidates), func(c model.Transaction) bool { return !e.compatible(c) || !linkable(b, &c, input.Cash) })
		if len(trades) == 1 && !trades[0].Pending && nearCash(cash.Amount, b.row(*trades[0].TransferPairID).Amount) {
			return held(model.SourceLinked, "", &trades[0])
		}
	}
	candidates = slices.DeleteFunc(candidates, func(c model.Transaction) bool {
		return row.Pending || c.Pending || !e.compatible(c) || !sameTrade(b, &c, input.Cash)
	})
	if len(candidates) == 0 {
		// Units with different cash can be the same trade. Only the owner knows.
		if similar && (row.Pending || cash != nil) {
			return held(model.SourceReview, model.SourceOverlap, nil)
		}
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
	err := tx.Model(&model.SourceRecord{}).Where("user_id=? AND (transaction_id=? OR total_of @> to_jsonb(?::bigint)) AND source<>'plaid' AND current", uid, id, id).Count(&n).Error
	return n > 0, err
}

// WithdrawProviderEvidence drops what a bank record that is gone matched, or
// waited for.
func WithdrawProviderEvidence(tx *gorm.DB, uid int64, accounts []int64, providerID string) error {
	return tx.Model(&model.SourceRecord{}).
		Where("user_id=? AND account_id IN ? AND source='plaid' AND source_key=? AND current AND outcome IN ('linked','pending_review')", uid, accounts, providerID).
		Update("current", false).Error
}

func (s *TransactionService) Evidence(ctx context.Context, uid, aid int64) ([]ActivityEvidence, error) {
	if _, err := s.shownAccount(ctx, uid, aid); err != nil {
		return nil, err
	}
	b, err := readBook(ctx, s.db, uid, aid, false)
	if err != nil {
		return nil, err
	}
	version := checksum(b.Rows)
	out := make([]ActivityEvidence, 0, len(b.Links))
	for _, e := range b.Links {
		if e.Reason == model.SourceRepeat || e.Source == model.SourcePlaid && e.Outcome != model.SourceLinked && e.Outcome != model.SourceReview {
			continue // booked or a repeat, nothing to decide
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
		fits := b.shareChoices(*e)
		if e.Source != model.SourcePlaid {
			fits = fitsOf(fits, e.ID)
		}
		e.Candidates = b.shareCandidates(fits, e.Source == model.SourcePlaid)
		more := e.candidates(b.Rows)
		for _, f := range b.tradeChoices(*e) {
			more = append(more, b.tradeCandidate(f))
		}
		for _, c := range more {
			if !slices.ContainsFunc(e.Candidates, func(o Candidate) bool { return o.ID == c.ID }) {
				e.Candidates = append(e.Candidates, c)
			}
		}
		// A card statement can give another day than the entry it belongs to,
		// and a total another amount.
		if e.TransactionID != nil && !slices.ContainsFunc(e.Candidates, func(c Candidate) bool { return c.ID == *e.TransactionID }) {
			if t := b.row(*e.TransactionID); t != nil && (e.JobID != nil || e.Reason == model.SourceTotal) {
				e.Candidates = append(e.Candidates, Candidate{ID: t.ID, Source: t.Source, Description: t.Description, Pending: t.Pending, Entries: e.TotalOf})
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
	return s.changeLedger(ctx, uid, func(ts *TransactionService) error {
		a, err := ts.accountWithHidden(ctx, uid, aid)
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
			// The lines of a total are decided together.
			group := map[int64]bool{}
			if e.Source != model.SourcePlaid {
				fits := b.shareChoices(e)
				if in.Match < 0 {
					for _, id := range together(fits, e.ID) {
						group[id] = true
					}
				} else if i := slices.IndexFunc(fits, func(f shareFit) bool { return f.bank.id == in.Match && f.has(e.ID) }); i >= 0 {
					addMoves(group, fits[i].lines)
				}
			}
			for _, f := range b.tradeChoices(e) {
				if in.Match < 0 || in.Match == f.entries[0].id {
					for _, m := range f.lines {
						group[m.id] = true
					}
				}
			}
			if in.Match > 0 {
				match := b.row(in.Match)
				chosen := slices.IndexFunc(e.Candidates, func(c Candidate) bool { return c.ID == in.Match && !c.Pending })
				if chosen < 0 || !linkable(b, match, e.Original.Cash) {
					return ErrDifferenceChanged
				}
				entries := []int64{in.Match}
				if e.TotalOf = e.Candidates[chosen].Entries; len(e.TotalOf) > 0 {
					entries = e.TotalOf
				}
				var left []int64
				for _, x := range b.Links {
					if group[x.ID] && x.ID != e.ID {
						records = append(records, x.ID)
						continue
					}
					if x.ID != e.ID && e.sameTotal(x) && *e.TransactionID != in.Match {
						left = append(left, x.ID)
						continue
					}
					if x.ID != e.ID && slices.ContainsFunc(x.Entries(), func(id int64) bool { return slices.Contains(entries, id) }) && x.Source == e.Source && (x.JobID == nil || (e.JobID != nil && *x.JobID == *e.JobID)) {
						return ErrDifferenceChanged
					}
				}
				// Without this line the others are no total any more, so they wait.
				if len(left) > 0 {
					open := ActivityEvidence{SourceRecord: model.SourceRecord{Outcome: model.SourceReview, Reason: model.SourceOverlap}}
					if err := open.decide(ts.db, left...); err != nil {
						return err
					}
				}
				// The same choice again leaves a total one.
				if len(group) > 1 || len(entries) > 1 {
					e.Reason = model.SourceTotal
				} else if value(e.TransactionID) != in.Match {
					e.Reason = ""
				}
				e.Outcome, e.TransactionID, e.CashTransactionID = model.SourceLinked, &in.Match, nil
				if match.Kind == model.KindTradeLeg {
					e.CashTransactionID = match.TransferPairID
				}
				if err := e.decide(ts.db, records...); err != nil {
					return err
				}
			} else {
				if e.TransactionID != nil || in.Match != -1 {
					return ErrDifferenceChanged
				}
				for _, x := range b.Links {
					if group[x.ID] && x.ID != e.ID {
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
	var changes []OpeningChange
	for i, asset := range assets {
		if settled {
			if err := NoteBalance(ctx, ts.db, uid, aid, asset); err != nil {
				return err
			}
			continue
		}
		o, anchor, confirmed := b.opening(asset)
		if confirmed && (o == nil || !beforeDay(anchor, e.Original.Date)) {
			return ErrDifferenceChanged
		}
		amount := e.Original.Amount
		if i > 0 {
			amount = *e.Original.Cash
		}
		line := importLine{asset: asset, row: e.Original, result: ImportRowResult{Status: ImportNew}, tx: model.Transaction{AssetID: asset, Amount: amount, TransactionDate: e.Original.Date}}
		if v := b.planOpening(asset, []importLine{line}, ImportReview{}); v != nil {
			if v.Blocked != "" {
				return ErrDifferenceChanged
			}
			changes = append(changes, *v)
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
	booked := make([]BookedEntry, len(entries))
	for i, entry := range entries {
		booked[i] = BookedEntry{ID: entry.ID, Updated: entry.UpdatedAt}
	}
	for _, v := range changes {
		// The opening held this entry, so what the account holds now stays.
		if err := ts.writeRevision(ctx, a, v); err != nil {
			return err
		}
		o := b.row(v.ID)
		o.Amount, o.TransactionDate = v.After, v.Start
		for i, entry := range entries {
			if entry.AssetID != v.AssetID {
				continue
			}
			booked[i].OpeningID, booked[i].Anchor = v.ID, v.Anchor
			if e.Source == model.SourcePlaid {
				// The bank can still take it back.
				if err := ts.db.Model(entry).UpdateColumn("caused_by_observation_id", o.CausedByObservationID).Error; err != nil {
					return err
				}
			}
		}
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
			receipt.Booked = append(receipt.Booked, booked...)
			receipt.Changes = append(receipt.Changes, changes...)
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
	e.Outcome, e.Reason, e.TotalOf = model.SourceBooked, "", nil
	return e.decide(ts.db, e.ID)
}

// decide saves what became of e, for it and for the records decided with it.
func (e *ActivityEvidence) decide(db *gorm.DB, records ...int64) error {
	return db.Model(&model.SourceRecord{}).Where("id IN ?", records).
		Select("transaction_id", "cash_transaction_id", "outcome", "reason", "total_of").Updates(&e.SourceRecord).Error
}

// keepRepeats saves the rows that were left out as repeats, with the import and
// next to the rows that stay. They have no entry and nothing counts them. They
// let the same file read again find its lines.
func (s *TransactionService) keepRepeats(ctx context.Context, b accountBook, ext *ingestion.Extraction, lines []importLine) error {
	var records []ActivityEvidence
	for _, row := range ext.Repeats {
		i := slices.IndexFunc(lines, func(l importLine) bool { return l.row.Line == row.Of })
		if i < 0 || lines[i].result.Status == ImportError {
			continue // the row that stays is not saved either
		}
		stays, key := lines[i].evidence, checksum(s.documentHash, row.Line)
		if stays.JobID == nil || b.link(stays.Source, key) != nil {
			continue
		}
		read := row.ParsedRow
		if read.Currency == "" && read.Symbol == "" && read.Cash == nil && ext.Statement != nil {
			read.Currency = ext.Statement.Currency
		}
		records = append(records, ActivityEvidence{Original: row.ParsedRow, SourceRecord: model.SourceRecord{
			UserID: stays.UserID, AccountID: stays.AccountID, Source: stays.Source, SourceKey: key, Digest: checksum(read), Current: true,
			JobID: stays.JobID, Line: row.Line, AssetID: stays.AssetID, Amount: row.Amount, BookedDate: row.Date.Format(time.DateOnly),
			Outcome: model.SourceSkipped, Reason: model.SourceRepeat,
		}})
	}
	if s.db == nil || len(records) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Create(&records).Error
}
