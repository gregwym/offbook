package plaid

import (
	"context"
	"fmt"
	"log"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/notify"
)

// FromConfig builds the service the web server and the scheduled sync both
// run. Without Plaid keys the calls that need Plaid return ErrNotConfigured,
// while listing and disconnecting saved connections still work, so an
// instance whose keys were removed still shows which banks it had (#641).
func FromConfig(cfg config.Config, db *gorm.DB) (*Service, error) {
	items, syncErrors := repository.NewPlaidItemRepository(db), repository.NewPlaidSyncErrorRepository(db)
	if !cfg.PlaidConfigured() {
		return NewService(nil, nil, items, nil, nil, syncErrors, nil, nil, nil, nil), nil
	}
	client, err := NewSDKClient(Config{
		ClientID:    cfg.PlaidClientID,
		Secret:      cfg.PlaidSecret,
		Env:         cfg.PlaidEnv,
		RedirectURI: cfg.PlaidRedirectURI(),
	})
	if err != nil {
		return nil, fmt.Errorf("plaid: %w", err)
	}
	box, err := crypto.NewSecretBox(cfg.PlaidTokenKey)
	if err != nil {
		return nil, fmt.Errorf("plaid: secretbox: %w", err)
	}
	mapper, err := NewCategoryMapper(context.Background(), repository.NewPlaidCategoryMapRepository(db))
	if err != nil {
		return nil, fmt.Errorf("plaid: load category map: %w", err)
	}
	return NewService(client, box, items,
		repository.NewAccountRepository(db),
		repository.NewTransactionRepository(db),
		syncErrors,
		repository.NewAssetRepository(db),
		repository.NewPositionRepository(db),
		mapper, db,
	).WithRuleRepo(repository.NewCategorizationRuleRepository(db)).
		WithNotifier(notify.Build(cfg, log.Printf)), nil
}
