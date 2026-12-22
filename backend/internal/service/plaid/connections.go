package plaid

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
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
	ctx = logging.WithPrivateLogs(ctx)
	if !s.Configured() {
		return LinkToken{}, ErrNotConfigured
	}
	item, err := findItem(ctx, s.itemRepo, userID, plaidItemID)
	if err != nil {
		return LinkToken{}, err
	}
	products, err := s.linkedAccountProducts(ctx, *item)
	if err != nil {
		return LinkToken{}, err
	}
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

// DisconnectItem stops a connection. Its accounts and entries stay. An older
// connection to the same accounts picks them up again on its next sync.
func (s *Service) DisconnectItem(ctx context.Context, userID int64, plaidItemID string) error {
	if s == nil || s.itemRepo == nil || s.db == nil {
		return ErrNotConfigured
	}
	return s.db.WithContext(logging.WithPrivateLogs(ctx)).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		items := repository.NewPlaidItemRepository(tx)
		item, err := findItem(ctx, items, userID, plaidItemID)
		if err != nil {
			return err
		}
		return items.SoftDelete(ctx, userID, item.ID)
	})
}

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
}

// ListItemsWithSyncErrors returns the user's connections with what each needs
// from its owner.
func (s *Service) ListItemsWithSyncErrors(ctx context.Context, userID int64) ([]PlaidItemSummary, error) {
	if s == nil || s.itemRepo == nil {
		return nil, ErrNotConfigured
	}
	ctx = logging.WithPrivateLogs(ctx)
	items, err := s.itemRepo.ListByUser(ctx, userID)
	if err != nil || len(items) == 0 {
		return []PlaidItemSummary{}, err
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
	out := make([]PlaidItemSummary, 0, len(items))
	for _, item := range items {
		products, err := s.linkedAccountProducts(ctx, item)
		if err != nil {
			return nil, err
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
		})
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

// linkedAccountProducts says what the accounts a connection feeds need.
func (s *Service) linkedAccountProducts(ctx context.Context, item model.PlaidItem) ([]LinkProduct, error) {
	if s.acctRepo == nil {
		return nil, nil
	}
	accounts, err := s.acctRepo.ListByPlaidItemID(logging.WithPrivateLogs(ctx), item.UserID, item.PlaidItemID)
	if err != nil {
		return nil, fmt.Errorf("plaid: check linked accounts: %w", err)
	}
	var bank, investment bool
	for _, account := range accounts {
		if account.IsActive {
			bank = bank || supportsBankTransactions(account.AccountType)
			investment = investment || model.IsPortfolioAccountType(account.AccountType)
		}
	}
	var products []LinkProduct
	if bank {
		products = append(products, LinkTransactions)
	}
	if investment {
		products = append(products, LinkInvestments)
	}
	return products, nil
}

func supportsBankTransactions(accountType string) bool {
	switch accountType {
	case "checking", "savings", "credit_card", "loan":
		return true
	default:
		return false
	}
}
