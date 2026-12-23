package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// ImportRowStatus classifies a parsed CSV row in the import preview/result.
type ImportRowStatus string

const (
	ImportReviewRow ImportRowStatus = "review"
	ImportReport    ImportRowStatus = "report"
	ImportNew       ImportRowStatus = "new"       // will be (or was) inserted
	ImportDuplicate ImportRowStatus = "duplicate" // already present, skipped
	ImportError     ImportRowStatus = "error"     // failed to parse, skipped
)

// reviewConfidenceThreshold marks new rows worth a second look in the preview:
// those the AI extractor was less sure about. CSV rows are always 1.0.
const reviewConfidenceThreshold = 0.8

// ImportRowResult is the per-row outcome surfaced to the UI for both preview
// (commit=false) and commit (commit=true) runs.
type ImportRowResult struct {
	Conflict    bool             `json:"conflict,omitempty"`
	Candidates  []Candidate      `json:"candidates,omitempty"`
	Match       int64            `json:"match,omitempty"`
	Symbol      string           `json:"symbol,omitempty"`
	Activity    string           `json:"activity,omitempty"`
	Cash        *decimal.Decimal `json:"cash,omitempty"`
	Early       bool             `json:"early,omitempty"`
	Line        int              `json:"line"`
	Date        time.Time        `json:"date"`
	Amount      decimal.Decimal  `json:"amount"`
	Description string           `json:"description"`
	ExternalID  string           `json:"external_id,omitempty"`
	Status      ImportRowStatus  `json:"status"`
	Error       string           `json:"error,omitempty"`
	// Currency is set when the row is booked in money other than the account's.
	Currency string `json:"currency,omitempty"`
	// Confidence is the extractor's certainty (0–1) for this row. NeedsReview is
	// set when a new row's confidence is below reviewConfidenceThreshold, so the
	// UI can point it out.
	Confidence    float64   `json:"confidence"`
	NeedsReview   bool      `json:"needs_review"`
	Page          int       `json:"page,omitempty"`
	PostedDate    time.Time `json:"posted_date,omitzero"`
	SourceText    string    `json:"source_text,omitempty"`
	SourceLocator string    `json:"source_locator,omitempty"`
	MemoLines     []string  `json:"memo_lines,omitempty"`
	// Optional credit-card credit explanation and effective category for new
	// positive cash flows. Other accounts and rows leave these empty.
	CategoryID   *int64          `json:"category_id,omitempty"`
	CategoryName string          `json:"category_name,omitempty"`
	CategorySlug string          `json:"category_slug,omitempty"`
	CardCredit   *CardCreditInfo `json:"card_credit,omitempty"`
}

// ImportResult summarizes a statement import attempt. On a preview run nothing
// is written and InsertedCount is 0; the counts let the UI render "N new, M
// duplicates, K errors" before the user commits. ReviewCount is how many new
// rows need review.
type ImportResult struct {
	Version        string          `json:"version,omitempty"`
	Changes        []OpeningChange `json:"changes,omitempty"`
	EvidenceCount  int             `json:"evidence_count"`
	receipt        ImportReceipt
	Committed      bool                    `json:"committed"`
	Source         string                  `json:"source"`
	Mapping        ingestion.ColumnMapping `json:"mapping"`
	Headers        []string                `json:"headers"`
	TotalRows      int                     `json:"total_rows"`
	NewCount       int                     `json:"new_count"`
	DuplicateCount int                     `json:"duplicate_count"`
	ErrorCount     int                     `json:"error_count"`
	ReviewCount    int                     `json:"review_count"`
	InsertedCount  int                     `json:"inserted_count"`
	Rows           []ImportRowResult       `json:"rows"`
	// AI-extraction fields (ADR-0019 §7), zero/nil for deterministic CSV:
	//   JobID      — the staged ingestion_job; pass to CommitJob to apply.
	//   Reconciled — nil when no statement total was detected; else whether the
	//                row sum matched one.
	//   RowSum     — signed decimal sum of valid rows, for the UI to display.
	//   DocTotals  — statement totals the extractor detected.
	JobID      *int64   `json:"job_id,omitempty"`
	Reconciled *bool    `json:"reconciled,omitempty"`
	RowSum     string   `json:"row_sum,omitempty"`
	DocTotals  []string `json:"doc_totals,omitempty"`
	// DuplicateOf is set when byte-identical document content was already
	// committed into this account (#376). Informational: row-level dedup still
	// prevents double-inserts.
	DuplicateOf *PriorImport `json:"duplicate_of,omitempty"`
	// Statement snapshots and remaining differences. Saving a report
	// does not create a reconciling transaction.
	Positions           []PositionPreview `json:"positions,omitempty"`
	ClosingBalance      *BalancePreview   `json:"closing_balance,omitempty"`
	PositionsReconciled int               `json:"positions_reconciled,omitempty"`
	AdjustmentsWritten  int               `json:"adjustments_written,omitempty"`
	// Statement is the preview metadata/source checks for AI extraction
	// (#960).
	Statement *ingestion.StatementMetadata `json:"statement,omitempty"`
}

