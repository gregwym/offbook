package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// ReconciliationCheckpoint keeps historical entries separate from the
// live comparison of a reported quantity and the ledger through that day.
type ReconciliationCheckpoint struct {
	ObservationID    int64           `json:"observation_id"`
	AssetID          int64           `json:"asset_id"`
	AsOf             time.Time       `json:"as_of"`
	Source           string          `json:"source"`
	ObservedQuantity decimal.Decimal `json:"observed_quantity"`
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
}

// ReconciliationReport is the per-account reconciliation view (#370):
// observation history, fold-vs-reported at each checkpoint, and whether the
// account has any unacknowledged unexplained delta.
type ReconciliationReport struct {
	AccountID      int64                      `json:"account_id"`
	Related        map[int64][]RelatedEntry   `json:"related,omitempty"`
	Checkpoints    []ReconciliationCheckpoint `json:"checkpoints"`
	NeedsAttention bool                       `json:"needs_attention"`
}

// ReconciliationService builds the read-only reconciliation view and handles
// adjustment acknowledgment. It depends only on transaction + balance-
// observation repos — same PII-free, pii_repo-free shape as every other
// service outside pii_service (see docs/ARCHITECTURE.md § PII Isolation).
type ReconciliationService struct {
	txRepo           repository.TransactionRepository
	obsRepo          repository.BalanceObservationRepository
	acctRepo         repository.AccountRepository
	flagPctThreshold decimal.Decimal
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

// Report builds the reconciliation view for one account, newest checkpoint
// first (mirrors the observation repo's existing "newest first" convention).
func (s *ReconciliationService) Report(ctx context.Context, userID, accountID int64) (*ReconciliationReport, error) {
	if _, err := s.acctRepo.GetByID(ctx, userID, accountID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrAccountNotFound
		}
		return nil, err
	}

	observations, err := s.obsRepo.ListByAccount(ctx, userID, accountID)
	if err != nil {
		return nil, fmt.Errorf("list observations: %w", err)
	}
	reconciling, err := s.txRepo.ListReconciling(ctx, userID, accountID)
	if err != nil {
		return nil, fmt.Errorf("list reconciling transactions: %w", err)
	}

	// Index reconciling rows by their causing observation (explicit link,
	// written at reconcile time — see ReconcilePosition). A second pass
	// below falls back to (asset, date) matching for legacy rows written
	// before the link existed.
	byObservation := make(map[int64]*model.Transaction, len(reconciling))
	usedByDate := make(map[string]*model.Transaction, len(reconciling))
	for i := range reconciling {
		t := &reconciling[i]
		// Oldest first, so a backdated correction's own row wins over the
		// offset it wrote at a later anchor (#669).
		if t.CausedByObservationID != nil {
			id := *t.CausedByObservationID
			if _, seen := byObservation[id]; !seen {
				byObservation[id] = t
			}
		} else {
			usedByDate[fmt.Sprintf("%d|%s", t.AssetID, t.TransactionDate.Format("2006-01-02"))] = t
		}
	}

	related := make(map[int64][]RelatedEntry)
	comparisons := make(map[int64]*ledgerComparison)
	confirmed := make(map[int64]bool)
	for _, row := range reconciling {
		if row.Kind == model.KindAdjustment && row.CausedByObservationID != nil {
			confirmed[*row.CausedByObservationID] = true
		}
	}
	checkpoints := make([]ReconciliationCheckpoint, 0, len(observations))
	anyFlagged := false
	for _, o := range observations {
		var tx *model.Transaction
		if t, ok := byObservation[o.ID]; ok {
			tx = t
		} else if t, ok := usedByDate[fmt.Sprintf("%d|%s", o.AssetID, o.AsOf.Format("2006-01-02"))]; ok {
			tx = t
			delete(usedByDate, fmt.Sprintf("%d|%s", o.AssetID, o.AsOf.Format("2006-01-02")))
		}

		cp := ReconciliationCheckpoint{
			ObservationID:    o.ID,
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
		}
		cp.AsOf = cp.AsOf.UTC()
		cp.Ledger = comparison.through(cp.AsOf)
		cp.Difference = o.ObservedQuantity.Sub(cp.Ledger)
		cp.Latest = !seen
		if tx == nil {
			cp.PriorFold = cp.Ledger
			cp.Delta = cp.Difference
		}
		if cp.Latest && !cp.Difference.IsZero() {
			anyFlagged = true
			cp.Current = comparison.current
			cp.After = cp.Current.Add(cp.Difference)
			cp.CanConfirm = !confirmed[o.ID] && !cp.AsOf.After(time.Now().UTC())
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
	return &ReconciliationReport{Related: related,
		AccountID:      accountID,
		Checkpoints:    checkpoints,
		NeedsAttention: anyFlagged,
	}, nil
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

// AccountsNeedingAttention reports unresolved differences, not past reviews.
func (s *ReconciliationService) AccountsNeedingAttention(ctx context.Context, userID int64) (map[int64]bool, error) {
	summaries, err := s.AttentionSummaries(ctx, userID)
	if err != nil {
		return nil, err
	}
	flagged := make(map[int64]bool, len(summaries))
	for id := range summaries {
		flagged[id] = true
	}
	return flagged, nil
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
