package service

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// Read the ordered ledger once per asset. Walk backwards as reports get
// older, keeping the opening in every comparison like FoldQuantityThrough.
type ledgerComparison struct {
	rows             []model.Transaction
	current, balance decimal.Decimal
	end              int
	since            time.Time
	pending          bool
}

func newLedgerComparison(rows []model.Transaction) *ledgerComparison {
	c := &ledgerComparison{rows: rows, end: len(rows)}
	for _, r := range rows {
		c.current = c.current.Add(r.Amount)
	}
	c.balance = c.current
	return c
}

func (c *ledgerComparison) through(asOf time.Time) decimal.Decimal {
	for c.end > 0 {
		r := c.rows[c.end-1]
		if r.TransactionDate.Format(time.DateOnly) <= asOf.UTC().Format(time.DateOnly) {
			break
		}
		if r.Kind != model.KindOpeningBalance {
			c.balance = c.balance.Sub(r.Amount)
		}
		c.end--
	}
	return c.balance
}

type RelatedEntry struct {
	ID                int64           `json:"id"`
	Date              string          `json:"date"`
	Source            string          `json:"source"`
	Amount            decimal.Decimal `json:"amount"`
	Description       *string         `json:"description,omitempty"`
	Pending           bool            `json:"pending,omitempty"`
	Late              bool            `json:"late,omitempty"`
	PossibleDuplicate bool            `json:"possible_duplicate,omitempty"`
}

func (c *ledgerComparison) related() []RelatedEntry {
	entries := []RelatedEntry{}
	type signature struct{ day, amount, description string }
	seen := map[signature]int{}
	for i := len(c.rows) - 1; i >= 0; i-- {
		row := c.rows[i]
		if row.Kind == model.KindOpeningBalance || row.Kind == model.KindAdjustment {
			continue
		}
		date := row.TransactionDate.Format(time.DateOnly)
		late := !c.since.IsZero() && date < c.since.Format(time.DateOnly) && row.CreatedAt.After(c.since)
		if !late && date < c.since.Format(time.DateOnly) {
			continue
		}
		entry := RelatedEntry{ID: row.ID, Date: date, Amount: row.Amount, Source: row.Source, Description: row.Description, Pending: row.Pending, Late: late}
		if row.Description != nil && *row.Description != "" {
			key := signature{date, row.Amount.String(), *row.Description}
			if j, ok := seen[key]; ok {
				entries[j].PossibleDuplicate = true
				entry.PossibleDuplicate = true
			}
			seen[key] = len(entries)
		}
		entries = append(entries, entry)
	}
	return entries
}

var ErrDifferenceChanged = errors.New("reconciliation difference changed")

type DifferencePreview struct {
	AssetID       int64            `json:"asset_id" binding:"gt=0"`
	ObservationID int64            `json:"observation_id" binding:"gt=0"`
	Difference    *decimal.Decimal `json:"difference" binding:"required"`
	Current       *decimal.Decimal `json:"current" binding:"required"`
	// Split is the split that the report showed for the difference, if any.
	Split *SplitRatio `json:"split"`
}