type importLine struct {
	row        ingestion.ParsedRow
	result     ImportRowResult
	asset      int64
	tx         model.Transaction
	evidence   ActivityEvidence
	repeat     bool
	cardCredit bool
}

func (s *TransactionService) ImportStatement(ctx context.Context, userID, accountID int64, ext *ingestion.Extraction, commit bool) (*ImportResult, error) {
	var res *ImportResult
	var err error
	if commit {
		err = s.inTx(ctx, func(ts *TransactionService) error {
			var runErr error
			res, runErr = ts.importStatement(ctx, userID, accountID, ext, true, nil, nil)
			return runErr
		})
	} else {
		res, err = s.importStatement(ctx, userID, accountID, ext, false, nil, nil)
	}
	if err == nil && commit && res != nil && res.InsertedCount > 0 {
		NotifyClassificationWork()
	}
	return res, err
}

func buildImportTxn(userID int64, account *model.Account, source string, row ingestion.ParsedRow, eid string, compiled []categorization.CompiledRule, jobID *int64) model.Transaction {
	eidCopy := eid
	t := model.Transaction{
		UserID:          userID,
		AccountID:       account.ID,
		AssetID:         account.PrimaryQuoteAssetID,
		Kind:            model.KindFlow,
		Amount:          row.Amount,
		TransactionDate: row.Date,
		Source:          source,
		ExternalID:      &eidCopy,
		ImportJobID:     jobID,
	}
	if desc := strings.TrimSpace(row.Description); desc != "" {
		t.Description = &desc
	}
	// No user-picked category on import — let rules categorize. Apply is a
	// no-op when compiled is empty, leaving the row uncategorized.
	if row.Cash == nil {
		t.FillDescriptionClean()
	}
	categorization.Apply(&t, compiled)
	return t
}

// dedupKey is the content signature for a row, normalized so trivial
// whitespace differences don't defeat dedup.
func dedupKey(row ingestion.ParsedRow) string {
	return strings.Join([]string{
		row.Date.Format("2006-01-02"),
		row.Amount.String(),
		strings.ToLower(strings.TrimSpace(row.Description)),
	}, "|")
}

// importExternalID hashes the content key + occurrence index into a short,
// stable id, prefixed by source so the same statement re-imported as a
// different format doesn't masquerade as a duplicate. 8 bytes (16 hex chars)
// is ample collision resistance for a single account's statement history.
func importExternalID(source, base string, occurrence int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d", base, occurrence)))
	return source + ":" + hex.EncodeToString(sum[:8])
}

