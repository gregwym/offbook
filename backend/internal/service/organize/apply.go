package organize

import (
	"context"
	"errors"
	"maps"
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
	// ReceiptID undoes the change. It is left out when nothing changed.
	ReceiptID int64 `json:"receipt_id,omitempty"`
	Updated   int   `json:"updated"`
	// Skipped lists transactions that were removed or split meanwhile, so the
	// chosen category does not apply to them.
	Skipped []int64   `json:"skipped,omitempty"`
	Refused []Refused `json:"refused,omitempty"`
}

// Apply saves the owner's decisions. They count as chosen by hand.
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
		receipt := model.ChangeReceipt{UserID: uid, Origin: model.OriginOrganize}
		var chosen []int64
		if err := repository.OpenReceipt(ctx, tx, &receipt); err != nil {
			return err
		}
		// Lock first, so that nobody splits or removes a transaction between
		// this check and the save.
		if _, err := lockRows(ctx, tx, uid, ids); err != nil {
			return err
		}
		splits, err := repository.SplitTransactionIDs(ctx, tx, uid)
		if err != nil {
			return err
		}
		transactions := repository.NewTransactionRepository(tx)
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
				if !slices.ContainsFunc(rows, func(t model.Transaction) bool { return t.ID == id }) || splits[id] {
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
				if category, reason, err = create(ctx, tx, uid, cats, created, *d.New); err != nil {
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
				if splits[t.ID] {
					continue
				}
				if !d.Keep {
					t.CategoryID = &category
				}
				// Leaving it uncategorized is a choice like any other.
				t.CategorizationMethod, t.CategorizationRuleID = new("manual"), nil
				if err := transactions.Update(ctx, t); err != nil {
					return err
				}
				chosen = append(chosen, t.ID)
			}
		}
		if _, err := service.FollowChoices(ctx, tx, uid, chosen); err != nil {
			return err
		}
		out.Updated, err = repository.CloseReceipt(ctx, tx, &receipt)
		out.ReceiptID = receipt.ID
		return err
	})
	return out, err
}

// settle files what an automatic run is sure of, all in one receipt. A new
// category is the owner's to make.
func (s *Service) settle(ctx context.Context, b *book) error {
	type filing struct {
		category int64
		method   string
	}
	changes := map[filing][]int64{}
	seen := map[int64]time.Time{}
	for _, g := range b.groups {
		to := g.suggested
		if !to.sure || to.category == 0 {
			continue
		}
		f := filing{to.category, to.source}
		if f.method == fromBank {
			f.method = service.MethodBank
		}
		for i := range g.rows {
			t := &g.rows[i].Transaction
			if !t.Unsettled() && value(t.CategoryID) == f.category && f.method != fromGuess {
				continue
			}
			seen[t.ID] = t.UpdatedAt
			changes[f] = append(changes[f], t.ID)
		}
	}
	if len(seen) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		receipt := model.ChangeReceipt{UserID: b.uid, Origin: model.OriginAuto}
		if err := repository.OpenReceipt(ctx, tx, &receipt); err != nil {
			return err
		}
		rows, err := lockRows(ctx, tx, b.uid, slices.Collect(maps.Keys(seen)))
		if err != nil {
			return err
		}
		unchanged := map[int64]bool{}
		for i := range rows {
			// Otherwise the owner or a sync got there first.
			unchanged[rows[i].ID] = rows[i].UpdatedAt.Equal(seen[rows[i].ID])
		}
		for f, ids := range changes {
			ids = slices.DeleteFunc(ids, func(id int64) bool { return !unchanged[id] })
			if err := repository.FileRows(ctx, tx, b.uid, ids, f.category, f.method); err != nil {
				return err
			}
		}
		_, err = repository.CloseReceipt(ctx, tx, &receipt)
		return err
	})
}

// lockRows takes the flows that are still there.
func lockRows(ctx context.Context, tx *gorm.DB, uid int64, ids []int64) ([]model.Transaction, error) {
	var rows []model.Transaction
	err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND kind = ? AND deleted_at IS NULL AND id IN ?", uid, model.KindFlow, ids).
		Order("id").Find(&rows).Error
	return rows, err
}

// create makes a new category, and its new parent, once per submission. A
// name that exists by now is that category. It runs in a savepoint: a refused
// name leaves the other decisions intact and explains itself.
func create(ctx context.Context, tx *gorm.DB, uid int64, cats categories, created map[string]int64, in NewCategory) (id int64, refused string, err error) {
	made := map[string]int64{}
	err = tx.Transaction(func(tx *gorm.DB) error {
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
	return id, "", nil
}
