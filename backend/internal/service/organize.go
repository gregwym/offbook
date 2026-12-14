package service

import (
	"context"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// Merchant choices never cross accounts, currencies or money directions.
type merchantKey struct {
	account, asset int64
	debit          bool
	name           string
}

func choiceKey(t *model.Transaction) merchantKey {
	return merchantKey{t.AccountID, t.AssetID, t.Amount.IsNegative(), categorization.NormalizeMerchantKey(t.MerchantName, t.DescriptionClean)}
}

type merchantChoice struct {
	category int64
	tags     model.Tags
	count    int
}

// Organizer is a read-only snapshot for one user's import or explicit run.
type Organizer struct {
	choices map[merchantKey]merchantChoice
	cache   map[string]int64
}

func loadOrganizer(ctx context.Context, db *gorm.DB, uid int64, threshold float64) (Organizer, error) {
	o := Organizer{choices: map[merchantKey]merchantChoice{}, cache: map[string]int64{}}
	rows, err := repository.ManualChoices(ctx, db, uid)
	if err != nil {
		return Organizer{}, err
	}
	for i := range rows {
		t := &rows[i]
		key := choiceKey(t)
		if key.name == "" {
			continue
		}
		t.Tags = personalTags(t)
		c := o.choices[key]
		if c.count == 0 {
			c.category = *t.CategoryID
			c.tags = t.Tags
		} else {
			if c.category != *t.CategoryID {
				c.category = 0
			}
			c.tags = slices.DeleteFunc(c.tags, func(tag string) bool {
				return !slices.ContainsFunc(t.Tags, func(other string) bool { return strings.EqualFold(tag, other) })
			})
		}
		c.count++
		o.choices[key] = c
	}
	if threshold > 0 {
		entries, err := repository.EnabledVerdicts(ctx, db, uid, threshold)
		if err != nil {
			return Organizer{}, err
		}
		for _, v := range entries {
			o.cache[v.MerchantKey] = v.CategoryID
		}
	}
	return o, nil
}

// A failed optional lookup must not abort the enclosing import transaction.
func ImportOrganizer(ctx context.Context, db *gorm.DB, uid int64, threshold float64) Organizer {
	if db == nil {
		return Organizer{}
	}
	var o Organizer
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		o, err = loadOrganizer(ctx, tx, uid, threshold)
		return err
	})
	if err != nil {
		return Organizer{}
	}
	return o
}

// FinishImport only runs on new cash flows after the winning rule and bank mapping.
func (o Organizer) FinishImport(t *model.Transaction) {
	ruled := t.CategorizationMethod != nil && *t.CategorizationMethod == categorization.MethodRule
	o.finish(t, ruled, true)
}

func (o Organizer) finish(t *model.Transaction, ruled, fresh bool) {
	key := choiceKey(t)
	c := o.choices[key]
	d := categorization.Decision{MarkReviewed: ruled}
	switch {
	case ruled:
		// The rule already supplied the category and any applicable tags.
	case c.count > 0:
		if c.category == 0 {
			return
		}
		t.CategoryID, t.CategorizationMethod, t.CategorizationRuleID = new(c.category), new("history"), nil
		d.MarkReviewed = true
		// One purchase can carry a one-off label. Only propagate repeated agreement.
		if c.count > 1 {
			d.AddTags = c.tags
		}
	case o.cache[key.name] != 0:
		applyVerdict(t, o.cache[key.name])
		d.MarkReviewed = true
	case fresh && t.CategoryID != nil:
		d.MarkReviewed = true
	}
	d.SetActions(t)
}

func (s *TransactionService) WithVerdictThreshold(v float64) *TransactionService {
	s.verdictThreshold = v
	return s
}

func (s *CategorizationRuleService) WithVerdictThreshold(v float64) *CategorizationRuleService {
	s.verdictThreshold = v
	return s
}

func personalTags(row *model.Transaction) model.Tags {
	if len(row.AutoTags) == 0 {
		return row.Tags
	}
	return slices.DeleteFunc(slices.Clone(row.Tags), func(tag string) bool {
		return slices.ContainsFunc(row.AutoTags, func(auto string) bool { return strings.EqualFold(tag, auto) })
	})
}

// Existing rows may have a wrong automatic category. Only a fresh decision
// can resolve them. A stored bank default alone is not new evidence.
func (o Organizer) existing(ctx context.Context, tx *gorm.DB, rules []categorization.CompiledRule, row *model.Transaction, result *ApplyResult) (*model.RuleApplyChange, error) {
	next := *row
	d, _ := categorization.Match(rules, row)
	d.Hide, d.RenameMerchant = false, nil
	// Start from the owner's labels, then reapply today's automatic ones.
	next.Tags = personalTags(row)
	next.AutoTags = model.Tags{}
	manual := row.CategorizationMethod != nil && *row.CategorizationMethod == "manual"
	if manual {
		d.CategoryID, d.MarkReviewed = nil, false
	}
	d.SetActions(&next)
	if !manual {
		o.finish(&next, d.SetsCategory(), false)
	}
	category := next.CategoryID != nil && (row.CategoryID == nil || *row.CategoryID != *next.CategoryID)
	tagged := !slices.Equal(next.Tags, row.Tags)
	reviewed := next.ReviewedAt != nil && row.ReviewedAt == nil
	if !category && !reviewed && !tagged && (d.CategoryID == nil || d.SameAs(row)) {
		return nil, nil
	}
	var change *model.RuleApplyChange
	if !result.DryRun {
		before := model.ChangeFromTransaction(row)
		ok, err := repository.SaveOrganization(ctx, tx, &next, row.ReviewedAt)
		if err != nil || !ok {
			return nil, err
		}
		before.AppliedUpdatedAt = next.UpdatedAt
		change = &before
	}
	result.Updated++
	if category {
		result.Recategorized++
	}
	if tagged {
		result.Tagged++
	}
	if reviewed {
		result.MarkedReviewed++
	}
	return change, nil
}
