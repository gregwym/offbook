package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// ReconciliationCheckpoint keeps historical entries separate from the
// live comparison of a reported quantity and the ledger through that day.
type ReconciliationCheckpoint struct {
	ReportKind       string                `json:"report_kind,omitempty"`
	CutoffUncertain  bool                  `json:"cutoff_uncertain,omitempty"`
	Resolution       *model.CardResolution `json:"resolution,omitempty"`
	ObservationID    int64                 `json:"observation_id"`
	AssetID          int64                 `json:"asset_id"`
	AsOf             time.Time             `json:"as_of"`
	Source           string                `json:"source"`
	ObservedQuantity decimal.Decimal       `json:"observed_quantity"`
	// PriorFold is the ledger balance before this checkpoint's reconciling
	// row was applied. Plaid activity is dated by day and adjustments use
	// their linked observation order within that day.
	PriorFold decimal.Decimal `json:"prior_fold"`
	// Delta preserves the linked entry amount, or the live difference
	// when no such entry exists. Use Difference for new confirmations.
	Delta decimal.Decimal `json:"delta"`
	// TransactionID/Kind are nil/"" when no reconciling row
	// exists for this checkpoint.
	TransactionID    *int64     `json:"transaction_id,omitempty"`
	Kind             string     `json:"kind,omitempty"`
	Acknowledged     bool       `json:"acknowledged"`
	AcknowledgedAt   *time.Time `json:"acknowledged_at,omitempty"`
	AcknowledgedNote *string    `json:"acknowledged_note,omitempty"`
	// NeedsAttention is true for an unacknowledged adjustment whose delta is
	// large relative to PriorFold — see Config.ReconciliationFlagPercentThreshold.
	// Always false for opening_balance (the expected day-0 anchor, never
	// "unexplained") and for already-acknowledged adjustments.
	NeedsAttention bool `json:"needs_attention"`
	// A live comparison is separate from the historical journal entry.
	Ledger     decimal.Decimal `json:"ledger"`
	Difference decimal.Decimal `json:"difference"`
	Latest     bool            `json:"latest"`
	CanConfirm bool            `json:"can_confirm"`
	Current    decimal.Decimal `json:"current"`
	After      decimal.Decimal `json:"after"`
	// UnmatchedTransfers lists Transfers-category rows from the period this
	// checkpoint covers that have no opposite-amount, same-asset row in
	// another of the user's accounts within five days. Computed on read for
	// this report only; nil when Difference is zero.
	UnmatchedTransfers *[]UnmatchedTransfer `json:"unmatched_transfers,omitempty"`
}

// UnmatchedTransfer is one possibly missing transfer leg shown under a
// mismatched reconciliation checkpoint.
type UnmatchedTransfer struct {
	ID          int64           `json:"id"`
	Date        string          `json:"date"`
	Description *string         `json:"description,omitempty"`
	Amount      decimal.Decimal `json:"amount"`
}

// ReconciliationReport is the per-account reconciliation view (#370):
// observation history, fold-vs-reported at each checkpoint, and whether the
// account has any unacknowledged unexplained delta.
type LedgerTotal struct {
	AssetID int64           `json:"asset_id"`
	Posted  decimal.Decimal `json:"posted"`
	Pending decimal.Decimal `json:"pending"`
	// Reported is a holding that the bank lists in parts. Its total has no
	// checkpoint, because parts never open or adjust the ledger.
	Reported *HoldingReport `json:"reported,omitempty"`
}

// HoldingReport is what the bank says an account holds of one asset now.
type HoldingReport struct {
	Quantity decimal.Decimal `json:"quantity"`
	AsOf     time.Time       `json:"as_of"`
	Source   string          `json:"source"`
	// VestedQuantity is set when the vesting of every unit is known.
	VestedQuantity *decimal.Decimal `json:"vested_quantity,omitempty"`
	// Difference is absent while the ledger has no entries for the asset:
	// there is nothing to compare yet. Entries record owned units, so awards
	// that have not vested are not a difference.
	Difference *decimal.Decimal `json:"difference,omitempty"`
}
type ReconciliationReport struct {
	AsOf            time.Time     `json:"ledger_as_of"`
	Totals          []LedgerTotal `json:"totals,omitempty"`
	StatementStatus string        `json:"statement_status,omitempty"`
	// OpenDifference is what the bank reports now less the ledger, on a linked
	// card. It waits for this period's statement: nothing is wrong yet.
	OpenDifference *decimal.Decimal           `json:"open_difference,omitempty"`
	AccountID      int64                      `json:"account_id"`
	Related        map[int64][]RelatedEntry   `json:"related,omitempty"`
	Checkpoints    []ReconciliationCheckpoint `json:"checkpoints"`
	NeedsAttention bool                       `json:"needs_attention"`
}

