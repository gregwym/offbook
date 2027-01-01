package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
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
	Conflict   bool        `json:"conflict,omitempty"`
	Candidates []Candidate `json:"candidates,omitempty"`
	Match      int64       `json:"match,omitempty"`
	// Together are the lines whose shares add up to what another source
	// recorded, this line included.
	Together []int `json:"together,omitempty"`
	// Restored: the matching entry was left out before and counts again.
	Restored bool `json:"restored,omitempty"`
	// Listed is how many units the line of the file has when the ledger has
	// some of them already. Amount and Cash are then what is added.
	Listed   *decimal.Decimal `json:"listed,omitempty"`
	Symbol   string           `json:"symbol,omitempty"`
	Activity string           `json:"activity,omitempty"`
	Cash     *decimal.Decimal `json:"cash,omitempty"`
	// OriginalAmount is the printed signed cash on a pending activity row whose
	// Amount is showing asset units, kept for the preview only.
	OriginalAmount *decimal.Decimal `json:"original_amount,omitempty"`
	// NeedsActivity marks a row whose values are readable but whose activity
	// still has to be chosen in the preview before it can be imported.
	NeedsActivity bool `json:"needs_activity,omitempty"`
	// ActivityFromAI marks an activity the AI explanation chose for this row,
	// so the preview can replay that decision on commit without another call.
	ActivityFromAI bool `json:"activity_from_ai,omitempty"`
	// StatedActivity is the file's own word for a line of money when nothing
	// could tell which activity it means. It does not hold back the import.
	StatedActivity string `json:"stated_activity,omitempty"`
	Early          bool   `json:"early,omitempty"`
	// SameDay: the bank reported a balance that day, before or after this line.
	SameDay     bool            `json:"same_day,omitempty"`
	Line        int             `json:"line"`
	Date        time.Time       `json:"date"`
	Amount      decimal.Decimal `json:"amount"`
	Description string          `json:"description"`
	Status      ImportRowStatus `json:"status"`
	Error       string          `json:"error,omitempty"`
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
	// CardCredit is set for new money in on a credit card.
	CardCredit *CardCreditInfo `json:"card_credit,omitempty"`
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
	Samples        []ingestion.SampleRow   `json:"samples,omitempty"`
	TotalRows      int                     `json:"total_rows"`
	NewCount       int                     `json:"new_count"`
	DuplicateCount int                     `json:"duplicate_count"`
	ErrorCount     int                     `json:"error_count"`
	ReviewCount    int                     `json:"review_count"`
	InsertedCount  int                     `json:"inserted_count"`
	Rows           []ImportRowResult       `json:"rows"`
	// Notes are the lines of the file that are no transaction. They are not
	// among the rows.
	Notes []ingestion.NoteLine `json:"notes,omitempty"`
	//   JobID      — the staged ingestion_job; pass to CommitJob to apply.
	//   Reconciled — nil when no statement total was detected; else whether the
	//                row sum matched one.
	//   RowSum     — signed decimal sum of valid rows, for the UI to display.
	//   DocTotals  — statement totals the extractor detected.
	JobID      *int64 `json:"job_id,omitempty"`
	Reconciled *bool  `json:"reconciled,omitempty"`
	// TotalsProveRows is true only when the statement's own printed figures
	// prove that every row was read: net change, opening plus closing, or
	// money in and out and their counts (ingestion.RowsAddUp), or a loan's
	// printed principal paid in the period. It is what Ready rule 1 and the
	// single-preview hint hiding use.
	TotalsProveRows bool     `json:"totals_prove_rows,omitempty"`
	RowSum          string   `json:"row_sum,omitempty"`
	DocTotals       []string `json:"doc_totals,omitempty"`
	// ReconcileDifference is the gap to the statement total when Reconciled is
	// false and the statement's own notices do not name one.
	ReconcileDifference string `json:"reconcile_difference,omitempty"`
	// Statement snapshots and remaining differences. Saving a report
	// does not create a reconciling transaction.
	Positions      []PositionPreview `json:"positions,omitempty"`
	Absent         []AbsentHolding   `json:"absent,omitempty"`
	ClosingBalance *BalancePreview   `json:"closing_balance,omitempty"`
	// Checks compares opening + changes with the closing of each asset.
	Checks []ingestion.AssetCheck `json:"checks,omitempty"`
	// Assets lists each security that a statement names without a ticker and the
	// asset it is booked to. AccountAssets are the holdings the owner can pick
	// from instead.
	Assets        []ImportAssetPreview `json:"assets,omitempty"`
	AccountAssets []AccountAssetChoice `json:"account_assets,omitempty"`
	// AssetTypes lists each symbol whose asset kind could not be taken from the
	// file or from one existing asset, once per symbol. Kind is set once the
	// owner chooses it; rows wait as new until then and commit is refused.
	AssetTypes []AssetTypePreview `json:"asset_types,omitempty"`
	// Renames are the symbols of a file that stand for another one, or could.
	Renames []SymbolRename `json:"renames,omitempty"`
	// Oversold are the securities that the import would take below zero. It
	// does not hold back the import.
	Oversold []Oversold `json:"oversold,omitempty"`
	// AIFailed says that AI was asked about the file and gave no answer for
	// "all" or "part" of it, and AIFailure why. What it left open waits for the
	// owner.
	AIFailed  string `json:"ai_failed,omitempty"`
	AIFailure string `json:"ai_failure,omitempty"`
	// NotListed are the entries a card or deposit statement does not list.
	NotListed *StatementReview `json:"not_listed,omitempty"`
	// Balance is what the import does to the balance of a cash account.
	Balance *BalanceChange `json:"balance,omitempty"`
	// Moved are the current holdings and cash of an investment account that
	// the import changes. Entries that the opening has already move nothing.
	Moved               []AssetMove `json:"moved,omitempty"`
	PositionsReconciled int         `json:"positions_reconciled,omitempty"`
	AdjustmentsWritten  int         `json:"adjustments_written,omitempty"`
	// Statement is the preview metadata/source checks for AI extraction
	// (#960).
	Statement *ingestion.StatementMetadata `json:"statement,omitempty"`
	// Loan is what a loan statement printed about its terms and payments.
	Loan *LoanPreview `json:"loan,omitempty"`
	// prepared is the extraction after loan reconciliation, for reconcile.
	prepared *ingestion.Extraction
}

