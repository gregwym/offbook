package plaid

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var ErrRelinkSelection = errors.New("this Plaid match is no longer available; refresh and review the connection")

type RelinkReview struct {
	Kind     string          `json:"kind"`
	Account  accountLink     `json:"account"`
	Accounts []relinkAccount `json:"accounts,omitempty"`
}

type relinkAccount struct {
	ID             int64   `json:"id"`
	Name           string  `json:"name"`
	LastFour       *string `json:"last_four,omitempty"`
	PlaidAccountID *string `json:"-"`
}

type RelinkSelection struct {
	Kind     string `json:"kind"`
	ReviewID int64  `json:"review_id"`
	MatchID  *int64 `json:"match_id"`
	New      bool   `json:"new"`
}

func (s *Service) RelinkReview(ctx context.Context, userID int64, plaidItemID string) (*RelinkReview, error) {
	item, err := s.itemRepo.GetByPlaidItemID(ctx, userID, plaidItemID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrItemNotFound
	}
	if err != nil {
		return nil, err
	}
	tx := s.db.WithContext(ctx)
	var account accountLink
	err = tx.Where("user_id = ? AND plaid_item_id = ? AND account_id IS NULL AND NOT confirmed_new AND NOT retired",
		userID, item.ID).Order("id").First(&account).Error
	if err == nil {
		var candidates []relinkAccount
		err = accountCandidates(tx, account).Order("accounts.name, accounts.id").Scan(&candidates).Error
		return &RelinkReview{Kind: "account", Account: account, Accounts: candidates}, err
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	return nil, nil
}

func (s *Service) ConfirmRelink(ctx context.Context, userID int64, plaidItemID string, selection RelinkSelection) error {
	if selection.ReviewID <= 0 || selection.New == (selection.MatchID != nil) ||
		(selection.MatchID != nil && *selection.MatchID <= 0) {
		return ErrRelinkSelection
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlaidLedger(ctx, tx, userID); err != nil {
			return err
		}
		item, err := repository.NewPlaidItemRepository(tx).GetByPlaidItemID(ctx, userID, plaidItemID)
		if errors.Is(err, repository.ErrNotFound) {
			return ErrItemNotFound
		}
		if err != nil {
			return err
		}
		accounts := tx.Where("user_id = ? AND plaid_item_id = ? AND NOT retired", userID, item.ID)
		if selection.Kind != "account" {
			return ErrRelinkSelection
		}
		var link accountLink
		if err := accounts.Where("account_id IS NULL AND NOT confirmed_new").First(&link, selection.ReviewID).Error; err != nil {
			return relinkLookupError(err)
		}
		if id := selection.MatchID; id != nil {
			var candidate relinkAccount
			if err := accountCandidates(tx, link).Where("accounts.id = ?", *id).Take(&candidate).Error; err != nil {
				return relinkLookupError(err)
			}
			var used int64
			other := tx.Model(&accountLink{}).Where("user_id = ? AND plaid_item_id = ? AND account_id = ? AND NOT retired", userID, item.ID, *id)
			if candidate.PlaidAccountID != nil {
				other = other.Where("external_id <> ?", *candidate.PlaidAccountID)
			}
			if err := other.Count(&used).Error; err != nil {
				return err
			}
			if used != 0 {
				return ErrRelinkSelection
			}
		}
		return tx.Model(&link).Updates(map[string]any{"account_id": selection.MatchID, "confirmed_new": selection.New}).Error
	})
}

func relinkLookupError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrRelinkSelection
	}
	return err
}

func accountCandidates(tx *gorm.DB, link accountLink) *gorm.DB {
	return tx.Model(&model.Account{}).Select("accounts.id, accounts.name, accounts.last_four, accounts.plaid_account_id").
		Joins("JOIN assets ON assets.id = accounts.primary_quote_asset_id").
		Where("accounts.user_id = ? AND accounts.plaid_item_id IS NOT NULL", link.UserID).
		Where("(accounts.institution_slug = ? OR accounts.institution_slug = '' OR ? = '') AND accounts.account_type = ? AND assets.symbol = ?",
			link.Institution, link.Institution, link.AccountType, link.Currency)
}