func (s *TransactionService) importStatement(ctx context.Context, uid, aid int64, ext *ingestion.Extraction, commit bool, jobID *int64, choices map[string]int64) (*ImportResult, error) {
	a, err := s.fetchOwnedAccount(ctx, uid, aid)
	if err != nil {
		return nil, err
	}
	b, err := readBook(ctx, s.db, uid, aid, commit)
	if err != nil {
		return nil, err
	}
	source := ext.Source
	if source == "" {
		source = "csv"
	}
	r := &ImportResult{Source: source, Committed: commit, Mapping: ext.Mapping, Headers: ext.Headers, Rows: []ImportRowResult{}, TotalRows: len(ext.Rows), Statement: ext.Statement}
	opt := s.review
	opt.Version = ""
	opt.Preview = false
	r.Version = checksum(uid, aid, s.documentHash, source, ext.Rows, ext.Positions, ext.ClosingBalance, ext.ClosingBalanceAt, opt, b)
	if commit && s.review.Version != "" && r.Version != s.review.Version {
		return nil, ErrDifferenceChanged
	}
	var rules []categorization.CompiledRule
	if s.ruleRepo != nil {
		raw, err := s.ruleRepo.List(ctx, uid)
		if err != nil {
			return nil, err
		}
		rules = categorization.Compile(raw)
	}
	if ext.ClosingBalance != nil && s.assetRepo != nil {
		portfolio, err := s.statementMayIncludeSecurities(ctx, a, ext)
		if err != nil {
			return nil, err
		}
		if portfolio {
			copy := *ext
			copy.ClosingBalance = nil
			if ext.ClosingBalanceAt != nil {
				copy.Rows = append(slices.Clone(ext.Rows), ingestion.ParsedRow{Line: -1, Date: *ext.ClosingBalanceAt, Amount: *ext.ClosingBalance, Activity: "valuation", Confidence: 1})
			}
			ext = &copy
		}
	}
	stated := ""
	if ext.Statement != nil {
		stated = ext.Statement.Currency
	}
	if a.Currency == "" && s.assetRepo != nil && (stated != "" || slices.ContainsFunc(ext.Rows, func(r ingestion.ParsedRow) bool { return r.Currency != "" })) {
		quote, err := s.assetRepo.GetByID(ctx, a.PrimaryQuoteAssetID)
		if err != nil {
			return nil, err
		}
		a.Currency = quote.Symbol
	}
	// The closing balance is stated in the statement's own currency. Without a
	// known asset for that currency there is nothing to compare it with.
	closing := a.PrimaryQuoteAssetID
	if stated != "" && !strings.EqualFold(stated, a.Currency) {
		currency, err := s.cashAsset(ctx, stated)
		if err != nil {
			return nil, err
		}
		if currency != nil {
			closing = currency.ID
		} else if ext.ClosingBalance != nil {
			copy := *ext
			copy.ClosingBalance = nil
			ext = &copy
		}
	}
	lines := make([]importLine, len(ext.Rows))
	ids := make([]string, 0, len(lines))
	refs := map[string]int{}
	occ := map[string]int{}
	for i, row := range ext.Rows {
		if row.Reference != "" && !row.Report() {
			refs[row.Reference]++
		}
		base := dedupKey(row)
		if s.documentHash != "" && s.db != nil {
			base = checksum(s.documentHash, row.Line, base, row.Symbol)
		}
		eid := importExternalID(source, base, occ[base])
		occ[base]++
		ids = append(ids, eid)
		l := &lines[i]
		l.row = row
		l.asset = a.PrimaryQuoteAssetID
		if row.Currency == "" && row.Symbol == "" && row.Cash == nil {
			row.Currency = stated
		}
		if row.Valid() && row.Currency != "" && !strings.EqualFold(row.Currency, a.Currency) {
			// Money in another currency is booked in that currency, whatever
			// currency the account itself uses.
			currency, err := s.rowCurrency(ctx, row)
			if err != nil {
				return nil, err
			}
			if currency == nil {
				l.row.Err = fmt.Sprintf("%s differs from the account's %s", row.Currency, a.Currency)
			} else {
				l.asset = currency.ID
			}
		}
		if l.row.Valid() && row.Symbol != "" {
			if !model.IsPortfolioAccountType(a.AccountType) || s.assetRepo == nil {
				l.row.Err = "Select an investment account for asset units"
			} else {
				asset, err := s.resolveAsset(ctx, row.Symbol, row.AssetKind)
				if errors.Is(err, errAmbiguousAsset) {
					l.row.Err = err.Error()
				} else if err != nil {
					return nil, err
				}
				if asset == nil && l.row.Valid() && !slices.Contains(positionAssetKinds, row.AssetKind) {
					l.row.Err = "Specify the asset kind for new symbols"
				}
				if asset == nil && commit && l.row.Valid() {
					asset, err = s.assetRepo.EnsureBySymbolKind(ctx, row.Symbol, row.AssetKind, row.Symbol)
					if err != nil {
						return nil, err
					}
				}
				if asset == nil {
					l.asset = 0
				} else {
					l.asset = asset.ID
				}
			}
		}
		l.result = ImportRowResult{Line: row.Line, Date: row.Date, Amount: row.Amount, Activity: row.Activity, Symbol: row.Symbol, Cash: row.Cash, Description: row.Description, Confidence: row.Confidence, ExternalID: eid, Page: row.Page, PostedDate: row.PostedDate, SourceText: row.SourceText, SourceLocator: row.SourceLocator, MemoLines: row.MemoLines}
		if row.Symbol == "" && l.asset != a.PrimaryQuoteAssetID {
			l.result.Currency = strings.ToUpper(row.Currency)
		}
		l.tx = buildImportTxn(uid, a, source, row, eid, rules, jobID)
		l.tx.AssetID = l.asset
		l.evidence = ActivityEvidence{UserID: uid, AccountID: aid, Source: source, SourceKey: checksum(s.documentHash, row.Line), Digest: checksum(row), JobID: jobID, Line: row.Line, AssetID: l.asset, Amount: row.Amount, Posted: row.Date}
	}
	existing, err := s.repo.ExistingExternalIDs(ctx, uid, aid, ids)
	if err != nil {
		return nil, err
	}
	used := map[int64]bool{}
	// An owner's choice keeps its entry even when an earlier line would
	// otherwise claim it automatically.
	chosen := map[int64]bool{}
	for _, id := range opt.Matches {
		chosen[id] = id > 0
	}
	// Lines that no exact link settles: rest is all of them, and free those
	// that may still pair with an entry by amount, day and name.
	var rest, free []int
	assets := []int64{}
	for i := range lines {
		l := &lines[i]
		row, rr, e := l.row, &l.result, &l.evidence
		if !row.Valid() {
			rr.Status, rr.Error = ImportError, row.Err
			continue
		}
		if !slices.Contains(assets, l.asset) {
			assets = append(assets, l.asset)
		}
		if prior := b.link(source, e.SourceKey); prior != nil {
			l.repeat = true
			rr.Status = ImportDuplicate
			if prior.TransactionID != nil {
				rr.Match = *prior.TransactionID
				used[rr.Match] = true
			}
			if prior.Digest != e.Digest {
				rr.Status, rr.Error = ImportError, "Different extraction for an existing source line"
			}
			continue
		}
		if _, ok := existing[rr.ExternalID]; ok {
			// Re-attaching a file after Undo needs a live link when a
			// different source or edit kept its original posting alive.
			if s.db != nil && s.documentHash != "" {
				for _, entry := range b.Rows {
					if entry.ExternalID != nil && *entry.ExternalID == rr.ExternalID && entry.AssetID == l.asset {
						rr.Status, rr.Match = ImportDuplicate, entry.ID
						e.TransactionID = &rr.Match
						used[entry.ID] = true
						break
					}
				}
				if rr.Match > 0 {
					continue
				}
			}
			rr.Status = ImportDuplicate
			l.repeat = true
			continue
		}
		if row.Report() {
			rr.Status = ImportReport
			continue
		}
		rr.Candidates = e.candidates(b.Rows)
		choice, explicit := opt.Matches[row.Line]
		if id, known := b.reference(uid, aid, row.Reference); known || refs[row.Reference] > 1 {
			match := slices.ContainsFunc(rr.Candidates, func(c Candidate) bool { return c.ID == id && !c.Pending })
			if !match || used[id] || refs[row.Reference] > 1 || !sameTrade(b, b.row(id), row.Cash) {
				rr.Candidates = nil
				rr.Status, rr.Conflict, rr.Error = ImportReviewRow, true, "Conflicting transaction ID. Check the original and revised details."
				continue
			}
			// This exact ID and both sides of the posting agree.
			rr.Candidates = nil
			rr.Status, rr.Match = ImportDuplicate, id
			e.TransactionID = &rr.Match
			used[id] = true
			continue
		}
		if choice > 0 {
			t := b.row(choice)
			if used[choice] || !slices.ContainsFunc(rr.Candidates, func(c Candidate) bool { return c.ID == choice && !c.Pending }) || !sameTrade(b, t, row.Cash) {
				return nil, ErrDifferenceChanged
			}
			used[choice] = true
			rr.Status, rr.Match = ImportDuplicate, choice
			e.TransactionID = &rr.Match
			continue
		}
		rest = append(rest, i)
		if !explicit && row.Cash == nil {
			free = append(free, i)
		}
	}
	names := make([]string, len(free))
	available := make([][]Candidate, len(free))
	for n, i := range free {
		names[n] = lines[i].row.Description
		for _, c := range lines[i].result.Candidates {
			if !c.Pending && !used[c.ID] && !chosen[c.ID] && sameTrade(b, b.row(c.ID), nil) {
				available[n] = append(available[n], c)
			}
		}
	}
	for n, id := range pairByName(names, available) {
		if id != 0 {
			l := &lines[free[n]]
			l.result.Status, l.result.Match = ImportDuplicate, id
			l.evidence.TransactionID = &l.result.Match
		}
	}
	for _, i := range rest {
		l := &lines[i]
		row, rr := l.row, &l.result
		if rr.Match > 0 {
			continue
		}
		choice, explicit := opt.Matches[row.Line]
		opening, anchor, protected := b.opening(l.asset)
		rr.Early = opening != nil && beforeDay(row.Date, anchor)
		sameDay := opening != nil && row.Date.Format(time.DateOnly) == anchor.Format(time.DateOnly)
		rr.Early = rr.Early || sameDay
		reviewCandidates := choice == 0 && (explicit || row.Cash != nil)
		if (protected && opening == nil) || (reviewCandidates && len(rr.Candidates) > 0) || (choice == 0 && sameDay && !slices.Contains(opt.Excluded, row.Line)) {
			rr.Status = ImportReviewRow
			rr.Error = "Check the matching entry or cutoff"
			continue
		}
		if sameDay && !slices.Contains(opt.Excluded, row.Line) {
			rr.Status, rr.Error = ImportReviewRow, "Same-day coverage is unknown"
			rr.Early = true
			continue
		}
		rr.Status = ImportNew
	}
	// Plan both sides of a trade before writing either leg. If one side
	// must be deferred, recompute without that trade on the other side.
	legs := slices.Clone(lines)
	for _, l := range lines {
		if l.row.Cash == nil {
			continue
		}
		l.asset = a.PrimaryQuoteAssetID
		l.row.Amount = *l.row.Cash
		l.tx.Amount = *l.row.Cash
		l.tx.AssetID = l.asset
		if l.result.Match > 0 {
			if t := b.row(l.result.Match); t != nil && t.TransferPairID != nil {
				l.result.Match = *t.TransferPairID
			}
		}
		legs = append(legs, l)
	}
	if ext.ClosingBalance != nil && ext.ClosingBalanceAt != nil {
		legs = append(legs, importLine{asset: closing, row: ingestion.ParsedRow{Line: -1, Activity: "closing", Amount: *ext.ClosingBalance, Date: *ext.ClosingBalanceAt}})
	}
	if len(legs) > len(lines) && !slices.Contains(assets, a.PrimaryQuoteAssetID) {
		assets = append(assets, a.PrimaryQuoteAssetID)
	}
	if ext.ClosingBalance != nil && !slices.Contains(assets, closing) {
		assets = append(assets, closing)
	}
	for {
		r.Changes = nil
		for _, asset := range assets {
			if v := b.planOpening(asset, legs, opt); v != nil {
				r.Changes = append(r.Changes, *v)
			}
		}
		deferred := map[int]string{}
		for _, l := range legs {
			if l.result.Status == ImportReviewRow {
				deferred[l.row.Line] = l.result.Error
			}
		}
		again := false
		for i := range legs {
			l := &legs[i]
			if msg, ok := deferred[l.row.Line]; ok && l.result.Status == ImportNew {
				l.result.Status, l.result.Error = ImportReviewRow, msg
				again = true
			}
		}
		if !again {
			break
		}
	}
	for i := range lines {
		lines[i].result = legs[i].result
	}
	if err = s.classifyCardCredits(ctx, a, uid, lines, choices); err != nil {
		return nil, err
	}
	if commit && (len(r.Changes) > 0 || len(opt.Matches) > 0 || len(opt.Excluded) > 0) && s.review.Version == "" {
		return nil, ErrDifferenceChanged
	}
	newSum := decimal.Zero
	for i := range lines {
		l := &lines[i]
		rr := &l.result
		switch rr.Status {
		case ImportError:
			r.ErrorCount++
		case ImportNew:
			r.NewCount++
			if l.asset == closing && (ext.ClosingBalanceAt == nil || !beforeDay(*ext.ClosingBalanceAt, l.row.Date)) {
				newSum = newSum.Add(rr.Amount)
			}
			if rr.Cash != nil && closing == a.PrimaryQuoteAssetID && (ext.ClosingBalanceAt == nil || !beforeDay(*ext.ClosingBalanceAt, l.row.Date)) {
				newSum = newSum.Add(*rr.Cash)
			}
		case ImportDuplicate:
			r.DuplicateCount++
		}
		if !l.repeat && rr.Status != ImportError {
			r.EvidenceCount++
			if rr.Confidence < reviewConfidenceThreshold {
				rr.NeedsReview = true
				r.ReviewCount++
			}
		}
		r.Rows = append(r.Rows, *rr)
	}
	if !commit {
		for _, v := range r.Changes {
			if v.Blocked == "" && v.AssetID == closing {
				newSum = newSum.Add(v.After.Sub(v.Before))
				for _, adj := range v.Adjustments {
					if ext.ClosingBalanceAt == nil || !beforeDay(*ext.ClosingBalanceAt, adj.Day) {
						newSum = newSum.Add(adj.After.Sub(adj.Before))
					}
				}
			}
		}
		if err = s.previewPositions(ctx, uid, a, closing, ext, newSum, r); err != nil {
			return nil, err
		}
		return r, nil
	}
	r.receipt.Version = r.Version
	r.receipt.Review = opt
	if err = s.postImport(ctx, a, lines, r); err != nil {
		return nil, err
	}
	if err = s.commitPositions(ctx, uid, a, closing, ext, r, jobID); err != nil {
		return nil, err
	}
	return r, nil
}

