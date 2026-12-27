package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// ClassificationRepository stores classification runs and the model's answers
// (ADR 0043).
type ClassificationRepository struct{ db *gorm.DB }

func NewClassificationRepository(db *gorm.DB) ClassificationRepository {
	return ClassificationRepository{db: db}
}

// OwnerRun returns the owner's current run, or nil.
func (r ClassificationRepository) OwnerRun(ctx context.Context, uid int64) (*model.ClassificationRun, error) {
	return r.first(r.db.WithContext(ctx).Where("user_id = ? AND trigger = ?", uid, model.ClassifyOwner))
}

// LastAutoRun returns the user's newest automatic run, or nil.
func (r ClassificationRepository) LastAutoRun(ctx context.Context, uid int64) (*model.ClassificationRun, error) {
	return r.first(r.db.WithContext(ctx).Where("user_id = ? AND trigger = ?", uid, model.ClassifyAuto).Order("id DESC"))
}

func (ClassificationRepository) first(q *gorm.DB) (*model.ClassificationRun, error) {
	var run model.ClassificationRun
	err := q.First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &run, err
}

// RunningOwnerRuns lists the owner runs that wait for work, oldest first.
func (r ClassificationRepository) RunningOwnerRuns(ctx context.Context) ([]model.ClassificationRun, error) {
	var runs []model.ClassificationRun
	err := r.db.WithContext(ctx).Where("trigger = ? AND state = ?", model.ClassifyOwner, model.RunRunning).
		Order("updated_at, id").Find(&runs).Error
	return runs, err
}

// StopAutoRuns closes automatic runs a restart interrupted. The next pass
// finds their remaining work in the ledger.
func (r ClassificationRepository) StopAutoRuns(ctx context.Context) error {
	return r.db.WithContext(ctx).Exec(`UPDATE classification_runs SET state = ?, updated_at = now()
		WHERE trigger = ? AND state = ?`, model.RunDone, model.ClassifyAuto, model.RunRunning).Error
}

func (r ClassificationRepository) CreateRun(ctx context.Context, run *model.ClassificationRun) error {
	return r.db.WithContext(ctx).Create(run).Error
}

// UpdateRun changes a run while it is in one of the given states. It reports
// false when the run is gone or no longer in them.
func (r ClassificationRepository) UpdateRun(ctx context.Context, id int64, states []string, changes map[string]any) (bool, error) {
	changes["updated_at"] = time.Now().UTC()
	res := r.db.WithContext(ctx).Model(&model.ClassificationRun{}).
		Where("id = ? AND state IN ?", id, states).Updates(changes)
	return res.RowsAffected == 1, res.Error
}

// HiddenAccounts lists the accounts that are hidden now, whoever owns them.
func (r ClassificationRepository) HiddenAccounts(ctx context.Context) ([]int64, error) {
	var ids []int64
	err := r.db.WithContext(ctx).Model(&model.Account{}).Where("NOT is_active").Order("id").Pluck("id", &ids).Error
	return ids, err
}

// HiddenAccountsOf lists the owner's accounts that are hidden now.
func (r ClassificationRepository) HiddenAccountsOf(ctx context.Context, uid int64) ([]int64, error) {
	var ids []int64
	err := r.db.WithContext(ctx).Model(&model.Account{}).Where("NOT is_active AND user_id = ?", uid).Order("id").Pluck("id", &ids).Error
	return ids, err
}

// DeleteOwnerRun discards the owner's run together with its answers.
func (r ClassificationRepository) DeleteOwnerRun(ctx context.Context, uid int64) error {
	return r.db.WithContext(ctx).Where("user_id = ? AND trigger = ?", uid, model.ClassifyOwner).
		Delete(&model.ClassificationRun{}).Error
}

// AutoCallsSince counts model calls automatic runs made since a moment,
// including CSV display-name requests, so both share the daily budget.
func (r ClassificationRepository) AutoCallsSince(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := r.db.WithContext(ctx).Raw(`SELECT
		(SELECT COALESCE(sum(calls), 0) FROM classification_runs WHERE trigger = ? AND created_at >= ?)
		+ (SELECT count(*) FROM csv_display_name_calls WHERE called_at >= ?)`,
		model.ClassifyAuto, since, since).Scan(&n).Error
	return n, err
}

// Answers returns the user's answers by question, only those saved at or
// after since when it is set. One that names a merged category stands for the
// one it went into, and one that names a deleted category no longer counts.
func (r ClassificationRepository) Answers(ctx context.Context, uid int64, since *time.Time) (map[string]model.ClassificationAnswer, error) {
	q := r.db.WithContext(ctx).Where("user_id = ?", uid)
	if since != nil {
		q = q.Where("created_at >= ?", *since)
	}
	var rows []model.ClassificationAnswer
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	live, err := Successors(ctx, r.db)
	if err != nil {
		return nil, err
	}
	out := make(map[string]model.ClassificationAnswer, len(rows))
	for _, a := range rows {
		if a.CategoryID != nil {
			id, ok := live[*a.CategoryID]
			if !ok {
				continue
			}
			a.CategoryID = &id
		}
		out[a.Question] = a
	}
	return out, nil
}

