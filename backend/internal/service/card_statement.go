package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

type CardStatementInput struct {
	Day       string  `json:"day" binding:"required"`
	Balance   string  `json:"balance" binding:"required"`
	Excluded  []int64 `json:"excluded"`
	Action    string  `json:"action"`
	Version   string  `json:"version"`
	Confirmed bool    `json:"confirmed"`
}

type CardStatementPreview struct {
	Ledger     decimal.Decimal `json:"ledger"`
	Opening    decimal.Decimal `json:"opening"`
	Difference decimal.Decimal `json:"difference"`
	Current    decimal.Decimal `json:"current"`
	ClosingDay []RelatedEntry  `json:"closing_day"`
	Version    string          `json:"version"`
}

func closedLedger(rows []model.Transaction, day string, excluded []int64) decimal.Decimal {
	total := decimal.Zero
	for _, r := range rows {
		if r.Kind == model.KindOpeningBalance || (!r.Pending && r.TransactionDate.Format(time.DateOnly) <= day && !slices.Contains(excluded, r.ID)) {
			total = total.Add(r.Amount)
		}
	}
	return total
}

// The owner supplies the statement figure and confirms which closing-day
// postings belong to it. A live bank observation is never a statement input.
func (s *AccountService) CardStatement(ctx context.Context, userID, accountID int64, in CardStatementInput) (CardStatementPreview, error) {
	var p CardStatementPreview
	day, err := time.Parse(time.DateOnly, in.Day)
	balance, amountErr := model.ParseLedgerAmount(in.Balance)
	if err != nil || amountErr != nil || day.Year() == 0 || day.After(time.Now().UTC()) {
		return p, ErrInvalidAccount
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		account, err := repository.NewAccountRepository(tx).GetByID(ctx, userID, accountID)
		if errors.Is(err, repository.ErrNotFound) {
			return ErrAccountNotFound
		}
		if err != nil {
			return err
		}
		if !account.IsActive || statementStatus(account) == "" {
			return ErrInvalidAccount
		}
		asset := account.PrimaryQuoteAssetID
		repo := repository.NewTransactionRepository(tx)
		rows, err := repo.ListByAccountAndAsset(ctx, userID, accountID, asset)
		if err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&model.AccountBalanceObservation{}).Where("user_id=? AND account_id=? AND asset_id=? AND card_resolution IS NOT NULL AND as_of=?", userID, accountID, asset, day).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrDifferenceChanged
		}

		var opening *model.Transaction
		earliest := day
		p.ClosingDay = []RelatedEntry{}
		excluded := 0
		for i := range rows {
			row := &rows[i]
			p.Current = p.Current.Add(row.Amount)
			if row.Kind == model.KindOpeningBalance {
				if opening != nil || row.Source != "system" || row.ImportJobID != nil {
					return ErrDifferenceChanged
				}
				opening = row
				p.Opening = row.Amount
			} else if !row.Pending && row.Kind == model.KindFlow {
				if row.TransactionDate.Before(earliest) {
					earliest = row.TransactionDate
				}
				if row.TransactionDate.Format(time.DateOnly) == in.Day {
					p.ClosingDay = append(p.ClosingDay, RelatedEntry{ID: row.ID, Date: in.Day, Amount: row.Amount, Description: row.Description, Source: row.Source})
					if slices.Contains(in.Excluded, row.ID) {
						excluded++
					}
				}
			}
		}
		if excluded != len(in.Excluded) {
			return ErrDifferenceChanged
		}
		p.Ledger = closedLedger(rows, in.Day, in.Excluded)
		p.Difference = balance.Sub(p.Ledger)
		// Bind the preview to the owner, the stated cutoff and exact row versions.
		proof, err := json.Marshal([]any{userID, accountID, asset, in.Day, balance, in.Excluded, rows})
		if err != nil {
			return err
		}
		p.Version = fmt.Sprintf("%x", sha256.Sum256(proof))
		if in.Action == "" {
			return nil
		}
		if !in.Confirmed || in.Version != p.Version || (in.Action == "match") != p.Difference.IsZero() ||
			(in.Action != "opening" && in.Action != "adjustment" && in.Action != "match") {
			return ErrDifferenceChanged
		}

		resolution := &model.CardResolution{Action: in.Action, Excluded: in.Excluded, Ledger: p.Ledger, PreviousOpening: p.Opening}
		o := model.AccountBalanceObservation{UserID: userID, AccountID: accountID, AssetID: asset, Source: "statement", AsOf: day, ObservedQuantity: balance, CardResolution: resolution}
		if err := repository.NewBalanceObservationRepository(tx).Insert(ctx, &o); err != nil {
			return err
		}
		if opening != nil && in.Action == "opening" {
			amount := opening.Amount.Add(p.Difference)
			result := tx.Model(&model.Transaction{}).Where("id=? AND user_id=? AND updated_at=?", opening.ID, userID, opening.UpdatedAt).Update("amount", amount)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrDifferenceChanged
			}
		}
		if in.Action == "adjustment" || (in.Action == "opening" && opening == nil) {
			now := time.Now().UTC()
			desc := "Confirmed statement adjustment"
			row := model.Transaction{UserID: userID, AccountID: accountID, AssetID: asset, Source: "system", Kind: model.KindAdjustment, Amount: p.Difference, TransactionDate: day, Description: &desc, CausedByObservationID: &o.ID, AcknowledgedAt: &now}
			if in.Action == "opening" {
				desc = "Opening balance"
				row.Kind = model.KindOpeningBalance
				row.TransactionDate = earliest
				row.AcknowledgedAt = nil
			}
			if err := repo.Create(ctx, &row); err != nil {
				return err
			}
		}
		return repository.NewPositionRepository(tx).Upsert(ctx, &model.Position{UserID: userID, AccountID: accountID, AssetID: asset, Quantity: p.Current.Add(p.Difference)})
	})
	return p, err
}
