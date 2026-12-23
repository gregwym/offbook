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

// Organizer is a read-only snapshot of one user's own category choices.
type Organizer struct {
	choices map[merchantKey]merchantChoice
}

// LoadOrganizer reads the choices the owner made by hand.
func LoadOrganizer(ctx context.Context, db *gorm.DB, uid int64) (Organizer, error) {
	o := Organizer{choices: map[merchantKey]merchantChoice{}}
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
	bank, err := repository.BankCategories(ctx, db, uid, ids)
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

// Choice returns the category the owner keeps choosing for transactions like
// t with this bank detail, and how often they chose. The category is 0 when
// their choices differ.
func (o Organizer) Choice(t *model.Transaction, detail string) (category int64, count int) {
	key := choiceKey(t, detail)
	if key.name == "" {
		return 0, 0
	}
	c := o.choices[key]
	return c.category, c.count
}

// A failed optional lookup must not abort the enclosing import transaction.
func ImportOrganizer(ctx context.Context, db *gorm.DB, uid int64) Organizer {
	if db == nil {
		return Organizer{}
	}
	var o Organizer
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		o, err = LoadOrganizer(ctx, tx, uid)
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

// TrustedBank reports whether the bank is sure about its own category.
func TrustedBank(level string) bool { return level == "HIGH" || level == "VERY_HIGH" }

// BankTransfer reports whether the bank files a transaction as money moved
// between accounts or a card repayment.
func BankTransfer(primary, detail string) bool {
	return strings.HasPrefix(primary, "TRANSFER_") || strings.HasPrefix(detail, "TRANSFER_") || detail == "LOAN_PAYMENTS_CREDIT_CARD_PAYMENT" || detail == "LOAN_PAYMENTS_OTHER_PAYMENT"
}

// InvestmentCategory reads the kind an institution gives investment activity
// other than a trade, in Plaid's words. Money moving in or out of the account
// is a transfer. Income only counts when it arrives.
func InvestmentCategory(subtype string, debit bool) string {
	switch strings.ToLower(subtype) {
	case "deposit", "withdrawal", "contribution":
		return model.TransferCategorySlug
	case "dividend", "qualified dividend", "non-qualified dividend":
		if !debit {
			return model.DividendsCategorySlug
		}
	case "interest", "long-term capital gain", "short-term capital gain", "unqualified gain":
		if !debit {
			return model.IncomeCategorySlug
		}
	case "account fee", "legal fee", "management fee", "margin expense", "transfer fee", "trust fee", "fund fee", "miscellaneous fee":
		return "fees-and-charges"
	}
	return ""
}

func (o Organizer) FinishBankImport(t *model.Transaction, primary, detail, confidence string) {
	ruled := t.CategorizationMethod != nil && *t.CategorizationMethod == categorization.MethodRule
	if !ruled && BankTransfer(primary, detail) {
		if t.CategoryID != nil && TrustedBank(confidence) {
			categorization.Decision{MarkReviewed: true}.SetActions(t)
		}
		return
	}
	o.finish(t, ruled, TrustedBank(confidence), detail)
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

func personalTags(row *model.Transaction) model.Tags {
	if len(row.AutoTags) == 0 {
		return row.Tags
	}
	return slices.DeleteFunc(slices.Clone(row.Tags), func(tag string) bool {
		return slices.ContainsFunc(row.AutoTags, func(auto string) bool { return strings.EqualFold(tag, auto) })
	})
}

// OwnerCategorized reports whether the owner settled this row's category.
func OwnerCategorized(row *model.Transaction) bool {
	return row.CategorizationMethod != nil && *row.CategorizationMethod == "manual" || row.CategoryID != nil && row.CategorizationMethod == nil
}
