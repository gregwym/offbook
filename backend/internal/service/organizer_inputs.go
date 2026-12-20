package service

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

const investmentReportLimitReason = "Applying this category would change how this investment activity appears in reports; kept as a proposal with reports unchanged"
const investmentIncomeEvidenceReason = "Income evidence is unclear; kept as a proposal until you choose a category"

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
	// Only cached verdicts for analyzable groups in the current scan belong to
	// this pass. Older model/effort rows, removed groups and stale history keys
	// stay out of the cross-batch summary instead of steering new proposals.
	relevant := make(map[string]bool, len(b.groups))
	for _, g := range b.groups {
		if g == nil || g.evidenceOnly || !g.eligible || g.cacheKey == "" {
			continue
		}
		relevant[g.cacheKey] = true
	}
	counts := map[key]int{}
	for k, cached := range b.cache {
		if !relevant[k] || strings.HasPrefix(k, "skip:") || cached.Pattern == nil || *cached.Pattern == "" {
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
	// A positive uncategorized investment inflow and the Income category, its
	// subcategories, or a new category under Income have the same income,
	// spending and refund treatment. Allow that report-safe move only when
	// every row has consistent income evidence; ambiguous transfers and
	// reversals keep the report limitation.
	incomeTarget := !creating && b.income(target)
	if creating && g.parentID != nil && b.income(*g.parentID) {
		incomeTarget = true
	}
	if incomeTarget && len(g.rows) > 0 {
		supported := true
		for i := range g.rows {
			r := &g.rows[i]
			// A row that already has a category or a recorded decision is not
			// an uncategorized inflow being guessed into Income. Confirming an
			// existing category, or explicitly choosing Income, keeps working.
			if r.before.CategoryID != nil || value(r.before.CategorizationMethod) != "" {
				continue
			}
			if !supportedInvestmentIncome(&r.before, r.src) {
				supported = false
				break
			}
		}
		if supported {
			return ""
		}
		return investmentIncomeEvidenceReason
	}
	if strings.EqualFold(g.bank.Kind, "transfer") && strings.EqualFold(g.bank.Subtype, "transfer") && !b.transfer(g.FromID) && (creating || target != g.FromID) && !b.transfer(target) {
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
		if r.src.SecurityMovement || r.before.Amount.IsPositive() && (target == 0 || !b.income(target)) {
			return investmentReportLimitReason
		}
	}
	return ""
}

// investmentDescriptionTokens normalizes a sanitized transaction name into
// plain words, including provider forms such as staking_reward or
// non-qualified.
func investmentDescriptionTokens(s string) []string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Fields(b.String())
}

func investmentIncomeWord(token string) bool {
	switch token {
	case "reward", "rewards", "yield", "coupon", "coupons", "distribution", "distributions", "gain", "gains", "earnings":
		return true
	}
	return investmentCategory(token, false) == "income"
}

// Only conflicting evidence can veto a provider income subtype. When the
// description is the only evidence, movement or uncertain wording makes
// an income word insufficient on its own.
func investmentIncomeContradicted(tokens []string, explicitSourceIncome bool) bool {
	for i, token := range tokens {
		switch token {
		case "non":
			if i+1 < len(tokens) && investmentIncomeWord(tokens[i+1]) {
				return true
			}
		case "no", "not", "never", "without",
			"transfer", "transfers", "transferred", "transferring",
			"fee", "fees", "charge", "charges", "charged", "commission", "commissions", "expense", "expenses",
			"refund", "refunds", "refunded", "rebate", "rebates", "reimburse", "reimbursed", "reimbursement",
			"return", "returns", "returned", "reversal", "reversals", "reversed", "reverse", "chargeback", "chargebacks", "clawback", "clawbacks",
			"cancel", "cancelled", "canceled", "cancellation", "void", "voided", "declined", "failed", "failure", "rejected", "reject",
			"correction", "corrections", "corrected", "adjustment", "adjustments", "adjusted", "reclassified", "reclassification",
			"negative", "minus", "loss", "losses", "deduct", "deducted", "deduction", "deductions", "withheld", "withholding",
			"reinvest", "reinvested", "reinvestment", "reinvestments":
			return true
		case "deposit", "deposits", "deposited", "withdrawal", "withdrawals", "withdraw", "withdrawn",
			"contribution", "contributions", "contributed", "redeem", "redeemed", "redemption", "redemptions",
			"buy", "buys", "sell", "sells", "sold", "sale", "sales", "trade", "trades", "trading", "purchase", "purchases", "purchased", "exchange", "exchanged", "rollover", "rollovers",
			"payment", "payments", "repayment", "repayments", "repay", "loan", "loans", "advance", "advances", "financing",
			"cost", "costs", "claim", "claims",
			"ambiguous", "unknown", "unclear", "maybe", "possible", "possibly", "estimated", "estimate",
			"pending", "hold", "holds", "debit", "debits":
			if !explicitSourceIncome {
				return true
			}
		}
	}
	return false
}

