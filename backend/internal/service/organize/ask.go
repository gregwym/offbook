package organize

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// ask is one question for the model with every transaction it stands for.
type ask struct {
	question  string
	merchant  string
	from      int64
	rows      []row
	candidate categorization.Candidate
}

// pending lists the questions without an answer, account by account so that
// a request never mixes accounts.
func (b *book) pending() []*ask {
	if b.target == nil {
		return nil
	}
	byQuestion := map[string]*ask{}
	var out []*ask
	for _, g := range b.groups {
		if !b.waiting(g) {
			continue
		}
		a := byQuestion[g.question]
		if a == nil {
			a = &ask{question: g.question, merchant: g.merchant, from: g.from}
			byQuestion[g.question] = a
			out = append(out, a)
		}
		a.rows = append(a.rows, g.rows...)
	}
	slices.SortStableFunc(out, func(x, y *ask) int {
		return cmp.Compare(x.rows[0].AccountID, y.rows[0].AccountID)
	})
	return out
}

// count sets how far a run is: the questions of the ledger as it reads now
// that the run answered or that still wait. The numbers saved with a run are
// from its last request, and accounts may have been hidden or shown since.
func (b *book) count(run *model.ClassificationRun) {
	run.Total, run.Remaining, run.Failed = 0, 0, 0
	seen := map[string]bool{}
	for _, g := range b.groups {
		if !g.ask || seen[g.question] {
			continue
		}
		seen[g.question] = true
		answer, answered := b.answers[g.question]
		if !answered {
			run.Remaining++
		}
		if answer.Unusable {
			run.Failed++
		}
		if !answered || answer.RunID == run.ID {
			run.Total++
		}
	}
}

// prepare fills in what the model gets to see: short sanitized names, the
// bank's category, a few amounts and dates, and what similar transactions in
// the same account were filed under. No identifiers, no contact details.
func (s *Service) prepare(ctx context.Context, b *book, asks []*ask) error {
	settled := b.settledSummary()
	var account *accountContext
	for _, a := range asks {
		first := &a.rows[0]
		if account == nil || account.id != first.AccountID {
			var err error
			if account, err = s.account(ctx, b, first.AccountID); err != nil {
				return err
			}
		}
		c := categorization.Candidate{
			AccountID: first.AccountID, AccountType: account.kind, Institution: account.institution, AccountCurrency: account.currency,
			Count: len(a.rows), AmountSign: direction(first), Currency: first.symbol,
			TransactionName: transactionName(&first.Transaction), Current: b.cats.byID[a.from].Slug,
			Bank: first.bank.Detailed, BankPrimary: first.bank.Primary, BankKind: first.bank.Kind,
			BankSubtype: first.bank.Subtype, BankConfidence: first.bank.Confidence,
		}
		if m := sanitize(a.merchant); m != "" {
			c.MerchantName = &m
		}
		asked := map[int64]bool{}
		for i := range a.rows {
			t := &a.rows[i].Transaction
			asked[t.ID] = true
			c.Dates = addExample(c.Dates, t.TransactionDate.Format(time.DateOnly))
			c.Amounts = addExample(c.Amounts, t.Amount.String())
			for _, p := range []*string{t.DescriptionClean, t.Description} {
				c.Descriptions = addExample(c.Descriptions, sanitize(value(p)))
			}
		}
		c.History, c.Examples = account.related(first, a.merchant, asked)
		c.PriorProposals = settled
		a.candidate = c
	}
	return nil
}

func addExample(list []string, v string) []string {
	if v == "" || len(list) == 3 || slices.ContainsFunc(list, func(o string) bool { return strings.EqualFold(o, v) }) {
		return list
	}
	return append(list, v)
}

// batch takes the questions of the next request.
func (b *book) batch(asks []*ask, size int) []*ask {
	candidates := make([]categorization.Candidate, len(asks))
	for i, a := range asks {
		candidates[i] = a.candidate
		candidates[i].Ref = i
	}
	batches := categorization.SplitAccountBatches(candidates, b.options, size, categorization.MaxCompactPromptChars)
	if len(batches) == 0 {
		return nil
	}
	return asks[:len(batches[0])]
}