// ReconciliationService builds the read-only reconciliation view and handles
// adjustment acknowledgment.
type ReconciliationService struct {
	txRepo           repository.TransactionRepository
	obsRepo          repository.BalanceObservationRepository
	acctRepo         repository.AccountRepository
	flagPctThreshold decimal.Decimal
	db               *gorm.DB
}

// WithDB lets the report tell which of two statements for one day counts.
func (s *ReconciliationService) WithDB(db *gorm.DB) *ReconciliationService {
	s.db = db
	return s
}

// settledBalances is what the ledger holds at each statement of a cash account.
func (s *ReconciliationService) settledBalances(ctx context.Context, account *model.Account, observations []model.AccountBalanceObservation) (map[int64]decimal.Decimal, error) {
	out := map[int64]decimal.Decimal{}
	if model.IsPortfolioAccountType(account.AccountType) {
		return out, nil
	}
	byAsset := map[int64][]model.AccountBalanceObservation{}
	for _, o := range observations {
		if statementClosing(o) {
			byAsset[o.AssetID] = append(byAsset[o.AssetID], o)
		}
	}
	for asset, statements := range byAsset {
		b := &balanceBook{account: account, reports: statements}
		if s.db != nil {
			var err error
			if b, err = readBalanceBook(ctx, s.db, account, asset); err != nil {
				return nil, err
			}
		}
		counted := b.statements()
		for _, o := range statements {
			out[o.ID] = counted[dayOf(o.AsOf)].ObservedQuantity
		}
	}
	return out, nil
}

func NewReconciliationService(
	txRepo repository.TransactionRepository,
	obsRepo repository.BalanceObservationRepository,
	acctRepo repository.AccountRepository,
	flagPercentThreshold float64,
) *ReconciliationService {
	return &ReconciliationService{
		txRepo:           txRepo,
		obsRepo:          obsRepo,
		acctRepo:         acctRepo,
		flagPctThreshold: decimal.NewFromFloat(flagPercentThreshold),
	}
}

// comparedReport picks the report the ledger should match, from one asset's
// reports, newest first. It is the newest one, except on a linked card: the
// bank's live figure proves nothing there, so only a balance the owner entered
// counts, until it is settled or a later statement arrives. settled holds
// the reports that already have an opening or adjustment.
func comparedReport(a *model.Account, reports []model.AccountBalanceObservation, settled map[int64]bool) *model.AccountBalanceObservation {
	for i := range reports {
		o := &reports[i]
		if statementStatus(a) == "" {
			return o
		}
		if o.Source == "statement" || o.Source == "manual" && settled[o.ID] {
			return nil
		}
		if o.Source == "manual" {
			return o
		}
	}
	return nil
}

// A linked card needs a verified statement cutoff. A live report, even
// one equal to the ledger, cannot establish that a cycle reconciled.
func statementStatus(a *model.Account) string {
	if a.AccountType == "credit_card" && (a.PlaidItemID != nil || a.PlaidAccountID != nil) {
		return "unverified"
	}
	return ""
}

