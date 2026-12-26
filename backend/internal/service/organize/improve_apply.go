package organize

import (
	"context"
	"slices"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// Accept applies one suggestion as a change that can be undone. It is worked
// out again first, so only what is still true happens, and only as the owner
// saw it.
func (s *Service) Accept(ctx context.Context, uid int64, key, version string) (*Applied, error) {
	out := &Applied{}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		in := s.within(tx)
		receipt := model.ChangeReceipt{UserID: uid, Origin: model.OriginOrganize}
		if err := repository.OpenReceipt(ctx, tx, &receipt); err != nil {
			return err
		}
		list, err := in.Improvements(ctx, uid)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(list, func(v Improvement) bool { return v.Key == key })
		if i < 0 {
			return ErrSuggestionGone
		}
		if list[i].Version != version {
			return ErrSuggestionChanged
		}
		if err := in.improve(ctx, tx, uid, list[i]); err != nil {
			return err
		}
		out.Updated, err = repository.CloseReceipt(ctx, tx, &receipt)
		out.ReceiptID = receipt.ID
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) improve(ctx context.Context, tx *gorm.DB, uid int64, v Improvement) error {
	categories := service.NewCategoryService(tx)
	switch v.Kind {
	case renameCategory:
		_, err := categories.Rename(ctx, uid, v.CategoryID, v.name)
		return err
	case moveCategory:
		_, err := categories.Update(ctx, uid, v.CategoryID, service.UpdateCategoryInput{SetParent: true, ParentID: v.parent})
		return err
	case mergeCategory:
		_, err := categories.Delete(ctx, uid, v.CategoryID, &v.TargetID)
		return err
	case removeCategory:
		_, err := categories.Delete(ctx, uid, v.CategoryID, nil)
		return err
	case mergeTag, removeTag:
		return s.reviews.ReplaceTag(ctx, uid, v.from, v.to)
	case addRule:
		rules := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(tx), repository.NewCategoryRepository(tx))
		rule, err := rules.Create(ctx, uid, service.CreateRuleInput{Pattern: v.pattern, MatchType: "contains", CategoryID: &v.TargetID})
		if err != nil {
			return err
		}
		return refile(ctx, tx, uid, v, categorization.MethodRule, &rule.ID)
	}
	// Like every choice in Organize, it counts as made by hand.
	return refile(ctx, tx, uid, v, "manual", nil)
}

// refile moves the suggestion's transactions, except those the owner chose a
// category for or split in the meantime.
func refile(ctx context.Context, tx *gorm.DB, uid int64, v Improvement, method string, rule *int64) error {
	rows, err := lockRows(ctx, tx, uid, v.ids)
	if err != nil {
		return err
	}
	splits, err := repository.SplitTransactionIDs(ctx, tx, uid)
	if err != nil {
		return err
	}
	transactions := repository.NewTransactionRepository(tx)
	for i := range rows {
		t := &rows[i]
		if byOwner(t) || splits[t.ID] {
			continue
		}
		t.CategoryID, t.CategorizationMethod, t.CategorizationRuleID = &v.TargetID, &method, rule
		if err := transactions.Update(ctx, t); err != nil {
			return err
		}
	}
	return nil
}
