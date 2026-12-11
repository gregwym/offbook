package plaid

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var ErrRelinkReview = errors.New("review this connection in Linked Institutions before importing its accounts or history")

type accountLink struct {
	ID              int64      `json:"id"`
	UserID          int64      `json:"-"`
	PlaidItemID     int64      `json:"-"`
	ExternalID      string     `json:"-"`
	AccountID       *int64     `json:"-"`
	Institution     string     `json:"-"`
	Name            string     `json:"name"`
	Mask            *string    `json:"mask,omitempty"`
	AccountType     string     `json:"account_type"`
	Currency        string     `json:"currency"`
	ConfirmedNew    bool       `json:"-"`
	Retired         bool       `json:"-"`
	RelinkedAt      *time.Time `json:"-"`
	HistoryVerified bool       `json:"-"`
}

func (accountLink) TableName() string { return "plaid_account_links" }

type discoveredAccountBinding struct {
	discovered DiscoveredAccount
	account    model.Account
	created    bool
	relinked   bool
	restore    accountLink
	deferCash  bool
	keepHolder bool
}

// Bind a whole discovery result before saving account snapshots. A different
// provider ID is only an account match with a persistent ID or user confirmation.
func (s *Service) bindDiscoveredAccounts(ctx context.Context, item *model.PlaidItem, institution string, incoming []DiscoveredAccount, reauthorized bool) ([]discoveredAccountBinding, error) {
	var bindings []discoveredAccountBinding
	var needsReview bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlaidLedger(ctx, tx, item.UserID); err != nil {
			return err
		}
		if _, err := repository.NewPlaidItemRepository(tx).GetByID(ctx, item.UserID, item.ID); err != nil {
			return err
		}

		var accounts []model.Account
		if err := tx.Unscoped().Where("user_id = ? AND (plaid_item_id IS NOT NULL OR plaid_account_id IS NOT NULL)", item.UserID).Find(&accounts).Error; err != nil {
			return err
		}
		var remembered []accountLink
		if err := tx.Where("user_id = ? AND plaid_item_id = ?", item.UserID, item.ID).Find(&remembered).Error; err != nil {
			return err
		}
		byExternal := make(map[string]accountLink, len(remembered))
		for _, link := range remembered {
			byExternal[link.ExternalID] = link
		}
		present := make(map[string]bool, len(incoming))
		for _, row := range incoming {
			if row.PlaidAccountID == "" || present[row.PlaidAccountID] {
				return errors.New("plaid: invalid account identifiers in discovery")
			}
			present[row.PlaidAccountID] = true
		}
		selected := make(map[int64]bool)
		for _, row := range incoming {
			link := byExternal[row.PlaidAccountID]
			if link.ID == 0 {
				link = accountLink{
					UserID: item.UserID, PlaidItemID: item.ID, ExternalID: row.PlaidAccountID,
					Institution: institution, Name: row.Name, Mask: row.Mask,
					AccountType: MapAccountType(row.Type, row.Subtype), Currency: row.Currency,
				}
			}
			account, uncertain := matchAccount(item, institution, row, link, accounts, present)
			if uncertain {
				if link.ID == 0 {
					if err := tx.Create(&link).Error; err != nil {
						return err
					}
				}
				needsReview = true
				continue
			}
			if account.DeletedAt.Valid || (link.AccountID != nil && account.ID == 0) {
				continue
			}
			relinked := account.ID != 0 && account.PlaidItemID != nil &&
				(*account.PlaidItemID != item.PlaidItemID || account.PlaidAccountID == nil || *account.PlaidAccountID != row.PlaidAccountID)
			oldBinding := link
			if link.ID == 0 && relinked && row.PersistentID != "" && account.PlaidPersistentID != nil && *account.PlaidPersistentID == row.PersistentID {
				for _, prior := range remembered {
					if !prior.Retired || prior.AccountID == nil || *prior.AccountID != account.ID {
						continue
					}
					if present[prior.ExternalID] || oldBinding.Retired {
						oldBinding = accountLink{Retired: true}
						break
					}
					oldBinding = prior
				}
			}
			var restore accountLink
			if oldBinding.Retired {
				if reauthorized && oldBinding.ID != 0 && relinked && account.IsActive && *account.PlaidItemID != item.PlaidItemID &&
					(oldBinding.RelinkedAt == nil || oldBinding.HistoryVerified) {
					pending, err := hasPendingReplacement(tx, account)
					if err != nil {
						return err
					}
					if pending {
						restore = oldBinding
					}
				}
				if restore.ID == 0 {
					continue
				}
			}
			if relinked && link.AccountID != nil && *account.PlaidItemID == item.PlaidItemID &&
				account.PlaidAccountID != nil && present[*account.PlaidAccountID] {
				// A manually selected account is still present as a different
				// account on this Item. Keep the new identifier in review.
				if err := tx.Model(&link).Update("account_id", nil).Error; err != nil {
					return err
				}
				needsReview = true
				continue
			}
			if account.ID != 0 {
				if selected[account.ID] {
					return ErrRelinkReview
				}
				selected[account.ID] = true
			}
			bindings = append(bindings, discoveredAccountBinding{
				discovered: row, account: account, created: account.ID == 0, relinked: relinked, restore: restore,
				keepHolder: relinked || link.RelinkedAt != nil,
				deferCash:  supportsBankTransactions(account.AccountType) && (relinked || (link.RelinkedAt != nil && !link.HistoryVerified)),
			})
		}
		if needsReview {
			return nil
		}
		for i := range bindings {
			b := &bindings[i]
			a, row := &b.account, b.discovered
			var sameItem bool
			var previous accountLink
			if b.relinked {
				sameItem = *a.PlaidItemID == item.PlaidItemID
				if sameItem && a.PlaidAccountID != nil {
					previous = byExternal[*a.PlaidAccountID]
				}
				if err := rememberPriorAccount(ctx, tx, a); err != nil {
					return err
				}
			}
			if b.created {
				quote, err := repository.NewAssetRepository(tx).EnsureBySymbolKind(ctx, row.Currency, model.AssetKindFiat, row.Currency)
				if err != nil {
					return fmt.Errorf("plaid: resolve account currency: %w", err)
				}
				a.UserID = item.UserID
				a.Name, a.InstitutionSlug = row.Name, institution
				a.AccountType, a.PrimaryQuoteAssetID = MapAccountType(row.Type, row.Subtype), quote.ID
				a.LastFour, a.IsActive = row.Mask, true
			}
			if row.PersistentID != "" && a.PlaidPersistentID == nil {
				a.PlaidPersistentID = strPtr(row.PersistentID)
			}
			a.PlaidAccountID, a.PlaidItemID = strPtr(row.PlaidAccountID), strPtr(item.PlaidItemID)
			if err := saveDiscoveredAccount(ctx, tx, a, row.Balances.Current.Decimal, b.deferCash); err != nil {
				return err
			}
			link := byExternal[row.PlaidAccountID]
			if !b.relinked && (link.ID == 0 || link.AccountID != nil) {
				continue
			}
			if link.ID == 0 {
				link = accountLink{
					UserID: item.UserID, PlaidItemID: item.ID, ExternalID: row.PlaidAccountID,
					Institution: institution, Name: row.Name, Mask: row.Mask,
					AccountType: MapAccountType(row.Type, row.Subtype), Currency: row.Currency,
				}
			}
			link.AccountID = &a.ID
			if b.restore.ID != 0 {
				link.Retired = false
				link.RelinkedAt = b.restore.RelinkedAt
				link.HistoryVerified = b.restore.HistoryVerified
				previous = b.restore
			} else if b.relinked {
				now := time.Now().UTC()
				link.RelinkedAt = &now
				// Reauthorization keeps the Item's bank cursor and provider
				// transaction IDs. Carry the old ID's decisions to its new binding.
				if sameItem && supportsBankTransactions(a.AccountType) && item.Cursor != nil && *item.Cursor != "" {
					link.HistoryVerified = previous.RelinkedAt == nil || previous.HistoryVerified
					if previous.RelinkedAt != nil {
						link.RelinkedAt = previous.RelinkedAt
					}
				}
			}
			if err := tx.Save(&link).Error; err != nil {
				return err
			}
			if previous.ID != 0 && previous.ID != link.ID {
				if err := tx.Model(&transactionLink{}).Where("user_id = ? AND account_link_id = ?", item.UserID, previous.ID).
					Update("account_link_id", link.ID).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if needsReview {
		return nil, ErrRelinkReview
	}
	return bindings, nil
}

func hasPendingReplacement(tx *gorm.DB, account model.Account) (bool, error) {
	var pending bool
	err := tx.Raw(`SELECT EXISTS (
		SELECT 1 FROM plaid_account_links l
		JOIN plaid_items i ON i.id = l.plaid_item_id AND i.user_id = l.user_id
		WHERE l.user_id = ? AND l.account_id = ? AND i.plaid_item_id = ? AND l.external_id = ?
			AND NOT l.retired AND l.relinked_at IS NOT NULL AND NOT l.history_verified
			AND (NOT ? OR COALESCE(i.cursor, '') = '')
	)`, account.UserID, account.ID, account.PlaidItemID, account.PlaidAccountID,
		supportsBankTransactions(account.AccountType)).Scan(&pending).Error
	return pending, err
}

func matchAccount(item *model.PlaidItem, institution string, row DiscoveredAccount, link accountLink, accounts []model.Account, present map[string]bool) (model.Account, bool) {
	var exact, persistent model.Account
	var ambiguous bool
	for _, account := range accounts {
		if link.AccountID != nil && account.ID == *link.AccountID {
			return account, false
		}
		if account.PlaidAccountID != nil && *account.PlaidAccountID == row.PlaidAccountID {
			exact = account
			continue
		}
		if account.DeletedAt.Valid || (institution != "" && account.InstitutionSlug != "" && account.InstitutionSlug != institution) {
			continue
		}
		if account.PlaidItemID != nil && *account.PlaidItemID == item.PlaidItemID && account.PlaidAccountID != nil && present[*account.PlaidAccountID] {
			continue
		}
		if row.PersistentID != "" && account.PlaidPersistentID != nil && institution != "" && account.InstitutionSlug == institution {
			if *account.PlaidPersistentID == row.PersistentID {
				if persistent.ID != 0 {
					return model.Account{}, true
				}
				persistent = account
			}
			continue
		}
		ambiguous = true
	}
	switch {
	case exact.ID != 0:
		return exact, false
	case link.ConfirmedNew:
		return model.Account{}, false
	case persistent.ID != 0:
		return persistent, false
	default:
		return model.Account{}, ambiguous
	}
}

func rememberPriorAccount(ctx context.Context, tx *gorm.DB, account *model.Account) error {
	if account.PlaidAccountID == nil {
		return nil
	}
	var prior model.PlaidItem
	if err := tx.WithContext(ctx).Unscoped().Select("id").
		Where("user_id = ? AND plaid_item_id = ?", account.UserID, *account.PlaidItemID).First(&prior).Error; err != nil {
		return err
	}
	retired := accountLink{
		UserID: account.UserID, PlaidItemID: prior.ID, ExternalID: *account.PlaidAccountID,
		AccountID: &account.ID, Institution: account.InstitutionSlug, Name: account.Name,
		Mask: account.LastFour, AccountType: account.AccountType, Retired: true,
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "plaid_item_id"}, {Name: "external_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"retired"}),
	}).Create(&retired).Error
}
