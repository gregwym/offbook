package plaid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/plaid/plaid-go/v40/plaid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// requestIDPattern strips Plaid `request_id=...` tokens (and JSON `"request_id":"..."`)
// from raw error strings before they're surfaced to users — they're internal-
// trace identifiers, not user-actionable.
var requestIDPattern = regexp.MustCompile(`(?i)(?:[, ]?\brequest_id\b\s*[:=]\s*"?[A-Za-z0-9_-]+"?)`)

// Domain errors. Handlers map these to HTTP status codes.
var (
	// ErrNotConfigured is returned when a Plaid-bound operation is attempted
	// on an instance that has no PLAID_CLIENT_ID. Handlers should 503.
	ErrNotConfigured = errors.New("plaid is not configured on this instance")

	// ErrInvalidPublicToken is returned when /link/exchange is called with an
	// empty or malformed token. Plaid itself enforces the deeper validation;
	// we just block obvious garbage before the round trip.
	ErrInvalidPublicToken = errors.New("public_token is required")

	// ErrItemNotFound is returned when sync-accounts is called against an
	// item_id that doesn't exist or doesn't belong to the session user.
	// Handlers should 404.
	ErrItemNotFound = errors.New("plaid item not found")
)

// reauthErrorCodes are Plaid `error_code` values that mean the stored
// access_token's credentials are stale — retrying the same token just fails
// forever, and only a fresh Link "update mode" session (see
// CreateUpdateLinkToken) can resolve it. See #364.
var reauthErrorCodes = map[string]bool{
	"ITEM_LOGIN_REQUIRED": true,
	"PENDING_EXPIRATION":  true,
}

// isReauthRequired reports whether the error chain contains a structured
// Plaid error whose error_code names a credential problem that requires
// Link update mode, as opposed to a transient/generic failure.
func isReauthRequired(err error) bool {
	for cur := err; cur != nil; cur = errors.Unwrap(cur) {
		if pe, convErr := plaid.ToPlaidError(cur); convErr == nil {
			return reauthErrorCodes[pe.ErrorCode]
		}
	}
	return false
}

// Notifier is alerted when a Plaid item's sync status enters "error" or
// "reauth_required". Matches the method shape of internal/service/jobs.Notifier
// and internal/service/notify.Notifier by structural typing; this package
// deliberately does not import either, to stay decoupled from the alerting
// implementation.
type Notifier interface {
	// Notify delivers a failure alert. Implementations must return promptly
	// and must not panic.
	Notify(ctx context.Context, subject, detail string)
}

// SyncAccountsResult summarizes what changed on a discovery run.
// Created + updated together cover every Plaid account on the item.
type SyncAccountsResult struct {
	Created                   int           `json:"created"`
	Updated                   int           `json:"updated"`
	Products                  []LinkProduct `json:"products"`
	portfoliosNeedingHoldings []string
	creditAccountIDs          []string
	productAccess             ItemProducts
	hasBankAccounts           bool
	itemID                    int64
	investmentItem            *model.PlaidItem
	investmentAccountIDs      []string
	reportedCash              map[string]decimal.Decimal
}

// SyncTransactionsResult summarizes a /transactions/sync drain. Inserted
// is the count of rows actually written (i.e., excludes duplicates that
// hit the ON CONFLICT DO NOTHING path). Resurrected counts `added` rows
// whose plaid_transaction_id matched a previously-soft-deleted local row —
// they are undeleted in place rather than inserted as duplicates (see #63).
// Removed is the count of Plaid IDs we were told to forget — for the
// initial pull this is always 0. Failed is the count of individual rows
// that landed in plaid_sync_errors instead of the transactions table —
// the cursor still advances and other rows still commit (see #80 +
// docs/ADR/0011).
type SyncTransactionsResult struct {
	Inserted    int64 `json:"inserted"`
	Resurrected int   `json:"resurrected"`
	Modified    int   `json:"modified"`
	Removed     int   `json:"removed"`
	Failed      int   `json:"failed"`
}

// Service orchestrates the Plaid Link flow: issue link tokens, exchange
// public_tokens for durable access_tokens, and discover accounts behind
// each linked item. access_tokens are encrypted at rest (ADR-0010).
//
// Like every domain service, it scopes by user_id derived from the session
// at the handler layer. Holder names from /identity/get are routed through
// piiSvc into pii_store — never written onto the accounts row directly.
type Service struct {
	client       Client
	box          *crypto.SecretBox
	itemRepo     repository.PlaidItemRepository
	acctRepo     repository.AccountRepository
	txRepo       repository.TransactionRepository
	syncErrRepo  repository.PlaidSyncErrorRepository
	assetRepo    repository.AssetRepository
	positionRepo repository.PositionRepository
	piiSvc       *service.PIIService
	// catMapper resolves Plaid PFCs to local categories at sync time.
	// Nil = no auto-categorization (rows land uncategorized; user picks).
	catMapper *CategoryMapper
	// ruleRepo lets the sync path load the user's categorization rules
	// once per drain and apply them ahead of the Plaid PFC default.
	// Nil = rules feature not wired in this build; sync still works.
	ruleRepo repository.CategorizationRuleRepository
	// notifier is alerted when an item's sync status flips to "error" (#360).
	// Nil = no alerting wired; the status column is still updated either way.
	notifier Notifier
	// now is overridable in tests. Nil uses the wall clock.
	now func() time.Time
	// Set only on the scheduled attempt for an item whose last sync failed.
	continuingSyncError bool
	// db is a deliberate exception to the "services don't see *gorm.DB"
	// guideline. SyncTransactions needs to wrap the per-item drain in a
	// single Postgres transaction so it can use savepoints around each
	// row insert (see #80 / docs/ADR/0011 — partial-success DLQ). Inside
	// the transaction callback we construct fresh tx-bound repo instances
	// so all writes hit the same transaction. SyncAccounts also uses it
	// to wrap the per-account (account + cash position) write pair so a
	// mid-flight failure rolls back both rows together.
	db *gorm.DB
}

// NewService constructs a Service. Pass nil for client/box/repos to
// indicate the instance is not Plaid-enabled — calls then return
// ErrNotConfigured. txRepo, piiSvc, db, and catMapper are only needed
// for the discovery and transaction-sync surfaces; link-only setups can
// pass nil and the affected methods will error out cleanly. catMapper
// may be nil even when Plaid is otherwise configured — transactions
// then land uncategorized.
func NewService(
	client Client,
	box *crypto.SecretBox,
	itemRepo repository.PlaidItemRepository,
	acctRepo repository.AccountRepository,
	txRepo repository.TransactionRepository,
	syncErrRepo repository.PlaidSyncErrorRepository,
	assetRepo repository.AssetRepository,
	positionRepo repository.PositionRepository,
	piiSvc *service.PIIService,
	catMapper *CategoryMapper,
	db *gorm.DB,
) *Service {
	return &Service{
		client:       client,
		box:          box,
		itemRepo:     itemRepo,
		acctRepo:     acctRepo,
		txRepo:       txRepo,
		syncErrRepo:  syncErrRepo,
		assetRepo:    assetRepo,
		positionRepo: positionRepo,
		piiSvc:       piiSvc,
		catMapper:    catMapper,
		db:           db,
	}
}

// WithRuleRepo wires the user-rule repository so SyncTransactions applies
// rules ahead of Plaid's PFC default. Optional; without it the sync still
// works and rows fall back to plaid_default / uncategorized.
func (s *Service) WithRuleRepo(r repository.CategorizationRuleRepository) *Service {
	s.ruleRepo = r
	return s
}

// WithNotifier wires the alerting seam for item sync errors (#360). Optional;
// without it, sync-status transitions still happen, just without an alert.
func (s *Service) WithNotifier(n Notifier) *Service {
	s.notifier = n
	return s
}

