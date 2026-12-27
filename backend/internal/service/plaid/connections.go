package plaid

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// CreateLinkToken returns a one-shot token for the institution picker.
func (s *Service) CreateLinkToken(ctx context.Context, userID int64, product LinkProduct) (LinkToken, error) {
	if !s.Configured() {
		return LinkToken{}, ErrNotConfigured
	}
	return s.client.CreateLinkToken(ctx, userID, product)
}

// CreateUpdateLinkToken returns a token that lets the owner sign in again on
// a connection they already have, and grant what its accounts need (#364).
func (s *Service) CreateUpdateLinkToken(ctx context.Context, userID int64, plaidItemID string) (LinkToken, error) {
	if !s.Configured() {
		return LinkToken{}, ErrNotConfigured
	}
	item, err := findItem(ctx, s.itemRepo, userID, plaidItemID)
	if err != nil {
		return LinkToken{}, err
	}
	accounts, err := s.linkedAccounts(ctx, *item)
	if err != nil {
		return LinkToken{}, err
	}
	products := accountProducts(accounts)
	token, err := s.accessToken(item)
	if err != nil {
		return LinkToken{}, err
	}
	var additional []LinkProduct
	if len(products) > 0 {
		access, err := s.client.FetchItemProducts(ctx, token)
		if err != nil {
			return LinkToken{}, err
		}
		for _, product := range products {
			supported := slices.Contains(access.Available, product) || slices.Contains(access.Products, product)
			if supported && !access.granted(product) {
				additional = append(additional, product)
			}
		}
	}
	return s.client.CreateUpdateLinkToken(ctx, userID, token, additional)
}

// ResetSandboxItemLogin makes a sandbox connection ask for a new sign-in, so
// that acceptance tests can go through it. The handler allows it only when
// PLAID_ENV is sandbox.
func (s *Service) ResetSandboxItemLogin(ctx context.Context, userID int64, plaidItemID string) error {
	if !s.Configured() {
		return ErrNotConfigured
	}
	item, err := findItem(ctx, s.itemRepo, userID, plaidItemID)
	if err != nil {
		return err
	}
	token, err := s.accessToken(item)
	if err != nil {
		return err
	}
	return s.client.ResetSandboxItemLogin(ctx, token)
}

// ExchangePublicToken trades the token Plaid Link returned for a lasting
// connection and stores it with its access token encrypted.
func (s *Service) ExchangePublicToken(ctx context.Context, userID int64, publicToken string) (*model.PlaidItem, error) {
	if !s.Configured() {
		return nil, ErrNotConfigured
	}
	publicToken = strings.TrimSpace(publicToken)
	if publicToken == "" {
		return nil, ErrInvalidPublicToken
	}
	item, err := s.client.ExchangePublicToken(ctx, publicToken)
	if err != nil {
		return nil, err
	}
	if item.AccessToken == "" || item.ItemID == "" {
		return nil, fmt.Errorf("plaid: exchange returned empty token/item_id")
	}
	enc, err := s.box.Encrypt([]byte(item.AccessToken))
	if err != nil {
		return nil, fmt.Errorf("plaid: encrypt access token: %w", err)
	}
	row := &model.PlaidItem{
		UserID:                        userID,
		PlaidItemID:                   item.ItemID,
		AccessTokenEnc:                enc,
		InstitutionID:                 item.InstitutionID,
		InstitutionName:               item.InstitutionName,
		Status:                        "active",
		InvestmentTransactionsEnabled: true,
	}
	if err := s.itemRepo.Create(ctx, row); err != nil {
		return nil, fmt.Errorf("plaid: persist item: %w", err)
	}
	return row, nil
}

// DisconnectItem ends a connection at Plaid and then here. Its accounts and
// entries stay. An older connection to the same accounts picks them up again
// on its next sync.
//
// The access token is the only way to end a connection at Plaid, so it is
// dropped only once Plaid has done that. If anything fails, the connection
// stays listed and disconnecting again finishes the job (#731).
func (s *Service) DisconnectItem(ctx context.Context, userID int64, plaidItemID string) error {
	if !s.Configured() || s.db == nil {
		return ErrNotConfigured
	}
	item, err := s.itemRepo.GetWithDisconnected(ctx, userID, plaidItemID)
	if errors.Is(err, repository.ErrNotFound) {
		return ErrItemNotFound
	}
	if err != nil {
		return fmt.Errorf("plaid: lookup item: %w", err)
	}
	if len(item.AccessTokenEnc) == 0 {
		return nil // already disconnected on both sides
	}
	token, err := s.accessToken(item)
	if err != nil {
		return err
	}
	if err := s.client.RemoveItem(ctx, token); err != nil {
		return err
	}
	// Plaid has removed it: record that even if the browser has gone away.
	ctx = context.WithoutCancel(ctx)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		return repository.NewPlaidItemRepository(tx).Disconnect(ctx, userID, plaidItemID)
	})
}

// statusDisconnected marks a connection that was disconnected here before
// Offbook also told Plaid. Disconnecting it again ends it at Plaid.
const statusDisconnected = "disconnected"

