package plaid

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/repository"
)

var ErrRelinkSelection = errors.New("this Plaid match is no longer available; refresh and review the connection")

// RelinkReview asks the owner which of their accounts a reported account is.
type RelinkReview struct {
	Account  RelinkQuestion    `json:"account"`
	Accounts []RelinkCandidate `json:"accounts"`
}

type RelinkQuestion struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	Mask        *string `json:"mask,omitempty"`
	AccountType string  `json:"account_type"`
	Currency    string  `json:"currency"`
}

type RelinkCandidate struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	LastFour *string `json:"last_four,omitempty"`
}

// RelinkSelection is the answer: one of the candidates, or a new account.
type RelinkSelection struct {
	ReviewID int64  `json:"review_id"`
	MatchID  *int64 `json:"match_id"`
	New      bool   `json:"new"`
}

// RelinkReview returns the next question about a connection, or nil.
func (s *Service) RelinkReview(ctx context.Context, userID int64, plaidItemID string) (*RelinkReview, error) {
	item, err := findItem(ctx, s.itemRepo, userID, plaidItemID)
	if err != nil {
		return nil, err
	}
	tx := s.db.WithContext(ctx)
	var link accountLink
	err = unresolvedLinks(tx, userID, item.ID).Order("id").First(&link).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	candidates, err := relinkCandidates(tx, link)
	return &RelinkReview{
		Account:  RelinkQuestion{link.ID, link.Name, link.Mask, link.AccountType, link.Currency},
		Accounts: candidates,
	}, err
}

// ConfirmRelink keeps the owner's answer. The next sync binds the account and
// reads its history from the start.
func (s *Service) ConfirmRelink(ctx context.Context, userID int64, plaidItemID string, selection RelinkSelection) error {
	if selection.New == (selection.MatchID != nil) {
		return ErrRelinkSelection
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		items := repository.NewPlaidItemRepository(tx)
		item, err := findItem(ctx, items, userID, plaidItemID)
		if err != nil {
			return err
		}
		var link accountLink
		err = unresolvedLinks(tx, userID, item.ID).First(&link, selection.ReviewID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRelinkSelection
		}
		if err != nil {
			return err
		}
		if selection.MatchID != nil {
			candidates, err := relinkCandidates(tx, link)
			if err != nil {
				return err
			}
			if !containsCandidate(candidates, *selection.MatchID) {
				return ErrRelinkSelection
			}
		}
		if err := tx.Model(&link).Updates(map[string]any{"account_id": selection.MatchID, "confirmed_new": selection.New}).Error; err != nil {
			return err
		}
		return items.ClearCursor(ctx, userID, item.ID)
	})
}

func unresolvedLinks(tx *gorm.DB, userID, itemID int64) *gorm.DB {
	return tx.Where("user_id = ? AND plaid_item_id = ? AND account_id IS NULL AND NOT confirmed_new", userID, itemID)
}

func relinkCandidates(tx *gorm.DB, link accountLink) ([]RelinkCandidate, error) {
	var accounts []quotedAccount
	if err := linkedAccounts(tx, link.UserID).Order("accounts.name, accounts.id").Scan(&accounts).Error; err != nil {
		return nil, err
	}
	out := []RelinkCandidate{}
	for _, a := range accounts {
		if link.couldBe(a) {
			out = append(out, RelinkCandidate{a.ID, a.Name, a.LastFour})
		}
	}
	return out, nil
}

func containsCandidate(candidates []RelinkCandidate, id int64) bool {
	for _, c := range candidates {
		if c.ID == id {
			return true
		}
	}
	return false
}
