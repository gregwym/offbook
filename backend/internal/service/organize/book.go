package organize

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	csvmerchant "github.com/gregwym/offbook/backend/internal/merchant"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// categories is the live catalog without the reconciliation role, which is
// never a classification.
type categories struct {
	order  []model.Category
	byID   map[int64]model.Category
	bySlug map[string]int64
}

func newCategories(all []model.Category) categories {
	c := categories{byID: map[int64]model.Category{}, bySlug: map[string]int64{}}
	for _, v := range all {
		if v.IsReconciliationCategory() {
			continue
		}
		c.order = append(c.order, v)
		c.byID[v.ID] = v
		c.bySlug[v.Slug] = v.ID
	}
	return c
}

// uncounted reports whether a category is left out of income and spending:
// Transfer, or a trade.
func (c categories) uncounted(id int64) bool {
	v := c.byID[id]
	parent := c.byID[value(v.ParentID)]
	return model.IsUncountedCategory(&v, &parent)
}

func (c categories) canParent(id int64) bool {
	v, ok := c.byID[id]
	return ok && v.ParentID == nil
}

// nameKey compares category names. A trailing s does not make another
// category, so "Investment" and "Investments" are the same one.
func nameKey(name string) string {
	key := service.CategorySlug(name)
	if len(key) > 1 {
		key = strings.TrimSuffix(key, "s")
	}
	return key
}

// find returns the category with this name under parent (0 for top level).
func (c categories) find(name string, parent int64) int64 {
	key := nameKey(name)
	for _, v := range c.order {
		if value(v.ParentID) == parent && nameKey(v.Name) == key {
			return v.ID
		}
	}
	return 0
}

// row is a transaction with the bank's own description of it.
type row struct {
	model.Transaction
	bank   repository.BankCategory
	symbol string
}

func (r *row) investment() bool { return r.bank.Product == "investment" }

// group is every transaction that asks the same question about the same current
// category.
type group struct {
	question string
	// merchant is the ledger's own wording. Questions, rules and earlier
	// choices compare it. title is what the owner reads.
	merchant string
	title    string
	// subject tells which groups show the owner the same thing.
	subject string
	rows    []row
	from    int64
	// unsettled transactions wait for the owner whatever the suggestion is.
	unsettled bool
	// restored transactions came back after the owner deleted them.
	restored bool
	// local is what the ledger itself decides, before asking the model.
	local suggestion
	// ask sends the question to the model.
	ask bool
	// unsure keeps an answer from starting selected.
	unsure    bool
	suggested suggestion
}

func (g *group) first() *row { return &g.rows[0] }

type book struct {
	uid    int64
	target *service.ResolvedProvider
	run    *model.ClassificationRun
	auto   bool
	// hidden are the accounts that were hidden when it was read.
	hidden []int64
	// preferences are the owner's own classification rules.
	preferences string

	cats categories
	// catalog also has the reconciliation role, so that names are checked
	// against every category.
	catalog   service.CategoryCatalog
	options   []categorization.CategoryOption
	filer     *service.Filer
	answers   map[string]model.ClassificationAnswer
	groups    []*group
	unsettled int
}

// load reads the ledger and groups it into questions. added narrows it to
// the transactions an automatic run may settle since then; nil loads everything the owner can
// decide.
func (s *Service) load(ctx context.Context, uid int64, run *model.ClassificationRun, added *time.Time) (*book, error) {
	b := &book{uid: uid, run: run, auto: added != nil}
	var err error
	if b.hidden, err = s.runs.HiddenAccounts(ctx); err != nil {
		return nil, err
	}
	if b.target, err = s.target(ctx); err != nil {
		return nil, err
	}
	var since *time.Time
	if run != nil {
		since = run.Since
	}
	var rows []model.Transaction
	if added != nil {
		rows, err = s.runs.NewRows(ctx, uid, *added)
	} else {
		rows, err = s.runs.Rows(ctx, uid, since != nil)
	}
	if err != nil {
		return nil, err
	}
	if b.answers, err = s.runs.Answers(ctx, uid, since); err != nil {
		return nil, err
	}
	if b.preferences, err = s.preferences(ctx, uid); err != nil {
		return nil, err
	}
	cats, err := repository.NewCategoryRepository(s.db).List(ctx, uid)
	if err != nil {
		return nil, err
	}
	b.cats, b.catalog = newCategories(cats), service.NewCategoryCatalog(cats)
	if b.filer, err = service.LoadFiler(ctx, s.db, uid, repository.ShownAccounts(uid)); err != nil {
		return nil, err
	}
	described, err := s.describe(ctx, uid, rows)
	if err != nil {
		return nil, err
	}
	counts := map[int64]int{}
	byKey := map[string]*group{}
	for i := range described {
		r := &described[i]
		if r.Unsettled() {
			b.unsettled++
		}
		counts[value(r.CategoryID)]++
		g := b.decide(r)
		key := digest(g.question, g.subject, g.from, g.unsettled, g.restored, g.local.source, g.local.category, g.ask, g.unsure)
		if prior := byKey[key]; prior != nil {
			prior.rows = append(prior.rows, *r)
			prior.local.sure = prior.local.sure && g.local.sure
			continue
		}
		g.rows = []row{*r}
		byKey[key] = g
		b.groups = append(b.groups, g)
	}
	for _, c := range b.cats.order {
		// Trades and splits file themselves, so the model never needs their
		// categories.
		if c.Slug != model.InvestmentBuysCategorySlug && c.Slug != model.InvestmentSellsCategorySlug && c.Slug != model.StockSplitsCategorySlug {
			b.options = append(b.options, categorization.CategoryOption{
				ID: c.ID, Slug: c.Slug, Name: c.Name, Parent: b.cats.byID[value(c.ParentID)].Slug, Count: counts[c.ID],
			})
		}
	}
	b.suggest(s.Threshold)
	return b, nil
}

