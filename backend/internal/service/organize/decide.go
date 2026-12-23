package organize

import (
	"strings"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// Where a suggestion comes from.
const (
	fromCurrent = "current"
	fromRule    = "rule"
	fromHistory = "history"
	fromBank    = "bank"
	fromAI      = "ai"
)

// suggestion is an existing category, a new one, or nothing yet.
type suggestion struct {
	category  int64
	name      string
	parent    int64
	newParent string

	source string
	// ready starts the suggestion selected in Organize. sure lets an automatic
	// run file it.
	ready, sure bool
	confidence  float64
	reason      string
}

func (s suggestion) empty() bool { return s.category == 0 && s.name == "" }

func (s suggestion) creates() bool { return s.name != "" }

// target identifies what the suggestion would file transactions under.
func (s suggestion) target() string {
	if s.empty() {
		return ""
	}
	return digest(s.category, nameKey(s.name), s.parent, strings.ToLower(s.newParent))
}

// decide settles what the ledger can answer by itself: the category it has,
// or what service.Filer says. Everything else is a question for the model.
func (b *book) decide(r *row) *group {
	t := &r.Transaction
	from := value(t.CategoryID)
	if _, ok := b.cats.byID[from]; !ok {
		from = 0
	}
	merchant := merchantName(t)
	g := &group{merchant: merchant, from: from, question: b.question(r, merchant)}
	again := b.run != nil && b.run.Since != nil && !b.auto
	switch {
	case b.splits[t.ID]:
		g.markOnly = true
		return g
	case b.cats.uncounted(from):
		g.local = suggestion{category: from, source: fromCurrent, ready: true}
		return g
	case service.OwnerCategorized(t) && from != 0:
		g.local = suggestion{category: from, source: fromCurrent, ready: true}
		g.ask = again
		return g
	}
	f := b.filer.Decide(t, r.bank, b.filer.Rule(t))
	g.unsure = f.Unsure
	if f.Category != 0 && !f.Unsure {
		g.local = suggestion{category: f.Category, source: fromBank, ready: f.Sure, sure: f.Sure}
		switch {
		case f.Method == categorization.MethodRule:
			g.local.source, g.local.reason = fromRule, "Matches one of your rules"
		case f.Method == service.MethodHistory:
			g.local.source, g.local.reason = fromHistory, "You chose this for the same merchant before"
		case b.cats.uncounted(f.Category):
			g.local.reason = "The bank reports a transfer between accounts"
			g.local.ready = true
			return g
		case f.Sure:
			g.local.reason = "The bank's own category"
		default:
			g.local.reason = "The bank's guess"
		}
		if f.Sure {
			g.ask = again
			return g
		}
	}
	g.ask = strings.TrimSpace(value(t.MerchantName)) != "" || transactionName(t) != ""
	return g
}

// suggest combines the ledger's own decision with the model's answer.
func (b *book) suggest(threshold float64) {
	answers := b.resolve()
	for _, g := range b.groups {
		g.suggested = g.local
		ai, ok := answers[g.question]
		if !g.ask || !ok || ai.empty() {
			if ok && g.local.empty() {
				g.suggested.reason = ai.reason
			}
			continue
		}
		confident := threshold > 0 && ai.confidence >= threshold
		if g.local.ready {
			// Asked again about a settled category: only a confident,
			// different answer is worth the owner's time.
			if confident && ai.target() != g.local.target() {
				g.suggested = ai
				g.suggested.ready, g.suggested.sure = false, false
			}
			continue
		}
		g.suggested = ai
		// Filed as a transfer, spending would drop out of reports. Money at a
		// broker mostly is one.
		left := b.cats.uncounted(ai.category) || b.cats.uncounted(ai.parent)
		g.suggested.ready = confident && !g.unsure && (!left || g.rows[0].investment())
		g.suggested.sure = g.suggested.ready
	}
}