// SetClock overrides the clock used for report timestamps in tests.
func (s *Service) SetClock(fn func() time.Time) *Service {
	s.now = fn
	return s
}

func (s *Service) nowUTC() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

// notifyItemError alerts the wired Notifier that a Plaid item's sync just
// entered "error" status. No-op when no notifier is wired (nil receiver or
// nil s.notifier). Never panics — a broken alert must not affect sync itself.
func (s *Service) notifyItemError(ctx context.Context, plaidItemID, detail string) {
	if s == nil || s.notifier == nil || s.continuingSyncError {
		return
	}
	defer func() { _ = recover() }()
	subject := fmt.Sprintf("Plaid item sync error: %s", plaidItemID)
	s.notifier.Notify(ctx, subject, detail)
}

// notifyItemReauth alerts the wired Notifier that a Plaid item's sync just
// entered "reauth_required" status (#364) — distinct subject line from
// notifyItemError so the alert is actionable ("go reconnect it") rather than
// read as a generic failure. No-op when no notifier is wired. Never panics.
func (s *Service) notifyItemReauth(ctx context.Context, plaidItemID, detail string) {
	if s == nil || s.notifier == nil {
		return
	}
	defer func() { _ = recover() }()
	subject := fmt.Sprintf("Plaid item needs reconnect: %s", plaidItemID)
	s.notifier.Notify(ctx, subject, detail)
}

// loadUserRules returns the user's active rules in priority order,
// precompiled. Returns nil when the rule repo isn't wired or the user has
// no rules — callers feed nil straight into MapPlaidTransaction.
func (s *Service) loadUserRules(ctx context.Context, userID int64) ([]categorization.CompiledRule, error) {
	if s == nil || s.ruleRepo == nil {
		return nil, nil
	}
	rules, err := s.ruleRepo.List(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("plaid: load rules: %w", err)
	}
	return categorization.Compile(rules), nil
}

// Configured reports whether the service has the wiring to actually call
// Plaid. Callers should usually let the methods themselves return
// ErrNotConfigured, but a few surfaces (health, frontend feature flags)
// want a cheap query.
func (s *Service) Configured() bool {
	return s != nil && s.client != nil && s.box != nil && s.itemRepo != nil
}

// CreateLinkToken returns a one-shot token for the institution picker.
func (s *Service) CreateLinkToken(ctx context.Context, userID int64, product LinkProduct) (LinkToken, error) {
	if !s.Configured() {
		return LinkToken{}, ErrNotConfigured
	}
	return s.client.CreateLinkToken(ctx, userID, product)
}

// CreateUpdateLinkToken returns a link_token that launches Plaid Link in
// update mode against plaidItemID's existing access_token — used to resolve
// a "reauth_required" item (#364). Ownership is enforced the same way as
// every other item-scoped call: GetByPlaidItemID is userID-scoped, so a
// caller can't request an update-mode token for someone else's item.
func (s *Service) CreateUpdateLinkToken(ctx context.Context, userID int64, plaidItemID string) (LinkToken, error) {
	ctx = logging.WithPrivateLogs(ctx)
	if !s.Configured() {
		return LinkToken{}, ErrNotConfigured
	}
	item, err := s.itemRepo.GetByPlaidItemID(ctx, userID, plaidItemID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return LinkToken{}, ErrItemNotFound
		}
		return LinkToken{}, fmt.Errorf("plaid: lookup item: %w", err)
	}
	products, err := s.linkedAccountProducts(ctx, *item)
	if err != nil {
		return LinkToken{}, err
	}
	tokenBytes, err := s.box.Decrypt(item.AccessTokenEnc)
	if err != nil {
		return LinkToken{}, fmt.Errorf("plaid: decrypt access_token: %w", err)
	}
	defer zeroBytes(tokenBytes)
	token := string(tokenBytes)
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

// ResetSandboxItemLogin forces plaidItemID into ITEM_LOGIN_REQUIRED via
// Plaid's sandbox-only /sandbox/item/reset_login, so acceptance tests can
// exercise the #364 re-auth flow without a real bank forcing it. Callers
// (the handler) must additionally gate this on PLAID_ENV=sandbox — Plaid's
// own API already rejects the call outside sandbox, but failing fast avoids
// leaking that round trip to a production caller.
func (s *Service) ResetSandboxItemLogin(ctx context.Context, userID int64, plaidItemID string) error {
	if !s.Configured() {
		return ErrNotConfigured
	}
	item, err := s.itemRepo.GetByPlaidItemID(ctx, userID, plaidItemID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrItemNotFound
		}
		return fmt.Errorf("plaid: lookup item: %w", err)
	}
	tokenBytes, err := s.box.Decrypt(item.AccessTokenEnc)
	if err != nil {
		return fmt.Errorf("plaid: decrypt access_token: %w", err)
	}
	defer zeroBytes(tokenBytes)
	return s.client.ResetSandboxItemLogin(ctx, string(tokenBytes))
}

// ListItems returns the user's linked Plaid items (excluding soft-deleted).
// The access_token is never serialized — see model.PlaidItem json tags.
func (s *Service) ListItems(ctx context.Context, userID int64) ([]model.PlaidItem, error) {
	if s == nil || s.itemRepo == nil {
		return nil, ErrNotConfigured
	}
	return s.itemRepo.ListByUser(ctx, userID)
}

// DisconnectItem stops syncing an Item in Offbook. Its ledger remains visible.
func (s *Service) DisconnectItem(ctx context.Context, userID int64, plaidItemID string) error {
	if s == nil || s.itemRepo == nil || s.db == nil {
		return ErrNotConfigured
	}
	ctx = logging.WithPrivateLogs(ctx)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlaidLedger(ctx, tx, userID); err != nil {
			return err
		}
		items := repository.NewPlaidItemRepository(tx)
		item, err := findDisconnectItem(ctx, items, userID, plaidItemID)
		if err != nil {
			return err
		}
		undo, pending, err := lookupReplacement(tx, *item)
		if err != nil {
			return err
		}
		if undo != nil {
			return ErrUndoReplacementRequired
		}
		if pending {
			return ErrUndoReplacementChanged
		}
		var dependents []int64
		if err := pendingReplacementBindings(tx, userID).Where("original.id = ?", item.ID).
			Limit(1).Pluck("a.id", &dependents).Error; err != nil {
			return err
		}
		if len(dependents) != 0 {
			return ErrPendingReplacementDependsOnOriginal
		}
		return items.SoftDelete(ctx, userID, item.ID)
	})
}

func findDisconnectItem(ctx context.Context, items repository.PlaidItemRepository, userID int64, plaidItemID string) (*model.PlaidItem, error) {
	item, err := items.GetByPlaidItemID(ctx, userID, plaidItemID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrItemNotFound
		}
		return nil, fmt.Errorf("plaid: lookup item: %w", err)
	}
	return item, nil
}

// ExchangePublicToken trades a public_token from Plaid Link for a durable
// access_token + item_id, encrypts the access_token, and persists a new
// plaid_items row scoped to userID.
//
// Returns the persisted model.PlaidItem (without the access token, which
// stays inside `AccessTokenEnc`).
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
		// Defensive: Plaid never returns a successful response with these
		// empty, but if the SDK contract ever drifts we want a clear error
		// rather than persisting a useless row.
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