// describe attaches what the bank says, the readable name of imported rows and
// the currency.
func (s *Service) describe(ctx context.Context, uid int64, rows []model.Transaction) ([]row, error) {
	if err := repository.AttachCSVDisplayNames(ctx, s.db, uid, rows); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].ID)
	}
	bank, err := repository.BankCategories(ctx, s.db, uid, ids)
	if err != nil {
		return nil, err
	}
	assets := repository.NewAssetRepository(s.db)
	symbols := map[int64]string{}
	out := make([]row, 0, len(rows))
	for i := range rows {
		t := rows[i]
		symbol, ok := symbols[t.AssetID]
		if !ok {
			a, err := assets.GetByID(ctx, t.AssetID)
			if err != nil {
				return nil, err
			}
			symbol = a.Symbol
			symbols[t.AssetID] = symbol
		}
		out = append(out, row{Transaction: t, bank: bank[t.ID], symbol: symbol})
	}
	return out, nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// question identifies what the model would be asked, wherever and whenever
// it is asked: the same words from the same account in the same direction.
// Amounts, dates and references that differ per transaction stay out, so one
// answer serves every repeat. Other preferences make it another question.
func (b *book) question(r *row, merchant string) string {
	var destination []any
	if b.target != nil {
		destination = []any{b.target.ConnectionID, b.target.Provider, b.target.Endpoint, b.target.Model, b.target.Effort}
	}
	return digest(destination, b.preferences, r.AccountID, r.AssetID, r.Amount.IsNegative(), words(merchant), words(transactionName(&r.Transaction)),
		r.bank.Product, r.bank.Primary, r.bank.Detailed, r.bank.Kind, r.bank.Subtype)
}

// words normalizes a name for comparison and drops the parts with digits:
// store numbers, order references, share counts and prices.
func words(s string) string {
	parts := strings.FieldsFunc(strings.ToUpper(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	kept := slices.DeleteFunc(slices.Clone(parts), func(w string) bool { return strings.ContainsFunc(w, unicode.IsDigit) })
	if len(kept) == 0 {
		kept = parts
	}
	return strings.Join(kept, " ")
}

// title is the name the Transactions page leads with.
func title(t *model.Transaction) string {
	if name := squash(value(t.CSVDisplayName)); name != "" && !hasMerchant(t) {
		return name
	}
	return merchantName(t)
}

// hasMerchant reports whether the bank, a rule or the owner named the merchant.
func hasMerchant(t *model.Transaction) bool { return squash(value(t.MerchantName)) != "" }

// subject identifies who and what a transaction is about for the owner: one
// payee, purpose, currency and direction. It only joins what Organize shows.
// Questions, rules and earlier choices never read it.
func subject(r *row) string {
	t := &r.Transaction
	name, purpose := title(t), ""
	if t.CSVDisplayName != nil && !hasMerchant(t) {
		name, purpose = csvmerchant.CSVSubject(value(t.Description), name)
	}
	return digest(words(name), purpose, r.symbol, t.Amount.IsNegative())
}

func merchantName(t *model.Transaction) string {
	for _, p := range []*string{t.MerchantName, t.DescriptionClean, t.Description} {
		if s := squash(value(p)); s != "" {
			return s
		}
	}
	return fmt.Sprintf("Unidentified #%d", t.ID)
}

var private = []*regexp.Regexp{
	regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`),
	regexp.MustCompile(`(?i)https?://\S+`),
	regexp.MustCompile(`(?i)\b(account|acct|card|iban|routing|ssn|phone|tel|email)\b\s*[:#=]\s*[A-Za-z0-9@._+\-]{3,}`),
	regexp.MustCompile(`\+?\d[\d\s().\-]{7,}\d`),
	regexp.MustCompile(`\b\d{7,}\b`),
}

// sanitize keeps a short, useful name and drops contact details and long
// account-like numbers. Everything sent to the model passes through it.
func sanitize(s string) string {
	for _, re := range private {
		s = re.ReplaceAllString(s, " ")
	}
	r := []rune(squash(s))
	return strings.TrimSpace(string(r[:min(len(r), 80)]))
}

func transactionName(t *model.Transaction) string {
	for _, p := range []*string{t.DescriptionClean, t.Description} {
		if s := sanitize(value(p)); s != "" {
			return s
		}
	}
	return ""
}
