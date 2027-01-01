package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// PlaidItemRepository owns persistence for plaid_items rows. Every read is
// scoped by user_id — there is no "fetch by id" path that bypasses the
// owner check.
type PlaidItemRepository interface {
	Create(ctx context.Context, item *model.PlaidItem) error
	GetByID(ctx context.Context, userID, id int64) (*model.PlaidItem, error)
	GetByPlaidItemID(ctx context.Context, userID int64, plaidItemID string) (*model.PlaidItem, error)
	ListByUser(ctx context.Context, userID int64) ([]model.PlaidItem, error)
	FillInstitution(ctx context.Context, userID, id int64, institutionID, name *string) error
	UpdateStatus(ctx context.Context, userID, id int64, status string, lastSyncError *string) error
	// UpdateCursor persists the /transactions/sync cursor + last sync time.
	// Called after each successful pagination flush so a crash mid-pull
	// resumes from the last committed page. Also flips last_sync_status to
	// 'ok' and clears last_sync_error — the cursor only advances on a
	// successful drain.
	UpdateCursor(ctx context.Context, userID, id int64, cursor string, lastSyncedAt time.Time) error
	// ClearCursor makes the next sync read the bank's whole history again.
	ClearCursor(ctx context.Context, userID, id int64) error
	SetInvestmentTransactionsEnabled(ctx context.Context, userID, id int64, enabled bool) error
	// SetConsentExpiry stores the date Plaid reports now, or none. It leaves
	// updated_at alone: ClearReauthorization reads that as a newer sync result.
	SetConsentExpiry(ctx context.Context, userID, id int64, at *time.Time) error
	// SetSyncPreferences saves the supplied preferences and leaves the other
	// one and updated_at untouched.
	SetSyncPreferences(ctx context.Context, userID, id int64, paused *bool, reminderDays *int64) error
	// ClaimReauthReminder records when the reminder for the current reauth
	// episode is sent. It succeeds only when the item still needs
	// reauthorization, is not paused, still has reminderDays, and has not been
	// reminded yet.
	ClaimReauthReminder(ctx context.Context, userID, id, reminderDays int64, at time.Time) (bool, error)
	// RecordSyncRecovery ends the previous sign-in reminder. A nil completedAt
	// preserves the last full sync time when only part of the data was saved.
	RecordSyncRecovery(ctx context.Context, userID, id int64, completedAt *time.Time) error
	MarkHoldingsSynced(ctx context.Context, userID, id int64, lastSyncedAt time.Time) error
	// UpdateSyncStatus writes the per-sync lifecycle fields. Called at the
	// start of a sync ('syncing') and on failure ('error' with the message).
	// Success is recorded alongside the ledger changes by UpdateCursor or
	// MarkHoldingsSynced.
	UpdateSyncStatus(ctx context.Context, userID, id int64, status string, syncError *string) error
	ClearReauthorization(ctx context.Context, item *model.PlaidItem) error
	// ListLeftAtPlaid returns connections the user disconnected here while
	// Plaid still has them: their access token is still stored (#731).
	ListLeftAtPlaid(ctx context.Context, userID int64) ([]model.PlaidItem, error)
	// GetWithDisconnected also finds a connection that was disconnected here.
	GetWithDisconnected(ctx context.Context, userID int64, plaidItemID string) (*model.PlaidItem, error)
	// Disconnect soft-deletes a connection Plaid has removed and drops its
	// access token. Doing it again changes nothing.
	Disconnect(ctx context.Context, userID int64, plaidItemID string) error
	// ListAllActive returns every non-deleted, status='active' plaid_item
	// across all users, ordered by id. It exists for the scheduled background
	// sync job (#363) — the one caller expected to iterate cross-user, the
	// same pattern InstanceConfigRepository.ListPriceRefreshUserIDs and
	// household.RunPurge already use for their own periodic jobs. Every other
	// read on this repository stays scoped to a single session's user_id.
	ListAllActive(ctx context.Context) ([]model.PlaidItem, error)
	// TryStartSync claims an item for this scheduled pass. An active sync
	// or an outstanding reauthorization request keeps the item unavailable.
	// It returns the status before the claim, or "" if the item was skipped.
	TryStartSync(ctx context.Context, userID, id int64) (string, error)
	ReleaseSyncClaim(ctx context.Context, userID, id int64, previousStatus string) error
}

