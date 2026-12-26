package model

import (
	"time"

	"gorm.io/gorm"
)

// PlaidItem is one user's link to one Plaid Item (≈ one institution
// connection). The bearer access_token is stored encrypted in
// AccessTokenEnc; never expose it through any GET endpoint.
//
// Soft-deletable: disconnecting ends the Item at Plaid, then sets deleted_at
// and empties AccessTokenEnc. The row stays for historical reconciliation. A
// deleted row that still has a token was disconnected before Offbook told
// Plaid about it (#731), and can still be ended there.
type PlaidItem struct {
	ID                            int64      `gorm:"primaryKey" json:"id"`
	UserID                        int64      `gorm:"not null" json:"user_id"`
	PlaidItemID                   string     `gorm:"column:plaid_item_id;not null" json:"plaid_item_id"`
	AccessTokenEnc                []byte     `gorm:"column:access_token_enc;type:bytea;not null" json:"-"`
	InstitutionID                 *string    `gorm:"column:institution_id" json:"institution_id,omitempty"`
	InstitutionName               *string    `gorm:"column:institution_name" json:"institution_name,omitempty"`
	Status                        string     `gorm:"not null;default:active" json:"status"`
	Cursor                        *string    `json:"-"`
	InvestmentTransactionsEnabled bool       `gorm:"not null;default:false" json:"-"`
	LastSyncedAt                  *time.Time `gorm:"column:last_synced_at" json:"last_synced_at,omitempty"`
	LastSyncError                 *string    `gorm:"column:last_sync_error" json:"last_sync_error,omitempty"`
	// ConsentExpiresAt is when the owner has to authorize the bank again, as
	// Plaid last reported it. Nil means Plaid gave no date.
	ConsentExpiresAt *time.Time `gorm:"column:consent_expires_at" json:"consent_expires_at,omitempty"`
	// LastSyncStatus: 'never' | 'syncing' | 'ok' | 'ok_with_errors' | 'error' |
	// 'reauth_required'. The lifecycle is owned by service/plaid — handlers
	// should not write this directly.
	LastSyncStatus string         `gorm:"column:last_sync_status;not null;default:never" json:"last_sync_status"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
	DeletedAt      gorm.DeletedAt `gorm:"index" json:"-"`
}

func (PlaidItem) TableName() string { return "plaid_items" }