// SyncAccounts pulls /accounts/get (plus best-effort /identity/get) for
// the given item and upserts matching accounts rows for the session user.
// Holder names land in pii_store via the injected pii_service; nothing in
// this method writes PII to the accounts row directly.
//
// Idempotency: re-running with no upstream changes produces 0 inserts and
// re-upserts the same pii_store rows (Set is keyed on the unique constraint).
//
// Not wrapped in db.Transaction: the Plaid sync is driven by an external
// source of truth and is naturally re-entrant — a mid-flight failure
// self-heals on the next sync. Wrapping would require threading a *gorm.DB
// through the repo abstraction, which is a broader refactor (filed as
// follow-up if needed).
func (s *Service) SyncAccounts(ctx context.Context, userID int64, plaidItemID string) (SyncAccountsResult, error) {
	return s.discoverAccounts(ctx, userID, plaidItemID, false)
}

// Combined sync holds the fresh report in memory until movements are imported.
func (s *Service) discoverAccounts(ctx context.Context, userID int64, plaidItemID string, combined bool) (out SyncAccountsResult, retErr error) {
	ctx = logging.WithPrivateLogs(ctx)
	if !s.Configured() || s.acctRepo == nil || s.piiSvc == nil {
		return SyncAccountsResult{}, ErrNotConfigured
	}

	item, err := s.itemRepo.GetByPlaidItemID(ctx, userID, plaidItemID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return SyncAccountsResult{}, ErrItemNotFound
		}
		return SyncAccountsResult{}, fmt.Errorf("plaid: lookup item: %w", err)
	}
	defer func() {
		if retErr != nil {
			s.recordSyncFailure(context.WithoutCancel(ctx), item, retErr)
		}
	}()

	tokenBytes, err := s.box.Decrypt(item.AccessTokenEnc)
	if err != nil {
		return SyncAccountsResult{}, fmt.Errorf("plaid: decrypt access_token: %w", err)
	}
	defer zeroBytes(tokenBytes)

	result, err := s.client.FetchAccounts(ctx, string(tokenBytes))
	if err != nil {
		return SyncAccountsResult{}, err
	}

	institutionSlug := ""
	if result.InstitutionID != nil {
		institutionSlug = *result.InstitutionID
	}

	out.Products = make([]LinkProduct, 0, 2)
	// A discovery that selected no portfolios differs from a holdings-only
	// pull with no discovery. Only the latter covers every linked portfolio.
	out.portfoliosNeedingHoldings = []string{}
	for _, product := range result.Products {
		if product == LinkTransactions || product == LinkInvestments {
			out.Products = append(out.Products, product)
		}
	}
	out.productAccess = result.ItemProducts
	out.itemID = item.ID
	investmentsGranted := result.granted(LinkInvestments)
	if institutionSlug == "" && item.InstitutionID != nil {
		institutionSlug = *item.InstitutionID
	}
	bindings, err := s.bindDiscoveredAccounts(ctx, item, institutionSlug, result.Accounts)
	if err != nil {
		return out, err
	}
	var hasInvestmentAccounts bool
	for _, binding := range bindings {
		da, acct := binding.discovered, binding.account
		accountType := acct.AccountType
		if !acct.IsActive {
			continue
		}
		out.hasBankAccounts = out.hasBankAccounts || supportsBankTransactions(accountType)
		if accountType == "credit_card" {
			out.creditAccountIDs = append(out.creditAccountIDs, da.PlaidAccountID)
		}
		if model.IsPortfolioAccountType(accountType) {
			out.portfoliosNeedingHoldings = append(out.portfoliosNeedingHoldings, da.PlaidAccountID)
			if da.Type == "investment" || da.Type == "brokerage" {
				hasInvestmentAccounts = true
				if investmentsGranted {
					out.investmentAccountIDs = append(out.investmentAccountIDs, da.PlaidAccountID)
				}
			}
		}
		if binding.created {
			out.Created++
		} else {
			out.Updated++
		}
		if !model.IsPortfolioAccountType(accountType) && da.Balances.Current.Valid {
			if out.reportedCash == nil {
				out.reportedCash = make(map[string]decimal.Decimal)
			}
			quantity := cashQuantity(accountType, da.Balances.Current.Decimal)
			out.reportedCash[da.PlaidAccountID] = quantity
			if !binding.deferCash && (!combined || !out.syncsBankTransactions()) {
				err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					deferOpening := supportsBankTransactions(accountType) && out.productAccess.granted(LinkTransactions)
					return reconcileCash(ctx, repository.NewTransactionRepository(tx), repository.NewBalanceObservationRepository(tx), repository.NewPositionRepository(tx), acct, &quantity, deferOpening)
				})
				if err != nil {
					return out, err
				}
			}
		}
		if !binding.keepHolder {
			if err := s.writeHolderNames(ctx, userID, acct.ID, da.HolderNames); err != nil {
				return out, err
			}
		}
	}
	// Plaid can accept the renewed credentials before reflecting the new
	// grants. With no product to run, account discovery clears the old login
	// error so the scheduler can check for the grants on its next pass.
	if item.LastSyncStatus == "reauth_required" && !out.syncsBankTransactions() && !out.syncsHoldings() {
		if err := s.itemRepo.ClearReauthorization(ctx, item); err != nil {
			return out, fmt.Errorf("plaid: clear renewed login status: %w", err)
		}
	}
	if hasInvestmentAccounts && !result.unknown() && item.InvestmentTransactionsEnabled != investmentsGranted {
		if err := s.itemRepo.SetInvestmentTransactionsEnabled(ctx, userID, item.ID, investmentsGranted); err != nil {
			return out, fmt.Errorf("plaid: update investment sync status: %w", err)
		}
		item.InvestmentTransactionsEnabled = investmentsGranted
	}
	if len(out.investmentAccountIDs) > 0 {
		out.investmentItem = item
	}
	s.fillInstitution(ctx, item, result)
	return out, nil
}

func (s *Service) fillInstitution(ctx context.Context, item *model.PlaidItem, accounts AccountsResult) {
	if item.InstitutionID != nil && item.InstitutionName != nil {
		return
	}
	id, name := item.InstitutionID, item.InstitutionName
	if id == nil {
		id = accounts.InstitutionID
	}
	if name == nil {
		name = accounts.InstitutionName
		if name == nil && id != nil {
			lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			found, err := s.client.FetchInstitutionName(lookupCtx, *id)
			cancel()
			if err == nil {
				name = strPtr(strings.TrimSpace(found))
			}
		}
	}

	// Metadata is best effort. Leave missing fields for the next sync to retry.
	if (item.InstitutionID == nil && id != nil) || (item.InstitutionName == nil && name != nil) {
		_ = s.itemRepo.FillInstitution(ctx, item.UserID, item.ID, id, name)
	}
}

// cashQuantity converts Plaid's reported balances.current into the signed
// position quantity ADR-0013 expects. Plaid reports credit card and loan
// balances as a positive "amount owed"; everywhere else in Offbook a
// liability must be a negative quantity so Σ(quantity × price) subtracts it
// from net worth instead of adding it (#369).
func cashQuantity(accountType string, reported decimal.Decimal) decimal.Decimal {
	if IsLiabilityAccountType(accountType) {
		return reported.Neg()
	}
	return reported
}

func saveDiscoveredAccount(ctx context.Context, tx *gorm.DB, acct *model.Account) error {
	repo := repository.NewAccountRepository(tx)
	var err error
	if acct.ID == 0 {
		err = repo.Create(ctx, acct)
	} else {
		err = tx.WithContext(ctx).Model(&model.Account{}).
			Where("user_id = ? AND id = ?", acct.UserID, acct.ID).
			Updates(map[string]any{
				"plaid_account_id":    acct.PlaidAccountID,
				"plaid_item_id":       acct.PlaidItemID,
				"plaid_persistent_id": acct.PlaidPersistentID,
			}).Error
	}
	return err
}

