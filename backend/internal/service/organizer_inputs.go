package service

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

const investmentReportLimitReason = "Applying this category would change how this investment activity appears in reports; kept as a proposal with reports unchanged"

var (
	classificationEmailRE = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	classificationURLRE   = regexp.MustCompile(`(?i)https?://\S+`)
	classificationLabelRE = regexp.MustCompile(`(?i)\b(account|acct|card|iban|routing|ssn|phone|tel|email)\b\s*[:#=]\s*[A-Za-z0-9@._+\-]{3,}`)
	classificationLongNum = regexp.MustCompile(`\b\d{7,}\b`)
	classificationPhoneRE = regexp.MustCompile(`\+?\d[\d\s().\-]{7,}\d`)
)

// sanitizeClassificationText keeps short, useful transaction names while
// dropping contact details and long account-like identifiers. It is applied
// before any description leaves the server.
func sanitizeClassificationText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	for _, re := range []*regexp.Regexp{classificationEmailRE, classificationURLRE, classificationLabelRE, classificationPhoneRE, classificationLongNum} {
		s = re.ReplaceAllString(s, " ")
	}
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > 80 {
		r = r[:80]
	}
	return strings.TrimSpace(string(r))
}

func transactionClassificationName(t *model.Transaction) string {
	for _, p := range []*string{t.DescriptionClean, t.Description} {
		if p == nil {
			continue
		}
		if s := sanitizeClassificationText(*p); s != "" {
			return s
		}
	}
	return ""
}

// classificationPurposeName is the local, normalized transaction-name clue
// used to keep distinct uses of one merchant separate. It is never sent by
// itself; the sanitized transaction name reaches the model through the shared
// candidate payload.
func classificationPurposeName(t *model.Transaction) string {
	return strings.ToUpper(strings.Join(strings.Fields(transactionClassificationName(t)), " "))
}

func (g *pattern) analysisCount() int {
	if g.investmentPair {
		return 1
	}
	return g.Count
}

func (b *patternBook) recordHistory(key, category string) {
	if key == "" || category == "" {
		return
	}
	if b.history == nil {
		b.history = map[string]map[string]int{}
	}
	if b.history[key] == nil {
		b.history[key] = map[string]int{}
	}
	b.history[key][category]++
}

// populateCandidate fills optional classification context from the group. It
// never adds local identifiers, contact data or raw provider payloads.
func (b *patternBook) populateCandidate(g *pattern) {
	if len(g.rows) == 0 {
		return
	}
	var descriptions, dates, amounts []string
	seenDesc := map[string]bool{}
	seenDate := map[string]bool{}
	seenAmount := map[string]bool{}
	allPending := true
	for i := range g.rows {
		r := &g.rows[i]
		t := &r.before
		if day := t.TransactionDate.UTC().Format("2006-01-02"); day != "" && !seenDate[day] && len(dates) < 3 {
			seenDate[day] = true
			dates = append(dates, day)
		}
		if amount := t.Amount.String(); amount != "" && !seenAmount[amount] && len(amounts) < 3 {
			seenAmount[amount] = true
			amounts = append(amounts, amount)
		}
		if !t.Pending {
			allPending = false
		}
		for _, p := range []*string{t.DescriptionClean, t.Description} {
			if p == nil {
				continue
			}
			if s := sanitizeClassificationText(*p); s != "" && !seenDesc[strings.ToLower(s)] {
				seenDesc[strings.ToLower(s)] = true
				if len(descriptions) < 3 {
					descriptions = append(descriptions, s)
				}
			}
		}
	}
	if g.investmentPair {
		canonical := &g.rows[0]
		for i := range g.rows {
			if g.rows[i].src.Product == "investment" && !g.rows[i].src.SecurityMovement {
				canonical = &g.rows[i]
				break
			}
		}
		g.bank = canonical.src
		g.Evidence = strings.TrimSpace(g.bank.Detailed + " " + g.bank.Confidence + " " + g.bank.Kind + " " + g.bank.Subtype)
		direction := categorization.AmountSignCredit
		if canonical.before.Amount.IsNegative() {
			direction = categorization.AmountSignDebit
		}
		g.Direction = direction
		g.candidate.AmountSign = direction
		g.candidate.Current = b.cats[value(canonical.before.CategoryID)].Slug
		if canonical.before.MerchantName != nil {
			name := sanitizeClassificationText(*canonical.before.MerchantName)
			g.candidate.MerchantName = &name
		}
	}
	if len(descriptions) > 0 {
		g.candidate.TransactionName = descriptions[0]
	}
	if g.candidate.MerchantName != nil {
		if clean := sanitizeClassificationText(*g.candidate.MerchantName); clean != "" {
			g.candidate.MerchantName = &clean
		} else {
			g.candidate.MerchantName = nil
		}
	}
	g.candidate.Descriptions = descriptions
	g.candidate.BankPrimary = g.bank.Primary
	g.candidate.BankKind = g.bank.Kind
	g.candidate.BankSubtype = g.bank.Subtype
	g.candidate.BankConfidence = g.bank.Confidence
	g.candidate.Currency = g.Symbol
	if g.isInvestment {
		g.candidate.Asset = g.Symbol
	}
	g.candidate.Kind = g.rows[0].before.Kind
	g.candidate.Pending = allPending && len(g.rows) > 0
	accountID := g.rows[0].before.AccountID
	if b.accountCache == nil {
		b.accountCache = map[int64]classificationAccount{}
	}
	account, ok := b.accountCache[accountID]
	if !ok {
		account = loadClassificationAccount(b.ctx, b.db, b.uid, accountID)
		b.accountCache[accountID] = account
	}
	g.candidate.AccountID = accountID
	g.candidate.AccountType = account.AccountType
	g.candidate.Institution = account.Institution
	g.candidate.AccountCurrency = account.Currency
	if b.historyCache == nil {
		b.historyCache = map[int64]accountHistorySnapshot{}
	}
	history, ok := b.historyCache[accountID]
	if !ok {
		history = loadAccountHistory(b.ctx, b.db, b.uid, accountID, time.Time{}, b.bankCache)
		b.historyCache[accountID] = history
	}
	g.candidate.History, g.candidate.Examples = candidateHistory(history, g, b.includePredictions)
	g.Pending = allPending && len(g.rows) > 0
}

