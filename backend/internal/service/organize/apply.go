package organize

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// Decision is what the owner chose for some transactions: an existing
// category, a new one, or keeping the category they have. It is final. The
// suggestions it started from play no part in saving it.
type Decision struct {
	Key            string       `json:"key"`
	TransactionIDs []int64      `json:"transaction_ids"`
	CategoryID     int64        `json:"category_id"`
	New            *NewCategory `json:"new"`
	Keep           bool         `json:"keep"`
}

// Refused is a decision that has no meaning, such as a category that no
// longer exists. The other decisions are saved.
type Refused struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

type Applied struct {
	// RunID identifies the change for undo; nil when nothing changed.
	RunID   *int64 `json:"run_id"`
	Updated int    `json:"updated"`
	// Skipped lists transactions that were removed or split meanwhile, so the
	// chosen category does not apply to them.
	Skipped []int64   `json:"skipped,omitempty"`
	Refused []Refused `json:"refused,omitempty"`
}

// Apply saves the owner's decisions and marks the transactions reviewed.
// Transactions deleted meanwhile are skipped.
func (s *Service) Apply(ctx context.Context, uid int64, decisions []Decision) (*Applied, error) {
	out := &Applied{}
	list, err := repository.NewCategoryRepository(s.db).List(ctx, uid)
	if err != nil {
		return nil, err
	}
	cats := newCategories(list)
	var ids []int64
	for _, d := range decisions {
		ids = append(ids, d.TransactionIDs...)
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock first, so that nobody splits or removes a transaction between
		// this check and the save.
		if _, err := lockRows(ctx, tx, uid, ids); err != nil {
			return err
		}
		splits, err := repository.SplitTransactionIDs(ctx, tx, uid)
		if err != nil {
			return err
		}
		w := writer{tx: tx, run: model.RuleApplyRun{UserID: uid, Scope: repository.ApplyScopeOrganize}, now: s.now()}
		created := map[string]int64{}
		for _, d := range decisions {
			// A new category is made only for transactions that are still
			// there to go in it.
			rows, err := lockRows(ctx, tx, uid, d.TransactionIDs)
			if err != nil {
				return err
			}
			fits := false
			for _, id := range d.TransactionIDs {
				if !slices.ContainsFunc(rows, func(t model.Transaction) bool { return t.ID == id }) || !d.Keep && splits[id] {
					out.Skipped = append(out.Skipped, id)
				} else {
					fits = true
				}
			}
			category := d.CategoryID
			reason := ""
			switch {
			case d.Keep || !fits:
			case d.New != nil:
				if category, reason, err = w.create(ctx, uid, cats, created, *d.New); err != nil {
					return err
				}
			case category == 0:
				reason = "choose a category"
			case cats.byID[category].ID == 0:
				reason = service.ErrCategoryNotFound.Error()
			}
			if reason != "" {
				out.Refused = append(out.Refused, Refused{Key: d.Key, Reason: reason})
				continue
			}
			for i := range rows {
				t := &rows[i]
				if splits[t.ID] && !d.Keep {
					continue
				}
				change := model.ChangeFromTransaction(t)
				t.ReviewedAt = &w.now
				if !splits[t.ID] {
					if !d.Keep {
						t.CategoryID = &category
					}
					// Leaving it uncategorized is a choice like any other.
					t.CategorizationMethod, t.CategorizationRuleID = new("manual"), nil
				}
				if err := w.save(ctx, t, change); err != nil {
					return err
				}
			}
		}
		if err := w.record(ctx); err != nil {
			return err
		}
		if len(w.changes) > 0 {
			out.RunID, out.Updated = &w.run.ID, len(w.changes)
		}
		return nil
	})
	return out, err
}

