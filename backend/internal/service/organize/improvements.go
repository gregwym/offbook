package organize

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// What an improvement changes.
const (
	renameCategory = "rename"
	moveCategory   = "move"
	mergeCategory  = "merge"
	removeCategory = "remove"
	fileMerchant   = "file"
	addRule        = "rule"
	mergeTag       = "merge_tag"
	removeTag      = "remove_tag"
)

const (
	// reviewEvery is how often Offbook looks for improvements.
	reviewEvery = 7 * 24 * time.Hour
	// maxOffered is how many suggestions wait at a time, apart from those of
	// an analysis the owner started.
	maxOffered = 5
)

var (
	// ErrSuggestionGone means that a suggestion is no longer true.
	ErrSuggestionGone = errors.New("this suggestion no longer applies")
	// ErrSuggestionChanged means that it would not do what the owner saw.
	ErrSuggestionChanged = errors.New("this suggestion changed since it was shown")
)

// Improvement is one change to the categories, tags or rules that the ledger
// gives a reason for (ADR 0054). It is worked out from the ledger every time,
// so it is gone once it is done or no longer true.
type Improvement struct {
	// Key names the same suggestion from one look to the next.
	Key string `json:"key"`
	// Version stands for everything it says. Only what the owner saw is
	// applied.
	Version string `json:"version"`
	// Kind is rename, move, merge or remove for a category, file or rule for a
	// merchant, merge_tag or remove_tag for a tag.
	Kind string `json:"kind"`
	// Subject is what changes and Target what it becomes or goes to.
	Subject string `json:"subject"`
	Target  string `json:"target,omitempty"`
	Reason  string `json:"reason"`
	// Count is how many transactions change.
	Count int `json:"count"`
	// Impact says what moves in the spending report. Without it the report
	// stays as it is.
	Impact      []Impact     `json:"impact,omitempty"`
	BudgetMoves []BudgetMove `json:"budget_moves,omitempty"`
	// Rules and Budgets go along with a merged category, and Others are
	// transactions of other members in it.
	Rules   int64 `json:"rules,omitempty"`
	Budgets int64 `json:"budgets,omitempty"`
	Others  int64 `json:"others,omitempty"`
	// Transactions are listed newest first.
	Transactions []Transaction `json:"transactions"`
	CategoryID   int64         `json:"category_id,omitempty"`
	TargetID     int64         `json:"target_id,omitempty"`

	// size is how much speaks for it.
	size int
	// asked marks a suggestion from an analysis the owner started.
	asked    bool
	merchant string
	ids      []int64
	pattern  string
	name     string
	parent   *int64
	from, to string
	// leaves are the categories that transactions leave.
	leaves []int64
}

// Impact is what moves between two categories.
type Impact struct {
	From   string  `json:"from"`
	To     string  `json:"to"`
	Count  int     `json:"count"`
	Totals []Total `json:"totals"`
}

type Total struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

// Improvements lists what waits for the owner. It neither writes nor asks the
// model.
func (s *Service) Improvements(ctx context.Context, uid int64) ([]Improvement, error) {
	run, err := s.runs.OwnerRun(ctx, uid)
	if err != nil {
		return nil, err
	}
	state, err := s.reviews.Get(ctx, uid)
	if err != nil {
		return nil, err
	}
	// Mostly there is nothing, and then the ledger need not be read.
	if len(state.Offered) == 0 && len(proposed(run)) == 0 {
		return nil, nil
	}
	b, err := s.load(ctx, uid, run, false)
	if err != nil {
		return nil, err
	}
	return s.improvements(ctx, b)
}

func (s *Service) improvements(ctx context.Context, b *book) ([]Improvement, error) {
	state, err := s.reviews.Get(ctx, b.uid)
	if err != nil {
		return nil, err
	}
	if len(state.Offered) == 0 && len(proposed(b.run)) == 0 {
		return nil, nil
	}
	all, err := s.found(ctx, b, state)
	if err != nil {
		return nil, err
	}
	out := b.compatible(slices.DeleteFunc(all, func(v Improvement) bool {
		return !v.asked && !slices.Contains(state.Offered, v.Key)
	}))
	for i := range out {
		out[i].Version = digest(out[i], out[i].ids, out[i].pattern)
	}
	return out, nil
}

