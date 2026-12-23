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

// Filer files a transaction the way its owner would. Bank sync, statement
// import, entry by hand and Organize all ask it, so they agree. It is a
// snapshot of one owner's rules, earlier choices and categories.
type Filer struct {
	rules      []categorization.CompiledRule
	choices    map[merchantKey]merchantChoice
	mapped     map[string]int64
	categories map[int64]model.Category
	slugs      map[string]int64
}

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
	// category is 0 when the owner filed this merchant in different ways.
	category int64
	tags     model.Tags
	count    int
}

// How an entry got its category, as stored in categorization_method.
const (
	MethodHistory = "history"
	MethodBank    = "plaid_default"
)

// LoadFiler reads what the owner decided so far.
func LoadFiler(ctx context.Context, db *gorm.DB, uid int64) (*Filer, error) {
	f := &Filer{choices: map[merchantKey]merchantChoice{}, mapped: map[string]int64{}, categories: map[int64]model.Category{}, slugs: map[string]int64{}}
	rules, err := repository.NewCategorizationRuleRepository(db).List(ctx, uid)
	if err != nil {
		return nil, err
	}
	f.rules = categorization.Compile(rules)
	categories, err := repository.NewCategoryRepository(db).List(ctx, uid)
	if err != nil {
		return nil, err
	}
	for _, c := range categories {
		if !c.IsReconciliationCategory() {
			f.categories[c.ID], f.slugs[c.Slug] = c, c.ID
		}
	}
	mappings, err := repository.PlaidCategories(ctx, db)
	if err != nil {
		return nil, err
	}
	for _, m := range mappings {
		f.mapped[m.PlaidPrimary+"|"+m.PlaidDetailed] = m.CategoryID
	}
	return f, f.loadChoices(ctx, db, uid)
}

func (f *Filer) loadChoices(ctx context.Context, db *gorm.DB, uid int64) error {
	rows, err := repository.ManualChoices(ctx, db, uid)
	if err != nil {
		return err
	}
	var ids []int64
	for _, t := range rows {
		if t.Source == "plaid" {
			ids = append(ids, t.ID)
		}
	}
	bank, err := repository.BankCategories(ctx, db, uid, ids)
	if err != nil {
		return err
	}
	for i := range rows {
		t := &rows[i]
		key := choiceKey(t, bank[t.ID].Detailed)
		if key.name == "" {
			continue
		}
		tags := personalTags(t)
		c := f.choices[key]
		if c.count == 0 {
			c.category, c.tags = *t.CategoryID, tags
		} else {
			if c.category != *t.CategoryID {
				c.category = 0
			}
			c.tags = slices.DeleteFunc(slices.Clone(c.tags), func(tag string) bool {
				return !slices.ContainsFunc(tags, func(other string) bool { return strings.EqualFold(tag, other) })
			})
		}
		c.count++
		f.choices[key] = c
	}
	return nil
}

// Filing is where a transaction belongs and how sure that is.
type Filing struct {
	// Category is 0 when nothing says where it belongs.
	Category int64
	// Method is how the category was found; Rule names the rule that did.
	Method string
	Rule   int64
	Tags   model.Tags
	// Sure: this needs no review.
	Sure bool
	// Unsure: the evidence disagrees with itself, so the owner decides.
	// Category is at most a guess.
	Unsure bool
}

// Rule returns what the first matching rule of the owner does to t. The zero
// Decision means that none matches.
func (f *Filer) Rule(t *model.Transaction) categorization.Decision {
	d, _ := categorization.Match(f.rules, t)
	return d
}

// File applies the owner's rules to a new entry and files it.
func (f *Filer) File(t *model.Transaction, bank repository.BankCategory) Filing {
	t.FillDescriptionClean()
	rule := f.Rule(t)
	rule.SetActions(t)
	filing := f.Decide(t, bank, rule)
	filing.Settle(t)
	return filing
}

// Decide finds the category of t from what is known, strongest first: the
// owner's rule, a transfer the bank reports, what the owner chose for the
// same merchant before, and the bank's own category.
func (f *Filer) Decide(t *model.Transaction, bank repository.BankCategory, rule categorization.Decision) Filing {
	if rule.SetsCategory() {
		return Filing{Category: *rule.CategoryID, Method: categorization.MethodRule, Rule: rule.RuleID, Sure: true}
	}
	debit, investment := t.Amount.IsNegative(), bank.Product == "investment"
	mapped := f.mapped[bank.Primary+"|"+bank.Detailed]
	if investment {
		mapped = f.slugs[investmentCategory(bank.Subtype, debit)]
	}
	if _, ok := f.categories[mapped]; !ok || bank.Primary == "INCOME" && debit {
		mapped = 0
	}
	// What an institution files about its own investment account is a fact.
	trusted := investment || bank.Confidence == "HIGH" || bank.Confidence == "VERY_HIGH"
	kind, subtype := strings.EqualFold(bank.Kind, "transfer"), strings.EqualFold(bank.Subtype, "transfer")
	// Brokers also file rewards and cash dividends under a bare "transfer",
	// so its name has to say what it was.
	bare := investment && kind && subtype && t.TransferPairID == nil
	if f.uncounted(mapped) || kind || subtype || bankTransfer(bank) {
		if !f.uncounted(mapped) {
			mapped = f.slugs[model.TransferCategorySlug]
		}
		if !bare && mapped != 0 {
			return Filing{Category: mapped, Method: MethodBank, Sure: trusted}
		}
	}
	chosen := merchantChoice{}
	if key := choiceKey(t, bank.Detailed); key.name != "" {
		chosen = f.choices[key]
	}
	if _, ok := f.categories[chosen.category]; ok {
		filing := Filing{Category: chosen.category, Method: MethodHistory, Sure: true}
		// One purchase can carry a one-off label. Only propagate repeated agreement.
		if chosen.count > 1 {
			filing.Tags = chosen.tags
		}
		return filing
	}
	filing := Filing{Unsure: bare || chosen.count > 0}
	if mapped != 0 {
		filing.Category, filing.Method, filing.Sure = mapped, MethodBank, trusted && !filing.Unsure
	}
	return filing
}

// Settle writes the filing on t.
func (g Filing) Settle(t *model.Transaction) {
	if g.Category == 0 {
		return
	}
	t.CategoryID, t.CategorizationMethod, t.CategorizationRuleID = new(g.Category), new(g.Method), nil
	if g.Rule != 0 {
		t.CategorizationRuleID = new(g.Rule)
	}
	categorization.Decision{MarkReviewed: g.Sure, AddTags: g.Tags}.SetActions(t)
}

func (f *Filer) uncounted(id int64) bool {
	c, ok := f.categories[id]
	if !ok {
		return false
	}
	var parent model.Category
	if c.ParentID != nil {
		parent = f.categories[*c.ParentID]
	}
	return model.IsUncountedCategory(&c, &parent)
}

// bankTransfer reports whether the bank files a transaction as money moved
// between accounts or a card repayment.
func bankTransfer(b repository.BankCategory) bool {
	return strings.HasPrefix(b.Primary, "TRANSFER_") || strings.HasPrefix(b.Detailed, "TRANSFER_") || b.Detailed == "LOAN_PAYMENTS_CREDIT_CARD_PAYMENT" || b.Detailed == "LOAN_PAYMENTS_OTHER_PAYMENT"
}

// investmentCategory reads the kind an institution gives investment activity
// other than a trade, in Plaid's words. Money moving in or out of the account
// is a transfer. Income only counts when it arrives.
func investmentCategory(subtype string, debit bool) string {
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
