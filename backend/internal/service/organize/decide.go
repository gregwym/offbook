package organize

import (
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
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

	source     string
	ready      bool
	confidence float64
	reason     string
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

// decide settles what the ledger can answer by itself, in this order: the
// owner's own category, the owner's rules, the bank's word that money only
// moved, what the owner chose for the same merchant before, and a bank
// category the bank is sure of. Everything else is a question for the model.
func (b *book) decide(r *row) *group {
	t := &r.Transaction
	from := value(t.CategoryID)
	if _, ok := b.cats.byID[from]; !ok {
		from = 0
	}
	merchant := merchantName(t)
	g := &group{merchant: merchant, from: from, question: b.question(r, merchant)}
	if b.splits[t.ID] {
		g.markOnly = true
		return g
	}
	again := b.run != nil && b.run.Since != nil && !b.auto
	settle := func(category int64, source, reason string) *group {
		g.local = suggestion{category: category, source: source, ready: true, reason: reason}
		g.ask = again
		return g
	}
	if b.cats.isTransfer(from) {
		g.local = suggestion{category: from, source: fromCurrent, ready: true}
		return g
	}
	if service.OwnerCategorized(t) && from != 0 {
		return settle(from, fromCurrent, "")
	}
	if d, _ := categorization.Match(b.rules, t); d.CategoryID != nil {
		return settle(*d.CategoryID, fromRule, "Matches one of your rules")
	}
	mapped := b.mapped[r.bank.Primary+"|"+r.bank.Detailed]
	if r.investment() {
		mapped = b.cats.bySlug[investmentCategory(r.bank.Subtype, t.Amount.IsNegative())]
	}
	kind, subtype := strings.ToLower(r.bank.Kind), strings.ToLower(r.bank.Subtype)
	// Brokers also file rewards and cash dividends under a bare "transfer",
	// so its name has to say what it was, and the owner confirms it.
	vague := r.investment() && !r.trade() && kind == "transfer" && subtype == "transfer" && t.TransferPairID == nil
	if !vague && (service.BankTransfer(r.bank.Primary, r.bank.Detailed) || kind == "transfer" || subtype == "transfer" || b.cats.isTransfer(mapped)) {
		if id := b.cats.bySlug[model.TransferCategorySlug]; id != 0 {
			g.local = suggestion{category: id, source: fromBank, ready: true, reason: "The bank reports a transfer between accounts"}
			return g
		}
	}
	chosen, times := b.choices.Choice(t, r.bank.Detailed)
	if _, ok := b.cats.byID[chosen]; ok {
		return settle(chosen, fromHistory, "You chose this for the same merchant before")
	}
	// The owner filed this merchant under several categories.
	g.unsure = vague || times > 0
	if r.bank.Primary == "INCOME" && t.Amount.IsNegative() {
		mapped = 0
	}
	if _, ok := b.cats.byID[mapped]; ok && !g.unsure {
		// An investment cash type is the institution's own statement.
		if service.TrustedBank(r.bank.Confidence) || r.investment() {
			return settle(mapped, fromBank, "The bank's own category")
		}
		g.local = suggestion{category: mapped, source: fromBank, reason: "The bank's guess"}
	}
	g.ask = strings.TrimSpace(value(t.MerchantName)) != "" || transactionName(t) != ""
	return g
}

// investmentCategory reads a Plaid investment cash type. Money moving in or
// out of the account is a transfer. Income only counts when it arrives.
func investmentCategory(subtype string, debit bool) string {
	switch strings.ToLower(subtype) {
	case "deposit", "withdrawal", "contribution":
		return model.TransferCategorySlug
	case "dividend", "qualified dividend", "non-qualified dividend", "interest", "long-term capital gain", "short-term capital gain", "unqualified gain":
		if !debit {
			return model.IncomeCategorySlug
		}
	case "account fee", "legal fee", "management fee", "margin expense", "transfer fee", "trust fee", "fund fee", "miscellaneous fee":
		return "fees-and-charges"
	}
	return ""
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
				g.suggested.ready = false
			}
			continue
		}
		g.suggested = ai
		g.suggested.ready = confident && !g.unsure && !g.first().trade() && !b.cats.isTransfer(ai.category) && !b.cats.isTransfer(ai.parent)
	}
}