// settle applies what an automatic run may decide by itself: ready
// suggestions for existing categories that come from the owner's rules and
// choices or from the model.
func (s *Service) settle(ctx context.Context, b *book) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		w := writer{tx: tx, run: model.RuleApplyRun{UserID: b.uid, Scope: repository.ApplyScopeAuto}, now: s.now()}
		for _, g := range b.groups {
			to := g.suggested
			if !to.ready || to.category == 0 || !slices.Contains([]string{fromRule, fromHistory, fromAI}, to.source) {
				continue
			}
			seen := map[int64]time.Time{}
			var ids []int64
			for _, it := range g.items {
				seen[it[0].ID] = it[0].UpdatedAt
				ids = append(ids, it[0].ID)
			}
			rows, err := lockRows(ctx, tx, b.uid, ids)
			if err != nil {
				return err
			}
			for i := range rows {
				t := &rows[i]
				// The owner or a sync got there first.
				if t.ReviewedAt != nil || !t.UpdatedAt.Equal(seen[t.ID]) {
					continue
				}
				change := model.ChangeFromTransaction(t)
				t.CategoryID, t.CategorizationMethod, t.CategorizationRuleID = &to.category, &to.source, nil
				t.ReviewedAt = &w.now
				if err := w.save(ctx, t, change); err != nil {
					return err
				}
			}
		}
		return w.record(ctx)
	})
}

// lockRows takes live flows and trades, with both legs of a trade.
func lockRows(ctx context.Context, tx *gorm.DB, uid int64, ids []int64) ([]model.Transaction, error) {
	var rows []model.Transaction
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND kind IN ? AND deleted_at IS NULL", uid, []string{model.KindFlow, model.KindTradeLeg}).
		Where("id IN ? OR (kind = ? AND transfer_pair_id IN ?)", ids, model.KindTradeLeg, ids).
		Order("id").Find(&rows).Error
	return rows, err
}

// writer saves category changes and records them as one run to undo.
type writer struct {
	tx      *gorm.DB
	run     model.RuleApplyRun
	changes []model.RuleApplyChange
	now     time.Time
}

func (w *writer) save(ctx context.Context, t *model.Transaction, before model.RuleApplyChange) error {
	if err := repository.NewTransactionRepository(w.tx).Update(ctx, t); err != nil {
		return err
	}
	before.AppliedUpdatedAt = t.UpdatedAt
	w.changes = append(w.changes, before)
	return nil
}

func (w *writer) record(ctx context.Context) error {
	if len(w.changes) == 0 {
		return nil
	}
	repo := repository.NewRuleApplyRunRepository(w.tx)
	if err := repo.Create(ctx, &w.run); err != nil {
		return err
	}
	return repo.AddChanges(ctx, w.run.ID, w.changes)
}

// create makes a new category, and its new parent, once per submission. A
// name that exists by now is that category. It runs in a savepoint: a refused
// name leaves the other decisions intact and explains itself.
func (w *writer) create(ctx context.Context, uid int64, cats categories, created map[string]int64, in NewCategory) (id int64, refused string, err error) {
	var ids []int64
	made := map[string]int64{}
	err = w.tx.Transaction(func(tx *gorm.DB) error {
		svc := service.NewCategoryService(tx)
		ensure := func(name string, parent int64) (int64, error) {
			key := digest(strings.ToLower(squash(name)), parent)
			if id := created[key]; id != 0 {
				return id, nil
			}
			for _, c := range cats.order {
				if value(c.ParentID) == parent && strings.EqualFold(c.Name, squash(name)) {
					return c.ID, nil
				}
			}
			input := service.CreateCategoryInput{Name: name}
			if parent != 0 {
				input.ParentID = &parent
			}
			c, err := svc.Create(ctx, uid, input)
			if err != nil {
				return 0, err
			}
			made[key] = c.ID
			ids = append(ids, c.ID)
			return c.ID, nil
		}
		parent := value(in.ParentID)
		if squash(in.ParentName) != "" {
			var err error
			if parent, err = ensure(in.ParentName, 0); err != nil {
				return err
			}
		}
		var err error
		id, err = ensure(in.Name, parent)
		return err
	})
	for _, known := range []error{service.ErrInvalidCategoryName, service.ErrCategoryNameTaken, service.ErrInvalidParent, service.ErrCategoryAdminRequired} {
		if errors.Is(err, known) {
			return 0, known.Error(), nil
		}
	}
	if err != nil {
		return 0, "", err
	}
	for key, id := range made {
		created[key] = id
	}
	w.run.CreatedCategories = append(w.run.CreatedCategories, ids...)
	return id, "", nil
}