type importLine struct {
	row ingestion.ParsedRow
	// read is the row that the digest covers.
	read     ingestion.ParsedRow
	result   ImportRowResult
	asset    int64
	tx       model.Transaction
	evidence ActivityEvidence
	repeat   bool
}

// renamed reports whether a line differs from its record only in what it is
// called. AI can read the same words differently the next time, and a line that
// is in the ledger keeps what it was imported as.
func (l importLine) renamed(prior *ActivityEvidence) bool {
	row := l.read
	row.Activity = prior.Original.Activity
	return checksum(row) == prior.Digest
}

func buildImportTxn(userID int64, account *model.Account, source string, row ingestion.ParsedRow, jobID *int64) model.Transaction {
	t := model.Transaction{
		UserID:          userID,
		AccountID:       account.ID,
		AssetID:         account.PrimaryQuoteAssetID,
		Kind:            model.KindFlow,
		Amount:          row.Amount,
		TransactionDate: row.Date,
		Source:          source,
		ImportJobID:     jobID,
	}
	if !row.PostedDate.IsZero() {
		t.PostedDate = &row.PostedDate
	}
	if desc := strings.TrimSpace(row.Description); desc != "" {
		t.Description = &desc
	}
	return t
}

func (s *TransactionService) importStatement(ctx context.Context, uid, aid int64, ext *ingestion.Extraction, commit bool, jobID *int64, choices map[string]int64) (*ImportResult, error) {
	a, err := s.accountWithHidden(ctx, uid, aid)
	if err != nil {
		return nil, err
	}
	b, err := s.readAccountBook(ctx, uid, aid, commit)
	if err != nil {
		return nil, err
	}
	// A statement can name a company instead of a ticker.
	var assetViews []ImportAssetPreview
	var accountAssets []AccountAssetChoice
	if namesSecurities(ext) && model.IsPortfolioAccountType(a.AccountType) && s.assetRepo != nil && s.db != nil {
		if ext, assetViews, accountAssets, err = s.resolveStatementAssets(ctx, a, ext, b); err != nil {
			return nil, err
		}
		if commit && slices.ContainsFunc(assetViews, func(v ImportAssetPreview) bool { return v.NeedsConfirmation }) {
			return nil, ErrAssetUnconfirmed
		}
	}
	source := ext.Source
	if source == "" {
		source = "csv"
	}
	var loanPreview *LoanPreview
	var loanDetails *ingestion.LoanDetails
	var prepared *ingestion.Extraction
	if a.AccountType == "loan" && ext.Loan != nil {
		previous, _ := s.loanTermsFor(ctx, uid, aid)
		owner, err := s.ownerLoanPaymentsFor(ctx, uid, aid)
		if err != nil {
			return nil, err
		}
		details, preview, rows, issues := prepareLoanImport(ext, previous, owner)
		loanPreview, loanDetails = preview, details
		copied := *ext
		copied.Loan, copied.Rows = details, rows
		if copied.Statement != nil {
			meta := *copied.Statement
			kept := make([]ingestion.StatementIssue, 0, len(meta.Issues))
			for _, issue := range meta.Issues {
				// Totals and balance notices are worked out again from the
				// prepared extraction below, so older previews reopen under the
				// current rules without being read again (#1258).
				if issue.Code == "unbalanced" {
					continue
				}
				kept = append(kept, issue)
			}
			meta.Issues = append(filterLoanStatementIssues(kept, details, issues), issues...)
			copied.Statement = &meta
		}
		ext = &copied
		if ext.Statement != nil {
			_, notices := ingestion.CheckTotals(ext)
			if len(notices) > 0 {
				meta := *ext.Statement
				meta.Issues = append(meta.Issues, notices...)
				ext.Statement = &meta
			}
		}
		prepared = ext
	}
	r := &ImportResult{Source: source, Committed: commit, Mapping: ext.Mapping, Headers: ext.Headers, Samples: ext.Samples, Rows: []ImportRowResult{}, Notes: ext.Notes, TotalRows: len(ext.Rows), Statement: ext.Statement, Assets: assetViews, AccountAssets: accountAssets, Loan: loanPreview, prepared: prepared}
	opt := s.review
	opt.Version = ""
	opt.Preview = false
	if !s.omitImportVersion || commit {
		r.Version = importVersionChecksum(uid, aid, s.documentHash, source, ext, opt, b)
	}
	if commit && s.review.Version != "" && r.Version != s.review.Version {
		return nil, ErrDifferenceChanged
	}
	// Statements decide the balance of a cash account by themselves (ADR 0051).
	// An investment account is worth its holdings, so its opening still needs
	// the owner's evidence.
	settled := s.db != nil && !model.IsPortfolioAccountType(a.AccountType)
	if ext.ClosingBalance != nil && source == "csv" {
		copy := *ext
		if !settled {
			// The activity of an investment account shows its cash alone.
			copy.ClosingBalance, copy.ClosingBalanceAt = nil, nil
		} else if ext.ClosingBalanceUnsigned && model.IsLiabilityAccountType(a.AccountType) && ext.ClosingBalance.IsPositive() {
			owed := ext.ClosingBalance.Neg()
			copy.ClosingBalance = &owed
		}
		ext = &copy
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
	} else if source == "csv" && ext.ClosingBalance != nil {
		if i := slices.IndexFunc(ext.Rows, ingestion.ParsedRow.Valid); i >= 0 {
			stated = ext.Rows[i].Currency
		}
	}
	if a.Currency == "" && s.assetRepo != nil && (stated != "" || slices.ContainsFunc(ext.Rows, func(r ingestion.ParsedRow) bool { return r.Currency != "" })) {
		quote, err := s.assetByID(ctx, a.PrimaryQuoteAssetID)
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
	keys := make([]string, 0, len(lines))
	refs := map[string]int{}
	// Each symbol whose kind the owner has to choose (or already chose in this
	// preview) is listed once, in the order its rows appear.
	listedAssetTypes := map[string]bool{}
	recordAssetType := func(symbol, name, kind string) {
		if listedAssetTypes[symbol] {
			return
		}
		listedAssetTypes[symbol] = true
		r.AssetTypes = append(r.AssetTypes, AssetTypePreview{Symbol: symbol, Name: name, Kind: kind})
	}
	assetName := func(symbol string) string {
		if i := slices.IndexFunc(assetViews, func(v ImportAssetPreview) bool { return v.Symbol == symbol && v.Name != "" }); i >= 0 {
			return assetViews[i].Name
		}
		return ext.Names[symbol]
	}
	var renames map[string]string
	if source == "csv" {
		r.Renames, renames = b.renames(ext, s.review.Symbols)
	}
	// Asset kinds are settled for the whole file before any asset is created:
	// a kind named on one row must not silently settle another row that needs
	// the owner's choice.
	type pendingAsset struct{ symbol, kind, display string }
	creations := map[string]int{}
	var pendingAssets []pendingAsset
	lineAsset := make([]int, len(ext.Rows))
	for i := range lineAsset {
		lineAsset[i] = -1
	}
	for i, row := range ext.Rows {
		if row.Reference != "" && !row.Report() {
			refs[row.Reference]++
		}
		l := &lines[i]
		l.row = row
		l.asset = a.PrimaryQuoteAssetID
		sourceKey := checksumSourceKey(s.documentHash, row.Line)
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
			} else if prior := b.link(source, sourceKey); prior != nil && prior.AssetID != 0 {
				// A line already booked from this file keeps its asset and is
				// recognized as a duplicate even when its symbol now has more
				// than one kind to choose from.
				l.asset = prior.AssetID
			} else {
				symbol := cmp.Or(renames[row.Symbol], row.Symbol)
				sourceKind := row.AssetKind
				if !slices.Contains(positionAssetKinds, sourceKind) {
					sourceKind = ""
				}
				kind := sourceKind
				if kind == "" {
					kind = assetKindChoice(s.review.AssetKinds, symbol)
				}
				var asset *model.Asset
				var err error
				needsChoice := false
				if kind != "" {
					asset, err = s.resolveAsset(ctx, symbol, kind)
					if err != nil {
						return nil, err
					}
					if sourceKind == "" {
						recordAssetType(symbol, assetName(symbol), kind)
					}
				} else {
					asset, err = s.resolveAsset(ctx, symbol, "")
					if errors.Is(err, errAmbiguousAsset) {
						// Several existing assets share this symbol; the owner
						// chooses which one this file means.
						asset, err = nil, nil
					}
					if err != nil {
						return nil, err
					}
					if asset == nil {
						needsChoice = true
						recordAssetType(symbol, assetName(symbol), "")
					}
				}
				if !needsChoice && asset == nil && commit {
					// Create assets only after every row has been checked for a
					// pending kind, so row order cannot change the outcome.
					key := symbol + "\x00" + kind
					idx, ok := creations[key]
					if !ok {
						pendingAssets = append(pendingAssets, pendingAsset{symbol, kind, cmp.Or(assetName(symbol), symbol)})
						idx = len(pendingAssets) - 1
						creations[key] = idx
					}
					lineAsset[i] = idx
				}
				if asset == nil {
					l.asset = 0
				} else {
					l.asset = asset.ID
				}
			}
		}
		l.result = ImportRowResult{Line: row.Line, Date: row.Date, Amount: row.Amount, Activity: cmp.Or(row.Kind(), row.Activity), Symbol: row.Symbol, Cash: row.Cash, OriginalAmount: row.OriginalAmount, Description: row.Description, Confidence: row.Confidence, Page: row.Page, PostedDate: row.PostedDate, SourceText: row.SourceText, SourceLocator: row.SourceLocator, MemoLines: row.MemoLines, NeedsActivity: source == "csv" && row.Err != "" && row.ActivityUnresolved}
		if model.IsPortfolioAccountType(a.AccountType) && l.row.Undecided() {
			l.result.StatedActivity = row.Stated
		}
		if to := renames[row.Symbol]; to != "" && l.result.Symbol != "" && b.link(source, sourceKey) == nil {
			l.result.Symbol = to
		}
		if row.Symbol == "" && l.asset != a.PrimaryQuoteAssetID {
			l.result.Currency = strings.ToUpper(row.Currency)
		}
		l.read = row
		l.tx = buildImportTxn(uid, a, source, row, jobID)
		l.tx.AssetID = l.asset
		// A summary is not written to the ledger, so a row's digest is only
		// needed when an earlier link or an undone entry is checked against it.
		digest := ""
		if !s.summaryOnly {
			digest = checksum(row)
		}
		l.evidence = ActivityEvidence{Original: l.row, SourceRecord: model.SourceRecord{
			UserID: uid, AccountID: &aid, Source: source, SourceKey: sourceKey, Digest: digest, ReferenceDigest: referenceDigest(uid, aid, row),
			JobID: jobID, Line: row.Line, AssetID: l.asset, Amount: row.Amount, BookedDate: row.Date.Format(time.DateOnly), Current: true,
		}}
		keys = append(keys, sourceKey)
	}
	if commit {
		for _, t := range r.AssetTypes {
			if t.Kind == "" {
				return nil, fmt.Errorf("%w: %s", ErrAssetKindRequired, t.Symbol)
			}
		}
		createdIDs := make([]int64, len(pendingAssets))
		for i, p := range pendingAssets {
			asset, err := s.assetRepo.EnsureBySymbolKind(ctx, p.symbol, p.kind, p.display)
			if err != nil {
				return nil, err
			}
			createdIDs[i] = asset.ID
		}
		for i, idx := range lineAsset {
			if idx < 0 {
				continue
			}
			l := &lines[i]
			l.asset = createdIDs[idx]
			l.tx.AssetID = l.asset
			l.evidence.AssetID = l.asset
		}
	}
	undone, err := s.undoneLines(ctx, uid, aid, source, keys)
	if err != nil {
		return nil, err
	}
	if s.summaryOnly {
		hasUndone := map[string]bool{}
		for k := range undone {
			hasUndone[k[0]] = true
		}
		for i := range lines {
			e := &lines[i].evidence
			if e.Digest == "" && (hasUndone[e.SourceKey] || b.link(source, e.SourceKey) != nil) {
				e.Digest = checksum(lines[i].read)
			}
		}
	}
	used := map[int64]bool{}
	// An owner's choice keeps its entry even when an earlier line would
	// otherwise claim it automatically.
	chosen := map[int64]bool{}
	for _, id := range opt.Matches {
		chosen[id] = id > 0
	}
	period := statementPeriod(a, ext)
	if !settled || jobID == nil && commit {
		period = nil // no receipt would keep the decision
	}
	taken := func(id int64) bool { return used[id] || chosen[id] }
	// Lines that no exact link settles: rest is all of them, and free those
	// that may still pair with an entry by amount, day and name. kept are those
	// with an entry that Undo left.
	var rest, free, kept []int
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
			if prior.Digest != e.Digest && !l.renamed(prior) {
				rr.Status, rr.Error = ImportError, "This line is in your ledger with different details"
			}
			continue
		}
		// Importing a file again after Undo finds the entry that something
		// else kept in the ledger.
		if entry := b.row(undone[[2]string{e.SourceKey, e.Digest}]); entry != nil && entry.AssetID == l.asset {
			rr.Status, rr.Match = ImportDuplicate, entry.ID
			e.TransactionID = &rr.Match
			used[entry.ID] = true
			kept = append(kept, i)
			continue
		}
		if row.Report() {
			rr.Status = ImportReport
			continue
		}
		rr.Candidates = b.candidatesFor(*e)
		choice, explicit := opt.Matches[row.Line]
		if explicit && period != nil {
			// The line may belong to an entry of another day.
			for _, t := range b.nearby(l, *period, func(id int64) bool { return used[id] || chosen[id] && id != choice }) {
				if !slices.ContainsFunc(rr.Candidates, func(c Candidate) bool { return c.ID == t.ID }) {
					rr.Candidates = append(rr.Candidates, Candidate{ID: t.ID, Source: t.Source, Description: t.Description, Pending: t.Pending})
				}
			}
		}
		if id, known := b.reference(uid, aid, row.Reference); known || refs[row.Reference] > 1 {
			match := slices.ContainsFunc(rr.Candidates, func(c Candidate) bool { return c.ID == id && !c.Pending })
			if match && !used[id] && refs[row.Reference] <= 1 && sameTrade(b, b.row(id), row.Cash) {
				// This exact ID and both sides of the posting agree.
				rr.Candidates = nil
				rr.Status, rr.Match = ImportDuplicate, id
				e.TransactionID = &rr.Match
				used[id] = true
				continue
			}
			// What a bank statement prints next to a payment can be the number of
			// the company or card, which all its payments share. There the day,
			// the amount and the balances tell entries apart.
			if !settled || source == "csv" {
				rr.Candidates = nil
				rr.Status, rr.Conflict, rr.Error = ImportReviewRow, true, "Conflicting transaction ID. Check the original and revised details."
				continue
			}
		}
		if choice > 0 {
			t := b.row(choice)
			if i := slices.IndexFunc(b.Aside, func(t model.Transaction) bool { return t.ID == choice }); i >= 0 {
				t = &b.Aside[i]
			}
			if !used[choice] && slices.ContainsFunc(rr.Candidates, func(c Candidate) bool { return c.ID == choice && !c.Pending }) && linkable(b, t, row.Cash) {
				used[choice] = true
				l.matchEntry(*t)
				continue
			}
			// It can still be part of a total.
			if settled || !b.Stocks[l.asset] && row.Cash == nil {
				return nil, ErrDifferenceChanged
			}
		}
		rest = append(rest, i)
		if !explicit {
			free = append(free, i)
		}
	}
	if period == nil {
		if err = b.matchTotals(lines, slices.Concat(kept, rest), used, opt.Matches); err != nil {
			return nil, err
		}
		free = slices.DeleteFunc(free, func(i int) bool { return lines[i].result.Match > 0 || lines[i].result.Status == ImportReviewRow })
	}
	names := make([]string, len(free))
	available := make([][]Candidate, len(free))
	for n, i := range free {
		names[n] = lines[i].row.Description
		for _, c := range lines[i].result.Candidates {
			if !c.Pending && !used[c.ID] && !chosen[c.ID] && sameTrade(b, b.row(c.ID), lines[i].row.Cash) {
				available[n] = append(available[n], c)
			}
		}
	}
	if period != nil {
		b.pairEntries(lines, free, available, *period, taken)
	} else {
		for n, id := range pairByName(names, available) {
			if id != 0 {
				l := &lines[free[n]]
				l.result.Status, l.result.Match = ImportDuplicate, id
				l.evidence.TransactionID = &l.result.Match
				used[id] = true
			}
		}
	}
	if !settled {
		b.matchTrades(lines, rest, used, opt.Matches)
	}
	whole := s.periodEnds(ext, lines, a.PrimaryQuoteAssetID)
	var legs []importLine
