package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
}

func (s TransactionService) Reviewing(r ImportReview) *TransactionService {
	s.review = r
	return &s
}

type ActivityEvidence struct {
	ID              int64               `json:"id"`
	UserID          int64               `json:"-"`
	AccountID       int64               `json:"-"`
	Source          string              `json:"source"`
	SourceKey       string              `json:"-"`
	Digest          string              `json:"-"`
	ReferenceDigest *string             `json:"-"`
	JobID           *int64              `json:"job_id,omitempty"`
	Line            int                 `json:"line"`
	AssetID         int64               `json:"asset_id"`
	Posted          time.Time           `json:"posted"`
	Amount          decimal.Decimal     `json:"amount"`
	TransactionID   *int64              `json:"transaction_id,omitempty"`
	Decision        string              `json:"decision"`
	CreatedAt       time.Time           `json:"created_at"`
	WithdrawnAt     *time.Time          `json:"withdrawn_at,omitempty"`
	Original        ingestion.ParsedRow `json:"original" gorm:"serializer:json"`
	Candidates      []Candidate         `json:"candidates,omitempty" gorm:"-"`
	Version         string              `json:"version,omitempty" gorm:"-"`
}

func (ActivityEvidence) TableName() string { return "activity_evidence" }

type Candidate struct {
	ID          int64   `json:"id"`
	Source      string  `json:"source"`
	Description *string `json:"description"`
	Pending     bool    `json:"pending"`
}

