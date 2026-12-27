package plaid

import (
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
// while saved connections are still listed, so an instance whose keys were
// removed still shows which banks it had (#641).
func FromConfig(cfg config.Config, db *gorm.DB) (*Service, error) {
	items, syncErrors := repository.NewPlaidItemRepository(db), repository.NewPlaidSyncErrorRepository(db)
	if !cfg.PlaidConfigured() {
		return NewService(nil, nil, items, repository.NewAccountRepository(db), nil, syncErrors, nil, nil, nil), nil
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
	return NewService(client, box, items,
		repository.NewAccountRepository(db),
		repository.NewTransactionRepository(db),
		syncErrors,
		repository.NewAssetRepository(db),
		repository.NewPositionRepository(db),
		db,
	).WithNotifier(notify.Build(cfg, log.Printf)), nil
}