// investmentSourceIncome reports whether the provider's own investment cash
// type identifies income. Buy, sell, fee and explicit contribution/withdrawal
// subtypes stay outside this path.
func investmentSourceIncome(src repository.BankCategory) bool {
	kind := strings.ToLower(strings.TrimSpace(src.Kind))
	if kind == "buy" || kind == "sell" || kind == "fee" {
		return false
	}
	subtype := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(src.Subtype, "_", " ")), " "))
	switch investmentCategory(subtype, false) {
	case "income":
		return true
	case "fees-and-charges", "transfer":
		return false
	}
	return subtype == "staking reward" || subtype == "staking rewards"
}

// supportedInvestmentIncome is the shared, row-level judgement used by the
// automatic worker and Organize. Moving a positive uncategorized investment
// inflow to top-level Income is report-safe only when the row is still an
// open flow and the sanitized description (or the provider cash type) gives
// income evidence without a contradicting transfer, fee, refund, reversal or
// negation clue. Direction or an already reviewed timestamp is never enough.
func supportedInvestmentIncome(t *model.Transaction, src repository.BankCategory) bool {
	if t == nil || t.Kind != model.KindFlow || t.CategoryID != nil || value(t.CategorizationMethod) != "" ||
		t.Pending || t.HiddenAt != nil || t.RestoredAfterUserDeleteAt != nil || t.IsTransfer || t.TransferPairID != nil ||
		!t.Amount.IsPositive() {
		return false
	}
	if src.Product != "investment" || strings.TrimSpace(src.Kind+src.Subtype+src.Primary+src.Detailed) == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(src.Kind), "buy") || strings.EqualFold(strings.TrimSpace(src.Kind), "sell") || strings.EqualFold(strings.TrimSpace(src.Kind), "fee") {
		return false
	}
	subtype := strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(src.Subtype, "_", " ")), " "))
	switch investmentCategory(subtype, false) {
	case "fees-and-charges", "transfer":
		return false
	}
	explicitSourceIncome := investmentSourceIncome(src)
	tokens := investmentDescriptionTokens(transactionClassificationName(t))
	if len(tokens) > 0 && investmentIncomeContradicted(tokens, explicitSourceIncome) {
		return false
	}
	if explicitSourceIncome {
		return true
	}
	for _, token := range tokens {
		if investmentIncomeWord(token) {
			return true
		}
	}
	return false
}

// reviewedInvestmentUncategorized recognizes an investment activity that
// sync or an earlier review left reviewed without any category or manual
// choice. It belongs to the existing Organize preview so the owner can see a
// proposal or choose a category; preview itself writes nothing.
func reviewedInvestmentUncategorized(t *model.Transaction, src repository.BankCategory) bool {
	if t == nil || t.Source != "plaid" || t.ReviewedAt == nil || t.CategoryID != nil || value(t.CategorizationMethod) != "" ||
		t.Pending || t.HiddenAt != nil || t.RestoredAfterUserDeleteAt != nil || t.IsTransfer || src.Product != "investment" {
		return false
	}
	if t.Kind != "" && t.Kind != model.KindFlow && t.Kind != model.KindTradeLeg {
		return false
	}
	return t.Kind == model.KindTradeLeg || t.TransferPairID == nil
}

// uncategorizedInvestmentTrade recognizes a complete trade leg that can join
// an ordinary Organize display group. Review state is deliberately not part of
// eligibility: both reviewed and unreviewed legs qualify while their original
// category, review state and provenance stay untouched until explicit apply.
func uncategorizedInvestmentTrade(t *model.Transaction, src repository.BankCategory) bool {
	if t == nil || t.Source != "plaid" || t.CategoryID != nil || value(t.CategorizationMethod) != "" ||
		t.Pending || t.HiddenAt != nil || t.RestoredAfterUserDeleteAt != nil || t.IsTransfer || src.Product != "investment" {
		return false
	}
	return t.Kind == model.KindTradeLeg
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
