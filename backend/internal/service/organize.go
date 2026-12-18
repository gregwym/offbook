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

// Merchant choices never cross accounts, currencies, purposes or money directions.
type merchantKey struct {
	account, asset int64
	debit          bool
	name, purpose  string
}

func choiceKey(t *model.Transaction, detail string) merchantKey {
	return merchantKey{t.AccountID, t.AssetID, t.Amount.IsNegative(), categorization.NormalizeMerchantKey(t.MerchantName, t.DescriptionClean), detail}
}

type merchantChoice struct {
	category int64
	tags     model.Tags
	count    int
}

// Organizer is a read-only snapshot for one user's import or explicit run.
type Organizer struct {
	choices map[merchantKey]merchantChoice
	// manualEvidence keeps each valid manual choice's date and id so the
	// explicit organizer can require prior evidence for this exact key.
	manualEvidence map[merchantKey][]repeatHistoryEntry
}

func loadOrganizer(ctx context.Context, db *gorm.DB, uid int64, bankCache *bankCategoryCache) (Organizer, error) {
	o := Organizer{choices: map[merchantKey]merchantChoice{}, manualEvidence: map[merchantKey][]repeatHistoryEntry{}}
	rows, err := repository.ManualChoices(ctx, db, uid)
	if err != nil {
		return Organizer{}, err
	}
	var ids []int64
	for _, t := range rows {
		if t.Source == "plaid" {
			ids = append(ids, t.ID)
		}
	}
	if bankCache == nil {
		bankCache = newBankCategoryCache(ctx, db, uid)
	}
	bank, err := bankCache.load(ids)
	if err != nil {
		return Organizer{}, err
	}
	for i := range rows {
		t := &rows[i]
		key := choiceKey(t, bank[t.ID].Detailed)
		if key.name == "" {
			continue
		}
		t.Tags = personalTags(t)
		o.manualEvidence[key] = append(o.manualEvidence[key], repeatHistoryEntry{
			id:       t.ID,
			date:     t.TransactionDate.Format("2006-01-02"),
			category: *t.CategoryID,
		})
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
	return o, nil
}

// A failed optional lookup must not abort the enclosing import transaction.
func ImportOrganizer(ctx context.Context, db *gorm.DB, uid int64) Organizer {
	if db == nil {
		return Organizer{}
	}
	var o Organizer
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		o, err = loadOrganizer(ctx, tx, uid, nil)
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
	o.finish(t, ruled, false, "")
}

func trusted(level string) bool { return level == "HIGH" || level == "VERY_HIGH" }

func bankTransfer(primary, detail string) bool {
	return strings.HasPrefix(primary, "TRANSFER_") || strings.HasPrefix(detail, "TRANSFER_") || detail == "LOAN_PAYMENTS_CREDIT_CARD_PAYMENT" || detail == "LOAN_PAYMENTS_OTHER_PAYMENT"
}

func (o Organizer) FinishBankImport(t *model.Transaction, primary, detail, confidence string) {
	ruled := t.CategorizationMethod != nil && *t.CategorizationMethod == categorization.MethodRule
	if !ruled && bankTransfer(primary, detail) {
		if t.CategoryID != nil && trusted(confidence) {
			categorization.Decision{MarkReviewed: true}.SetActions(t)
		}
		return
	}
	o.finish(t, ruled, trusted(confidence), detail)
}

func (o Organizer) finish(t *model.Transaction, ruled, fresh bool, detail string) {
	key := choiceKey(t, detail)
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
	case fresh && t.CategoryID != nil:
		d.MarkReviewed = true
	}
	d.SetActions(t)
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
func (o Organizer) local(rules []categorization.CompiledRule, row *model.Transaction, detail string) (model.Transaction, bool) {
	next := *row
	d, _ := categorization.Match(rules, row)
	d.Hide, d.RenameMerchant = false, nil
	// Start from the owner's labels, then reapply today's automatic ones.
	next.Tags = personalTags(row)
	next.AutoTags = model.Tags{}
	manual := manualCategory(row)
	if manual {
		d.CategoryID, d.MarkReviewed = nil, false
	}
	d.SetActions(&next)
	if !manual {
		o.finish(&next, d.SetsCategory(), false, detail)
	}
	return next, d.SetsCategory() && !d.SameAs(row)
}

func manualCategory(row *model.Transaction) bool {
	return row.CategorizationMethod != nil && *row.CategorizationMethod == "manual" || row.CategoryID != nil && row.CategorizationMethod == nil
}