// writeHolderNames routes Plaid's owner names into pii_store. We coalesce
// multiple names into a single semicolon-delimited string so the storage
// schema (one field per record) stays simple — joint accounts surface as
// "Alice Smith; Bob Smith" rather than overwriting each other.
func (s *Service) writeHolderNames(ctx context.Context, userID, accountID int64, names []string) error {
	cleaned := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n != "" {
			cleaned = append(cleaned, n)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	joined := strings.Join(cleaned, "; ")
	if err := s.piiSvc.SetAccountPII(ctx, userID, accountID, map[string]string{
		"holder_name": joined,
	}); err != nil {
		return fmt.Errorf("plaid: pii holder_name: %w", err)
	}
	return nil
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	v := s
	return &v
}

// zeroBytes scrubs a decrypted token buffer after use. Best-effort — Go's
// GC may have already copied — but reduces the window where a heap dump
// would surface the plaintext bearer token.
func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// safeSyncErrorMessage extracts a user-presentable string from a sync error.
//
// Preference order:
//  1. If the chain contains a Plaid GenericOpenAPIError, surface the
//     structured `error_code` + `display_message` (already polished by Plaid).
//  2. Otherwise fall back to the error string with two redactions: any
//     `request_id=...` token gets dropped, and the result is capped so a
//     pathological wrapped error doesn't blow out the TEXT column or UI pill.
//
// Internal stack frames are already absent — `fmt.Errorf("plaid: ... %w")`
// only contains our own prefixes, which are safe to expose.
func safeSyncErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	for cur := err; cur != nil; cur = errors.Unwrap(cur) {
		if pe, convErr := plaid.ToPlaidError(cur); convErr == nil {
			msg := pe.ErrorCode
			if pe.DisplayMessage.IsSet() && pe.DisplayMessage.Get() != nil {
				dm := strings.TrimSpace(*pe.DisplayMessage.Get())
				if dm != "" {
					msg = pe.ErrorCode + ": " + dm
				}
			}
			return capErrorMessage(msg)
		}
	}
	// No structured Plaid error → redact request_id from the wrapped text.
	return capErrorMessage(requestIDPattern.ReplaceAllString(err.Error(), ""))
}

// capErrorMessage trims and caps to keep the TEXT column + UI pill sane.
func capErrorMessage(s string) string {
	s = strings.TrimSpace(s)
	const max = 500
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}

func (s *Service) SyncItem(ctx context.Context, userID int64, plaidItemID string) error {
	accounts, err := s.discoverAccounts(ctx, userID, plaidItemID, true)
	if err != nil {
		log.Printf("plaid sync: source=manual accounts=failed error=%s", syncErrorKind(err))
		return err
	}
	transactionsErr, holdingsErr, investmentErr := s.syncItemData(ctx, userID, plaidItemID, accounts, false, "manual")
	return errors.Join(transactionsErr, holdingsErr, investmentErr)
}

func (a SyncAccountsResult) syncsBankTransactions() bool {
	return a.hasBankAccounts && (a.productAccess.granted(LinkTransactions) || a.productAccess.unknown())
}

// Consent alone must not start a holdings pull for a bank-only selection.
// Initialized items still need the holdings check if a local portfolio
// disappeared while Plaid continues reporting it.
func (a SyncAccountsResult) syncsHoldings() bool {
	return a.productAccess.granted(LinkInvestments) &&
		(len(a.portfoliosNeedingHoldings) > 0 || slices.Contains(a.productAccess.Products, LinkInvestments))
}

func (s *Service) syncItemData(ctx context.Context, userID int64, plaidItemID string, accounts SyncAccountsResult, legacyHoldings bool, source string) (error, error, error) {
	access := accounts.productAccess
	var transactions SyncTransactionsResult
	var holdings HoldingsReconcileResult
	var transactionsErr, holdingsErr error
	diagnostic := transactionSyncLog{
		phase: "skipped", status: "unavailable",
		discoveredCreditAccounts: len(accounts.creditAccountIDs), creditAccountIDs: accounts.creditAccountIDs,
	}
	if accounts.syncsBankTransactions() {
		daysRequested := 0
		if !slices.Contains(access.Products, LinkTransactions) && !access.unknown() {
			daysRequested = plaidMaxTransactionHistoryDays
		}
		transactions, transactionsErr = s.syncTransactions(ctx, userID, plaidItemID, daysRequested, &diagnostic, accounts.reportedCash)
	}
	if accounts.syncsHoldings() || legacyHoldings {
		diagnostic.holdingsAttempted = true
		// Keep the bank failure or partial-sync status while saving positions.
		holdings, holdingsErr = s.syncHoldings(ctx, userID, plaidItemID, accounts.portfoliosNeedingHoldings, len(accounts.investmentAccountIDs) > 0, transactionsErr == nil && transactions.Failed == 0)
	}
	diagnostic.write(source, s.creditTransactionsPresent(ctx, userID, diagnostic.creditAccountIDs),
		s.unresolvedSyncErrors(ctx, userID, accounts), transactionsErr, holdingsErr)
	var investmentErr error
	if len(accounts.investmentAccountIDs) > 0 &&
		!isReauthRequired(transactionsErr) && !isReauthRequired(holdingsErr) {
		result, err := s.syncInvestmentTransactions(ctx, accounts, holdings)
		kind := syncErrorKind(err)
		log.Printf("plaid investment sync: source=%s status=%s pairs=%d cash=%d security=%d cancelled=%d skipped=%d failed=%d",
			source, kind, result.PairedInserted, result.CashInserted, result.SecurityInserted, result.Cancelled, result.Skipped, result.Failed)
		if kind != "product_not_ready" {
			investmentErr = err
		}
		if investmentErr != nil && (isReauthRequired(investmentErr) ||
			(transactionsErr == nil && holdingsErr == nil && transactions.Failed == 0)) {
			s.recordSyncFailure(context.WithoutCancel(ctx), accounts.investmentItem, investmentErr)
		}
	}
	return transactionsErr, holdingsErr, investmentErr
}

func (s *Service) recordSyncFailure(ctx context.Context, item *model.PlaidItem, err error) {
	message := safeSyncErrorMessage(err)
	status := "error"
	if isReauthRequired(err) {
		status = "reauth_required"
	}
	_ = s.itemRepo.UpdateSyncStatus(ctx, item.UserID, item.ID, status, &message)
	if item.LastSyncStatus == status {
		return
	}
	if status == "reauth_required" {
		s.notifyItemReauth(ctx, item.PlaidItemID, message)
	} else {
		s.notifyItemError(ctx, item.PlaidItemID, message)
	}
}

// SyncTransactions runs /transactions/sync for the given item. Works
// identically for the first-time historical pull (empty cursor) and for
// incremental refreshes (persisted cursor) — the same Plaid endpoint
// covers both via the cursor handshake.
//
// Two-phase per-item drain (#62 + #80):
//   - Phase 1: page through Plaid until exhaustion, accumulating in memory.
//     No DB writes — a Plaid failure can't leave the DB half-updated.
//   - Phase 2: one db.Transaction. Each `added`/`modified`/`removed` row is
//     processed inside its own SAVEPOINT so a single bad row (decimal
//     overflow, bad date, mapping error) goes to plaid_sync_errors instead
//     of rolling back the whole batch. The cursor + last_synced_at advance
//     once at the end regardless of how many rows DLQ'd.
//
// Sync status terminus:
//   - All rows ok → 'ok'
//   - At least one DLQ'd row → 'ok_with_errors' (post-commit write)
//   - Transactional / Plaid failure → 'error' (recorded by the defer)
//
// See docs/ADR/0011 for the rationale on advancing the cursor across
// partial failures.
func (s *Service) SyncTransactions(ctx context.Context, userID int64, plaidItemID string) (SyncTransactionsResult, error) {
	return s.syncTransactions(ctx, userID, plaidItemID, 0, &transactionSyncLog{}, nil)
}

