package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// SuggestionRepository keeps what the owner answered to suggested
// improvements, and reads the evidence for them (ADR 0054). Hidden accounts
// give none.
type SuggestionRepository struct{ db *gorm.DB }

func NewSuggestionRepository(db *gorm.DB) SuggestionRepository { return SuggestionRepository{db: db} }

// Get returns the user's state. It is empty before the first look.
func (r SuggestionRepository) Get(ctx context.Context, uid int64) (model.SuggestionReview, error) {
	out := model.SuggestionReview{UserID: uid}
	err := r.db.WithContext(ctx).Take(&out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = nil
	}
	return out, err
}

// Due lists the users nobody looked at since a moment.
func (r SuggestionRepository) Due(ctx context.Context, since time.Time) ([]int64, error) {
	var ids []int64
	err := r.db.WithContext(ctx).Raw(`SELECT u.id FROM users u LEFT JOIN suggestion_reviews s ON s.user_id = u.id
		WHERE u.deleted_at IS NULL AND (s.checked_at IS NULL OR s.checked_at <= ?) ORDER BY u.id`, since).Scan(&ids).Error
	return ids, err
}

// SaveReview stores the result of a look. What the owner dismissed meanwhile
// stays dismissed.
func (r SuggestionRepository) SaveReview(ctx context.Context, v model.SuggestionReview) error {
	return r.db.WithContext(ctx).Omit("dismissed").Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"checked_at", "offered", "reviewed", "catalog"}),
	}).Create(&v).Error
}

// Dismiss notes the owner's answer in one statement, so two tabs cannot undo
// each other.
func (r SuggestionRepository) Dismiss(ctx context.Context, uid int64, key string, size int) error {
	return r.db.WithContext(ctx).Exec(`INSERT INTO suggestion_reviews (user_id, dismissed) VALUES (?, jsonb_build_object(?::text, ?::int))
		ON CONFLICT (user_id) DO UPDATE SET dismissed = suggestion_reviews.dismissed || EXCLUDED.dismissed`, uid, key, size).Error
}

// Settled lists the whole flows whose category somebody decided.
func (r SuggestionRepository) Settled(ctx context.Context, uid int64) ([]model.Transaction, error) {
	var rows []model.Transaction
	err := wholeFlows(r.db.WithContext(ctx).Model(&model.Transaction{})).
		Where(ShownAccounts(uid).where("transactions.user_id", "transactions.account_id")).
		Where("NOT " + unsettledCategory).Order("transactions.id").Find(&rows).Error
	return rows, err
}

// InCategory lists the user's flows in a category as reports count them. One
// that is split stands for its lines there.
func (r SuggestionRepository) InCategory(ctx context.Context, uid, category int64) ([]model.Transaction, error) {
	flows := func() *gorm.DB {
		return r.db.WithContext(ctx).Model(&model.Transaction{}).
			Where(ShownAccounts(uid).where("transactions.user_id", "transactions.account_id")).
			Where("transactions.kind = ? AND transactions.hidden_at IS NULL", model.KindFlow)
	}
	var rows, split []model.Transaction
	if err := flows().Where("transactions.category_id = ?", category).
		Where("NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = transactions.id)").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	err := flows().Joins(`JOIN (SELECT transaction_id, sum(amount) AS part FROM transaction_splits
			WHERE category_id = ? GROUP BY transaction_id) s ON s.transaction_id = transactions.id`, category).
		Omit("amount").Select("transactions.*, s.part AS amount").Find(&split).Error
	return append(rows, split...), err
}

// TagUse is one spelling of a tag and what carries it.
type TagUse struct {
	Name  string
	Count int
	Last  time.Time
	Rules int
}

// Tags lists the user's tags with their use, most used first.
func (r SuggestionRepository) Tags(ctx context.Context, uid int64) ([]TagUse, error) {
	var out []TagUse
	err := r.db.WithContext(ctx).Raw(`SELECT tag AS name, count(*) AS count, max(t.transaction_date) AS last,
			(SELECT count(*) FROM categorization_rules r WHERE r.user_id = @u AND r.deleted_at IS NULL AND tag = ANY (r.add_tags)) AS rules
		FROM transactions t, unnest(t.tags) AS tag WHERE t.user_id = @u AND `+Shown("t.account_id")+` AND t.deleted_at IS NULL
		GROUP BY tag ORDER BY count(*) DESC, tag`, map[string]any{"u": uid}).Scan(&out).Error
	return out, err
}

// Tagged lists the user's entries that carry a tag in this spelling, newest
// first.
func (r SuggestionRepository) Tagged(ctx context.Context, uid int64, tag string) ([]model.Transaction, error) {
	var rows []model.Transaction
	err := r.db.WithContext(ctx).Where(ShownAccounts(uid).where("user_id", "account_id")).Where("? = ANY (tags)", tag).
		Order("transaction_date DESC, id DESC").Find(&rows).Error
	return rows, err
}

// ReplaceTag writes a tag in another spelling wherever Tagged finds it, and in
// the rules, or takes it off when to is empty.
func (r SuggestionRepository) ReplaceTag(ctx context.Context, uid int64, from, to string) error {
	// Each list keeps its order and never names the same tag twice.
	list := func(column string) string {
		return `ARRAY(SELECT tag FROM (SELECT DISTINCT ON (lower(tag)) tag, n FROM (
			SELECT CASE WHEN tag = @from THEN @to ELSE tag END AS tag, n FROM unnest(` + column + `) WITH ORDINALITY AS u (tag, n)) x
			WHERE tag <> '' ORDER BY lower(tag), n) y ORDER BY n)`
	}
	args := map[string]any{"u": uid, "from": from, "to": to}
	for _, q := range []string{
		`UPDATE transactions SET updated_at = now(), tags = ` + list("tags") + `, auto_tags = ` + list("auto_tags") + `
			WHERE user_id = @u AND ` + Shown("account_id") + ` AND (@from = ANY (tags) OR @from = ANY (auto_tags))`,
		`UPDATE categorization_rules SET updated_at = now(), add_tags = ` + list("add_tags") + ` WHERE user_id = @u AND @from = ANY (add_tags)`,
	} {
		if err := r.db.WithContext(ctx).Exec(q, args).Error; err != nil {
			return err
		}
	}
	return nil
}