// send asks one batch. Rows the model garbled are asked once more on their
// own and then saved as unusable, so they never block the others. A row it
// leaves out of a readable reply is an answer: it has no suggestion. claim runs
// before every request and may refuse it; answers received by then are returned
// with its error.
func (s *Service) send(ctx context.Context, b *book, batch []*ask, claim func() error) ([]model.ClassificationAnswer, error) {
	client, err := s.client(b)
	if err != nil {
		return nil, err
	}
	var out []model.ClassificationAnswer
	for try := 1; ; try++ {
		candidates := make([]categorization.Candidate, len(batch))
		for i, a := range batch {
			candidates[i] = a.candidate
			candidates[i].Ref = i
		}
		var verdicts []categorization.Verdict
		err := s.retry(ctx, b.hidden, func() (err error) {
			if err := claim(); err != nil {
				return err
			}
			verdicts, err = client.Categorize(ctx, candidates, b.options)
			return err
		})
		garbled := errors.Is(err, service.AnalysisInvalid)
		if err != nil && !garbled {
			return out, err
		}
		answered := map[int]bool{}
		for _, v := range verdicts {
			answered[v.Ref] = true
			out = append(out, b.answer(batch[v.Ref].question, v, s.now()))
		}
		rest := batch[:0:0]
		for i, a := range batch {
			if !answered[i] {
				rest = append(rest, a)
			}
		}
		if garbled && len(rest) > 0 && try == 1 {
			batch = rest
			continue
		}
		for _, a := range rest {
			saved := b.answer(a.question, categorization.Verdict{Reason: categorization.NoSuggestionReason}, s.now())
			saved.Unusable = garbled
			out = append(out, saved)
		}
		return out, nil
	}
}

func (b *book) answer(question string, v categorization.Verdict, at time.Time) model.ClassificationAnswer {
	a := model.ClassificationAnswer{
		UserID: b.uid, Question: question, NewName: v.NewName, NewParent: v.Parent,
		Confidence: v.Confidence, Reason: v.Reason, CreatedAt: at,
	}
	if id := b.cats.bySlug[v.CategorySlug]; id != 0 {
		a.CategoryID = &id
	}
	return a
}

func (s *Service) client(b *book) (categorization.Categorizer, error) {
	target := *b.target
	target.Preferences = b.preferences
	return s.factory(&target)
}

// errHiddenChanged means a request was put together before an account was
// hidden or shown. It has to be put together again.
var errHiddenChanged = errors.New("the hidden accounts changed")