// The live Plaid transaction key is user-scoped. Keep other Plaid writes
// from claiming a posted ID between the pending-row check and its update.
func lockPlaidLedger(ctx context.Context, tx *gorm.DB, userID int64) error {
	return tx.WithContext(logging.WithPrivateLogs(ctx)).Exec(`SELECT pg_advisory_xact_lock(hashtextextended(format('plaid-ledger:%s', ?::bigint), 0))`, userID).Error
}

func (s *Service) syncTransactions(ctx context.Context, userID int64, plaidItemID string, daysRequested int, diagnostic *transactionSyncLog, reportedCash map[string]decimal.Decimal) (result SyncTransactionsResult, retErr error) {
	ctx = logging.WithPrivateLogs(ctx)
	diagnostic.phase = "setup_failed"
	if !s.Configured() || s.acctRepo == nil || s.txRepo == nil || s.syncErrRepo == nil || s.db == nil {
		return SyncTransactionsResult{}, ErrNotConfigured
	}

	item, err := s.itemRepo.GetByPlaidItemID(ctx, userID, plaidItemID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return SyncTransactionsResult{}, ErrItemNotFound
		}
		return SyncTransactionsResult{}, fmt.Errorf("plaid: lookup item: %w", err)
	}

	// Per-sync lifecycle: flip to 'syncing' up front. On success, UpdateCursor
	// (inside the DB transaction below) flips to 'ok' and clears the error.
	// On error/panic, the defer flips to 'error' with a user-safe message.
	// Use a background ctx for the status writes so a request cancel doesn't
	// leave the row stuck in 'syncing'.
	statusCtx := context.WithoutCancel(ctx)
	if err := s.itemRepo.UpdateSyncStatus(statusCtx, userID, item.ID, "syncing", nil); err != nil {
		return SyncTransactionsResult{}, fmt.Errorf("plaid: mark syncing: %w", err)
	}
	defer func() {
		if r := recover(); r != nil {
			message := fmt.Sprintf("panic during sync: %v", r)
			_ = s.itemRepo.UpdateSyncStatus(statusCtx, userID, item.ID, "error", &message)
			if item.LastSyncStatus != "error" {
				s.notifyItemError(statusCtx, plaidItemID, message)
			}
			panic(r)
		}
		if retErr != nil {
			s.recordSyncFailure(statusCtx, item, retErr)
		}
	}()

	tokenBytes, err := s.box.Decrypt(item.AccessTokenEnc)
	if err != nil {
		return SyncTransactionsResult{}, fmt.Errorf("plaid: decrypt access_token: %w", err)
	}
	defer zeroBytes(tokenBytes)
	accessToken := string(tokenBytes)

	cursor := ""
	if item.Cursor != nil {
		cursor = *item.Cursor
	}
	diagnostic.hadCursor = cursor != ""

	// Phase 1: drain every page from Plaid into memory. No DB writes
	// happen here so a Plaid failure can't leave the DB half-updated.
	var added, modified []PlaidTransaction
	var removed []RemovedPlaidTransaction
	var sources []*sourceCapture
	var historyStatus plaid.TransactionsUpdateStatus
	startingCursor := cursor
	diagnostic.phase = "provider_failed"
	for {
		page, err := s.client.SyncTransactions(ctx, accessToken, cursor, daysRequested)
		daysRequested = 0
		if err != nil {
			return SyncTransactionsResult{}, err
		}
		added = append(added, page.Added...)
		modified = append(modified, page.Modified...)
		sources = appendBankSources(sources, page)
		for _, removal := range page.Removed {
			if removal.PlaidTransactionID != "" {
				removed = append(removed, removal)
			}
		}
		diagnostic.observe(page)
		historyStatus = page.UpdateStatus
		cursor = page.NextCursor
		if !page.HasMore {
			break
		}
	}
	historyComplete := historyStatus == plaid.TRANSACTIONSUPDATESTATUS_HISTORICAL_UPDATE_COMPLETE
	diagnostic.phase = "import_failed"

	// Load the user's categorization rules once for the whole drain.
	// Doing this before the DB transaction means a rule-repo failure
	// fails the sync cleanly without leaving the txn half-open.
	userRules, err := s.loadUserRules(ctx, userID)
	if err != nil {
		return SyncTransactionsResult{}, err
	}

	// Phase 2: one transaction for all writes. Tx-bound repos so every
	// statement hits the same Postgres transaction. Per-row savepoints
	// isolate individual failures — see SAVEPOINT helper below.
	var reviewPending bool
	var reviewWait error
	var classificationEnqueued bool
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlaidLedger(ctx, tx, userID); err != nil {
			return err
		}
		txRepo := repository.NewTransactionRepository(tx)
		itemRepo := repository.NewPlaidItemRepository(tx)
		acctRepo := repository.NewAccountRepository(tx)
		syncErrRepo := repository.NewPlaidSyncErrorRepository(tx)
		obsRepo := repository.NewBalanceObservationRepository(tx)
		posRepo := repository.NewPositionRepository(tx)
		currentItem, err := itemRepo.GetByID(ctx, userID, item.ID)
		if err != nil {
			return err
		}
		if err := matchBankSources(ctx, tx, item, sources); err != nil {
			return err
		}
		if currentItem.Cursor != nil && *currentItem.Cursor != startingCursor {
			for _, source := range sources {
				source.outcome("ignored", "cursor_already_advanced")
			}
			return persistSourceCaptures(ctx, tx, item, sources)
		}
		state, err := loadItemHistory(tx, userID, item.ID)
		prepareSourceCaptures(sources, state)
		if errors.Is(err, ErrRelinkReview) {
			reviewPending = true
			return persistSourceCaptures(ctx, tx, item, sources)
		}
		if err != nil {
			return err
		}
		if state.awaitingHistory(false) && !historyComplete {
			reviewWait = errRelinkLoading
			return persistSourceCaptures(ctx, tx, item, sources)
		}
		entries := make([]historyEntry, 0, len(added)+len(modified))
		for _, rows := range [][]PlaidTransaction{added, modified} {
			for _, row := range rows {
				if row.Amount == nil {
					continue
				}
				entries = append(entries, historyEntry{row.PlaidAccountID, row.PlaidTransactionID, row.PendingTransactionID, row.Date, row.Name, row.Amount.Neg()})
			}
		}
		reviewPending, err = state.check(tx, entries, historyComplete, false)
		if errors.Is(err, errRelinkLoading) {
			reviewWait = err
			return persistSourceCaptures(ctx, tx, item, sources)
		}
		if err != nil {
			return err
		}
		if reviewPending {
			return persistSourceCaptures(ctx, tx, item, sources)
		}
		for _, source := range sources {
			if source.row.Event == "removed" && source.row.ProviderID == "" {
				source.outcome("failed", "missing_provider_id")
			}
		}
		added = state.bankRows(added)
		modified = state.bankRows(modified)
		// Check both streams before resurrection, pending adoption or fresh insertion.
		if len(added)+len(modified) > 0 {
			undone, err := loadBankUndos(tx, item, added, modified)
			if err != nil {
				return err
			}
			added = slices.DeleteFunc(added, undone.ignore)
			modified = slices.DeleteFunc(modified, undone.ignore)
		}
		activeRemovals := state.bankRemovals(removed)
		result.Removed += len(removed) - len(activeRemovals)
		removed = activeRemovals
		accountIDCache := map[string]accountRef{}
		// The balance was read before this drain. A posting or reversal can
		// clear the last pending row after that read, leaving a stale first report.
		pendingCleared := make(map[int64]bool)
		fresh := make(map[int64][]string)
		classPlaid := map[int64][]string{}
		markClassPlaid := func(accountID int64, plaidID string) {
			if accountID == 0 || plaidID == "" {
				return
			}
			if !slices.Contains(classPlaid[accountID], plaidID) {
				classPlaid[accountID] = append(classPlaid[accountID], plaidID)
			}
		}
		spIdx := 0

		// withSavepoint wraps fn in a Postgres SAVEPOINT so a row-level
		// failure (constraint violation, type error) rolls back only that
		// row's work, not the whole batch. After ROLLBACK TO SAVEPOINT
		// the outer transaction is still alive — subsequent statements
		// (including the DLQ insert) execute normally.
		withSavepoint := func(fn func() error) error {
			spIdx++
			name := fmt.Sprintf("plaid_row_%d", spIdx)
			if err := tx.SavePoint(name).Error; err != nil {
				return fmt.Errorf("plaid: savepoint %s: %w", name, err)
			}
			if err := fn(); err != nil {
				if rErr := tx.RollbackTo(name).Error; rErr != nil {
					return fmt.Errorf("plaid: rollback to %s: %w (orig: %v)", name, rErr, err)
				}
				return err
			}
			return nil
		}

		// recordDLQ writes a plaid_sync_errors row. Runs OUTSIDE the
		// just-rolled-back savepoint so it can't itself be reverted by a
		// later RollbackTo. Stays inside the outer transaction so the
		// cursor advance and DLQ rows commit atomically.
		recordDLQ := func(pt PlaidTransaction, code string, cause error) error {
			pt.source.outcome("failed", code)
			payload := syncErrorPayload{PlaidTransaction: pt}
			if pt.source != nil {
				digest, err := pt.source.digest()
				if err != nil {
					return err
				}
				payload.SourceProviderID = pt.source.row.ProviderID
				payload.SourceDigest = digest
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			var ptxIDPtr *string
			if pt.PlaidTransactionID != "" {
				v := pt.PlaidTransactionID
				ptxIDPtr = &v
			}
			row := &model.PlaidSyncError{
				UserID:             userID,
				PlaidItemID:        item.ID,
				PlaidTransactionID: ptxIDPtr,
				RawPayload:         raw,
				ErrorCode:          code,
				ErrorMessage:       capErrorMessage(cause.Error()),
				OccurredAt:         time.Now().UTC(),
			}
			if err := syncErrRepo.Create(ctx, row); err != nil {
				return fmt.Errorf("plaid: write DLQ row: %w", err)
			}
			result.Failed++
			diagnostic.rowFailed(code)
			return nil
		}

		// classifyRowError categorizes a per-row failure so the UI can
		// group by error_code. account-resolution and mapping errors are
		// surfaced separately from raw DB errors because they tend to
		// point at different fixes (run sync-accounts vs. file a bug).
		classifyRowError := func(err error) string {
			msg := err.Error()
			switch {
			case strings.Contains(msg, "no local account for plaid_account_id"):
				return model.PlaidSyncErrorCodeMapping
			case errors.Is(err, errMissingBankAmount), strings.Contains(msg, "parse date"), strings.Contains(msg, "parse authorized_date"):
				return model.PlaidSyncErrorCodeValidation
			case errors.Is(err, errBankAmountRange), strings.Contains(msg, "numeric field overflow"), strings.Contains(msg, "value out of range"):
				return model.PlaidSyncErrorCodeDecimalOverflow
			case strings.Contains(msg, "transaction_id empty"), strings.Contains(msg, "account_id empty"):
				return model.PlaidSyncErrorCodeValidation
			default:
				return model.PlaidSyncErrorCodeDB
			}
		}

		var organizer service.Organizer
		if len(added)+len(modified) > 0 {
			organizer = service.ImportOrganizer(ctx, tx, userID)
		}
		// A correction can be the first successful delivery of a posted ID.
		// Look for its local hold before counting any insertion as history.
		bookNew := func(pt PlaidTransaction, ref accountRef) error {
			// Adopt the hold to keep user edits and splits. A live row wins,
			// otherwise revive the latest removed hold (#690, #696).
			if pt.PendingTransactionID != "" && pt.PendingTransactionID != pt.PlaidTransactionID {
				pendingCleared[ref.ID] = true
				var pending model.Transaction
				perr := tx.WithContext(ctx).Unscoped().
					Where("user_id = ? AND account_id = ? AND plaid_transaction_id = ?", userID, ref.ID, pt.PendingTransactionID).
					Order("deleted_at IS NOT NULL, id DESC").
					First(&pending).Error
				if perr == nil {
					merged, err := s.mergeSynced(tx, pending, pt, ref, userRules, organizer)
					if err != nil {
						return err
					}
					var postedExists bool
					err = tx.WithContext(ctx).Raw(`SELECT EXISTS (
						SELECT 1 FROM transactions
						WHERE user_id = ? AND plaid_transaction_id = ? AND deleted_at IS NULL
					)`, userID, pt.PlaidTransactionID).Scan(&postedExists).Error
					if err != nil {
						return err
					}
					if postedExists {
						return errors.New("posted Plaid transaction already exists")
					}
					id := pt.PlaidTransactionID
					merged.PlaidTransactionID = &id
					if pending.DeletedAt.Valid {
						ReviveSoftDeleted(pending, &merged, time.Now())
						res := tx.WithContext(ctx).Unscoped().Save(&merged)
						if res.Error != nil {
							return res.Error
						}
						if res.RowsAffected == 0 {
							return repository.ErrNotFound
						}
						result.Resurrected++
					} else {
						if err := txRepo.UpdateByPlaidTransactionID(ctx, userID, pt.PendingTransactionID, merged); err != nil {
							return err
						}
						result.Modified++
					}
					markClassPlaid(ref.ID, pt.PlaidTransactionID)
					if pt.source != nil {
						pt.source.replaces = pt.PendingTransactionID
					}
					pt.source.outcome("booked", "replaced_pending")
					diagnostic.imported(pt, 1)
					return nil
				} else if !errors.Is(perr, gorm.ErrRecordNotFound) {
					return perr
				}
			}
			row, err := MapPlaidTransaction(pt, userID, ref.ID, ref.AssetID, s.catMapper, userRules)
			if err != nil {
				return err
			}
			if pt.PendingTransactionID != "" {
				if err := service.WithdrawProviderEvidence(tx, userID, tx.Model(&model.Account{}).Select("id").Where("id=? AND user_id=?", ref.ID, userID), pt.PendingTransactionID); err != nil {
					return err
				}
			}
			if held, err := service.ReviewProviderActivity(ctx, tx, &row, nil); err != nil {
				return err
			} else if held {
				pt.source.outcome("pending_review", "possible_overlap")
				return nil
			}
			organizer.FinishBankImport(&row, pt.PFCPrimary, pt.PFCDetailed, pt.PFCConfidence)
			n, err := txRepo.CreateBatch(ctx, []model.Transaction{row})
			if err != nil {
				return err
			}
			result.Inserted += n
			if n > 0 {
				markClassPlaid(ref.ID, pt.PlaidTransactionID)
			}
			if n > 0 && !row.Pending {
				fresh[row.AccountID] = append(fresh[row.AccountID], pt.PlaidTransactionID)
			}
			if n == 0 {
				pt.source.outcome("ignored", plaidsource.DuplicateAdded)
			} else {
				pt.source.outcome("booked", "")
			}
			diagnostic.imported(pt, n)
			return nil
		}

		// Restore deleted rows with the same ID before processing new IDs.
		if len(added) > 0 {
			plaidIDs := make([]string, 0, len(added))
			addedByPlaidID := make(map[string]PlaidTransaction, len(added))
			for _, pt := range added {
				plaidIDs = append(plaidIDs, pt.PlaidTransactionID)
				addedByPlaidID[pt.PlaidTransactionID] = pt
			}

			deleted, err := txRepo.FindSoftDeletedByPlaidTransactionIDs(ctx, userID, plaidIDs)
			if err != nil {
				return fmt.Errorf("plaid: lookup soft-deleted for resurrect: %w", err)
			}
			resurrectedIDs := make(map[string]struct{}, len(deleted))
			for _, existing := range deleted {
				if existing.PlaidTransactionID == nil {
					continue
				}
				ptxID := *existing.PlaidTransactionID
				incoming, ok := addedByPlaidID[ptxID]
				if !ok {
					continue
				}
				if state.accounts[incoming.PlaidAccountID].RelinkedAt != nil {
					incoming.source.outcome("ignored", "linked_ledger_entry_deleted")
					resurrectedIDs[ptxID] = struct{}{}
					continue
				}
				perRowErr := withSavepoint(func() error {
					ref, err := resolveAccount(ctx, acctRepo, userID, plaidItemID, incoming.PlaidAccountID, accountIDCache)
					if err != nil {
						return err
					}
					incoming.source.bind(ref.ID, ptxID)
					if existing.AccountID != ref.ID {
						return errors.New("transaction belongs to another Plaid account")
					}
					merged, err := s.mergeSynced(tx, existing, incoming, ref, userRules, organizer)
					if err != nil {
						return err
					}
					if !incoming.Pending && (existing.Pending || incoming.PendingTransactionID != "") {
						pendingCleared[ref.ID] = true
					}
					ReviveSoftDeleted(existing, &merged, time.Now())
					return txRepo.ResurrectByPlaidTransactionID(ctx, userID, ptxID, merged)
				})
				if perRowErr != nil {
					if err := recordDLQ(incoming, classifyRowError(perRowErr), perRowErr); err != nil {
						return err
					}
					// Mark as "handled" so the insert pass below doesn't
					// try again on the same row.
					resurrectedIDs[ptxID] = struct{}{}
					continue
				}
				resurrectedIDs[ptxID] = struct{}{}
				incoming.source.outcome("booked", "restored")
				markClassPlaid(existing.AccountID, ptxID)
				result.Resurrected++
				diagnostic.imported(incoming, 1)
			}

			for _, pt := range added {
				if _, done := resurrectedIDs[pt.PlaidTransactionID]; done {
					continue
				}
				perRowErr := withSavepoint(func() error {
					ref, err := resolveAccount(ctx, acctRepo, userID, plaidItemID, pt.PlaidAccountID, accountIDCache)
					if err != nil {
						return err
					}
					pt.source.bind(ref.ID, pt.PlaidTransactionID)
					return bookNew(pt, ref)
				})
				if perRowErr != nil {
					if err := recordDLQ(pt, classifyRowError(perRowErr), perRowErr); err != nil {
						return err
					}
				}
			}
		}

		// Modifications: merge with the existing row so user-edited
		// fields survive. Wrap each in a savepoint so a single bad
		// `modified` doesn't poison the rest of the batch.
		for _, pt := range modified {
			perRowErr := withSavepoint(func() error {
				ref, err := resolveAccount(ctx, acctRepo, userID, plaidItemID, pt.PlaidAccountID, accountIDCache)
				if err != nil {
					return err
				}
				pt.source.bind(ref.ID, pt.PlaidTransactionID)
				var existing model.Transaction
				query := tx.WithContext(ctx).
					Where("user_id = ? AND account_id = ? AND plaid_transaction_id = ?", userID, ref.ID, pt.PlaidTransactionID)
				if state.accounts[pt.PlaidAccountID].RelinkedAt != nil {
					query = query.Unscoped().Order("deleted_at IS NOT NULL, id DESC")
				}
				err = query.First(&existing).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return bookNew(pt, ref)
				}
				if err != nil {
					return err
				}
				if existing.DeletedAt.Valid {
					pt.source.outcome("ignored", "linked_ledger_entry_deleted")
					return nil
				}
				if pt.source.alreadyBooked(existing) {
					pt.source.outcome("ignored", plaidsource.DuplicateAdded)
					return nil
				}
				merged, err := s.mergeSynced(tx, existing, pt, ref, userRules, organizer)
				if err != nil {
					return err
				}
				if supported, err := service.HasSupportingEvidence(tx, userID, ref.ID, existing.ID); err != nil {
					return err
				} else if supported && (!merged.Amount.Equal(existing.Amount) || !merged.TransactionDate.Equal(existing.TransactionDate)) {
					pt.source.outcome("pending_review", "conflicting_evidence")
					return nil
				}
				if existing.Pending && !merged.Pending {
					pendingCleared[ref.ID] = true
				}
				if err := txRepo.UpdateByPlaidTransactionID(ctx, userID, pt.PlaidTransactionID, merged); err != nil {
					return err
				}
				pt.source.outcome("booked", "modified")
				markClassPlaid(ref.ID, pt.PlaidTransactionID)
				result.Modified++
				diagnostic.imported(pt, 1)
				return nil
			})
			if perRowErr != nil {
				if err := recordDLQ(pt, classifyRowError(perRowErr), perRowErr); err != nil {
					return err
				}
			}
		}

		// Removals: soft-delete. ErrNotFound is benign (already deleted
		// or never seen). A real DB error here is rare and almost always
		// systemic — abort rather than DLQ a string ID with no payload.
		var removedClassIDs []int64
		var retiredAccountIDs []int64
		for _, link := range state.accounts {
			if link.Retired && link.AccountID != nil {
				retiredAccountIDs = append(retiredAccountIDs, *link.AccountID)
			}
		}
		for _, removal := range removed {
			ptxID := removal.PlaidTransactionID
			ownedAccounts := tx.Model(&model.Account{}).Select("id").
				Where("user_id = ? AND (plaid_item_id = ? OR plaid_item_id IS NULL)", userID, plaidItemID)
			if removal.PlaidAccountID != "" {
				ownedAccounts = ownedAccounts.Where("plaid_account_id = ?", removal.PlaidAccountID)
			} else if len(retiredAccountIDs) > 0 {
				ownedAccounts = ownedAccounts.Where("id NOT IN ?", retiredAccountIDs)
			}
			var matching model.Transaction
			err := tx.Model(&model.Transaction{}).Select("id", "account_id", "pending").
				Where("user_id = ? AND plaid_transaction_id = ? AND account_id IN (?)", userID, ptxID, ownedAccounts).
				Take(&matching).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err := service.WithdrawProviderEvidence(tx, userID, ownedAccounts, ptxID); err != nil {
				return err
			}
			if matching.ID != 0 {
				if supported, err := service.HasSupportingEvidence(tx, userID, matching.AccountID, matching.ID); err != nil {
					return err
				} else if supported {
					removal.source.outcome("removed", "other_evidence")
					continue
				}
			}
			removal.source.outcome("removed", "")
			if matching.ID == 0 {
				removal.source.outcome("removed", "no_live_ledger_entry")
				if removal.source != nil {
					removal.source.ledgerID = ptxID
				}
				result.Removed++
				continue
			}
			if matching.Pending {
				pendingCleared[matching.AccountID] = true
			}
			removal.source.bind(matching.AccountID, ptxID)
			err = txRepo.SoftDeleteByPlaidTransactionID(ctx, userID, ptxID)
			switch {
			case errors.Is(err, repository.ErrNotFound):
				// Already gone — count it anyway so the response number
				// matches what Plaid asked us to forget.
				result.Removed++
			case err != nil:
				return fmt.Errorf("plaid: soft-delete removed: %w", err)
			default:
				result.Removed++
				removedClassIDs = append(removedClassIDs, matching.ID)
			}
		}
		if len(removedClassIDs) > 0 {
			if err := repository.RemoveClassificationTransactions(ctx, tx, userID, removedClassIDs); err != nil {
				return err
			}
		}

		accounts, err := acctRepo.ListByPlaidItemID(ctx, userID, plaidItemID)
		if err != nil {
			return err
		}
		for _, acct := range accounts {
			if !acct.IsActive || model.IsPortfolioAccountType(acct.AccountType) || acct.PlaidAccountID == nil || state.accounts[*acct.PlaidAccountID].Retired {
				continue
			}
			var report *decimal.Decimal
			if qty, ok := reportedCash[*acct.PlaidAccountID]; ok {
				report = &qty
			}
			if acct.AccountType == "credit_card" {
				if err := reconcileCard(ctx, tx, acct, report, fresh[acct.ID], historyStatus == "NOT_READY"); err != nil {
					return err
				}
				continue
			}
			// A replacement connection cannot attest to the old connection's opening.
			if len(fresh[acct.ID]) > 0 && state.accounts[*acct.PlaidAccountID].RelinkedAt == nil {
				if err := extendAutomaticOpening(ctx, tx, acct.UserID, acct.ID, acct.PrimaryQuoteAssetID, fresh[acct.ID], false); err != nil {
					return err
				}
			}
			// Older responses without an update status keep their existing behavior.
			deferOpening := (historyStatus != "" && !historyComplete) || pendingCleared[acct.ID]
			if err := reconcileCash(ctx, txRepo, obsRepo, posRepo, acct, report, deferOpening); err != nil {
				return err
			}
		}
		if err := persistSourceCaptures(ctx, tx, item, sources); err != nil {
			return err
		}
		if result.Failed == 0 {
			recovered, err := s.recoverQueuedBankHistory(ctx, tx, currentItem, userRules)
			if err != nil {
				return err
			}
			result.Inserted += recovered
		}

		if len(classPlaid) > 0 {
			nowClass := time.Now().UTC()
			for accountID, plaidIDs := range classPlaid {
				n, err := repository.EnqueueClassificationPlaidTransactions(ctx, tx, userID, accountID, plaidIDs, nowClass)
				if err != nil {
					return err
				}
				if n > 0 {
					classificationEnqueued = true
				}
			}
		}
		// Cursor advance — final write inside the same transaction. Always
		// happens, even when result.Failed > 0: the whole point of the DLQ
		// is to let good rows commit and let the cursor move past the
		// poison row instead of replaying the failure forever (#80).
		// UpdateCursor sets status='ok' + clears last_sync_error; if any
		// rows DLQ'd we flip to 'ok_with_errors' AFTER commit (below).
		if err := itemRepo.UpdateCursor(ctx, userID, item.ID, cursor, time.Now().UTC()); err != nil {
			return fmt.Errorf("plaid: persist cursor: %w", err)
		}
		return nil
	})
	if err != nil {
		diagnostic.creditImported = 0 // The transaction rolled back.
		return SyncTransactionsResult{}, err
	}
	if classificationEnqueued {
		service.NotifyClassificationWork()
	}
	if reviewPending {
		return SyncTransactionsResult{}, ErrRelinkReview
	}
	if reviewWait != nil {
		return SyncTransactionsResult{}, reviewWait
	}
	diagnostic.phase = "complete"

	// Post-commit status fix-up: if any rows DLQ'd, mark the item
	// 'ok_with_errors' with a summary message. Done outside the tx so a
	// failure here is non-fatal — the cursor and DLQ rows already
	// committed; the worst case is a stale 'ok' status that the next sync
	// will overwrite. statusCtx is detached so a request cancel doesn't
	// leave it inconsistent.
	if result.Failed > 0 {
		msg := fmt.Sprintf("%d row(s) failed to import; see Linked Institutions", result.Failed)
		_ = s.itemRepo.UpdateSyncStatus(statusCtx, userID, item.ID, "ok_with_errors", &msg)
	}
	return result, nil
}