replan:
	for _, i := range rest {
		l := &lines[i]
		if period == nil && opt.Matches[l.row.Line] > 0 && l.result.Match == 0 {
			return nil, ErrDifferenceChanged
		}
		row, rr := l.row, &l.result
		if rr.Match > 0 || rr.Status == ImportReviewRow {
			continue
		}
		choice, explicit := opt.Matches[row.Line]
		// Units with different cash can be the same trade. Only the owner knows.
		reviewCandidates := choice == 0 && (explicit || row.Cash != nil && slices.ContainsFunc(rr.Candidates, func(c Candidate) bool { return !used[c.ID] }))
		if settled {
			rr.Status = ImportNew
			if reviewCandidates && len(rr.Candidates) > 0 {
				rr.Status, rr.Error = ImportReviewRow, "Check the matching entry"
			}
			continue
		}
		opening, _, protected := b.opening(l.asset)
		sides := []int64{l.asset}
		if row.Cash != nil {
			sides = append(sides, a.PrimaryQuoteAssetID)
		}
		sameDay := false
		for _, asset := range sides {
			side, anchor, _ := b.opening(asset)
			if side == nil || beforeDay(anchor, row.Date) {
				continue
			}
			rr.Early = true
			// The opening of a period leaves its first day out.
			if !beforeDay(row.Date, anchor) && (whole[asset] == nil || len(rr.Candidates) > 0) {
				sameDay = true
			}
		}
		rr.SameDay = sameDay
		if (protected && opening == nil) || (reviewCandidates && len(rr.Candidates) > 0) || (choice == 0 && sameDay && !slices.Contains(opt.Excluded, row.Line)) {
			rr.Status = ImportReviewRow
			rr.Error = "Check the matching entry or cutoff"
			continue
		}
		if sameDay && !slices.Contains(opt.Excluded, row.Line) {
			rr.Status, rr.Error = ImportReviewRow, "Same-day coverage is unknown"
			continue
		}
		rr.Status = ImportNew
	}
	// Plan both sides of a trade before writing either leg. If one side
	// must be deferred, recompute without that trade on the other side.
	legs = slices.Clone(lines)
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
	for !settled {
		r.Changes = nil
		for _, asset := range assets {
			review, ends := opt, whole[asset]
			review.Complete = opt.Complete || ends != nil
			v := b.planOpening(asset, append(slices.Clip(legs), ends...), review)
			if v == nil {
				continue
			}
			if ends != nil && (v.Blocked != "" || !opt.Complete && v.changed() && beforeDay(ends[1].row.Date, v.Anchor) && !v.Proposed.Equal(v.Current)) {
				// The period does not explain what the ledger has, so its lines
				// are judged one by one.
				delete(whole, asset)
				goto replan
			}
			r.Changes = append(r.Changes, *v)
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
		l := &lines[i]
		l.result = legs[i].result
		if t := b.row(l.result.Match); t != nil && t.Kind == model.KindTradeLeg {
			l.evidence.CashTransactionID = t.TransferPairID
		}
	}
	for i := range lines {
		if rr := &lines[i].result; whole[lines[i].asset] != nil && rr.Status == ImportNew && !slices.Contains(opt.Excluded, rr.Line) {
			rr.Early = false
		}
	}
	if !settled {
		r.Moved = b.moved(legs, r.Changes, a)
		r.Oversold = b.oversold(r.Moved, lines, s.review.Symbols)
	}
	var loanBank repository.BankCategory
	if a.AccountType == "loan" {
		loanBank = loanBankCategory(a, ext)
	}
	// A hand-entered principal payment already in the ledger is the same
	// principal entry: link the statement line to it instead of booking a
	// second one, so the balance and the payment list keep one row.
	if a.AccountType == "loan" && s.db != nil {
		usedManual := map[int64]bool{}
		manual, err := s.loanManualEntries(ctx, uid, aid)
		if err != nil {
			return nil, err
		}
		for i := range lines {
			l := &lines[i]
			if l.result.Status != ImportNew || !l.row.Amount.IsPositive() || l.row.Report() {
				continue
			}
			for _, t := range manual {
				if usedManual[t.ID] || !t.Amount.Equal(l.row.Amount) || dayOfDate(t.TransactionDate) != dayOfDate(l.row.Date) {
					continue
				}
				usedManual[t.ID] = true
				l.result.Status, l.result.Match, l.result.Error = ImportDuplicate, t.ID, ""
				break
			}
		}
	}
	if !s.summaryOnly || model.IsLiabilityAccountType(a.AccountType) {
		if err = s.fileImport(ctx, a, lines, choices, loanBank); err != nil {
			return nil, err
		}
	}
	if period != nil {
		if r.NotListed, err = b.reviewStatement(*period, closing, lines, opt.LeaveOut); err != nil {
			return nil, err
		}
	} else if len(opt.LeaveOut) > 0 {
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
		if settled {
			if err = s.previewBalance(ctx, a, closing, ext, source, lines, r); err != nil {
				return nil, err
			}
		}
		if loanPreview != nil && loanDetails != nil {
			s.presentLoanPreviewRows(ctx, r, loanDetails, a, ext)
		}
		return r, nil
	}
	if settled {
		for _, asset := range assets {
			if err = NoteBalance(ctx, s.db, uid, aid, asset); err != nil {
				return nil, err
			}
		}
		if _, ok := printedDepositOpening(ext, a.AccountType); ok {
			r.receipt.OpeningBefore = openingBeforeStatement(b, closing)
		}
	}
	r.receipt.Version = r.Version
	r.receipt.Review = opt
	r.receipt.Review.Symbols = nil    // the source records name the asset
	r.receipt.Review.AssetKinds = nil // the source records name the asset kind
	r.receipt.Review.Activities = nil // the source records carry the parsed row
	if period != nil && period.proven {
		r.receipt.Covers = period
	}
	if r.NotListed != nil {
		for _, e := range r.NotListed.Entries {
			switch {
			case e.LeaveOut:
				r.receipt.LeftOut = append(r.receipt.LeftOut, e.ID)
			case e.suggested:
				r.receipt.Kept = append(r.receipt.Kept, e.ID)
			}
		}
	}
	if err = s.postImport(ctx, a, lines, r, b.Receipts); err != nil {
		return nil, err
	}
	if err = s.keepRepeats(ctx, b, ext, lines); err != nil {
		return nil, err
	}
	if err = s.commitPositions(ctx, uid, a, closing, ext, r, jobID); err != nil {
		return nil, err
	}
	if jobID != nil && a.AccountType == "loan" && ext.Loan != nil {
		if err = saveLoanImport(ctx, s.db, uid, aid, *jobID, ext.Loan, ext); err != nil {
			return nil, err
		}
		if err = applyLoanImportGroups(ctx, s.db, a, ext, *jobID, r); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// AssetMove is what an account holds of an asset now and after an import. The
// account's own cash has no symbol.
type AssetMove struct {
	Symbol string          `json:"symbol,omitempty"`
	Before decimal.Decimal `json:"before"`
	After  decimal.Decimal `json:"after"`
}

// moved lists each asset whose current amount the lines and the openings change.
func (b accountBook) moved(legs []importLine, changes []OpeningChange, a *model.Account) []AssetMove {
	type key struct {
		asset  int64
		symbol string // for a security that is not known yet
	}
	var order []key
	names, delta := map[key]string{}, map[key]decimal.Decimal{}
	for _, l := range legs {
		name := cmp.Or(l.result.Symbol, l.row.Symbol)
		if l.asset == a.PrimaryQuoteAssetID {
			name = ""
		} else if name == "" {
			name = strings.ToUpper(l.row.Currency)
		}
		k := key{asset: l.asset}
		if l.asset == 0 {
			k.symbol = name
		}
		if _, ok := names[k]; !ok {
			names[k], order = name, append(order, k)
		}
		if l.result.Status == ImportNew {
			delta[k] = delta[k].Add(l.tx.Amount)
		}
	}
	var out []AssetMove
	for _, k := range order {
		m := AssetMove{Symbol: names[k]}
		for _, t := range b.byAsset(k.asset) {
			m.Before = m.Before.Add(t.Amount)
		}
		m.After = m.Before.Add(delta[k])
		for _, c := range changes {
			if c.AssetID == k.asset && c.Blocked == "" {
				m.After = m.After.Add(c.After.Sub(c.Before))
				for _, adj := range c.Adjustments {
					m.After = m.After.Add(adj.After.Sub(adj.Before))
				}
			}
		}
		if !m.After.Equal(m.Before) {
			out = append(out, m)
		}
	}
	return out
}

// periodEnds are the opening and the closing of each asset whose rows explain
// the change between them, by asset. The entries of such a period belong to it
// as a whole, also when the ledger starts later.
func (s *TransactionService) periodEnds(ext *ingestion.Extraction, lines []importLine, cash int64) map[int64][]importLine {
	ends := map[int64][]importLine{}
	if ext.Statement == nil {
		return ends
	}
	from, err := time.Parse(time.DateOnly, ext.Statement.PeriodStart)
	if err != nil {
		return ends
	}
	for _, c := range ingestion.CheckAssets(ext) {
		asset, to := cash, c.To
		if c.Symbol == "" {
			to, _ = time.Parse(time.DateOnly, ext.Statement.PeriodEnd)
		} else {
			asset = 0
		}
		for _, l := range lines {
			if l.row.Valid() && !l.row.Report() && l.row.Symbol == c.Symbol {
				asset = l.asset
			}
		}
		if c.State != ingestion.AssetMatched || c.Rows == 0 || asset == 0 || to.Before(from) {
			continue
		}
		end := func(activity string, day time.Time, amount decimal.Decimal) importLine {
			return importLine{asset: asset, row: ingestion.ParsedRow{Line: -1, Activity: activity, Date: day, Amount: amount}}
		}
		ends[asset] = []importLine{end("opening", from, *c.Opening), end("closing", to, *c.Closing)}
	}
	return ends
}

// undoneLines finds the entries that lines of a file made before its import
// was undone, by source key and digest.
func (s *TransactionService) undoneLines(ctx context.Context, uid, aid int64, source string, keys []string) (map[[2]string]int64, error) {
	out := map[[2]string]int64{}
	if s.db == nil || s.documentHash == "" {
		return out, nil
	}
	if s.reads != nil {
		rows, err := s.undoneRecords(ctx, uid, aid)
		if err != nil {
			return nil, err
		}
		return undoneByKey(source, rows, undoneKeySet(keys)), nil
	}
	for chunk := range slices.Chunk(keys, 500) {
		var rows []model.SourceRecord
		if err := s.db.WithContext(ctx).Select("source_key", "digest", "transaction_id").
			Where("user_id = ? AND account_id = ? AND source = ? AND source_key IN ? AND NOT current AND outcome = 'booked'", uid, aid, source, chunk).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.TransactionID != nil {
				out[[2]string{row.SourceKey, row.Digest}] = *row.TransactionID
			}
		}
	}
	return out, nil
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
	currency, err := s.assetBySymbolKind(ctx, strings.ToUpper(code), model.AssetKindFiat)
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
	return other != nil && sameCash(other.Amount, *cash, 2)
}

// linkable: the owner can say that a line is this entry. Sources can give one
// trade different cash, such as with and without a fee, and the entry keeps
// its own. Units without cash are not a trade.
func linkable(b accountBook, t *model.Transaction, cash *decimal.Decimal) bool {
	if t == nil || cash == nil || t.TransferPairID == nil {
		return sameTrade(b, t, cash)
	}
	other := b.row(*t.TransferPairID)
	return t.Kind == model.KindTradeLeg && other != nil && other.Amount.Sign() == cash.Sign()
}

// Confirmation of a deferred occurrence uses the same posting path as an
// initial import. A trade always has reciprocal security and cash legs.
func (s *TransactionService) createActivity(ctx context.Context, quote int64, t *model.Transaction, amount *decimal.Decimal) ([]*model.Transaction, error) {
	if amount == nil {
		return []*model.Transaction{t}, s.repo.Create(ctx, t)
	}
	if t.AssetID == quote || t.Amount.IsZero() || amount.Sign() != -t.Amount.Sign() {
		return nil, ErrDifferenceChanged
	}
	cash := *t
	cash.AssetID, cash.Amount = quote, *amount
	t.Kind, cash.Kind = model.KindTradeLeg, model.KindTradeLeg
	return []*model.Transaction{t, &cash}, s.repo.CreateTradePair(ctx, t, &cash)
}

func (s *TransactionService) postImport(ctx context.Context, a *model.Account, lines []importLine, r *ImportResult, receipts []ImportReceipt) error {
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
			entries, err := s.createActivity(ctx, a.PrimaryQuoteAssetID, t, l.row.Cash)
			if err != nil {
				return err
			}
			r.InsertedCount += len(entries)
			e.Outcome = model.SourceBooked
			e.TransactionID, e.CashTransactionID = &t.ID, t.TransferPairID
			if len(e.TotalOf) > 0 {
				e.TotalOf = append([]int64{t.ID}, e.TotalOf...)
			}
			for _, entry := range entries {
				touched[entry.AssetID] = true
				d := BookedEntry{ID: entry.ID, Updated: entry.UpdatedAt}
				for _, v := range r.Changes {
					// Link a booked entry to the opening it was taken out of; undo
					// then knows to give its amount back. A proof that changes
					// nothing took nothing out.
					if v.Blocked == "" && (v.Proof == "" || v.changed()) && v.AssetID == entry.AssetID && beforeDay(entry.TransactionDate, v.Anchor) && !slices.Contains(s.review.Excluded, l.row.Line) {
						d.OpeningID, d.Anchor = v.ID, v.Anchor
					}
				}
				r.receipt.Booked = append(r.receipt.Booked, d)
			}
		case ImportDuplicate:
			e.Outcome = model.SourceLinked
		case ImportReport:
			e.Outcome = model.SourceReport
			stated := l.row.Activity == "closing" || l.row.Activity == "position" ||
				l.row.Activity == "opening" && !model.IsPortfolioAccountType(a.AccountType)
			if s.db != nil && stated {
				if err := repository.NewBalanceObservationRepository(s.db).Insert(ctx, &model.AccountBalanceObservation{UserID: a.UserID, AccountID: a.ID, AssetID: l.asset, AsOf: l.row.Date, ObservedQuantity: l.row.Amount, Source: "statement", ReportKind: l.row.Activity, ImportJobID: e.JobID}); err != nil {
					return err
				}
				touched[l.asset] = true
				r.PositionsReconciled++
			}
		default:
			e.Outcome, e.Reason, e.TotalOf = model.SourceReview, model.SourceOverlap, nil
			if l.result.Conflict {
				e.Reason = model.SourceConflict
			}
		}
		if s.db != nil && e.JobID != nil {
			if err := s.db.WithContext(ctx).Create(e).Error; err != nil {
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
	if s.db != nil {
		assets, err := settleAside(ctx, s.db, a.UserID, a.ID, append(slices.Clone(receipts), r.receipt))
		if err != nil {
			return err
		}
		for _, id := range assets {
			touched[id] = true
		}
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
		updates := map[string]any{"amount": c.After, "transaction_date": day}
		if !c.Before.Equal(c.After) {
			// A cost filled for the old quantity no longer describes this batch.
			updates["total_cost"] = nil
		}
		result := s.db.WithContext(ctx).Model(&model.Transaction{}).Where("user_id=? AND account_id=? AND asset_id=? AND id=? AND kind=? AND amount=? AND transaction_date=?::date", a.UserID, a.ID, v.AssetID, c.ID, kind, c.Before, c.Day).Updates(updates)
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