// Report builds the reconciliation view for one account, newest checkpoint
// first (mirrors the observation repo's existing "newest first" convention).
func (s *ReconciliationService) Report(ctx context.Context, userID, accountID int64) (*ReconciliationReport, error) {
	account, err := s.acctRepo.GetByID(ctx, userID, accountID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrAccountNotFound
		}
		return nil, err
	}

	observations, err := s.obsRepo.ListByAccount(ctx, userID, accountID)
	if err != nil {
		return nil, fmt.Errorf("list observations: %w", err)
	}
	// A note about the start of a period only dates the opening.
	observations = slices.DeleteFunc(observations, func(o model.AccountBalanceObservation) bool { return o.ReportKind == "opening" })
	balances, err := s.settledBalances(ctx, account, observations)
	if err != nil {
		return nil, fmt.Errorf("statement balances: %w", err)
	}
	reconciling, err := s.txRepo.ListReconciling(ctx, userID, accountID)
	if err != nil {
		return nil, fmt.Errorf("list reconciling transactions: %w", err)
	}

	// Migration 000030 linked unambiguous legacy rows. A date alone
	// cannot tell us which report caused an opening or adjustment.
	byObservation := make(map[int64]*model.Transaction, len(reconciling))
	confirmed := make(map[int64]bool)
	settled := make(map[int64]bool)
	for i := range reconciling {
		row := &reconciling[i]
		if row.CausedByObservationID == nil {
			continue
		}
		id := *row.CausedByObservationID
		settled[id] = true
		// A historical correction precedes its offset in this list.
		if byObservation[id] == nil {
			byObservation[id] = row
		}
		if row.Kind == model.KindAdjustment {
			confirmed[id] = true
		}
	}

	byAsset := make(map[int64][]model.AccountBalanceObservation)
	for _, o := range observations {
		byAsset[o.AssetID] = append(byAsset[o.AssetID], o)
	}
	compared := make(map[int64]bool)
	for _, reports := range byAsset {
		if o := comparedReport(account, reports, settled); o != nil {
			compared[o.ID] = true
		}
	}

	related := make(map[int64][]RelatedEntry)
	comparisons := make(map[int64]*ledgerComparison)
	checkpoints := make([]ReconciliationCheckpoint, 0, len(observations))
	status := statementStatus(account)
	anyFlagged := false
	now := time.Now().UTC()
	var totals []LedgerTotal
	var open *decimal.Decimal
	quoted := false
	for i, o := range observations {
		tx := byObservation[o.ID]
		cp := ReconciliationCheckpoint{
			ObservationID: o.ID, ReportKind: o.ReportKind,
			AssetID:          o.AssetID,
			AsOf:             o.AsOf,
			Source:           o.Source,
			ObservedQuantity: o.ObservedQuantity,
			PriorFold:        o.ObservedQuantity,
			Acknowledged:     true,
		}

		if tx != nil {
			fold, err := s.txRepo.FoldBeforeReconciliation(ctx, tx)
			if err != nil {
				return nil, fmt.Errorf("fold before checkpoint: %w", err)
			}
			cp.PriorFold = fold
			cp.Delta = tx.Amount
			id := tx.ID
			cp.TransactionID = &id
			cp.Kind = tx.Kind
			cp.Acknowledged = tx.AcknowledgedAt != nil
			cp.AcknowledgedAt = tx.AcknowledgedAt
			cp.AcknowledgedNote = tx.AcknowledgedNote

			if tx.Kind == model.KindAdjustment && !cp.Acknowledged && exceedsReconciliationThreshold(cp.Delta, cp.PriorFold, s.flagPctThreshold) {
				cp.NeedsAttention = true
				// Retain the legacy review action in history only.
			}
		}

		comparison, seen := comparisons[o.AssetID]
		if !seen {
			rows, err := s.txRepo.ListByAccountAndAsset(ctx, userID, accountID, o.AssetID)
			if err != nil {
				return nil, err
			}
			comparison = newLedgerComparison(rows)
			comparisons[o.AssetID] = comparison
			totals = append(totals, ledgerTotal(o.AssetID, rows, now))
		}
		cp.AsOf = cp.AsOf.UTC()
		cp.Ledger = comparison.through(cp.AsOf)
		if o.CardResolution != nil {
			cp.ReportKind = "closing"
			cp.Resolution = o.CardResolution
			cp.Ledger = closedLedger(comparison.rows, cp.AsOf.Format(time.DateOnly), o.CardResolution.Excluded)
		}
		if o.ReportKind == "closing" && o.CardResolution == nil {
			day := cp.AsOf.Format(time.DateOnly)
			cp.Ledger = closedLedger(comparison.rows, day, nil)
			for _, r := range comparison.rows {
				if !r.Pending && r.Kind == model.KindFlow && r.TransactionDate.Format(time.DateOnly) == day {
					cp.CutoffUncertain = true
					break
				}
			}
		}
		if balance, ok := balances[o.ID]; ok {
			cp.Ledger, cp.CutoffUncertain = balance, false
		}
		cp.Difference = o.ObservedQuantity.Sub(cp.Ledger)
		if !cp.Difference.IsZero() {
			var after *time.Time
			if i+1 < len(observations) {
				previous := observations[i+1].AsOf.UTC()
				after = &previous
			}
			rows, err := s.txRepo.ListUnmatchedTransfers(ctx, userID, accountID, after, cp.AsOf)
			if err != nil {
				return nil, fmt.Errorf("list unmatched transfers: %w", err)
			}
			unmatched := make([]UnmatchedTransfer, 0, len(rows))
			for _, row := range rows {
				unmatched = append(unmatched, UnmatchedTransfer{
					ID: row.ID, Date: row.TransactionDate.Format(time.DateOnly),
					Description: row.Description, Amount: row.Amount,
				})
			}
			cp.UnmatchedTransfers = &unmatched
		}
		if o.AssetID == account.PrimaryQuoteAssetID && !quoted {
			// Only the newest report can say something about the open period.
			quoted = true
			if status != "" && o.Source != "statement" && o.Source != "manual" && !cp.Difference.IsZero() {
				open = &cp.Difference
			}
		}
		cp.Latest = compared[o.ID]
		if cp.Resolution != nil {
			cp.PriorFold = cp.Resolution.Ledger
			cp.Delta = o.ObservedQuantity.Sub(cp.PriorFold)
			if tx != nil && tx.Kind == model.KindAdjustment {
				cp.Delta = tx.Amount
			}
		} else if tx == nil {
			cp.PriorFold = cp.Ledger
			cp.Delta = cp.Difference
		}
		if cp.Latest && !cp.Difference.IsZero() {
			anyFlagged = true
			cp.Current = comparison.current
			cp.After = cp.Current.Add(cp.Difference)
			cp.CanConfirm = !cp.CutoffUncertain && !confirmed[o.ID] && !cp.AsOf.After(time.Now().UTC())
			comparison.pending = true
		} else if comparison.pending && cp.Difference.IsZero() && comparison.since.IsZero() {
			comparison.since = cp.AsOf
		}
		checkpoints = append(checkpoints, cp)
	}

	for id, comparison := range comparisons {
		if comparison.pending {
			related[id] = comparison.related()
		}
	}
	// Activity-only assets have no observation to drive a checkpoint.
	if model.IsPortfolioAccountType(account.AccountType) {
		pairs, err := s.txRepo.DistinctAccountAssetPairs(ctx, userID)
		if err != nil {
			return nil, err
		}
		for _, pair := range pairs {
			if pair.AccountID != accountID || pair.AssetID == account.PrimaryQuoteAssetID || comparisons[pair.AssetID] != nil {
				continue
			}
			rows, err := s.txRepo.ListByAccountAndAsset(ctx, userID, accountID, pair.AssetID)
			if err != nil {
				return nil, err
			}
			totals = append(totals, ledgerTotal(pair.AssetID, rows, now))
		}
	}
	if id := account.PrimaryQuoteAssetID; id > 0 && comparisons[id] == nil {
		rows, err := s.txRepo.ListByAccountAndAsset(ctx, userID, accountID, id)
		if err != nil {
			return nil, err
		}
		totals = append(totals, ledgerTotal(id, rows, now))
	}
	if model.IsPortfolioAccountType(account.AccountType) {
		if totals, err = s.addHoldingReports(ctx, account, byAsset, totals, now); err != nil {
			return nil, err
		}
	}
	return &ReconciliationReport{AsOf: now, Totals: totals, Related: related, StatementStatus: status, OpenDifference: open,
		AccountID:      accountID,
		Checkpoints:    checkpoints,
		NeedsAttention: anyFlagged,
	}, nil
}

