package service

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// The preview shows how many unreviewed transactions remain after applying.
type ReviewInbox struct {
	Total int `json:"total"`
}

func (s *CategorizationRuleService) reviewInbox(ctx context.Context, uid int64) (*ReviewInbox, error) {
	rows, err := repository.ReviewRows(ctx, s.db, uid)
	if err != nil {
		return nil, err
	}
	return &ReviewInbox{Total: len(rows)}, nil
}

func organizerSource(source string) bool {
	switch source {
	case "plaid", "csv", "pdf", "photo", "manual":
		return true
	}
	return false
}

// reviewOnlyGroups adds explicit review-only entries for unreviewed inbox rows
// that the normal categorization scope deliberately does not read. The scope
// conditions mirror ListForCategorizationScope(CategorizationScopeOrganize):
// pending, split, hidden, restored or unsupported-source rows are excluded
// there, never filled in from whatever is left over after decisions. These
// groups only settle review and never enter analysis, rules or suggestions.
func (s *CategorizationRuleService) addReviewOnlyGroups(ctx context.Context, uid int64, b *patternBook) error {
	rows, err := repository.ReviewRows(ctx, s.db, uid)
	if err != nil {
		return err
	}
	splits, err := repository.SplitTransactionIDs(ctx, s.db, uid)
	if err != nil {
		return err
	}
	byPurpose := map[string]*pattern{}
	var order []string
	symbols := map[int64]string{}
	for i := range rows {
		t := rows[i]
		if t.ReviewedAt != nil {
			continue
		}
		var states []string
		excluded := splits[t.ID] || t.HiddenAt != nil || t.RestoredAfterUserDeleteAt != nil || !organizerSource(t.Source)
		// Ordinary uncategorized pending purchases with a usable name are
		// covered by the main organizer scan for explicit analysis. Other
		// pending rows (categorized, unnamed, split, hidden, restored or
		// unsupported) stay review-only as before.
		hasName := strings.TrimSpace(value(t.MerchantName)) != ""
		if !hasName {
			hasName = transactionClassificationName(&t) != ""
		}
		mainPending := b.config != nil && t.Pending && t.Kind == model.KindFlow && t.CategoryID == nil && t.CategorizationMethod == nil && hasName
		if !excluded && mainPending {
			continue
		}
		if t.Pending {
			states = append(states, "Pending")
		}
		if splits[t.ID] {
			states = append(states, "Split")
		}
		if t.HiddenAt != nil {
			states = append(states, "Hidden")
		}
		if t.RestoredAfterUserDeleteAt != nil {
			states = append(states, "Restored")
		}
		if !organizerSource(t.Source) {
			states = append(states, "Unsupported source")
		}
		if len(states) == 0 {
			continue
		}
		status := strings.Join(states, " · ")
		name := categorization.NormalizeMerchantKey(t.MerchantName, t.DescriptionClean)
		direction := categorization.AmountSignCredit
		if t.Amount.IsNegative() {
			direction = categorization.AmountSignDebit
		}
		cat := value(t.CategoryID)
		purpose := digest(t.AccountID, t.AssetID, t.Source, direction, name, cat, value(t.CategorizationMethod), status)
		if name == "" {
			purpose = digest(purpose, t.ID)
			name = "Unidentified"
		}
		g := byPurpose[purpose]
		if g == nil {
			symbol, ok := symbols[t.AssetID]
			if !ok {
				a, err := repository.NewAssetRepository(s.db).GetByID(ctx, t.AssetID)
				if err != nil {
					return err
				}
				symbol = a.Symbol
				symbols[t.AssetID] = symbol
			}
			g = &pattern{
				PatternGroup: PatternGroup{
					Merchant: name, Direction: direction, AccountID: t.AccountID, Source: t.Source,
					Symbol: symbol, From: b.cats[cat].Name, To: b.cats[cat].Name,
					Review: true, ReviewOnly: true, Status: status, NoSuggestion: true,
					MarksReviewed: true, FromID: cat, Reason: markOnlyReason(status, t.Pending, cat),
					BudgetFrom: b.budget(cat), BudgetTo: b.budget(cat),
				},
				mapped: 0, fixed: true,
			}
			byPurpose[purpose] = g
			order = append(order, purpose)
		}
		symbol := symbols[t.AssetID]
		g.rows = append(g.rows, patternRow{before: t, after: t, symbol: symbol})
		g.Count++
		g.Unreviewed++
		g.Amount = g.Amount.Add(t.Amount)
		if g.Sample == "" {
			g.Sample = t.TransactionDate.Format("2006-01-02") + " · " + t.Amount.String() + " " + symbol
		}
	}
	for _, purpose := range order {
		g := byPurpose[purpose]
		state := make([]any, 0, len(g.rows)*9+1)
		for i := range g.rows {
			r := &g.rows[i]
			state = append(state, r.before.ID, r.before.UpdatedAt, value(r.before.ReviewedAt),
				value(r.before.CategoryID), value(r.before.CategorizationMethod), r.before.Pending,
				value(r.before.HiddenAt), value(r.before.RestoredAfterUserDeleteAt), splits[r.before.ID])
		}
		g.Key = digest(purpose, state)
		b.groups = append(b.groups, g)
	}
	return nil
}