// ConfirmDifference serves the owner's web requests.
// Re-read the latest observation after taking the same
// transaction-scoped position lock as sync, and never trust the posted amount.
func (s *AccountService) ConfirmDifference(ctx context.Context, userID, accountID int64, in DifferencePreview) (*RecordedBalanceTxn, error) {
	var recorded RecordedBalanceTxn
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		account, err := repository.NewAccountRepository(tx).GetWithHidden(ctx, userID, accountID)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return ErrAccountNotFound
			}
			return err
		}
		rows := repository.NewTransactionRepository(tx)
		current, err := rows.FoldQuantity(ctx, userID, accountID, in.AssetID)
		if err != nil {
			return err
		}
		reports, err := repository.NewBalanceObservationRepository(tx).ListByAccountAsset(ctx, userID, accountID, in.AssetID)
		if err != nil {
			return err
		}
		var settledIDs []int64
		if err := tx.Model(&model.Transaction{}).Where("user_id=? AND account_id=? AND asset_id=? AND caused_by_observation_id IS NOT NULL", userID, accountID, in.AssetID).Pluck("caused_by_observation_id", &settledIDs).Error; err != nil {
			return err
		}
		settled := make(map[int64]bool, len(settledIDs))
		for _, id := range settledIDs {
			settled[id] = true
		}
		latest := comparedReport(account, reports, settled)
		if latest != nil && latest.Source == "statement" && !model.IsPortfolioAccountType(account.AccountType) {
			return ErrDifferenceChanged // settled by itself (ADR 0051)
		}
		if latest == nil || latest.ID != in.ObservationID || in.Current == nil || !in.Current.Equal(current) {
			return ErrDifferenceChanged
		}
		now := time.Now().UTC()
		fold, err := rows.FoldQuantityThrough(ctx, userID, accountID, in.AssetID, latest.AsOf)
		if err != nil {
			return err
		}
		if latest.ReportKind == "closing" {
			entries, err := rows.ListByAccountAndAsset(ctx, userID, accountID, in.AssetID)
			if err != nil {
				return err
			}
			day := latest.AsOf.UTC().Format(time.DateOnly)
			for _, r := range entries {
				if r.Kind == model.KindFlow && !r.Pending && countedOn(r) == day {
					return ErrDifferenceChanged
				}
			}
			fold = closedLedger(entries, day, nil)
		}
		delta := latest.ObservedQuantity.Sub(fold)
		if delta.IsZero() || in.Difference == nil || !delta.Equal(*in.Difference) || latest.AsOf.After(now) {
			return ErrDifferenceChanged
		}
		vesting, err := loadReportedVesting(ctx, tx, repository.Accounts(accountID))
		if err != nil {
			return err
		}
		split := vesting.split(accountID, in.AssetID, latest.ObservedQuantity, latest.AsOf.UTC())
		if owned := vesting.ownedDifference(split, accountID, in.AssetID, latest.AsOf, latest.ObservedQuantity, fold); owned == nil || !owned.Equal(delta) {
			return ErrDifferenceChanged // it would bring in awards that are not owned
		}
		var n int64
		if err := tx.Model(&model.Transaction{}).Where("user_id=? AND account_id=? AND asset_id=? AND caused_by_observation_id=? AND kind=?", userID, accountID, in.AssetID, latest.ID, model.KindAdjustment).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrDifferenceChanged
		}
		likely, err := likelySplitOf(ctx, tx, account, latest, fold)
		if err != nil {
			return err
		}
		if (likely == nil) != (in.Split == nil) || likely != nil && (!likely.After.Equal(in.Split.After) || !likely.Before.Equal(in.Split.Before)) {
			return ErrDifferenceChanged
		}
		if likely != nil {
			split := []model.Transaction{splitEntry(model.Transaction{
				UserID: userID, AccountID: accountID, AssetID: in.AssetID, Amount: delta,
				TransactionDate: likely.day, CausedByObservationID: &latest.ID, AcknowledgedAt: &now,
			}, likely.SplitRatio)}
			if err := saveSplits(ctx, tx, split); err != nil {
				return err
			}
			recorded = RecordedBalanceTxn{ID: split[0].ID, Kind: split[0].Kind, Amount: delta}
			_, err := RefreshCost(ctx, tx, userID, accountID, in.AssetID)
			return err
		}
		description := "Confirmed reconciliation adjustment"
		row := &model.Transaction{
			UserID: userID, AccountID: accountID, AssetID: in.AssetID,
			Kind: model.KindAdjustment, Amount: delta, Description: &description,
			TransactionDate: latest.AsOf.UTC(), Source: "system",
			CausedByObservationID: &latest.ID, AcknowledgedAt: &now, ImportJobID: latest.ImportJobID,
		}
		if err := rows.Create(ctx, row); err != nil {
			return err
		}
		recorded = RecordedBalanceTxn{ID: row.ID, Kind: row.Kind, Amount: delta}
		var noted int64
		if err := tx.Model(&model.BalanceAnchor{}).Where("user_id=? AND observation_id=?", userID, latest.ID).Count(&noted).Error; err != nil {
			return err
		}
		if noted > 0 {
			if err := renoteBalance(ctx, tx, userID, accountID, in.AssetID); err != nil {
				return err
			}
		}
		return RefreshBalance(ctx, tx, userID, accountID, in.AssetID)
	})
	if err != nil {
		return nil, err
	}
	return &recorded, nil
}