// addHoldingReports sets the current report of each holding that is newer than
// every balance reported for it beside its ledger total.
func (s *ReconciliationService) addHoldingReports(ctx context.Context, account *model.Account, reports map[int64][]model.AccountBalanceObservation, totals []LedgerTotal, now time.Time) ([]LedgerTotal, error) {
	held, err := repository.ReportedHoldings(ctx, s.db, account.ID)
	if err != nil {
		return nil, fmt.Errorf("reported holdings: %w", err)
	}
	held = slices.DeleteFunc(held, func(h repository.ReportedHolding) bool {
		// Newest first.
		seen := reports[h.AssetID]
		return len(seen) > 0 && !h.AsOf.After(seen[0].AsOf)
	})
	if len(held) == 0 {
		return totals, nil
	}
	timeline, err := repository.LoadVestingTimeline(ctx, s.db, repository.Accounts(account.ID))
	if err != nil {
		return nil, fmt.Errorf("vesting: %w", err)
	}
	for _, h := range held {
		rows, err := s.txRepo.ListByAccountAndAsset(ctx, account.UserID, account.ID, h.AssetID)
		if err != nil {
			return nil, err
		}
		report := &HoldingReport{Quantity: h.Quantity, AsOf: h.AsOf.UTC(), Source: "plaid"}
		owned := h.Quantity
		if split := timeline.Split(h.Quantity, account.ID, h.AssetID, false, now, false); split.Tracked && split.State == model.VestingComplete {
			owned = split.CountedQuantity
			report.VestedQuantity = &owned
		}
		i := slices.IndexFunc(totals, func(t LedgerTotal) bool { return t.AssetID == h.AssetID })
		if i < 0 {
			i = len(totals)
			totals = append(totals, ledgerTotal(h.AssetID, rows, now))
		}
		if len(rows) > 0 {
			difference := owned.Sub(totals[i].Posted)
			if totals[i].Posted.Equal(h.Quantity) {
				// The ledger can also carry the whole reported total.
				difference = decimal.Zero
			}
			report.Difference = &difference
		}
		totals[i].Reported = report
	}
	return totals, nil
}

