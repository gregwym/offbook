package repository

import (
	"context"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
)

// LockLedger makes multi-step writes to one user's ledger wait for each other
// until tx ends: bank sync, statement import and record changes each read the
// ledger before they write to it.
func LockLedger(ctx context.Context, tx *gorm.DB, userID int64) error {
	return tx.WithContext(logging.WithPrivateLogs(ctx)).
		Exec(`SELECT pg_advisory_xact_lock(hashtextextended(format('plaid-ledger:%s', ?::bigint), 0))`, userID).Error
}