type plaidItemRepo struct {
	db *gorm.DB
}

func NewPlaidItemRepository(db *gorm.DB) PlaidItemRepository {
	return &plaidItemRepo{db: db}
}

func (r *plaidItemRepo) Create(ctx context.Context, item *model.PlaidItem) error {
	return r.db.WithContext(ctx).Create(item).Error
}

func (r *plaidItemRepo) GetByID(ctx context.Context, userID, id int64) (*model.PlaidItem, error) {
	var item model.PlaidItem
	if err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
		First(&item, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &item, nil
}

func (r *plaidItemRepo) GetByPlaidItemID(ctx context.Context, userID int64, plaidItemID string) (*model.PlaidItem, error) {
	var item model.PlaidItem
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND plaid_item_id = ?", userID, plaidItemID).
		First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &item, nil
}

func (r *plaidItemRepo) ListByUser(ctx context.Context, userID int64) ([]model.PlaidItem, error) {
	var items []model.PlaidItem
	if err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
		Order("id DESC").
		Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

func (r *plaidItemRepo) SetInvestmentTransactionsEnabled(ctx context.Context, userID, id int64, enabled bool) error {
	result := r.db.WithContext(ctx).Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ?", userID, id).
		Update("investment_transactions_enabled", enabled)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *plaidItemRepo) SetConsentExpiry(ctx context.Context, userID, id int64, at *time.Time) error {
	return r.db.WithContext(ctx).Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ? AND consent_expires_at IS DISTINCT FROM ?", userID, id, at).
		UpdateColumn("consent_expires_at", at).Error
}

func (r *plaidItemRepo) SetSyncPreferences(ctx context.Context, userID, id int64, paused *bool, reminderDays *int64) error {
	updates := map[string]any{}
	if paused != nil {
		updates["sync_paused"] = *paused
	}
	if reminderDays != nil {
		updates["reauth_reminder_days"] = *reminderDays
	}
	if len(updates) == 0 {
		return nil
	}
	res := r.db.WithContext(ctx).Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ?", userID, id).
		UpdateColumns(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *plaidItemRepo) ClaimReauthReminder(ctx context.Context, userID, id, reminderDays int64, at time.Time) (bool, error) {
	res := r.db.WithContext(ctx).Model(&model.PlaidItem{}).
		Where(`user_id = ? AND id = ? AND deleted_at IS NULL AND status = 'active'
			AND last_sync_status = 'reauth_required' AND sync_paused = FALSE
			AND reauth_reminder_days = ? AND reauth_notified_at IS NULL`, userID, id, reminderDays).
		UpdateColumn("reauth_notified_at", at)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

func (r *plaidItemRepo) RecordSyncRecovery(ctx context.Context, userID, id int64, completedAt *time.Time) error {
	updates := map[string]any{"reauth_notified_at": nil}
	if completedAt != nil {
		updates["last_complete_sync_at"] = *completedAt
	}
	res := r.db.WithContext(ctx).Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ?", userID, id).
		UpdateColumns(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *plaidItemRepo) FillInstitution(ctx context.Context, userID, id int64, institutionID, name *string) error {
	return r.db.WithContext(ctx).
		Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ?", userID, id).
		Updates(map[string]any{
			"institution_id":   gorm.Expr("COALESCE(institution_id, ?)", institutionID),
			"institution_name": gorm.Expr("COALESCE(institution_name, ?)", name),
		}).Error
}

func (r *plaidItemRepo) UpdateStatus(ctx context.Context, userID, id int64, status string, lastSyncError *string) error {
	res := r.db.WithContext(ctx).
		Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ?", userID, id).
		Updates(map[string]any{
			"status":          status,
			"last_sync_error": lastSyncError,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *plaidItemRepo) UpdateCursor(ctx context.Context, userID, id int64, cursor string, lastSyncedAt time.Time) error {
	// The cursor only advances on a successful drain — so this is also the
	// success terminus for the per-sync lifecycle. Clear any prior error and
	// flip status to 'ok' in the same write so the UI doesn't have to stitch
	// these together across rows.
	res := r.db.WithContext(ctx).
		Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ?", userID, id).
		Updates(map[string]any{
			"cursor":           cursor,
			"last_synced_at":   lastSyncedAt,
			"last_sync_status": "ok",
			"last_sync_error":  nil,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *plaidItemRepo) ClearCursor(ctx context.Context, userID, id int64) error {
	return r.db.WithContext(ctx).Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ?", userID, id).
		Update("cursor", nil).Error
}

func (r *plaidItemRepo) MarkHoldingsSynced(ctx context.Context, userID, id int64, lastSyncedAt time.Time) error {
	res := r.db.WithContext(ctx).
		Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ?", userID, id).
		Updates(map[string]any{
			"last_synced_at":   lastSyncedAt,
			"last_sync_status": "ok",
			"last_sync_error":  nil,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *plaidItemRepo) UpdateSyncStatus(ctx context.Context, userID, id int64, status string, syncError *string) error {
	res := r.db.WithContext(ctx).
		Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ?", userID, id).
		Updates(map[string]any{
			"last_sync_status": status,
			"last_sync_error":  syncError,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// ClearReauthorization makes the item eligible for scheduled sync after Plaid
// accepts the account credentials. Keep the last data sync time and any newer
// sync result untouched.
func (r *plaidItemRepo) ClearReauthorization(ctx context.Context, item *model.PlaidItem) error {
	return r.db.WithContext(ctx).Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ? AND last_sync_status = 'reauth_required' AND updated_at = ?", item.UserID, item.ID, item.UpdatedAt).
		Updates(map[string]any{
			"last_sync_status":   gorm.Expr("CASE WHEN last_synced_at IS NULL THEN 'never' ELSE 'ok' END"),
			"last_sync_error":    nil,
			"reauth_notified_at": nil,
		}).Error
}

func (r *plaidItemRepo) ListAllActive(ctx context.Context) ([]model.PlaidItem, error) {
	var items []model.PlaidItem
	if err := r.db.WithContext(ctx).
		Where("status = ?", "active").
		Order("id").
		Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

func (r *plaidItemRepo) TryStartSync(ctx context.Context, userID, id int64) (string, error) {
	// Lock before reading the status: a manual sync may have finished since
	// ListAllActive, in which case its outcome determines whether to alert.
	var previous string
	err := r.db.WithContext(ctx).Raw(`
		WITH eligible AS (
			SELECT id, last_sync_status FROM plaid_items
			WHERE user_id = ? AND id = ? AND deleted_at IS NULL AND status = 'active'
				AND sync_paused = FALSE
				AND last_sync_status NOT IN ('syncing', 'reauth_required')
			FOR UPDATE
		)
		UPDATE plaid_items AS item SET last_sync_status = 'syncing', updated_at = NOW()
		FROM eligible WHERE item.id = eligible.id
		RETURNING eligible.last_sync_status`, userID, id).Scan(&previous).Error
	return previous, err
}

func (r *plaidItemRepo) ReleaseSyncClaim(ctx context.Context, userID, id int64, previousStatus string) error {
	return r.db.WithContext(ctx).Model(&model.PlaidItem{}).
		Where("user_id = ? AND id = ? AND last_sync_status = 'syncing'", userID, id).
		Update("last_sync_status", previousStatus).Error
}

func (r *plaidItemRepo) ListLeftAtPlaid(ctx context.Context, userID int64) ([]model.PlaidItem, error) {
	var items []model.PlaidItem
	err := r.db.WithContext(ctx).Unscoped().
		Where(`user_id = ? AND deleted_at IS NOT NULL AND octet_length(access_token_enc) > 0
			AND NOT EXISTS (SELECT 1 FROM plaid_items live WHERE live.plaid_item_id = plaid_items.plaid_item_id AND live.deleted_at IS NULL)`, userID).
		Order("id DESC").
		Find(&items).Error
	return items, err
}

func (r *plaidItemRepo) GetWithDisconnected(ctx context.Context, userID int64, plaidItemID string) (*model.PlaidItem, error) {
	var item model.PlaidItem
	err := r.db.WithContext(ctx).Unscoped().
		Where("user_id = ? AND plaid_item_id = ?", userID, plaidItemID).
		Order("deleted_at IS NOT NULL, octet_length(access_token_enc) = 0, id DESC").
		Take(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (r *plaidItemRepo) Disconnect(ctx context.Context, userID int64, plaidItemID string) error {
	return r.db.WithContext(ctx).Unscoped().Model(&model.PlaidItem{}).
		Where("user_id = ? AND plaid_item_id = ?", userID, plaidItemID).
		Updates(map[string]any{
			"access_token_enc": []byte{},
			"deleted_at":       gorm.Expr("COALESCE(deleted_at, NOW())"),
		}).Error
}