// found works out every improvement the owner has not dismissed, the most
// worthwhile first.
func (s *Service) found(ctx context.Context, b *book, state model.SuggestionReview) ([]Improvement, error) {
	admin, err := repository.NewCategoryRepository(s.db).IsAdmin(ctx, b.uid)
	if err != nil {
		return nil, err
	}
	var out []Improvement
	// Everyone shares the categories, so only an administrator changes them.
	if admin {
		if out, err = s.categoryImprovements(ctx, b, state); err != nil {
			return nil, err
		}
	}
	tags, err := s.tagImprovements(ctx, b)
	if err != nil {
		return nil, err
	}
	merchants, err := s.merchantImprovements(ctx, b)
	if err != nil {
		return nil, err
	}
	out = append(append(out, tags...), merchants...)
	return slices.DeleteFunc(out, func(v Improvement) bool {
		then, dismissed := state.Dismissed[v.Key]
		// Much more speaks for it now than when it was dismissed.
		return dismissed && (v.size < 2*then || v.size < then+3)
	}), nil
}

// compatible leaves out what contradicts something earlier in the list or an
// open question in Organize. It comes back when the other one is settled.
func (b *book) compatible(list []Improvement) []Improvement {
	open, filling := map[string]bool{}, map[int64]bool{}
	for _, g := range b.groups {
		if g.open() {
			open[words(g.merchant)] = true
			filling[g.suggested.category] = true
		}
	}
	changing, going := map[int64]bool{}, map[int64]bool{}
	var out []Improvement
	for _, v := range list {
		switch v.Kind {
		case renameCategory, moveCategory, mergeCategory, removeCategory:
			ends := v.Kind == mergeCategory || v.Kind == removeCategory
			if changing[v.CategoryID] || v.TargetID != 0 && changing[v.TargetID] || ends && filling[v.CategoryID] {
				continue
			}
			changing[v.CategoryID], going[v.CategoryID] = true, ends
			if v.TargetID != 0 {
				changing[v.TargetID] = true
			}
		case fileMerchant, addRule:
			if open[v.merchant] || going[v.TargetID] || slices.ContainsFunc(v.leaves, func(id int64) bool { return going[id] }) {
				continue
			}
		}
		out = append(out, v)
	}
	return out
}

// Dismiss keeps a suggestion away until much more speaks for it.
func (s *Service) Dismiss(ctx context.Context, uid int64, key string) error {
	list, err := s.Improvements(ctx, uid)
	if err != nil {
		return err
	}
	for _, v := range list {
		if v.Key == key {
			return s.reviews.Dismiss(ctx, uid, key, v.size)
		}
	}
	return nil
}

// Review looks for improvements for everyone whose last look was a week ago.
// The time of the look is stored, so a restart does not bring it forward.
func (s *Service) Review(ctx context.Context) (int, error) {
	// The daily job comes by a little earlier or later each time.
	due, err := s.reviews.Due(ctx, s.now().Add(time.Hour-reviewEvery))
	if err != nil {
		return 0, err
	}
	var failed []error
	for _, uid := range due {
		if err := s.reviewFor(ctx, uid); err != nil {
			failed = append(failed, err)
		}
	}
	return len(due) - len(failed), errors.Join(failed...)
}

func (s *Service) reviewFor(ctx context.Context, uid int64) error {
	run, err := s.runs.OwnerRun(ctx, uid)
	if err != nil {
		return err
	}
	state, err := s.reviews.Get(ctx, uid)
	if err != nil {
		return err
	}
	b, err := s.load(ctx, uid, run, false)
	if err != nil {
		return err
	}
	if err := s.askOverlaps(ctx, b, &state); errors.Is(err, errHiddenChanged) {
		return s.reviewFor(ctx, uid)
	} else if err != nil {
		// What the ledger itself shows does not need the model.
		log.Printf("[job] improvements: overlapping categories: %v", err)
	}
	all, err := s.found(ctx, b, state)
	if err != nil {
		return err
	}
	// What waits already stays, so the list does not grow from week to week.
	waits := func(v Improvement) int { return 1 - boolInt(slices.Contains(state.Offered, v.Key)) }
	all = slices.DeleteFunc(b.compatible(all), func(v Improvement) bool { return v.asked })
	slices.SortStableFunc(all, func(x, y Improvement) int { return cmp.Compare(waits(x), waits(y)) })
	state.Offered = []string{}
	for _, v := range all[:min(len(all), maxOffered)] {
		state.Offered = append(state.Offered, v.Key)
	}
	state.CheckedAt = new(s.now().UTC())
	return s.reviews.SaveReview(ctx, state)
}

