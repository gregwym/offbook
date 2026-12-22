// Package plaid links bank connections, imports what they report, and keeps
// the original records (docs/ADR/0045).
//
// service.go holds the wiring, connections.go the connections themselves,
// sync.go one sync from start to finish, accounts.go which reported account
// is which, bank_sync.go and bank_import.go bank and card entries,
// investment_*.go and holding*.go portfolios, history_match.go the entries an
// earlier connection already imported.
package plaid

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// Domain errors. Handlers map these to HTTP status codes.
var (
	ErrNotConfigured      = errors.New("plaid is not configured on this instance")
	ErrInvalidPublicToken = errors.New("public_token is required")
	// ErrItemNotFound covers a connection that does not exist and one that
	// belongs to somebody else.
	ErrItemNotFound = errors.New("plaid item not found")
)

// Notifier is alerted when a connection starts failing or needs its owner to
// sign in again. Implementations must return promptly and must not panic.
type Notifier interface {
	Notify(ctx context.Context, subject, detail string)
}

// Service links connections and imports what they report. Every call is
// scoped to the user the handler passes in. Access tokens are encrypted at
// rest (ADR-0010).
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
	// catMapper turns Plaid's categories into local ones. Nil leaves new
	// entries uncategorized.
	catMapper *CategoryMapper
	// ruleRepo loads the owner's rules, which win over Plaid's categories.
	ruleRepo repository.CategorizationRuleRepository
	notifier Notifier
	now      func() time.Time // tests only; nil reads the wall clock
	// continuingSyncError is set on a scheduled attempt after a failed one,
	// so that one outage sends one alert.
	continuingSyncError bool
	// db lets an import write entries, originals and the sync position in one
	// database transaction (ADR-0011).
	db *gorm.DB
}

// NewService builds the service. A nil client, box or repository leaves the
// calls that need it returning ErrNotConfigured.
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

// WithRuleRepo applies the owner's rules to imported entries.
func (s *Service) WithRuleRepo(r repository.CategorizationRuleRepository) *Service {
	s.ruleRepo = r
	return s
}

// WithNotifier alerts the owner about failing connections.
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

// Configured reports whether this instance can call Plaid.
func (s *Service) Configured() bool {
	return s != nil && s.client != nil && s.box != nil && s.itemRepo != nil
}

// findItem loads one of the user's connections.
func findItem(ctx context.Context, items repository.PlaidItemRepository, userID int64, plaidItemID string) (*model.PlaidItem, error) {
	item, err := items.GetByPlaidItemID(ctx, userID, plaidItemID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrItemNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("plaid: lookup item: %w", err)
	}
	return item, nil
}

func (s *Service) accessToken(item *model.PlaidItem) (string, error) {
	token, err := s.box.Decrypt(item.AccessTokenEnc)
	if err != nil {
		return "", fmt.Errorf("plaid: decrypt access_token: %w", err)
	}
	return string(token), nil
}

func (s *Service) loadUserRules(ctx context.Context, userID int64) ([]categorization.CompiledRule, error) {
	if s.ruleRepo == nil {
		return nil, nil
	}
	rules, err := s.ruleRepo.List(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("plaid: load rules: %w", err)
	}
	return categorization.Compile(rules), nil
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