// A first observation fixes the opening, even for an exact match. Wait until
// the opening no longer depends on whether current includes pending activity.
// Established accounts still record every report for comparison (ADR-0024).
func cashReportReady(ctx context.Context, rows repository.TransactionRepository, acct model.Account, asOf time.Time, deferOpening bool) (bool, error) {
	anchored, err := rows.HasBalanceHistory(ctx, acct.UserID, acct.ID, acct.PrimaryQuoteAssetID)
	if err != nil || anchored || deferOpening {
		return anchored, err
	}
	entries, err := rows.ListByAccountAndAsset(ctx, acct.UserID, acct.ID, acct.PrimaryQuoteAssetID)
	if err != nil {
		return false, err
	}
	pending := decimal.Zero
	day := asOf.UTC().Format(time.DateOnly)
	for _, row := range entries {
		if row.Pending && row.Source == "plaid" && row.TransactionDate.Format(time.DateOnly) <= day {
			pending = pending.Add(row.Amount)
		}
	}
	return pending.IsZero(), nil
}

// A transactions-only drain has no new report. Never recycle a cached
// ledger position as if it came from the institution.
func reconcileCash(ctx context.Context, rows repository.TransactionRepository, obs repository.BalanceObservationRepository, positions repository.PositionRepository, acct model.Account, report *decimal.Decimal, deferOpening bool) error {
	if report != nil {
		now := time.Now().UTC()
		ready, err := cashReportReady(ctx, rows, acct, now, deferOpening)
		if err != nil {
			return err
		}
		if ready {
			if _, err := service.ReconcilePosition(ctx, rows, obs, acct.UserID, acct.ID, acct.PrimaryQuoteAssetID, *report, now, "plaid"); err != nil {
				return err
			}
		}
	}
	qty, err := rows.FoldQuantity(ctx, acct.UserID, acct.ID, acct.PrimaryQuoteAssetID)
	if err != nil {
		return err
	}
	return positions.Upsert(ctx, &model.Position{UserID: acct.UserID, AccountID: acct.ID, AssetID: acct.PrimaryQuoteAssetID, Quantity: qty})
}