// rowCurrency finds the money a cash row is stated in. A trade settles in the
// account's own currency, so one stated in another has no asset here.
func (s *TransactionService) rowCurrency(ctx context.Context, row ingestion.ParsedRow) (*model.Asset, error) {
	if row.Symbol != "" || row.Cash != nil {
		return nil, nil
	}
	return s.cashAsset(ctx, row.Currency)
}

func (s *TransactionService) cashAsset(ctx context.Context, code string) (*model.Asset, error) {
	if s.assetRepo == nil {
		return nil, nil
	}
	currency, err := s.assetRepo.GetBySymbolKind(ctx, strings.ToUpper(code), model.AssetKindFiat)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, nil
	}
	return currency, err
}

func sameTrade(b accountBook, t *model.Transaction, cash *decimal.Decimal) bool {
	if t == nil {
		return false
	}
	if cash == nil {
		return t.Kind != model.KindTradeLeg
	}
	if t.Kind != model.KindTradeLeg || t.TransferPairID == nil {
		return false
	}
	other := b.row(*t.TransferPairID)
	return other != nil && other.Amount.Equal(*cash)
}

// Confirmation of a deferred occurrence uses the same posting path as an
// initial import. A trade always has reciprocal security and cash legs.
func (s *TransactionService) createActivity(ctx context.Context, quote int64, t *model.Transaction, amount *decimal.Decimal) ([]*model.Transaction, error) {
	if amount == nil {
		return []*model.Transaction{t}, s.repo.Create(ctx, t)
	}
	if t.AssetID == quote || t.ExternalID == nil || t.Amount.IsZero() || amount.Sign() != -t.Amount.Sign() {
		return nil, ErrDifferenceChanged
	}
	cash := *t
	eid := *t.ExternalID + ":cash"
	cash.AssetID, cash.Amount, cash.ExternalID = quote, *amount, &eid
	if t.PlaidTransactionID != nil {
		id := *t.PlaidTransactionID + ":cash"
		cash.PlaidTransactionID = &id
	}
	t.Kind, cash.Kind = model.KindTradeLeg, model.KindTradeLeg
	return []*model.Transaction{t, &cash}, s.repo.CreateTradePair(ctx, t, &cash)
}