// priorProposalSummary condenses verdicts already saved in this pass (or
// older cached suggestions) into a small deduplicated cross-batch context.
func (b *patternBook) priorProposalSummary() []categorization.ProposalSummary {
	type key struct{ category, name, parent string }
	counts := map[key]int{}
	for k, cached := range b.cache {
		if strings.HasPrefix(k, "skip:") || cached.Pattern == nil || *cached.Pattern == "" {
			continue
		}
		var v categorization.Verdict
		if json.Unmarshal([]byte(*cached.Pattern), &v) != nil {
			continue
		}
		v.NewName = strings.Join(strings.Fields(v.NewName), " ")
		v.Parent = strings.TrimSpace(v.Parent)
		v.CategorySlug = strings.TrimSpace(v.CategorySlug)
		if v.NewName == "" && v.CategorySlug == "" {
			continue
		}
		if v.NewName == "" && b.since == nil && cached.CategoryID == 0 {
			continue
		}
		count := v.AnalyzedCount
		if count <= 0 {
			count = 1
		}
		counts[key{v.CategorySlug, v.NewName, v.Parent}] += count
	}
	if len(counts) == 0 {
		return nil
	}
	out := make([]categorization.ProposalSummary, 0, len(counts))
	for k, count := range counts {
		out = append(out, categorization.ProposalSummary{Category: k.category, Name: k.name, Parent: k.parent, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		if out[i].Parent != out[j].Parent {
			return out[i].Parent < out[j].Parent
		}
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Count > out[j].Count
	})
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}

func (b *patternBook) refreshPriorProposals() {
	if b.daily {
		return
	}
	summary := b.priorProposalSummary()
	for _, task := range b.pending {
		if len(summary) == 0 {
			task.candidate.PriorProposals = nil
		} else {
			task.candidate.PriorProposals = append([]categorization.ProposalSummary(nil), summary...)
		}
	}
}

// investmentLimit explains when applying a category would alter spending or
// income semantics. The proposal stays visible, but cannot be applied until
// the owner resolves the report limitation.
func (b *patternBook) investmentLimit(g *pattern, target int64, creating bool) string {
	if !g.isInvestment || g.ReviewOnly {
		return ""
	}
	if b.since != nil && strings.EqualFold(g.bank.Kind, "transfer") && strings.EqualFold(g.bank.Subtype, "transfer") && !b.transfer(g.FromID) && (creating || target != g.FromID) {
		return investmentReportLimitReason
	}
	if creating {
		for _, r := range g.rows {
			if r.before.Kind != model.KindFlow {
				continue
			}
			if r.src.SecurityMovement || r.before.Amount.IsPositive() {
				return investmentReportLimitReason
			}
		}
		return ""
	}
	for _, r := range g.rows {
		if r.before.Kind != model.KindFlow {
			continue
		}
		from := value(r.before.CategoryID)
		if target == from {
			continue
		}
		if target != 0 && b.transfer(target) {
			continue
		}
		if r.src.SecurityMovement || r.before.Amount.IsPositive() && (target == 0 || b.cats[target].Slug != "income") {
			return investmentReportLimitReason
		}
	}
	return ""
}

// pairRootsForRows connects paired trade legs and shared provider IDs without
// relying on a particular leg being the source-linked one.
func pairRootsForRows(rows []model.Transaction) map[int64]int64 {
	parent := map[int64]int64{}
	var find func(int64) int64
	find = func(x int64) int64 {
		if parent[x] == 0 {
			parent[x] = x
		}
		if parent[x] != x {
			parent[x] = find(parent[x])
		}
		return parent[x]
	}
	union := func(a, b int64) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		if ra < rb {
			parent[rb] = ra
		} else {
			parent[ra] = rb
		}
	}
	byProvider := map[string]int64{}
	for i := range rows {
		r := &rows[i]
		if r.Kind != model.KindTradeLeg {
			continue
		}
		find(r.ID)
		if r.TransferPairID != nil {
			union(r.ID, *r.TransferPairID)
		}
		if r.PlaidTransactionID != nil {
			base := strings.TrimSuffix(*r.PlaidTransactionID, ":cash")
			if base != "" {
				if prior := byProvider[base]; prior != 0 {
					union(r.ID, prior)
				} else {
					byProvider[base] = r.ID
				}
			}
		}
	}
	out := make(map[int64]int64, len(parent))
	for id := range parent {
		out[id] = find(id)
	}
	return out
}

func investmentPairKey(t *model.Transaction, roots map[int64]int64) string {
	if root := roots[t.ID]; root != 0 {
		return fmt.Sprintf("%d:%d", t.AccountID, root)
	}
	base := fmt.Sprintf("%d", t.ID)
	if t.TransferPairID != nil && *t.TransferPairID < t.ID {
		base = fmt.Sprintf("%d", *t.TransferPairID)
	}
	if t.PlaidTransactionID != nil {
		if p := strings.TrimSuffix(*t.PlaidTransactionID, ":cash"); p != "" {
			base = "p:" + p
		}
	}
	return fmt.Sprintf("%d:%s", t.AccountID, base)
}
