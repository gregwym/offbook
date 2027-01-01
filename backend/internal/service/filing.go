package service

import (
	"context"
	"regexp"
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
	stocks     map[int64]bool
}

// Merchant choices never cross currencies, purposes or money directions. What
// the owner chose in the same account comes first; account 0 holds what they
// chose in all accounts that are shown.
type merchantKey struct {
	account, asset int64
	debit          bool
	name, purpose  string
}

func choiceKey(t *model.Transaction, bank repository.BankCategory) merchantKey {
	key := merchantKey{t.AccountID, t.AssetID, t.Amount.IsNegative(), categorization.NormalizeMerchantKey(t.MerchantName, t.DescriptionClean), bank.Detailed}
	if bank.Product == "investment" && bank.Kind != "" {
		key.purpose = strings.ToLower(bank.Kind + "|" + bank.Subtype)
	}
	if value(t.MerchantName) != "" && bankTransfer(bank) {
		// The merchant of a payment app is the app. Who was paid and what for
		// is in the rest of the name.
		key.name += "|" + categorization.Words(value(t.DescriptionClean))
	}
	return key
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
	MethodBank    = model.CategorizationBank
	// MethodGuess is the bank's category when it was not sure.
	MethodGuess = model.CategorizationGuess
)

// LoadFiler reads what the owner decided so far. It learns from the choices in
// the given accounts.
func LoadFiler(ctx context.Context, db *gorm.DB, uid int64, accounts repository.AccountSet) (*Filer, error) {
	f := &Filer{choices: map[merchantKey]merchantChoice{}, mapped: map[string]int64{}, categories: map[int64]model.Category{}, slugs: map[string]int64{}, stocks: map[int64]bool{}}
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
	var stocks []int64
	if err := db.WithContext(ctx).Model(&model.Asset{}).Where("kind = ?", model.AssetKindEquity).Pluck("id", &stocks).Error; err != nil {
		return nil, err
	}
	for _, id := range stocks {
		f.AddStock(id)
	}
	return f, f.loadChoices(ctx, db, uid, accounts)
}

// AddStock names an asset that became known after the filer was loaded.
func (f *Filer) AddStock(id int64) { f.stocks[id] = true }

func (f *Filer) loadChoices(ctx context.Context, db *gorm.DB, uid int64, accounts repository.AccountSet) error {
	rows, err := repository.ManualChoices(ctx, db, accounts)
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(rows))
	for _, t := range rows {
		ids = append(ids, t.ID)
	}
	bank, err := repository.BankCategories(ctx, db, uid, ids)
	if err != nil {
		return err
	}
	var hidden []int64
	if accounts.MayHide() {
		if hidden, err = repository.NewClassificationRepository(db).HiddenAccountsOf(ctx, uid); err != nil {
			return err
		}
	}
	for i := range rows {
		t := &rows[i]
		key := choiceKey(t, bank[t.ID])
		if key.name == "" {
			continue
		}
		f.choices[key] = f.choices[key].and(t)
		if !slices.Contains(hidden, t.AccountID) {
			key.account = 0
			f.choices[key] = f.choices[key].and(t)
		}
	}
	return nil
}

func (c merchantChoice) and(t *model.Transaction) merchantChoice {
	tags := personalTags(t)
	if c.count == 0 {
		return merchantChoice{category: *t.CategoryID, tags: tags, count: 1}
	}
	if c.category != *t.CategoryID {
		c.category = 0
	}
	c.tags = slices.DeleteFunc(slices.Clone(c.tags), func(tag string) bool {
		return !slices.ContainsFunc(tags, func(other string) bool { return strings.EqualFold(tag, other) })
	})
	c.count++
	return c
}

// chosen is what the owner chose for the merchant of t before. In an account
// that is new to the merchant, only a choice they made the same way everywhere
// counts.
func (f *Filer) chosen(t *model.Transaction, bank repository.BankCategory) merchantChoice {
	key := choiceKey(t, bank)
	if key.name == "" {
		return merchantChoice{}
	}
	if c := f.choices[key]; c.count > 0 {
		return c
	}
	key.account = 0
	if c := f.choices[key]; c.category != 0 {
		return c
	}
	return merchantChoice{}
}

