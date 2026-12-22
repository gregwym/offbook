package organize

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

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

func (c categories) isTransfer(id int64) bool {
	v := c.byID[id]
	return v.Slug == model.TransferCategorySlug || c.byID[value(v.ParentID)].Slug == model.TransferCategorySlug
}

func (c categories) canParent(id int64) bool {
	v, ok := c.byID[id]
	return ok && v.ParentID == nil && v.Slug != model.TransferCategorySlug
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
func (r *row) trade() bool      { return r.Kind == model.KindTradeLeg }

// item is what the owner sees as one transaction: a cash flow, or a trade
// with both of its legs. The first row speaks for it.
type item []row

// group is every item that asks the same question about the same current
// category.
type group struct {
	question string
	merchant string
	items    []item
	from     int64
	markOnly bool
	// local is what the ledger itself decides, before asking the model.
	local suggestion
	// ask sends the question to the model.
	ask bool
	// unsure keeps an answer from starting selected.
	unsure    bool
	suggested suggestion
}

func (g *group) first() *row { return &g.items[0][0] }

type book struct {
	uid    int64
	target *service.ResolvedProvider
	run    *model.ClassificationRun
	auto   bool

	cats    categories
	options []categorization.CategoryOption
	mapped  map[string]int64
	rules   []categorization.CompiledRule
	choices service.Organizer
	splits  map[int64]bool
	answers map[string]model.ClassificationAnswer
	groups  []*group
	inbox   int
}

// load reads the ledger and groups it into questions. rows narrows it to new
// transactions for an automatic run; nil loads everything the owner can
// decide.
func (s *Service) load(ctx context.Context, uid int64, run *model.ClassificationRun, rows []model.Transaction) (*book, error) {
	b := &book{uid: uid, run: run, auto: rows != nil, mapped: map[string]int64{}}
	var err error
	if b.target, err = s.target(ctx); err != nil {
		return nil, err
	}
	var since *time.Time
	if run != nil {
		since = run.Since
	}
	if rows == nil {
		if rows, err = s.runs.Rows(ctx, uid, since); err != nil {
			return nil, err
		}
	}
	if b.answers, err = s.runs.Answers(ctx, uid, since); err != nil {
		return nil, err
	}
	cats, err := repository.NewCategoryRepository(s.db).List(ctx, uid)
	if err != nil {
		return nil, err
	}
	b.cats = newCategories(cats)
	mappings, err := repository.NewPlaidCategoryMapRepository(s.db).LoadAll(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range mappings {
		b.mapped[m.PlaidPrimary+"|"+m.PlaidDetailed] = m.CategoryID
	}
	stored, err := repository.NewCategorizationRuleRepository(s.db).List(ctx, uid)
	if err != nil {
		return nil, err
	}
	b.rules = categorization.Compile(stored)
	if b.choices, err = service.LoadOrganizer(ctx, s.db, uid); err != nil {
		return nil, err
	}
	if b.splits, err = repository.SplitTransactionIDs(ctx, s.db, uid); err != nil {
		return nil, err
	}
	items, err := s.items(ctx, uid, rows)
	if err != nil {
		return nil, err
	}
	counts := map[int64]int{}
	byKey := map[string]*group{}
	for _, it := range items {
		first := &it[0]
		if first.Kind == model.KindFlow && first.ReviewedAt == nil {
			b.inbox++
		}
		// Reviewed rows without a category only come back when they are
		// investment activity, which imports mark reviewed on their own.
		if since == nil && !first.investment() && first.ReviewedAt != nil {
			continue
		}
		if first.trade() && !first.investment() {
			continue
		}
		counts[value(first.CategoryID)]++
		g := b.decide(first)
		key := digest(g.question, g.from, g.markOnly, g.local.source, g.local.category, g.ask, g.unsure)
		if prior := byKey[key]; prior != nil {
			prior.items = append(prior.items, it)
			continue
		}
		g.items = []item{it}
		byKey[key] = g
		b.groups = append(b.groups, g)
	}
	for _, c := range b.cats.order {
		if !b.cats.isTransfer(c.ID) {
			b.options = append(b.options, categorization.CategoryOption{
				ID: c.ID, Slug: c.Slug, Name: c.Name, Parent: b.cats.byID[value(c.ParentID)].Slug, Count: counts[c.ID],
			})
		}
	}
	b.suggest(s.Threshold)
	return b, nil
}

// items attaches bank evidence and currency, and joins the legs of a trade.
func (s *Service) items(ctx context.Context, uid int64, rows []model.Transaction) ([]item, error) {
	var ids []int64
	for i := range rows {
		if rows[i].Source == "plaid" {
			ids = append(ids, rows[i].ID)
		}
	}
	bank, err := repository.BankCategories(ctx, s.db, uid, ids)
	if err != nil {
		return nil, err
	}
	assets := repository.NewAssetRepository(s.db)
	symbols := map[int64]string{}
	trades := map[int64]int{}
	var out []item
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
		r := row{Transaction: t, bank: bank[t.ID], symbol: symbol}
		if r.trade() && t.TransferPairID != nil {
			pair := min(t.ID, *t.TransferPairID)
			if at, ok := trades[pair]; ok {
				out[at] = append(out[at], r)
				continue
			}
			trades[pair] = len(out)
		}
		out = append(out, item{r})
	}
	// The cash side of a trade carries its amount and direction.
	for _, it := range out {
		slices.SortStableFunc(it, func(a, b row) int {
			return cmp.Compare(boolInt(a.bank.SecurityMovement), boolInt(b.bank.SecurityMovement))
		})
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
// answer serves every repeat.
func (b *book) question(r *row, merchant string) string {
	var destination []any
	if b.target != nil {
		destination = []any{b.target.ConnectionID, b.target.Provider, b.target.Endpoint, b.target.Model, b.target.Effort}
	}
	prompt := ""
	if b.run != nil {
		prompt = b.run.Prompt
	}
	return digest(destination, prompt, r.AccountID, r.AssetID, r.trade(), r.Amount.IsNegative(), words(merchant), words(transactionName(&r.Transaction)),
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
