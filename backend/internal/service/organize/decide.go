package organize

import (
	"strings"

	"github.com/gregwym/offbook/backend/internal/repository"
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
	// fromGuess keeps the category and leaves it to the owner to confirm.
	fromGuess = service.MethodGuess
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

const restoredReason = "You deleted this and the bank sent it again. Delete it in Transactions if it should not count."

// decide settles what the ledger can answer by itself: what service.Filer
// says for sure, or the category it has. Everything else is a question for
// the model.
func (b *book) decide(r *row) *group {
	t := &r.Transaction
	from := value(t.CategoryID)
	if _, ok := b.cats.byID[from]; !ok {
		from = 0
	}
	merchant := merchantName(t)
	g := &group{
		merchant: merchant, title: title(t), subject: subject(r), from: from, question: b.question(r, merchant),
		unsettled: t.Unsettled(), restored: t.RestoredAfterUserDeleteAt != nil,
	}
	known := hasMerchant(t) || transactionName(t) != ""
	f := b.filer.Decide(t, r.bank, b.filer.Rule(t))
	own := f.Method == categorization.MethodRule || f.Method == service.MethodHistory
	if b.between[t.ID] && !own {
		f = b.filer.BetweenOwnAccounts()
	}
	g.unsure = f.Unsure
	switch {
	case b.auto && !g.unsettled:
		b.recheck(g, r, f, known)
	case g.restored && from != 0:
		g.local = suggestion{category: from, source: fromCurrent}
	case f.Sure && (!g.unsettled || !f.Vague || !known):
		g.local = sure(f)
		g.ask = !g.unsettled && known
	case !g.unsettled:
		g.local = suggestion{category: from, source: fromCurrent, ready: true}
		g.ask = known
	default:
		if f.Category != 0 && !f.Unsure {
			g.local = suggestion{category: f.Category, source: fromBank, reason: "The bank's guess"}
		}
		g.ask = known
	}
	return g
}

func sure(f service.Filing) suggestion {
	s := suggestion{category: f.Category, source: fromBank, ready: true, sure: true, reason: "The bank's own category"}
	switch f.Method {
	case categorization.MethodRule:
		s.source, s.reason = fromRule, "Matches one of your rules"
	case service.MethodHistory:
		s.source, s.reason = fromHistory, "You chose this for the same merchant before"
	}
	return s
}

// recheck looks again at a category that only the bank gave, in an automatic
// run. What is known by now replaces it, and the model is asked when the bank
// was vague or not sure.
func (b *book) recheck(g *group, r *row, f service.Filing, known bool) {
	g.local = suggestion{category: g.from, source: fromCurrent}
	switch {
	case f.Method == categorization.MethodRule:
		// Running a new rule over old entries is for the owner to start.
	case f.Unsure:
		g.local = b.doubt(g)
	case known && (f.Vague || f.Method == service.MethodGuess):
		g.ask = true
	case f.Sure && (f.Method == service.MethodHistory || b.between[r.ID] || r.bank != repository.BankCategory{}):
		// A file can say what an entry is and the ledger does not keep that, so
		// without the bank's record the category stays.
		g.local = sure(f)
	}
}

// doubt is for a category that only the bank gave and nothing confirms. As a
// transfer the entry would be missing from every report, so the owner is
// asked. A vague kind of spending is still right enough to keep.
func (b *book) doubt(g *group) suggestion {
	return suggestion{category: g.from, source: fromGuess, sure: b.cats.uncounted(g.from)}
}

// suggest combines the ledger's own decision with the model's answer.
func (b *book) suggest(threshold float64) {
	answers := b.resolve()
	for _, g := range b.groups {
		b.suggestFor(g, answers, threshold)
		if !b.auto && !g.unsettled && g.suggested.category != g.from {
			// It has a category. Another one is for the owner to pick.
			g.suggested.ready, g.suggested.sure = false, false
		}
		if g.restored {
			// Whether it counts at all is for the owner to say.
			g.suggested.ready, g.suggested.sure, g.suggested.reason = false, false, restoredReason
		}
	}
}

func (b *book) suggestFor(g *group, answers map[string]suggestion, threshold float64) {
	g.suggested = g.local
	ai, ok := answers[g.question]
	confident := threshold > 0 && ai.confidence >= threshold
	if b.auto && !g.unsettled && g.ask && ok && threshold > 0 && (ai.category == 0 || !confident) {
		g.suggested = b.doubt(g)
		return
	}
	if !g.ask || !ok || ai.empty() {
		if ok && g.local.empty() {
			g.suggested.reason = ai.reason
		}
		return
	}
	if g.local.ready {
		// Asked again about a settled category: only a confident,
		// different answer is worth the owner's time.
		if confident && ai.target() != g.local.target() {
			g.suggested = ai
			g.suggested.ready, g.suggested.sure = false, false
		}
		return
	}
	g.suggested = ai
	g.suggested.ready = confident && !g.unsure
	g.suggested.sure = g.suggested.ready
}
