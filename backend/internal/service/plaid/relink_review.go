package plaid

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var ErrRelinkSelection = errors.New("this Plaid match is no longer available; refresh and review the connection")

type RelinkReview struct {
	Kind         string              `json:"kind"`
	Account      accountLink         `json:"account"`
	Transaction  *transactionLink    `json:"transaction,omitempty"`
	Accounts     []relinkAccount     `json:"accounts,omitempty"`
	Transactions []relinkTransaction `json:"transactions,omitempty"`
}

type relinkAccount struct {
	ID             int64   `json:"id"`
	Name           string  `json:"name"`
	LastFour       *string `json:"last_four,omitempty"`
	PlaidAccountID *string `json:"-"`
}

type relinkTransaction struct {
	ID              int64           `json:"id"`
	Description     *string         `json:"description,omitempty"`
	TransactionDate time.Time       `json:"transaction_date"`
	Amount          decimal.Decimal `json:"amount"`
	Notes           *string         `json:"notes,omitempty"`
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
	var transaction transactionLink
	err = tx.Model(&transactionLink{}).Select("plaid_transaction_links.*").
		Joins("JOIN plaid_account_links AS l ON l.id = account_link_id AND l.user_id = plaid_transaction_links.user_id").
		Where("l.user_id = ? AND l.plaid_item_id = ? AND NOT l.retired AND transaction_id IS NULL AND NOT plaid_transaction_links.confirmed_new", userID, item.ID).
		Order("date, plaid_transaction_links.id").First(&transaction).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Where("user_id = ? AND plaid_item_id = ?", userID, item.ID).First(&account, transaction.AccountLinkID).Error; err != nil {
		return nil, err
	}
	var candidates []relinkTransaction
	if err := transactionCandidates(tx, account).Select("id, description, transaction_date, amount, notes").
		Order(clause.OrderBy{Expression: clause.Expr{
			SQL:  "ABS(transaction_date - CAST(? AS date)), ABS(amount - ?), id",
			Vars: []any{transaction.Date, transaction.Amount},
		}}).Limit(100).Scan(&candidates).Error; err != nil {
		return nil, err
	}
	return &RelinkReview{Kind: "transaction", Account: account, Transaction: &transaction, Transactions: candidates}, nil
}

func (s *Service) ConfirmRelink(ctx context.Context, userID int64, plaidItemID string, selection RelinkSelection) error {
	if selection.ReviewID <= 0 || selection.New == (selection.MatchID != nil) ||
		(selection.MatchID != nil && *selection.MatchID <= 0) {
		return ErrRelinkSelection
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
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
		switch selection.Kind {
		case "account":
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
		case "transaction":
			var draft transactionLink
			if err := tx.Where("user_id = ? AND transaction_id IS NULL AND NOT confirmed_new", userID).First(&draft, selection.ReviewID).Error; err != nil {
				return relinkLookupError(err)
			}
			var link accountLink
			if err := accounts.Where("account_id IS NOT NULL").First(&link, draft.AccountLinkID).Error; err != nil {
				return relinkLookupError(err)
			}
			var canonical *string
			if id := selection.MatchID; id != nil {
				var existing model.Transaction
				if err := transactionCandidates(tx, link).First(&existing, *id).Error; err != nil {
					return relinkLookupError(err)
				}
				canonical = existing.PlaidTransactionID
			}
			return tx.Model(&draft).Updates(map[string]any{
				"transaction_id": selection.MatchID, "confirmed_new": selection.New, "canonical_id": canonical,
			}).Error
		default:
			return ErrRelinkSelection
		}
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

func transactionCandidates(tx *gorm.DB, link accountLink) *gorm.DB {
	return tx.Unscoped().Model(&model.Transaction{}).
		Where("user_id = ? AND account_id = ? AND source = 'plaid' AND created_at <= ? AND plaid_transaction_id IS NOT NULL AND plaid_transaction_id NOT LIKE '%:cash'",
			link.UserID, link.AccountID, link.RelinkedAt).
		Where("id NOT IN (?)", tx.Model(&transactionLink{}).Select("transaction_id").
			Where("user_id = ? AND account_link_id = ? AND transaction_id IS NOT NULL", link.UserID, link.ID))
}