// accountRef bundles the two values transaction mapping needs from a Plaid
// account_id lookup: the local accounts.id and the account's
// primary_quote_asset_id (which becomes the transaction's asset_id).
type accountRef struct {
	ID      int64
	AssetID int64
}

// resolveAccount maps a Plaid account_id to (local id, primary quote asset),
// memoizing in a per-call cache. Returns an error if no local account
// exists — the caller should run /sync-accounts first. Operates against
// the supplied AccountRepository so transactional callers can pass a
// tx-bound instance.
func resolveAccount(
	ctx context.Context,
	repo repository.AccountRepository,
	userID int64,
	plaidItemID, plaidAcctID string,
	cache map[string]accountRef,
) (accountRef, error) {
	if ref, ok := cache[plaidAcctID]; ok {
		return ref, nil
	}
	a, err := repo.FindByPlaidAccountID(ctx, userID, plaidAcctID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return accountRef{}, fmt.Errorf("plaid: no local account for plaid_account_id=%s (run sync-accounts first)", plaidAcctID)
		}
		return accountRef{}, fmt.Errorf("plaid: lookup account %s: %w", plaidAcctID, err)
	}
	if a.PlaidItemID != nil && *a.PlaidItemID != plaidItemID {
		return accountRef{}, errors.New("account is synced by a different Plaid connection")
	}
	ref := accountRef{ID: a.ID, AssetID: a.PrimaryQuoteAssetID}
	cache[plaidAcctID] = ref
	return ref, nil
}