// markOnlyReason explains why a review-only entry cannot take a category.
// An ordinary uncategorized pending expense is waiting for the bank, not for
// an analysis retry or a review tick.
func markOnlyReason(status string, pending bool, category int64) string {
	if pending && category == 0 && status == "Pending" {
		return "Pending · waiting for the bank to post; not sent for analysis while pending; marks reviewed only"
	}
	return status + " · marks reviewed only"
}

// An unrelated use of the merchant still requires opt-in. Only collapse
// confidence levels when the destination and the independent evidence agree.
func (b *patternBook) annotateBankPurpose(g *pattern, threshold float64) {
	if !g.Review || !g.MarksReviewed || g.conflictingChoices || g.bank.Product != "bank" || g.mapped == 0 {
		return
	}
	if g.FromID != 0 && g.FromID != g.mapped || !g.Create && g.ToID != g.mapped {
		return
	}
	agrees := g.bank.Confidence == "MEDIUM" && threshold > 0 && g.verdict != nil &&
		g.verdict.Confidence >= threshold && b.cache[g.cacheKey].CategoryID == g.mapped
	if !trusted(g.bank.Confidence) && !agrees {
		return
	}
	g.Purpose = bankPurpose(g.bank)
	if g.Purpose == "" {
		return
	}
	if g.mixed && !g.Create {
		g.Reason = "This merchant has several uses. Confirm just this bank purpose."
	}
}

// Keep provider caches granular. Join decisions only after resolving
// destinations and include every member in stale-preview and skip checks.
func (b *patternBook) decisions(threshold float64, daily bool) {
	decisions := b.groups[:0]
	for _, g := range b.groups {
		if g.evidenceOnly || !b.propose(g, threshold, daily) {
			continue
		}
		if daily {
			decisions = append(decisions, g)
			continue
		}
		g.CanKeep = g.Review && g.MarksReviewed && g.FromID != 0 && !manualCategory(&g.rows[0].before) &&
			slices.ContainsFunc(b.options, func(o categorization.CategoryOption) bool { return o.ID == g.FromID })
		b.annotateBankPurpose(g, threshold)
		decisions = append(decisions, g)
	}
	b.groups = decisions
}

func normalizedDecisionMerchant(g *pattern) (string, bool) {
	name := g.Merchant
	if g.isInvestment && g.investmentPair {
		if tradeName := normalizeInvestmentTradePurpose(name); tradeName != "" {
			name = tradeName
		}
	}
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" || key == "unidentified" || strings.HasPrefix(key, "unidentified #") {
		return "", false
	}
	return key, true
}

// merchantDecisionKey is the display grouping key: normalized merchant name
// plus the decision outcome, independent of account, direction, description
// spelling, pending state and original category.
func merchantDecisionKey(g *pattern) string {
	name, ok := normalizedDecisionMerchant(g)
	if !ok {
		return ""
	}
	return digest(name, g.ToID, g.To, value(g.parentID), g.Parent, g.ParentNew, g.Create, g.Review, g.ReviewOnly,
		g.NoSuggestion, g.Limitation, g.ChangesTags)
}

// mergeMerchantDecisions joins groups that ask the owner the same question.
// Provider caches and analysis tasks stay per input; only the display groups
// coalesce, so adding a member keeps every member in stale-preview, skip and
// apply checks.
func mergeMerchantDecisions(groups []*pattern) []*pattern {
	merged := make(map[string]*pattern)
	out := make([]*pattern, 0, len(groups))
	for _, g := range groups {
		key := merchantDecisionKey(g)
		if key == "" {
			out = append(out, g)
			continue
		}
		prior := merged[key]
		if prior == nil {
			merged[key] = g
			out = append(out, g)
			continue
		}
		fromMixed := prior.FromMixed || g.FromMixed || prior.FromID != g.FromID
		prior.rows = append(prior.rows, g.rows...)
		prior.Count += g.Count
		prior.Unreviewed += g.Unreviewed
		prior.Amount = prior.Amount.Add(g.Amount)
		prior.Key = digest(prior.Key, g.Key)
		prior.skipped = prior.skipped || g.skipped
		prior.MarksReviewed = prior.MarksReviewed || g.MarksReviewed
		prior.ChangesCategory = prior.ChangesCategory || g.ChangesCategory
		prior.ChangesTags = prior.ChangesTags || g.ChangesTags
		prior.FromMixed = fromMixed
		prior.CanKeep = prior.CanKeep && g.CanKeep && prior.FromID == g.FromID && !fromMixed
		if prior.Confidence == 0 || g.Confidence == 0 {
			prior.Confidence = 0
		} else if g.Confidence < prior.Confidence {
			prior.Confidence = g.Confidence
		}
		if g.Evidence != "" && !slices.Contains(strings.Split(prior.Evidence, " · "), g.Evidence) {
			if prior.Evidence == "" {
				prior.Evidence = g.Evidence
			} else {
				prior.Evidence += " · " + g.Evidence
			}
		}
		if prior.verdict == nil && g.verdict != nil {
			prior.verdict = g.verdict
		}
	}
	// Never describe a group that contains an unreviewed pair as reviewed.
	for _, g := range out {
		if !strings.Contains(g.Reason, "Reviewed investment activity") {
			continue
		}
		for i := range g.rows {
			if g.rows[i].before.ReviewedAt == nil {
				g.Reason = "No reliable match"
				break
			}
		}
	}
	return out
}