func checksum(v ...any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (e ActivityEvidence) compatible(r model.Transaction) bool {
	day := e.Posted.Format(time.DateOnly)
	return r.AssetID == e.AssetID && (r.Kind == model.KindFlow || r.Kind == model.KindTradeLeg) && r.Amount.Equal(e.Amount) &&
		(r.TransactionDate.Format(time.DateOnly) == day || r.PostedDate != nil && r.PostedDate.Format(time.DateOnly) == day)
}

func (e ActivityEvidence) candidates(rows []model.Transaction) []Candidate {
	var out []Candidate
	for _, r := range rows {
		if !e.compatible(r) || (e.Source == "plaid" && r.Source == "plaid") {
			continue
		}
		out = append(out, Candidate{r.ID, r.Source, r.Description, r.Pending})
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

func (e *ActivityEvidence) save(ctx context.Context, db *gorm.DB, row ingestion.ParsedRow) error {
	if row.Reference != "" && !row.Report() {
		key := checksum(e.UserID, e.AccountID, row.Reference)
		e.ReferenceDigest = &key
	}
	e.Original = row
	return db.WithContext(ctx).Create(e).Error
}

func lockBook(db *gorm.DB, uid int64) error {
	if db == nil {
		return nil
	}
	return repository.LockLedger(db.Statement.Context, db, uid)
}

type accountBook struct {
	Rows      []model.Transaction
	Links     []ActivityEvidence
	Reports   []model.AccountBalanceObservation
	Receipts  []ImportReceipt
	Decisions []*model.CardResolution
	Protected map[int64]bool
}

func readBook(ctx context.Context, db *gorm.DB, uid, aid int64, lock bool) (accountBook, error) {
	b := accountBook{Protected: map[int64]bool{}}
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
	if err := scope().Order("as_of,id").Find(&b.Reports).Error; err != nil {
		return b, err
	}
	if err := scope().Where("withdrawn_at IS NULL").Order("id").Find(&b.Links).Error; err != nil {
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
	for _, t := range b.Rows {
		if t.PlaidTransactionID != nil && *t.PlaidTransactionID == ref {
			id = t.ID
			break
		}
	}
	known := id != 0
	digest := checksum(uid, aid, ref)
	for _, e := range b.Links {
		if e.ReferenceDigest == nil || *e.ReferenceDigest != digest {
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
	if err := db.Raw(`SELECT plaid_transaction_id FROM transactions WHERE user_id = @uid AND account_id = @aid AND plaid_transaction_id IN @ids
		UNION SELECT source_key FROM activity_evidence WHERE user_id = @uid AND account_id = @aid AND source = 'plaid' AND withdrawn_at IS NULL AND source_key IN @ids`,
		map[string]any{"uid": uid, "aid": aid, "ids": ids}).Scan(&known).Error; err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(arrivals), func(a Arrival) bool {
		return slices.Contains(known, a.ID) || a.PendingID != "" && slices.Contains(known, a.PendingID)
	}), nil
}

// Provider rows still use their native archive. Only collisions require an
// owner decision. Different IDs from the same provider remain separate. An
// entry whose name is closer to one of the waiting arrivals is left for it.
func ReviewProviderActivity(ctx context.Context, tx *gorm.DB, row *model.Transaction, cash *model.Transaction, waiting []Arrival) (bool, error) {
	if row == nil || row.PlaidTransactionID == nil {
		return false, nil
	}
	uid, aid := row.UserID, row.AccountID
	e := ActivityEvidence{UserID: uid, AccountID: aid, Source: "plaid", SourceKey: *row.PlaidTransactionID, AssetID: row.AssetID, Posted: row.TransactionDate, Amount: row.Amount, Decision: "review"}
	input := ingestion.ParsedRow{Reference: e.SourceKey, Date: e.Posted, Amount: e.Amount, Confidence: 1}
	if row.Description != nil {
		input.Description = *row.Description
	}
	if cash != nil {
		input.Cash = &cash.Amount
	}
	e.Digest = checksum(e.AssetID, input, row.Pending)
	q := tx.WithContext(ctx)
	var b accountBook
	if err := q.Where("user_id=? AND account_id=? AND withdrawn_at IS NULL AND ((source='plaid' AND source_key=?) OR reference_digest=?)", uid, aid, e.SourceKey, checksum(uid, aid, e.SourceKey)).Find(&b.Links).Error; err != nil {
		return false, err
	}
	if prior := b.link(e.Source, e.SourceKey); prior != nil {
		if e.Digest == prior.Digest {
			return true, nil
		}
		if err := q.Model(prior).Update("withdrawn_at", time.Now().UTC()).Error; err != nil {
			return false, err
		}
		e.Decision = "conflict"
		e.TransactionID = prior.TransactionID
		if !row.Pending && cash == nil && prior.TransactionID != nil {
			var linked model.Transaction
			err := q.Where("user_id=? AND account_id=? AND id=?", uid, aid, *prior.TransactionID).First(&linked).Error
			if err == nil && e.compatible(linked) {
				e.Decision = "linked"
			} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return false, err
			}
		}
	} else if len(b.Links) > 0 {
		// Compare the exact reference, including the cash leg, before
		// considering similar postings. A native replay needs no new link.
		id, _ := b.reference(uid, aid, e.SourceKey)
		if err := q.Where("user_id=? AND account_id=? AND (id=? OR transfer_pair_id=? OR plaid_transaction_id=?)", uid, aid, id, id, e.SourceKey).Order("id").Find(&b.Rows).Error; err != nil {
			return false, err
		}
		id, _ = b.reference(uid, aid, e.SourceKey)
		t := b.row(id)
		if t == nil || t.Pending || !e.compatible(*t) || !sameTrade(b, t, input.Cash) {
			e.Decision = "conflict"
		} else if t.PlaidTransactionID != nil && *t.PlaidTransactionID == e.SourceKey {
			return false, nil
		} else {
			e.TransactionID, e.Decision = &id, "linked"
		}
	} else {
		var candidates []model.Transaction
		claimed := q.Model(&ActivityEvidence{}).Select("transaction_id").
			Where("user_id=? AND account_id=? AND source='plaid' AND withdrawn_at IS NULL AND transaction_id IS NOT NULL", uid, aid)
		if err := q.Where("user_id=? AND account_id=? AND asset_id=? AND source<>'plaid' AND amount=? AND (transaction_date=? OR posted_date=?) AND plaid_transaction_id IS NULL AND id NOT IN (?)", uid, aid, row.AssetID, e.Amount, e.Posted, e.Posted, claimed).Find(&candidates).Error; err != nil {
			return false, err
		}
		if row.Pending || cash != nil {
			if len(e.candidates(candidates)) == 0 {
				return false, nil
			}
		} else {
			var available []Candidate
			for i := range candidates {
				c := &candidates[i]
				if c.Pending || !e.compatible(*c) || !sameTrade(b, c, nil) {
					continue
				}
				available = append(available, Candidate{ID: c.ID, Source: c.Source, Description: c.Description, Pending: c.Pending})
			}
			if len(available) == 0 {
				return false, nil
			}
			waiting, err := unbooked(q, uid, aid, waiting)
			if err != nil {
				return false, err
			}
			names, lists := []string{input.Description}, [][]Candidate{available}
			for _, a := range waiting {
				names, lists = append(names, a.Description), append(lists, available)
			}
			id := pairByName(names, lists)[0]
			if id == 0 {
				return false, nil
			}
			e.TransactionID, e.Decision = &id, "linked"
			return true, e.save(ctx, tx, input)
		}
	}
	if row.Pending {
		e.Decision = "pending"
	}
	return true, e.save(ctx, tx, input)
}

// A removal or amendment cannot retract another document or an owner choice.
func HasSupportingEvidence(tx *gorm.DB, uid, aid, id int64) (bool, error) {
	var n int64
	err := tx.Model(&ActivityEvidence{}).Where("user_id=? AND account_id=? AND transaction_id=? AND withdrawn_at IS NULL", uid, aid, id).Count(&n).Error
	return n > 0, err
}

func WithdrawProviderEvidence(tx *gorm.DB, uid int64, accounts *gorm.DB, providerID string) error {
	return tx.Model(&ActivityEvidence{}).Where("user_id=? AND account_id IN (?) AND source='plaid' AND source_key=? AND withdrawn_at IS NULL", uid, accounts, providerID).Update("withdrawn_at", time.Now().UTC()).Error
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
		e.describe(b, version)
		out = append(out, e)
	}
	return out, nil
}

// describe adds the entries this record could belong to, and the version a
// later choice has to match.
func (e *ActivityEvidence) describe(b accountBook, version string) {
	if e.Decision != "report" && e.Decision != "created" && e.Decision != "pending" {
		e.Candidates = e.candidates(b.Rows)
	}
	e.Version = checksum(e.ID, e.Digest, e.TransactionID, e.Decision, e.Candidates, version)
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
			if in.Version != e.Version || e.Decision == "pending" || e.Decision == "conflict" || e.Decision == "report" || e.Decision == "created" || in.Match == 0 {
				return ErrDifferenceChanged
			}
			if in.Match > 0 {
				if !sameTrade(b, b.row(in.Match), e.Original.Cash) || !slices.ContainsFunc(e.Candidates, func(c Candidate) bool { return c.ID == in.Match && !c.Pending }) {
					return ErrDifferenceChanged
				}
				for _, x := range b.Links {
					if x.ID != e.ID && x.TransactionID != nil && *x.TransactionID == in.Match && x.Source == e.Source && (x.JobID == nil || (e.JobID != nil && *x.JobID == *e.JobID)) {
						return ErrDifferenceChanged
					}
				}
				e.TransactionID = &in.Match
				e.Decision = "linked"
			} else {
				if e.TransactionID != nil || in.Match != -1 {
					return ErrDifferenceChanged
				}
				assets := []int64{e.AssetID}
				if e.Original.Cash != nil {
					assets = append(assets, a.PrimaryQuoteAssetID)
				}
				for _, asset := range assets {
					if o, anchor, protected := b.opening(asset); (o != nil && !beforeDay(anchor, e.Posted)) || (o == nil && protected) {
						return ErrDifferenceChanged
					}
				}
				t := buildImportTxn(uid, a, e.Source, e.Original, "review:"+checksum(e.SourceKey), e.JobID)
				t.AssetID = e.AssetID
				if e.Source == "plaid" {
					t.PlaidTransactionID = &e.SourceKey
				}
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
					for _, receipt := range b.Receipts {
						if receipt.JobID != *e.JobID || receipt.Undone {
							continue
						}
						for _, entry := range entries {
							receipt.Booked = append(receipt.Booked, BookedEntry{ID: entry.ID, Updated: entry.UpdatedAt, Reviewed: entry.ReviewedAt != nil})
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
				e.TransactionID = &t.ID
				e.Decision = "created"
			}
			if err := ts.db.Model(&ActivityEvidence{}).Where("id=? AND user_id=? AND account_id=?", e.ID, uid, aid).Update("withdrawn_at", time.Now().UTC()).Error; err != nil {
				return err
			}
			e.ID = 0
			e.CreatedAt = time.Time{}
			return e.save(ctx, ts.db, e.Original)
		}
		return ErrDifferenceChanged
	})
}