func (s *TransactionService) postImport(ctx context.Context, a *model.Account, lines []importLine, r *ImportResult) error {
	organizer := ImportOrganizer(ctx, s.db, a.UserID)
	touched := map[int64]bool{}
	for i := range lines {
		l := &lines[i]
		if l.repeat || l.result.Status == ImportError {
			continue
		}
		e := &l.evidence
		switch l.result.Status {
		case ImportNew:
			t := &l.tx
			if l.row.Cash == nil && !l.cardCredit {
				organizer.FinishImport(t)
			}
			entries, err := s.createActivity(ctx, a.PrimaryQuoteAssetID, t, l.row.Cash)
			if err != nil {
				return err
			}
			r.InsertedCount += len(entries)
			e.Decision = "created"
			e.TransactionID = &t.ID
			for _, entry := range entries {
				touched[entry.AssetID] = true
				d := BookedEntry{ID: entry.ID, Updated: entry.UpdatedAt}
				for _, v := range r.Changes {
					if v.Blocked == "" && v.AssetID == entry.AssetID && beforeDay(entry.TransactionDate, v.Anchor) && !slices.Contains(s.review.Excluded, l.row.Line) {
						d.OpeningID, d.Anchor = v.ID, v.Anchor
					}
				}
				r.receipt.Booked = append(r.receipt.Booked, d)
			}
		case ImportDuplicate:
			e.Decision = "linked"
		case ImportReport:
			e.Decision = "report"
			if s.db != nil && (l.row.Activity == "closing" || l.row.Activity == "position") {
				if err := repository.NewBalanceObservationRepository(s.db).Insert(ctx, &model.AccountBalanceObservation{UserID: a.UserID, AccountID: a.ID, AssetID: l.asset, AsOf: l.row.Date, ObservedQuantity: l.row.Amount, Source: "statement", ReportKind: l.row.Activity, ImportJobID: e.JobID}); err != nil {
					return err
				}
				touched[l.asset] = true
				r.PositionsReconciled++
			}
		default:
			e.Decision = "review"
			if l.result.Conflict {
				e.Decision = "conflict"
			}
		}
		if s.db != nil && e.JobID != nil {
			if err := e.save(ctx, s.db, l.row); err != nil {
				return err
			}
		}
	}
	for _, v := range r.Changes {
		if v.Blocked != "" || !v.changed() {
			continue
		}
		if err := s.writeRevision(ctx, a, v); err != nil {
			return err
		}
		touched[v.AssetID] = true
		r.receipt.Changes = append(r.receipt.Changes, v)
	}
	for id := range touched {
		if err := s.refreshPosition(ctx, a.UserID, a.ID, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *TransactionService) writeRevision(ctx context.Context, a *model.Account, v OpeningChange) error {
	write := func(c Revision, kind string, day time.Time) error {
		result := s.db.WithContext(ctx).Model(&model.Transaction{}).Where("user_id=? AND account_id=? AND asset_id=? AND id=? AND kind=? AND amount=? AND transaction_date=?::date", a.UserID, a.ID, v.AssetID, c.ID, kind, c.Before, c.Day).Updates(map[string]any{"amount": c.After, "transaction_date": day})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrDifferenceChanged
		}
		return nil
	}
	if err := write(v.Revision, model.KindOpeningBalance, v.Start); err != nil {
		return err
	}
	for _, a := range v.Adjustments {
		if !a.Before.Equal(a.After) {
			if err := write(a.Revision, model.KindAdjustment, a.Day); err != nil {
				return err
			}
		}
	}
	return nil
}