// retry sends a request, and repeats it when the provider could not serve it
// right now. hidden are the accounts that were hidden when the request was put
// together. Once they are others nothing is sent.
func (s *Service) retry(ctx context.Context, hidden []int64, call func() error) error {
	for wait := 5 * time.Second; ; wait *= 4 {
		if err := s.stillHidden(ctx, hidden); err != nil {
			return err
		}
		err := call()
		if !temporary(err) || wait > 20*time.Second {
			return err
		}
		s.pause(ctx, wait)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// cutOffBatch is what classification and naming share when a reply did not
// fit: ask half as many next time. A single row cannot be split further and
// is settled on its own.
func cutOffBatch(asked int) (next int, single bool) {
	if asked <= 1 {
		return 1, true
	}
	return max(asked/2, 1), false
}

func (s *Service) stillHidden(ctx context.Context, hidden []int64) error {
	now, err := s.runs.HiddenAccounts(ctx)
	if err == nil && !slices.Equal(now, hidden) {
		return errHiddenChanged
	}
	return err
}

func temporary(err error) bool {
	return errors.Is(err, service.AnalysisTimeout) || errors.Is(err, service.AnalysisLimited) || errors.Is(err, service.AnalysisUnavailable)
}

func failure(err error) string {
	var known service.AnalysisFailure
	switch {
	case errors.As(err, &known):
		return string(known)
	case errors.Is(err, service.ErrCategorizationSettings):
		return string(service.AnalysisSettings)
	}
	return string(service.AnalysisUnavailable)
}

// accountContext is what the model learns about one account.
type accountContext struct {
	id                          int64
	kind, institution, currency string
	history                     []pastChoice
}

// pastChoice is how one earlier transaction of the account was filed.
type pastChoice struct {
	id                                          int64
	merchant, name, bank, category, dir, source string
	corrected                                   bool
	tokens                                      map[string]bool
}

const historyRows = 500

func (s *Service) account(ctx context.Context, b *book, id int64) (*accountContext, error) {
	out := &accountContext{id: id}
	account, err := repository.NewAccountRepository(s.db).GetByID(ctx, b.uid, id)
	if err != nil {
		return nil, err
	}
	currency, err := repository.NewAssetRepository(s.db).GetByID(ctx, account.PrimaryQuoteAssetID)
	if err != nil {
		return nil, err
	}
	out.kind, out.institution, out.currency = sanitize(account.AccountType), sanitize(account.InstitutionSlug), currency.Symbol
	rows, corrected, err := s.runs.History(ctx, b.uid, id, historyRows)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for _, t := range rows {
		ids = append(ids, t.ID)
	}
	bank, err := repository.BankCategories(ctx, s.db, b.uid, ids)
	if err != nil {
		return nil, err
	}
	// Asking again about everything must not lean on what a model said before.
	again := b.run != nil && b.run.Since != nil && !b.auto
	for i := range rows {
		t := &rows[i]
		category := value(t.CategoryID)
		source := historySource(value(t.CategorizationMethod))
		if source == "" || b.cats.byID[category].ID == 0 || again && source == "prediction" {
			continue
		}
		p := pastChoice{
			id: t.ID, merchant: sanitize(value(t.MerchantName)), name: transactionName(t), bank: bank[t.ID].Detailed,
			category: b.cats.byID[category].Slug, dir: direction(&row{Transaction: *t}), source: source, corrected: corrected[t.ID],
		}
		p.tokens = tokens(p.merchant, p.name, p.bank)
		out.history = append(out.history, p)
	}
	return out, nil
}

// historySource labels who filed a transaction. A bank default says nothing
// the candidate's own bank category does not.
func historySource(method string) string {
	switch method {
	case "", "manual":
		return "user"
	case "ai":
		return "prediction"
	case "rule", "history":
		return method
	}
	return ""
}

func tokens(parts ...string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(words(strings.Join(parts, " "))) {
		if len(w) >= 3 {
			out[w] = true
		}
	}
	return out
}

// related picks how similar transactions of this account were filed: totals
// for the three most used categories and four recent examples.
func (a *accountContext) related(r *row, merchantName string, asked map[int64]bool) ([]categorization.ChoiceHistory, []categorization.HistoryExample) {
	merchant, name := sanitize(merchantName), transactionName(&r.Transaction)
	own := tokens(merchant, name, r.bank.Detailed)
	var found []pastChoice
	stats := map[categorization.ChoiceHistory]int{}
	corrected := map[string]bool{}
	for _, p := range a.history {
		shared := 0
		for w := range p.tokens {
			if own[w] {
				shared++
			}
		}
		same := merchant != "" && strings.EqualFold(merchant, p.merchant) || name != "" && strings.EqualFold(name, p.name) ||
			r.bank.Detailed != "" && r.bank.Detailed == p.bank
		if asked[p.id] || !same && shared < 2 {
			continue
		}
		found = append(found, p)
		stats[categorization.ChoiceHistory{Category: p.category, Direction: p.dir, Source: p.source}]++
		corrected[p.category] = corrected[p.category] || p.corrected
	}
	history := make([]categorization.ChoiceHistory, 0, len(stats))
	for h, n := range stats {
		h.Count, h.Corrected = n, corrected[h.Category]
		history = append(history, h)
	}
	slices.SortFunc(history, func(x, y categorization.ChoiceHistory) int {
		return cmp.Or(cmp.Compare(y.Count, x.Count), strings.Compare(x.Category, y.Category),
			strings.Compare(x.Source, y.Source), strings.Compare(x.Direction, y.Direction))
	})
	var top []string
	history = slices.DeleteFunc(history, func(h categorization.ChoiceHistory) bool {
		if !slices.Contains(top, h.Category) && len(top) < 3 {
			top = append(top, h.Category)
		}
		return !slices.Contains(top, h.Category)
	})
	var examples []categorization.HistoryExample
	for _, p := range found[:min(len(found), 4)] {
		examples = append(examples, categorization.HistoryExample{
			MerchantName: p.merchant, TransactionName: p.name, Category: p.category,
			Direction: p.dir, Source: p.source, Corrected: p.corrected,
		})
	}
	return history, examples
}
