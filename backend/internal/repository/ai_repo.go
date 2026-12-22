package repository

import (
	"context"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// AIThreadRepository stores advisor conversations and their messages. It does
// not decide who may read a thread; ai.Service does.
type AIThreadRepository interface {
	Create(ctx context.Context, t *model.AIThread) error
	GetByID(ctx context.Context, id int64) (*model.AIThread, error)
	// ListPersonal and ListShared return the newest activity first.
	ListPersonal(ctx context.Context, userID int64) ([]model.AIThread, error)
	ListShared(ctx context.Context, householdID int64) ([]model.AIThread, error)
}

// AIMessageRepository stores the turns of a thread. Messages are append-only.
type AIMessageRepository interface {
	Create(ctx context.Context, m *model.AIMessage) error
	ListByThread(ctx context.Context, threadID int64) ([]model.AIMessage, error)
}

type aiThreadRepo struct{ db *gorm.DB }

func NewAIThreadRepository(db *gorm.DB) AIThreadRepository { return &aiThreadRepo{db: db} }

func (r *aiThreadRepo) Create(ctx context.Context, t *model.AIThread) error {
	return r.db.WithContext(ctx).Create(t).Error
}

func (r *aiThreadRepo) GetByID(ctx context.Context, id int64) (*model.AIThread, error) {
	return firstRow[model.AIThread](r.db.WithContext(ctx).Where("id = ?", id))
}

func (r *aiThreadRepo) ListPersonal(ctx context.Context, userID int64) ([]model.AIThread, error) {
	var out []model.AIThread
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND NOT shared_with_household", userID).
		Order("updated_at DESC").Find(&out).Error
	return out, err
}

func (r *aiThreadRepo) ListShared(ctx context.Context, householdID int64) ([]model.AIThread, error) {
	var out []model.AIThread
	err := r.db.WithContext(ctx).
		Where("household_id = ? AND shared_with_household", householdID).
		Order("updated_at DESC").Find(&out).Error
	return out, err
}

type aiMessageRepo struct{ db *gorm.DB }

func NewAIMessageRepository(db *gorm.DB) AIMessageRepository { return &aiMessageRepo{db: db} }

func (r *aiMessageRepo) Create(ctx context.Context, m *model.AIMessage) error {
	return r.db.WithContext(ctx).Create(m).Error
}

func (r *aiMessageRepo) ListByThread(ctx context.Context, threadID int64) ([]model.AIMessage, error) {
	var out []model.AIMessage
	err := r.db.WithContext(ctx).
		Where("thread_id = ?", threadID).
		Order("created_at ASC, id ASC").Find(&out).Error
	return out, err
}
