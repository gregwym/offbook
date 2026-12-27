package plaid

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// ErrInvalidPreferences covers an empty update or a negative reminder delay.
var ErrInvalidPreferences = errors.New("give sync_paused or reauth_reminder_days; days must be a non-negative whole number")

// ItemPreferences is a partial update of one connection's sync preferences.
// Nil fields stay as they are.
type ItemPreferences struct {
	SyncPaused         *bool
	ReauthReminderDays *int64
}

// UpdateItemPreferences saves the owner's pause and reminder-delay choices for
// one of their connections and returns its updated summary.
func (s *Service) UpdateItemPreferences(ctx context.Context, userID int64, plaidItemID string, in ItemPreferences) (PlaidItemSummary, error) {
	if s == nil || s.itemRepo == nil {
		return PlaidItemSummary{}, ErrNotConfigured
	}
	if in.SyncPaused == nil && in.ReauthReminderDays == nil {
		return PlaidItemSummary{}, ErrInvalidPreferences
	}
	if in.ReauthReminderDays != nil && *in.ReauthReminderDays < 0 {
		return PlaidItemSummary{}, ErrInvalidPreferences
	}
	item, err := findItem(ctx, s.itemRepo, userID, plaidItemID)
	if err != nil {
		return PlaidItemSummary{}, err
	}
	if err := s.itemRepo.SetSyncPreferences(ctx, userID, item.ID, in.SyncPaused, in.ReauthReminderDays); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return PlaidItemSummary{}, ErrItemNotFound
		}
		return PlaidItemSummary{}, fmt.Errorf("plaid: save preferences: %w", err)
	}
	summaries, err := s.ListItemsWithSyncErrors(ctx, userID)
	if err != nil {
		return PlaidItemSummary{}, err
	}
	for _, summary := range summaries {
		if summary.ID == item.ID {
			return summary, nil
		}
	}
	return PlaidItemSummary{}, ErrItemNotFound
}

// reauthReminderDue reports whether a connection that needs a new sign-in
// should alert its owner now. Zero days and a connection that has not
// completed a successful sync alert at once; otherwise the delay is measured
// from the last successful complete sync and must be strictly exceeded.
func reauthReminderDue(item *model.PlaidItem, now time.Time) bool {
	if item == nil || item.Status != "active" || item.LastSyncStatus != "reauth_required" ||
		item.SyncPaused || item.ReauthNotifiedAt != nil {
		return false
	}
	if item.ReauthReminderDays == 0 || item.LastCompleteSyncAt == nil {
		return true
	}
	day := int64(24 * time.Hour)
	if item.ReauthReminderDays > math.MaxInt64/day {
		return false
	}
	return now.After(item.LastCompleteSyncAt.Add(time.Duration(item.ReauthReminderDays) * 24 * time.Hour))
}

// notifyReauthReminderIfDue sends the original reauthorization alert once per
// disconnection, honoring the connection's pause and reminder delay. It never
// contacts Plaid; the scheduler calls it for items it already skips.
func (s *Service) notifyReauthReminderIfDue(ctx context.Context, userID, itemID int64) {
	if s == nil || s.itemRepo == nil || s.notifier == nil {
		return
	}
	item, err := s.itemRepo.GetByID(ctx, userID, itemID)
	if err != nil || item == nil {
		return
	}
	now := s.nowUTC()
	if !reauthReminderDue(item, now) {
		return
	}
	claimed, err := s.itemRepo.ClaimReauthReminder(ctx, userID, itemID, item.ReauthReminderDays, now)
	if err != nil || !claimed {
		return
	}
	detail := "Open the connection in Offbook to see what went wrong."
	if item.LastSyncError != nil && strings.TrimSpace(*item.LastSyncError) != "" {
		detail = *item.LastSyncError
	}
	subject := "Bank connection needs a new sign-in: " + connectionName(item)
	// The persisted claim already dedupes each disconnection. Clear the
	// notifier's subject throttle so a new disconnection inside its window is
	// delivered too.
	if forgetter, ok := s.notifier.(interface{ Forget(string) }); ok {
		forgetNotificationThrottle(forgetter, subject)
	}
	s.notify(ctx, subject, detail)
}

// forgetNotificationThrottle never lets a broken notifier affect the sync.
func forgetNotificationThrottle(forgetter interface{ Forget(string) }, subject string) {
	defer func() { _ = recover() }()
	forgetter.Forget(subject)
}
