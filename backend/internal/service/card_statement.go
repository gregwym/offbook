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

func closedLedger(rows []model.Transaction, day string, excluded []int64) decimal.Decimal {
	total := decimal.Zero
	y, m, d, ok := dateNumber(day)
	for _, r := range rows {
		onOrBefore := false
		if ok {
			ry, rm, rd := r.TransactionDate.Date()
			onOrBefore = ry < y || ry == y && (int(rm) < m || int(rm) == m && rd <= d)
		} else {
			onOrBefore = r.TransactionDate.Format(time.DateOnly) <= day
		}
		if r.Kind == model.KindOpeningBalance || (!r.Pending && onOrBefore && !slices.Contains(excluded, r.ID)) {
			total = total.Add(r.Amount)
		}
	}
	return total
}

func dateNumber(day string) (int, int, int, bool) {
	if len(day) != 10 || day[4] != '-' || day[7] != '-' {
		return 0, 0, 0, false
	}
	atoi := func(s string) (int, bool) {
		n := 0
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return 0, false
			}
			n = n*10 + int(s[i]-'0')
		}
		return n, true
	}
	y, ok1 := atoi(day[:4])
	m, ok2 := atoi(day[5:7])
	d, ok3 := atoi(day[8:])
	return y, m, d, ok1 && ok2 && ok3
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