// suggestedTarget is the actual category suggestion a group offers. Groups
// with no category suggestion (review-only, no-suggestion, enter-only or tag
// only) never create a merchant conflict.
func suggestedTarget(g *pattern) (string, bool) {
	if g.ReviewOnly || g.NoSuggestion || (!g.Create && !g.ChangesCategory) {
		return "", false
	}
	to := strings.TrimSpace(g.To)
	if to == "" {
		return "", false
	}
	return digest(g.ToID, to, value(g.parentID), strings.TrimSpace(g.Parent)), true
}

// markMerchantConflicts flags groups whose merchant has more than one distinct
// suggested category target. Differences only in limitation, tags, review
// state or missing suggestions are not conflicts.
func markMerchantConflicts(groups []*pattern) {
	targets := map[string]map[string]bool{}
	for _, g := range groups {
		name, ok := normalizedDecisionMerchant(g)
		if !ok {
			continue
		}
		target, ok := suggestedTarget(g)
		if !ok {
			continue
		}
		if targets[name] == nil {
			targets[name] = map[string]bool{}
		}
		targets[name][target] = true
	}
	for _, g := range groups {
		name, ok := normalizedDecisionMerchant(g)
		if !ok || len(targets[name]) < 2 {
			continue
		}
		if _, ok := suggestedTarget(g); ok {
			g.Conflict = true
		}
	}
}

func transactionRowDisplayName(t *model.Transaction) string {
	for _, p := range []*string{t.MerchantName, t.DescriptionClean, t.Description} {
		if p != nil {
			if s := strings.TrimSpace(*p); s != "" {
				return s
			}
		}
	}
	return ""
}

func transactionRowBankDescription(t *model.Transaction) string {
	if t.Description == nil {
		return ""
	}
	raw := strings.TrimSpace(*t.Description)
	if raw == "" || strings.EqualFold(raw, transactionRowDisplayName(t)) {
		return ""
	}
	return raw
}

func (g *pattern) previewTransactionRow(r *patternRow, amount decimal.Decimal) PatternTransaction {
	t := &r.before
	var categoryID *int64
	if t.CategoryID != nil {
		id := *t.CategoryID
		categoryID = &id
	}
	currency := r.symbol
	if currency == "" {
		currency = g.Symbol
	}
	if currency == "" {
		currency = "USD"
	}
	return PatternTransaction{
		ID:              t.ID,
		Date:            t.TransactionDate.Format("2006-01-02"),
		Name:            transactionRowDisplayName(t),
		BankDescription: transactionRowBankDescription(t),
		Amount:          amount,
		Currency:        currency,
		AccountID:       t.AccountID,
		CategoryID:      categoryID,
	}
}

func (g *pattern) previewTransactions() []PatternTransaction {
	out := make([]PatternTransaction, 0, len(g.rows))
	if g.investmentPair && len(g.rows) > 0 {
		// Mirror the pair count/amount calculation: one preview row per
		// complete trade, using its cash leg when present.
		type pairInfo struct {
			cash  *patternRow
			first *patternRow
			sum   decimal.Decimal
		}
		pairs := map[string]*pairInfo{}
		order := make([]string, 0, len(g.rows)/2)
		for i := range g.rows {
			r := &g.rows[i]
			key := r.pairKey
			if key == "" {
				key = fmt.Sprintf("row:%d", r.before.ID)
			}
			p := pairs[key]
			if p == nil {
				p = &pairInfo{}
				pairs[key] = p
				order = append(order, key)
			}
			p.sum = p.sum.Add(r.before.Amount)
			if p.first == nil {
				p.first = r
			}
			if p.cash == nil && r.src.Product == "investment" && !r.src.SecurityMovement {
				p.cash = r
			}
		}
		for _, key := range order {
			p := pairs[key]
			chosen := p.cash
			amount := p.sum
			if chosen != nil {
				amount = chosen.before.Amount
			} else {
				chosen = p.first
			}
			out = append(out, g.previewTransactionRow(chosen, amount))
		}
	} else {
		for i := range g.rows {
			r := &g.rows[i]
			out = append(out, g.previewTransactionRow(r, r.before.Amount))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date > out[j].Date
		}
		return out[i].ID > out[j].ID
	})
	return out
}