// askOverlaps asks the model which categories mean the same. Only names can
// tell, so the same list is asked about once for the accounts shown.
func (s *Service) askOverlaps(ctx context.Context, b *book, state *model.SuggestionReview) error {
	if state.Overlaps == nil {
		state.Overlaps = json.RawMessage("[]")
	}
	admin, err := repository.NewCategoryRepository(s.db).IsAdmin(ctx, b.uid)
	if err != nil || !admin || b.target == nil || s.DailyCalls <= 0 {
		return err
	}
	var names []string
	for _, c := range b.cats.order {
		names = append(names, strconv.FormatInt(c.ID, 10), b.catalog.Path(c))
	}
	hidden, err := s.runs.HiddenAccountsOf(ctx, b.uid)
	if err != nil {
		return err
	}
	for _, id := range hidden {
		names = append(names, "without", strconv.FormatInt(id, 10))
	}
	catalog := digest(names)
	if catalog == state.Catalog {
		return nil
	}
	raw, err := s.reviewCategories(ctx, b)
	if err != nil || raw == nil {
		return err
	}
	state.Overlaps, state.Catalog = raw, catalog
	return nil
}

// proposed is what the model suggested for the category list in the owner's
// analysis.
func proposed(run *model.ClassificationRun) []proposal {
	if run == nil || run.Suggestions == nil {
		return nil
	}
	return read(json.RawMessage(*run.Suggestions))
}

// proposal is a saved suggestion of the model, with the accounts that were
// hidden when it was asked.
type proposal struct {
	categorization.CategoryReviewSuggestion
	Hidden []int64 `json:"hidden,omitempty"`
}

func read(raw json.RawMessage) []proposal {
	var out []proposal
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// show fills in the transactions a suggestion is about, newest first. The
// first changed of them change.
func (v *Improvement) show(rows []row, changed int) {
	v.Count = changed
	v.Transactions = []Transaction{}
	order := func(part []row) {
		slices.SortStableFunc(part, func(x, y row) int {
			return cmp.Or(y.TransactionDate.Compare(x.TransactionDate), cmp.Compare(y.ID, x.ID))
		})
	}
	order(rows[:changed])
	order(rows[changed:])
	for i := range rows {
		v.Transactions = append(v.Transactions, rows[i].view())
	}
}

// moves sums up rows that go to another category, by the one they leave.
func (b *book) moves(rows []row, to string) []Impact {
	byFrom := map[int64][]row{}
	var order []int64
	for _, r := range rows {
		from := value(r.CategoryID)
		if byFrom[from] == nil {
			order = append(order, from)
		}
		byFrom[from] = append(byFrom[from], r)
	}
	slices.SortStableFunc(order, func(x, y int64) int { return cmp.Compare(len(byFrom[y]), len(byFrom[x])) })
	var out []Impact
	for _, from := range order {
		out = append(out, Impact{From: b.catalog.Path(b.cats.byID[from]), To: to, Count: len(byFrom[from]), Totals: totals(byFrom[from])})
	}
	return out
}

// totals never combines different currencies.
func totals(rows []row) []Total {
	sums := map[string]decimal.Decimal{}
	for _, r := range rows {
		sums[r.symbol] = sums[r.symbol].Add(r.Amount)
	}
	out := []Total{}
	for symbol, sum := range sums {
		out = append(out, Total{Currency: symbol, Amount: sum.String()})
	}
	slices.SortFunc(out, func(x, y Total) int { return strings.Compare(x.Currency, y.Currency) })
	return out
}

func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + one + "s"
}

// byOwner reports whether the owner chose the category, by hand or by rule.
func byOwner(t *model.Transaction) bool {
	return service.OwnerCategorized(t) || value(t.CategorizationMethod) == categorization.MethodRule
}