// PlaidItemSummary is a connection as the Settings page shows it.
type PlaidItemSummary struct {
	model.PlaidItem
	HoldingsNotice       string        `json:"holdings_notice,omitempty"`
	UnresolvedSyncErrors int64         `json:"unresolved_sync_errors"`
	ReauthorizeFor       []LinkProduct `json:"reauthorize_for,omitempty"`
	// NeedsRelinkReview: Offbook cannot tell which account one of the
	// reported accounts is, and is waiting for the owner to say.
	NeedsRelinkReview bool `json:"needs_relink_review,omitempty"`
	// Replaced: a newer connection now feeds every account this one had.
	Replaced bool `json:"replaced,omitempty"`
	// TransactionsPending: Plaid accepted the connection for transactions but
	// has not prepared the first batch.
	TransactionsPending bool `json:"transactions_pending,omitempty"`
	// HiddenAccounts names the accounts it feeds that the owner hid. When
	// those are all of them, AllHidden says that only Settings speaks of it.
	HiddenAccounts []string `json:"hidden_accounts,omitempty"`
	AllHidden      bool     `json:"all_hidden,omitempty"`
}

// ListItemsWithSyncErrors returns the user's connections with what each needs
// from its owner. Connections that only Plaid still has come last.
func (s *Service) ListItemsWithSyncErrors(ctx context.Context, userID int64) ([]PlaidItemSummary, error) {
	if s == nil || s.itemRepo == nil {
		return nil, ErrNotConfigured
	}
	items, err := s.itemRepo.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	left, err := s.itemRepo.ListLeftAtPlaid(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	counts := map[int64]int64{}
	if s.syncErrRepo != nil {
		if counts, err = s.syncErrRepo.UnresolvedCountsByItems(ctx, userID, ids); err != nil {
			return nil, fmt.Errorf("plaid: count sync errors: %w", err)
		}
	}
	links, err := s.linkStates(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]PlaidItemSummary, 0, len(items)+len(left))
	for _, item := range items {
		accounts, err := s.linkedAccounts(ctx, item)
		if err != nil {
			return nil, err
		}
		products := accountProducts(accounts)
		var hidden []string
		for _, account := range accounts {
			if !account.IsActive {
				hidden = append(hidden, account.Name)
			}
		}
		pending := slices.Contains(products, LinkTransactions) && item.Cursor != nil && *item.Cursor == ""
		notice, holdingsOnly := service.HoldingsNotice(&item, nil)
		if holdingsOnly {
			item.LastSyncError = nil
		}
		out = append(out, PlaidItemSummary{
			PlaidItem:            item,
			HoldingsNotice:       notice,
			UnresolvedSyncErrors: counts[item.ID],
			ReauthorizeFor:       slices.DeleteFunc(products, func(p LinkProduct) bool { return hasConsent(item, p) }),
			NeedsRelinkReview:    links[item.ID].Unresolved,
			Replaced:             links[item.ID].Replaced,
			TransactionsPending:  pending,
			HiddenAccounts:       hidden,
			AllHidden:            len(hidden) > 0 && len(hidden) == len(accounts),
		})
	}
	for _, item := range left {
		item.Status, item.LastSyncStatus, item.LastSyncError = statusDisconnected, statusDisconnected, nil
		out = append(out, PlaidItemSummary{PlaidItem: item})
	}
	return out, nil
}

// hasConsent reports whether a connection has a product its accounts need, or
// it is too early to tell. A stored sync position, even an empty one, means
// Plaid accepted /transactions/sync. Without one, only a completed sync shows
// that consent is missing: a failed one gets the ordinary reconnect.
func hasConsent(item model.PlaidItem, product LinkProduct) bool {
	if product == LinkInvestments {
		return item.InvestmentTransactionsEnabled
	}
	return item.Cursor != nil || (item.LastSyncStatus != "ok" && item.LastSyncStatus != "ok_with_errors")
}

type linkState struct {
	PlaidItemID int64
	Unresolved  bool
	Replaced    bool
}

func (s *Service) linkStates(ctx context.Context, userID int64) (map[int64]linkState, error) {
	out := map[int64]linkState{}
	if s.db == nil {
		return out, nil
	}
	var rows []linkState
	err := s.db.WithContext(ctx).Raw(`
		SELECT l.plaid_item_id, bool_or(l.account_id IS NULL AND NOT l.confirmed_new) AS unresolved,
			bool_and(l.account_id IS NOT NULL) AND NOT EXISTS (
				SELECT 1 FROM accounts a WHERE a.user_id = i.user_id AND a.plaid_item_id = i.plaid_item_id AND a.deleted_at IS NULL
			) AS replaced
		FROM plaid_account_links l JOIN plaid_items i ON i.id = l.plaid_item_id
		WHERE l.user_id = ? GROUP BY l.plaid_item_id, i.user_id, i.plaid_item_id`, userID).Scan(&rows).Error
	for _, row := range rows {
		out[row.PlaidItemID] = row
	}
	return out, err
}

// linkedAccounts lists the accounts a connection feeds, hidden ones too.
func (s *Service) linkedAccounts(ctx context.Context, item model.PlaidItem) ([]model.Account, error) {
	if s.acctRepo == nil {
		return nil, nil
	}
	accounts, err := s.acctRepo.ListByPlaidItemID(ctx, item.UserID, item.PlaidItemID)
	if err != nil {
		return nil, fmt.Errorf("plaid: check linked accounts: %w", err)
	}
	return accounts, nil
}

// accountProducts says what the accounts a connection feeds need.
func accountProducts(accounts []model.Account) []LinkProduct {
	var bank, investment bool
	for _, account := range accounts {
		bank = bank || model.IsBankAccountType(account.AccountType)
		investment = investment || model.IsPortfolioAccountType(account.AccountType)
	}
	var products []LinkProduct
	if bank {
		products = append(products, LinkTransactions)
	}
	if investment {
		products = append(products, LinkInvestments)
	}
	return products
}