// Filing is where a transaction belongs and how sure that is.
type Filing struct {
	// Category is 0 when nothing says where it belongs.
	Category int64
	// Method is how the category was found; Rule names the rule that did.
	Method string
	Rule   int64
	Tags   model.Tags
	// Sure: nobody has to look at it.
	Sure bool
	// Unsure: the evidence disagrees with itself, so the owner decides.
	// Category is at most a guess.
	Unsure bool
	// Vague: the bank leaves open what the money was for, so a model looks at
	// it as well.
	Vague bool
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
// owner's rule, what the owner chose for the same merchant before, the bank's
// own category, and what the asset says.
func (f *Filer) Decide(t *model.Transaction, bank repository.BankCategory, rule categorization.Decision) Filing {
	if rule.SetsCategory() {
		return Filing{Category: *rule.CategoryID, Method: categorization.MethodRule, Rule: rule.RuleID, Sure: true}
	}
	debit, investment := t.Amount.IsNegative(), bank.Product == "investment"
	chosen := f.chosen(t, bank)
	if chosen.count == 0 && investment && !f.uncounted(f.slugs[investmentCategory(t, bank)]) {
		// The ledger does not keep what a file called an entry. A choice made for
		// one still counts, except for money that the file says was moved.
		chosen = f.chosen(t, repository.BankCategory{})
	}
	if _, ok := f.categories[chosen.category]; ok {
		filing := Filing{Category: chosen.category, Method: MethodHistory, Sure: true}
		// One purchase can carry a one-off label. Only propagate repeated agreement.
		if chosen.count > 1 {
			filing.Tags = chosen.tags
		}
		return filing
	}
	conflict := chosen.count > 0
	cardReward := !investment && !debit && t.TransferPairID == nil && bank.Primary != "LOAN_PAYMENTS" &&
		namesCardReward(value(t.MerchantName)+" "+value(t.Description))
	mapped := f.mapped[bank.Primary+"|"+bank.Detailed]
	if investment {
		mapped = f.slugs[investmentCategory(t, bank)]
	} else if cardReward {
		mapped = f.slugs[model.RewardsCategorySlug]
	} else if !f.uncounted(mapped) && bankTransfer(bank) {
		mapped = f.slugs[model.TransferCategorySlug]
	}
	if _, ok := f.categories[mapped]; !ok || bank.Primary == "INCOME" && debit {
		mapped = 0
	}
	// What an institution files about its own investment account is a fact, and
	// so is a card reward it names.
	trusted := investment || cardReward || bank.Confidence == "HIGH" || bank.Confidence == "VERY_HIGH"
	filing := Filing{}
	if mapped != 0 {
		filing = bankFiling(mapped, trusted && !conflict)
	}
	filing.Unsure, filing.Vague = conflict, !investment && !cardReward && vague(bank)
	if filing.Category == 0 && !conflict && t.Kind == model.KindFlow && f.stocks[t.AssetID] {
		return bankFiling(f.slugs[shareCategory(t)], true)
	}
	return filing
}

// shareCategory files stock that came or went without cash. Released, withheld
// or moved shares are neither income nor spending, whether a statement or an
// institution reports them.
func shareCategory(t *model.Transaction) string {
	if !t.Amount.IsNegative() {
		if named := incomeNamed(value(t.MerchantName) + " " + value(t.Description)); named != "" {
			return named
		}
	}
	return model.TransferCategorySlug
}

// Unaided is how t would be filed if the owner had never chosen anything for
// its merchant, as when the bank files the merchant under another kind.
func (f *Filer) Unaided(t *model.Transaction, bank repository.BankCategory) Filing {
	fresh := *f
	fresh.choices = nil
	return fresh.Decide(t, bank, categorization.Decision{})
}

func bankFiling(category int64, sure bool) Filing {
	if sure {
		return Filing{Category: category, Method: MethodBank, Sure: true}
	}
	return Filing{Category: category, Method: MethodGuess}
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
	categorization.Decision{AddTags: g.Tags}.SetActions(t)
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

// vague reports whether the bank's category leaves open what the money was for.
// Banks file payments to people, rewards and cash as transfers, and a store
// that sells everything as merchandise. A card repayment is what it says.
func vague(b repository.BankCategory) bool {
	return bankTransfer(b) && b.Detailed != "LOAN_PAYMENTS_CREDIT_CARD_PAYMENT" ||
		b.Primary == "GENERAL_MERCHANDISE" || strings.Contains(b.Detailed, "_OTHER_")
}

// splitCategory is what an institution says of units that a stock split adds or
// a reverse split takes away. A file that says the same is filed the same way.
var splitCategory = repository.BankCategory{Product: "investment", Kind: "transfer", Subtype: "split"}

// movedCategory is money that a file says went in or out of an investment
// account. The preview showed that kind and the owner could change it, so the
// name does not decide again, as it does for a deposit that Plaid reports.
var movedCategory = repository.BankCategory{Product: "investment", Kind: "cash", Subtype: "contribution"}

// investmentCategory reads the kind an institution gives investment activity
// other than a trade, in Plaid's words. Income only counts when it arrives.
// Institutions also report dividends, interest and rewards as a deposit or a
// bare transfer. Then the name decides, and the answer is "" when it does not
// tell.
func investmentCategory(t *model.Transaction, bank repository.BankCategory) string {
	kind, subtype, arrives := strings.ToLower(bank.Kind), strings.ToLower(bank.Subtype), !t.Amount.IsNegative()
	switch subtype {
	case "dividend", "qualified dividend", "non-qualified dividend", "long-term capital gain", "short-term capital gain", "unqualified gain":
		if arrives {
			return model.DividendsCategorySlug
		}
		return ""
	case "interest":
		if arrives {
			return model.InterestCategorySlug
		}
		return ""
	case "reward":
		if arrives {
			return model.RewardsCategorySlug
		}
		return ""
	case "fee", "account fee", "legal fee", "management fee", "margin expense", "transfer fee", "trust fee", "fund fee", "miscellaneous fee":
		return "fees-and-charges"
	}
	if kind == splitCategory.Kind && subtype == splitCategory.Subtype {
		return model.StockSplitsCategorySlug
	}
	bare := kind == "transfer" && subtype == "transfer"
	switch {
	case kind != "transfer" && !slices.Contains([]string{"transfer", "deposit", "withdrawal", "contribution"}, subtype):
		return ""
	case t.TransferPairID == nil && arrives && (bare || subtype == "deposit"):
		return incomeNamed(value(t.MerchantName) + " " + value(t.Description))
	case t.TransferPairID == nil && bare:
		return ""
	}
	return model.TransferCategorySlug
}

// What statements call the money an account earned. "REC 12/10/26 PAY
// 12/12/26" are the record and payment days of a dividend. Migration 90 files
// older entries by the same words.
var (
	dividendWords = regexp.MustCompile(`(?i)\b(dividends?|div)\b|\brec [0-9/]+ pay [0-9/]+`)
	interestWords = regexp.MustCompile(`(?i)\binterest\b`)
	rewardWords   = regexp.MustCompile(`(?i)\b(rewards?|rebates?|cash ?back)\b`)
	// At a bank "reward" alone can be the name of an account or a shop, so only
	// whole phrases say that a card paid its reward. A repayment never is one,
	// whatever the card is called.
	cardRewardWords = regexp.MustCompile(`(?i)\bcash ?back (rewards?|bonus|credit|redemption)\b|\b(cash|rewards?) redemption\b|\brewards? credit\b|` +
		`\b(points?|miles|rewards?|cash ?back)\b.{0,20}\bred(eem(ed|ing)?|emption)\b|\bred(eem(ed|ing)?|emption)\b.{0,20}\b(points?|miles|rewards?|cash ?back)\b`)
	creditCardWords = regexp.MustCompile(`(?i)\bcredit card\b`)
)

// namesCardReward reports whether a name says that a card paid its reward. The
// credit in "REWARDS CREDIT CARD PAYMENT" belongs to the card, not the reward.
func namesCardReward(name string) bool {
	return cardRewardWords.MatchString(creditCardWords.ReplaceAllString(name, "card"))
}

func incomeNamed(name string) string {
	switch {
	case dividendWords.MatchString(name):
		return model.DividendsCategorySlug
	case interestWords.MatchString(name):
		return model.InterestCategorySlug
	case rewardWords.MatchString(name):
		return model.RewardsCategorySlug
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