// SaveAnswers stores a batch of answers. It reports false when the run was
// discarded meanwhile, so nothing was stored.
func (r ClassificationRepository) SaveAnswers(ctx context.Context, runID int64, answers []model.ClassificationAnswer) (bool, error) {
	saved := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ids []int64
		if err := tx.Model(&model.ClassificationRun{}).Clauses(clause.Locking{Strength: "SHARE"}).
			Where("id = ?", runID).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
			return err
		}
		saved = true
		if len(answers) == 0 {
			return nil
		}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "user_id"}, {Name: "question"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"run_id", "category_id", "new_name", "new_parent", "confidence", "reason", "unusable", "created_at",
			}),
		}).Create(&answers).Error
	})
	return saved && err == nil, err
}

// ForgetUnusable drops a run's unusable answers so they are asked again.
func (r ClassificationRepository) ForgetUnusable(ctx context.Context, runID int64) error {
	return r.db.WithContext(ctx).Where("run_id = ? AND unusable", runID).Delete(&model.ClassificationAnswer{}).Error
}

// UsersWithNewRows lists users with unsettled transactions added since
// a moment.
func (r ClassificationRepository) UsersWithNewRows(ctx context.Context, since time.Time) ([]int64, error) {
	var ids []int64
	err := r.newRows(ctx, since).Distinct().Order("user_id").Pluck("user_id", &ids).Error
	return ids, err
}

// NewRows lists the rows automatic classification may settle: unsettled ones
// added since a moment outside hidden accounts that the owner neither deleted before nor took back
// from an earlier automatic run.
func (r ClassificationRepository) NewRows(ctx context.Context, uid int64, since time.Time) ([]model.Transaction, error) {
	var rows []model.Transaction
	err := r.newRows(ctx, since).Where("transactions.user_id = ?", uid).Order("transactions.id").Find(&rows).Error
	return rows, err
}

func (r ClassificationRepository) newRows(ctx context.Context, since time.Time) *gorm.DB {
	return unsettled(r.db.WithContext(ctx).Model(&model.Transaction{})).
		Where(Shown("transactions.account_id")).
		Where("transactions.restored_after_user_delete_at IS NULL").
		Where("transactions.created_at >= ? AND transactions.transaction_date >= ?", since, since.UTC().Format(time.DateOnly)).
		Where(`NOT EXISTS (SELECT 1 FROM record_changes c JOIN change_receipts r ON r.id = c.receipt_id
			JOIN change_receipts u ON u.undo_of = r.id
			WHERE c.table_name = 'transactions' AND c.row_id = transactions.id AND r.origin = ?)`, model.OriginAuto)
}

// Rows lists the unsettled transactions outside hidden accounts. With everything also those that a
// bank, a model or an earlier choice filed, outside Transfer and trades. What
// the owner chose, by hand or by rule, is never asked about.
func (r ClassificationRepository) Rows(ctx context.Context, uid int64, everything bool) ([]model.Transaction, error) {
	q := r.db.WithContext(ctx).Model(&model.Transaction{}).
		Where(ShownAccounts(uid).where("transactions.user_id", "transactions.account_id"))
	if everything {
		q = wholeFlows(q).Where(unsettledCategory + ` OR transactions.categorization_method NOT IN ('manual', 'rule')
			AND NOT txn_in_uncounted_category(transactions.category_id)`)
	} else {
		q = unsettled(q)
	}
	var rows []model.Transaction
	err := q.Order("transactions.id").Find(&rows).Error
	return rows, err
}

// History lists an account's newest categorized transactions, and which of
// them the owner changed after an automatic run had filed them.
func (r ClassificationRepository) History(ctx context.Context, uid, accountID int64, limit int) ([]model.Transaction, map[int64]bool, error) {
	db := r.db.WithContext(ctx)
	var rows []model.Transaction
	if err := db.Where("user_id = ? AND account_id = ? AND category_id IS NOT NULL AND kind = ? AND hidden_at IS NULL AND deleted_at IS NULL",
		uid, accountID, model.KindFlow).
		Order("transaction_date DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	var ids []int64
	err := db.Raw(`SELECT DISTINCT t.id FROM record_changes c
		JOIN change_receipts r ON r.id = c.receipt_id AND r.origin = ? AND r.undo_of IS NULL
			AND NOT EXISTS (SELECT 1 FROM change_receipts u WHERE u.undo_of = r.id)
		JOIN transactions t ON t.id = c.row_id AND c.table_name = 'transactions'
		WHERE r.user_id = ? AND t.account_id = ? AND t.categorization_method = 'manual'`,
		model.OriginAuto, uid, accountID).Scan(&ids).Error
	corrected := make(map[int64]bool, len(ids))
	for _, id := range ids {
		corrected[id] = true
	}
	return rows, corrected, err
}
