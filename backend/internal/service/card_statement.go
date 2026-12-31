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
	Day      string  `json:"day" binding:"required"`
	Balance  string  `json:"balance" binding:"required"`
	Excluded []int64 `json:"excluded"`
	// Save is false for a preview.
	Save    bool   `json:"save"`
	Version string `json:"version"`
}

type CardStatementPreview struct {
	Ledger     decimal.Decimal `json:"ledger"`
	Opening    decimal.Decimal `json:"opening"`
	Difference decimal.Decimal `json:"difference"`
	// Balance is what saving the statement does.
	Balance    *BalanceChange `json:"balance"`
	ClosingDay []RelatedEntry `json:"closing_day"`
	Version    string         `json:"version"`
}

// closedLedger is what the ledger holds at the end of day, counting each
// entry from the day it reached the account like the settlement engine does.
func closedLedger(rows []model.Transaction, day string, excluded []int64) decimal.Decimal {
	total := decimal.Zero
	for _, r := range rows {
		if r.Kind == model.KindOpeningBalance || (!r.Pending && countedOn(r) <= day && !slices.Contains(excluded, r.ID)) {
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
		account, err := repository.NewAccountRepository(tx).GetWithHidden(ctx, userID, accountID)
		if errors.Is(err, repository.ErrNotFound) {
			return ErrAccountNotFound
		}
		if err != nil {
			return err
		}
		if statementStatus(account) == "" {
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

		p.ClosingDay = []RelatedEntry{}
		excluded := 0
		for i := range rows {
			row := &rows[i]
			if row.Kind == model.KindOpeningBalance {
				p.Opening = p.Opening.Add(row.Amount)
			} else if !row.Pending && row.Kind == model.KindFlow {
				if countedOn(*row) == in.Day {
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
		o := model.AccountBalanceObservation{UserID: userID, AccountID: accountID, AssetID: asset, Source: "statement", ReportKind: "closing", AsOf: day, ObservedQuantity: balance,
			CardResolution: &model.CardResolution{Excluded: in.Excluded, Ledger: p.Ledger, PreviousOpening: p.Opening}}
		if !in.Save {
			b, err := readBalanceBook(ctx, tx, account, asset)
			if err != nil {
				return err
			}
			b.withNote()
			o.ID = b.newReport()
			b.reports = append(b.reports, o)
			p.Balance = b.change(nil, nil)
			return nil
		}
		if in.Version != p.Version {
			return ErrDifferenceChanged
		}
		if err := NoteBalance(ctx, tx, userID, accountID, asset); err != nil {
			return err
		}
		if err := repository.NewBalanceObservationRepository(tx).Insert(ctx, &o); err != nil {
			return err
		}
		return RefreshBalance(ctx, tx, userID, accountID, asset)
	})
	return p, err
}