func ledgerTotal(asset int64, rows []model.Transaction, now time.Time) LedgerTotal {
	total := LedgerTotal{AssetID: asset}
	for _, r := range rows {
		if beforeDay(now, r.TransactionDate) {
			continue
		}
		if r.Pending {
			total.Pending = total.Pending.Add(r.Amount)
		} else {
			total.Posted = total.Posted.Add(r.Amount)
		}
	}
	return total
}

// Acknowledge marks an adjustment transaction reviewed, clearing its "needs
// attention" flag without altering ledger fields.
func (s *ReconciliationService) Acknowledge(ctx context.Context, userID, transactionID int64, note *string) (*model.Transaction, error) {
	tx, err := s.txRepo.AcknowledgeAdjustment(ctx, userID, transactionID, note)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrTransactionNotFound
		}
		return nil, err
	}
	return tx, nil
}

// AttentionSummary counts assets with a current discrepancy in this account.
type AttentionSummary struct {
	Count int
	// Delta/AssetID describe the single difference; zero when
	// Count > 1 (no one amount explains several adjustments).
	Delta   decimal.Decimal
	AssetID int64
}

// AttentionSummaries compares all accounts in one query.
func (s *ReconciliationService) AttentionSummaries(ctx context.Context, userID int64) (map[int64]AttentionSummary, error) {
	diffs, err := s.obsRepo.LatestDifferences(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]AttentionSummary)
	for _, diff := range diffs {
		sum := out[diff.AccountID]
		sum.Count++
		if sum.Count == 1 {
			sum.Delta, sum.AssetID = diff.Delta, diff.AssetID
		} else {
			sum.Delta, sum.AssetID = decimal.Zero, 0
		}
		out[diff.AccountID] = sum
	}
	return out, nil
}

// exceedsReconciliationThreshold reports whether an adjustment delta is
// "unexplained" relative to the ledger fold immediately before it: at or
// above pct of abs(priorFold), or any nonzero delta when priorFold is zero
// (an adjustment against nothing held is 100% unexplained by definition).
func exceedsReconciliationThreshold(delta, priorFold, pct decimal.Decimal) bool {
	if delta.IsZero() {
		return false
	}
	base := priorFold.Abs()
	if base.IsZero() {
		return true
	}
	return delta.Abs().Div(base).GreaterThanOrEqual(pct)
}
