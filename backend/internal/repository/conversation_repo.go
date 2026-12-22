package repository

import (
	"context"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// ConversationRepository reads the conversations people had with the assistant
// before it was removed. Nothing writes them any more.
type ConversationRepository struct{ db *gorm.DB }

func NewConversationRepository(db *gorm.DB) *ConversationRepository {
	return &ConversationRepository{db: db}
}

// List returns a person's private conversations or the ones a household
// shares, newest activity first.
func (r *ConversationRepository) List(ctx context.Context, owner PlanOwner) ([]model.AIThread, error) {
	q := r.db.WithContext(ctx)
	if owner.HouseholdID != nil {
		q = q.Where("shared_with_household AND household_id = ?", *owner.HouseholdID)
	} else {
		q = q.Where("NOT shared_with_household AND user_id = ?", owner.UserID)
	}
	var out []model.AIThread
	return out, q.Order("updated_at DESC").Find(&out).Error
}

// Messages returns a conversation the user may read, oldest message first:
// their own, or one shared in the household they are in now. The prompt that
// was saved with an answer is left out, because it can hold figures of
// accounts that are no longer shared.
func (r *ConversationRepository) Messages(ctx context.Context, userID, threadID int64) ([]model.AIMessage, error) {
	thread, err := firstRow[model.AIThread](r.db.WithContext(ctx).Where(`id = ? AND CASE
		WHEN shared_with_household THEN household_id IN (SELECT household_id FROM household_members WHERE user_id = ?)
		ELSE user_id = ? END`, threadID, userID, userID))
	if err != nil {
		return nil, err
	}
	var out []model.AIMessage
	err = r.db.WithContext(ctx).Omit("context_snapshot").
		Where("thread_id = ?", thread.ID).Order("created_at, id").Find(&out).Error
	return out, err
}
