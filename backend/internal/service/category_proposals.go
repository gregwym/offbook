package service

import (
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func bankPurpose(src repository.BankCategory) string {
	detail, ok := strings.CutPrefix(src.Detailed, src.Primary+"_")
	if !ok || strings.HasPrefix(detail, "OTHER_") {
		return ""
	}
	return cases.Title(language.English).String(strings.ReplaceAll(detail, "_", " "))
}

type categoryProposal struct {
	name      string
	parent    int64
	newParent string
	count     int
	conflict  bool
	groups    []*pattern
}

// Daily runs defer a valid new category for a repeated individual pattern.
// Only the interactive organizer combines evidence across patterns.
// normalizedCategoryKey compares category names by slug and ignores a trailing
// plural s, so "Investment" and "Investments" (and other singular/plural
// spellings) identify the same category for matching and new-parent choice.
func normalizedCategoryKey(name string) string {
	key := slugify(name)
	if len(key) > 1 && strings.HasSuffix(key, "s") {
		key = strings.TrimSuffix(key, "s")
	}
	return key
}

func (b *patternBook) needsCategoryReview(g *pattern) bool {
	v := g.verdict
	name := strings.TrimSpace(v.NewName)
	return g.Direction == categorization.AmountSignDebit && g.Count > 1 && name != "" &&
		utf8.RuneCountInString(name) <= MaxCategoryName && (v.Parent == "" || b.canParent(b.slugs[v.Parent])) &&
		!slices.ContainsFunc(b.options, func(o categorization.CategoryOption) bool {
			return normalizedCategoryKey(o.Name) == normalizedCategoryKey(name)
		})
}

func (b *patternBook) findCategoryByName(name string) (int64, bool) {
	var found int64
	key := normalizedCategoryKey(name)
	for id, c := range b.cats {
		if id == 0 || c.ID == 0 || normalizedCategoryKey(c.Name) != key {
			continue
		}
		if found != 0 && found != id {
			return 0, false
		}
		found = id
	}
	return found, found != 0
}

func (b *patternBook) missingCategory(g *pattern, threshold float64) (string, int64, string) {
	if g.Direction != categorization.AmountSignDebit && !g.isInvestment {
		return "", 0, ""
	}
	if g.fixed && !b.suggestOnly(g) {
		if g.bankDetail != "" && (trusted(g.bank.Confidence) || g.bank.Confidence == "MEDIUM") {
			return g.bankDetail, g.mapped, ""
		}
		return "", 0, ""
	}
	v := g.verdict
	if v == nil || threshold <= 0 || v.Confidence < threshold {
		return "", 0, ""
	}
	// Zero means no listed category fits and the model only named a missing one.
	id := b.cache[g.cacheKey].CategoryID
	from := value(g.rows[0].before.CategoryID)
	if id != 0 && b.cats[id].ID == 0 {
		return "", 0, ""
	}
	if b.since == nil && !g.isInvestment && !g.rows[0].before.Pending {
		if g.mapped != 0 && g.mapped != id || from != 0 && from != id {
			return "", 0, ""
		}
	}
	name := strings.Join(strings.Fields(v.NewName), " ")
	if utf8.RuneCountInString(name) > MaxCategoryName {
		return "", 0, ""
	}
	if g.bankDetail != "" {
		if id == 0 {
			return "", 0, ""
		}
		parent := b.slugs[strings.TrimSpace(v.Parent)]
		if g.bank.Confidence != "MEDIUM" || name != "" && (parent != id || !strings.EqualFold(name, g.bankDetail)) {
			return "", 0, ""
		}
		return g.bankDetail, id, ""
	}
	if name == "" {
		return "", 0, ""
	}
	parentRaw := strings.Join(strings.Fields(v.Parent), " ")
	parent, newParent := int64(0), ""
	if parentRaw != "" {
		if pid := b.slugs[parentRaw]; pid != 0 {
			if !b.canParent(pid) {
				return "", 0, ""
			}
			parent = pid
		} else if pid, ok := b.findCategoryByName(parentRaw); ok {
			if !b.canParent(pid) {
				return "", 0, ""
			}
			parent = pid
		} else {
			if utf8.RuneCountInString(parentRaw) > MaxCategoryName || strings.EqualFold(parentRaw, name) {
				return "", 0, ""
			}
			newParent = parentRaw
		}
	}
	// Ordinary analysis keeps the closest-category relation. Full
	// re-analysis and investment proposals may use any existing root or a
	// missing root proposed together with its child.
	if b.since == nil && !g.isInvestment && id != 0 && newParent == "" && parentRaw != "" && (parent != id && parent != value(b.cats[id].ParentID)) {
		return "", 0, ""
	}
	return name, parent, newParent
}

// proposalChoice is one missing or existing category decision derived from
// current evidence rather than from a model-supplied name alone.
type proposalChoice struct {
	name      string
	parent    int64
	newParent string
	existing  int64
}

type proposalParent struct {
	parent    int64
	newParent string
}

type proposalParentTally struct {
	rows   int
	groups int
	label  string
	raw    string
}

func (b *patternBook) parentChoiceLabel(parent int64, newParent string) string {
	if label := strings.Join(strings.Fields(newParent), " "); label != "" {
		return label
	}
	if parent != 0 {
		if c, ok := b.cats[parent]; ok {
			if label := strings.Join(strings.Fields(c.Name), " "); label != "" {
				return label
			}
		}
	}
	return ""
}

// betterProposalSupport compares parent support by rows first, then by
// groups, then lexicographically by the parent label.
func betterProposalSupport(rows, groups int, label string, bestRows, bestGroups int, bestLabel string, bestSet bool) bool {
	if !bestSet {
		return true
	}
	if rows != bestRows {
		return rows > bestRows
	}
	if groups != bestGroups {
		return groups > bestGroups
	}
	lower, bestLower := strings.ToLower(label), strings.ToLower(bestLabel)
	if lower != bestLower {
		return lower < bestLower
	}
	return label < bestLabel
}

// bestProposalParent selects one parent for entries whose proposed name
// matches, using the same row, group and lexical rules both within one purpose
// pool and when merging the same-name proposals of several pools.
func (b *patternBook) bestProposalParent(entries []proposalEntry, matches func(proposalChoice) bool) (proposalParent, bool) {
	tallies := map[proposalParent]*proposalParentTally{}
	var best proposalParent
	var bestTally proposalParentTally
	found := false
	for _, entry := range entries {
		if !matches(entry.choice) {
			continue
		}
		rawParent := strings.Join(strings.Fields(entry.choice.newParent), " ")
		key := proposalParent{parent: entry.choice.parent, newParent: strings.ToLower(rawParent)}
		tally := tallies[key]
		if tally == nil {
			tally = &proposalParentTally{label: b.parentChoiceLabel(entry.choice.parent, rawParent), raw: rawParent}
			tallies[key] = tally
		}
		tally.rows += voteTotal(entry.g)
		tally.groups++
		if betterProposalSupport(tally.rows, tally.groups, tally.label, bestTally.rows, bestTally.groups, bestTally.label, found) {
			best = proposalParent{parent: entry.choice.parent, newParent: tally.raw}
			bestTally = *tally
			found = true
		}
	}
	if !found {
		return proposalParent{}, false
	}
	// Re-scan so the winner is independent of map order if two keys share a
	// label but differ in parent identity.
	for key, tally := range tallies {
		label := tally.label
		if bestTally.label == label && (key.parent != best.parent || key.newParent != strings.ToLower(best.newParent)) &&
			(key.parent < best.parent || key.parent == best.parent && key.newParent < strings.ToLower(best.newParent)) {
			best = proposalParent{parent: key.parent, newParent: key.newParent}
		}
	}
	return best, true
}

type proposalEntry struct {
	g      *pattern
	choice proposalChoice
}

// proposalPool keeps candidate proposals that share one evidence-based
// purpose, so different model spellings or guessed parents for that purpose
// can be resolved to one consistent recommendation.
type proposalPool struct {
	purpose  string
	entries  []proposalEntry
	existing bool
}

type proposalVote struct {
	groups int
	count  int
}

func voteTotal(g *pattern) int {
	if g == nil || g.mixed {
		return 0
	}
	return g.analysisCount()
}

func betterProposalVote(groups, count int, key string, best proposalVote, bestKey string) bool {
	if groups != best.groups {
		return groups > best.groups
	}
	if count != best.count {
		return count > best.count
	}
	return bestKey == "" || key < bestKey
}

// proposalPurposeKey identifies equivalent purposes from transaction evidence
// already used to group the organizer: direction, original provider kind and
// subtype for investment activity, and merchant plus normalized purpose text
// for ordinary activity. It never looks at the model's proposed category name,
// so synonym spellings cannot split one purpose and distinct purposes cannot
// be merged merely because they share a guessed name.
func proposalPurposeKey(g *pattern) string {
	if g == nil {
		return ""
	}
	if g.isInvestment {
		if _, ok := proposalReinvestmentName(g); ok {
			return digest("investment-evidence", g.Direction, g.bank.Product, "reinvestment")
		}
		kind := proposalEvidenceToken(g.bank.Kind)
		subtype := proposalEvidenceToken(g.bank.Subtype)
		if kind == "transfer" && subtype == "transfer" && !g.investmentPair {
			// Generic provider transfer flows carry their purpose in the
			// transaction name (rewards, interest and cash movements must not
			// share or overwrite one another's model proposal).
			name := g.Merchant
			if len(g.rows) > 0 {
				name = classificationPurposeName(&g.rows[0].before)
			}
			if name == "" {
				name = strings.ToUpper(strings.Join(strings.Fields(g.candidate.TransactionName), " "))
			}
			return digest("investment-evidence", g.Direction, g.bank.Product, kind, subtype, name)
		}
		if kind == "" && subtype == "" && len(g.rows) > 0 {
			name := normalizeInvestmentTradePurpose(transactionClassificationName(&g.rows[0].before))
			return digest("investment-evidence", g.Direction, g.bank.Product, name)
		}
		return digest("investment-evidence", g.Direction, g.bank.Product, kind, subtype)
	}
	if len(g.rows) == 0 {
		return digest("ordinary-evidence", g.Direction, g.Merchant, g.bank.Product, g.bank.Primary, g.bank.Detailed, g.bank.Kind, g.bank.Subtype)
	}
	first := &g.rows[0].before
	name := categorization.NormalizeMerchantKey(first.MerchantName, first.DescriptionClean)
	purpose := classificationPurposeName(first)
	if purpose == "" {
		purpose = strings.ToUpper(strings.Join(strings.Fields(transactionClassificationName(first)), " "))
	}
	if name == "" && purpose == "" {
		return digest("ordinary-evidence", g.Direction, g.Key)
	}
	return digest("ordinary-evidence", g.Direction, name, purpose,
		proposalEvidenceToken(g.bank.Product), proposalEvidenceToken(g.bank.Primary), proposalEvidenceToken(g.bank.Detailed),
		proposalEvidenceToken(g.bank.Kind), proposalEvidenceToken(g.bank.Subtype))
}

func proposalEvidenceToken(s string) string {
	s = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "_", " "))
	return strings.Join(strings.Fields(s), " ")
}

// proposalReinvestmentName recognizes dividend reinvestment from the original
// provider subtype or, for generic trade types, an explicit reinvestment action
// at the start of the normalized transaction description. Its display name is
// derived from that original evidence so a model-supplied generic buy name
// cannot merge it back into ordinary purchases.
func proposalReinvestmentName(g *pattern) (string, bool) {
	if g == nil || !g.isInvestment {
		return "", false
	}
	subtype := proposalEvidenceToken(g.bank.Subtype)
	if proposalReinvestmentSubtype(subtype) {
		return proposalReinvestmentSubtypeLabel(subtype), true
	}
	if !proposalGenericInvestmentType(g.bank.Kind, g.bank.Subtype) {
		return "", false
	}
	description := g.candidate.TransactionName
	if description == "" && len(g.rows) > 0 {
		description = transactionClassificationName(&g.rows[0].before)
	}
	if !proposalReinvestmentDescription(description) {
		return "", false
	}
	return proposalReinvestmentDescriptionLabel(description), true
}

func proposalReinvestmentSubtype(subtype string) bool {
	for _, token := range investmentDescriptionTokens(subtype) {
		if token == "drip" || strings.Contains(token, "reinvest") {
			return true
		}
	}
	return false
}

func proposalReinvestmentSubtypeLabel(subtype string) string {
	tokens := investmentDescriptionTokens(subtype)
	if len(tokens) == 0 {
		return "Dividend Reinvestment"
	}
	if tokens[0] == "drip" {
		return "Dividend Reinvestment"
	}
	if len(tokens) == 1 {
		switch tokens[0] {
		case "reinvest", "reinvested", "reinvesting", "reinvests", "reinvestment", "reinvestments":
			return "Reinvestment"
		}
	}
	return proposalClipCategoryName(cases.Title(language.English).String(strings.Join(tokens, " ")))
}

func proposalGenericInvestmentType(kind, subtype string) bool {
	k := proposalEvidenceToken(kind)
	s := proposalEvidenceToken(subtype)
	if k == "" && s == "" {
		return true
	}
	if k != "" && k != "buy" && k != "trade" {
		return false
	}
	return s == "" || s == "buy" || s == "trade" || s == k
}

func proposalReinvestmentDescription(description string) bool {
	tokens := investmentDescriptionTokens(description)
	if len(tokens) == 0 {
		return false
	}
	if tokens[0] == "drip" || strings.HasPrefix(tokens[0], "reinvest") {
		return true
	}
	return tokens[0] == "dividend" && len(tokens) > 1 &&
		(strings.HasPrefix(tokens[1], "reinvest") || tokens[1] == "drip")
}

func proposalReinvestmentDescriptionLabel(description string) string {
	tokens := investmentDescriptionTokens(description)
	if len(tokens) == 0 {
		return "Dividend Reinvestment"
	}
	if tokens[0] == "drip" || tokens[0] == "dividend" {
		return "Dividend Reinvestment"
	}
	switch tokens[0] {
	case "reinvest", "reinvesting", "reinvests", "reinvestment", "reinvestments":
		return "Reinvestment"
	case "reinvested":
		return "Reinvested"
	}
	return "Dividend Reinvestment"
}

func proposalClipCategoryName(name string) string {
	runes := []rune(strings.Join(strings.Fields(name), " "))
	if len(runes) > MaxCategoryName {
		runes = runes[:MaxCategoryName]
	}
	return strings.TrimSpace(string(runes))
}

func (b *patternBook) matchingExistingCategory(name string, parent int64, newParent string) (int64, bool) {
	if strings.TrimSpace(newParent) != "" {
		return 0, false
	}
	key := normalizedCategoryKey(name)
	var found int64
	for id, c := range b.cats {
		if id == 0 || c.ID == 0 || c.IsReconciliationCategory() {
			continue
		}
		if normalizedCategoryKey(c.Slug) != key && normalizedCategoryKey(c.Name) != key {
			continue
		}
		if parent == 0 {
			if c.ParentID != nil {
				continue
			}
		} else if c.ParentID == nil || *c.ParentID != parent {
			continue
		}
		if found != 0 && found != id {
			return 0, false
		}
		found = id
	}
	return found, found != 0
}

func (b *patternBook) adoptExistingProposal(g *pattern, id int64) {
	if g == nil || id == 0 || b.cats[id].ID == 0 {
		return
	}
	c := b.cats[id]
	g.Create = false
	g.ParentNew = false
	g.newParent = ""
	g.parentID = nil
	g.Parent = ""
	if g.verdict != nil {
		g.verdict.CategorySlug = c.Slug
		g.verdict.NewName = ""
		g.verdict.Parent = ""
	}
	if cached, ok := b.cache[g.cacheKey]; ok {
		cached.CategoryID = id
		b.cache[g.cacheKey] = cached
	}
}

func (b *patternBook) canonicalProposal(pool *proposalPool) (proposalChoice, bool) {
	// Prefer saved category decisions. Only match proposals by name and
	// hierarchy when no group already has an existing-category decision.
	var existing int64
	for _, entry := range pool.entries {
		c := entry.choice
		id := c.existing
		if !pool.existing {
			id, _ = b.matchingExistingCategory(c.name, c.parent, c.newParent)
		}
		if id == 0 {
			continue
		}
		if existing != 0 && existing != id {
			// Keep conflicting decisions separate regardless of vote counts.
			return proposalChoice{existing: -1}, true
		}
		existing = id
	}
	if existing != 0 {
		return proposalChoice{name: b.cats[existing].Name, existing: existing}, true
	}
	// Choose the most supported proposed name for this purpose first, then
	// the most supported parent for that name. Ties are lexical, never map
	// order, so reopening stored results is deterministic.
	type stat struct {
		groups int
		count  int
		raw    string
	}
	nameVotes := map[string]*stat{}
	for _, entry := range pool.entries {
		c := entry.choice
		key := strings.ToLower(strings.Join(strings.Fields(c.name), " "))
		st := nameVotes[key]
		if st == nil {
			st = &stat{raw: c.name}
			nameVotes[key] = st
		}
		st.groups++
		st.count += voteTotal(entry.g)
	}
	bestNameKey := ""
	var bestName proposalVote
	for key, st := range nameVotes {
		if betterProposalVote(st.groups, st.count, key, proposalVote{groups: bestName.groups, count: bestName.count}, bestNameKey) {
			bestName = proposalVote{groups: st.groups, count: st.count}
			bestNameKey = key
		}
	}
	if bestNameKey == "" {
		return proposalChoice{}, false
	}
	choice := proposalChoice{name: nameVotes[bestNameKey].raw}
	if parent, ok := b.bestProposalParent(pool.entries, func(c proposalChoice) bool {
		return strings.ToLower(strings.Join(strings.Fields(c.name), " ")) == bestNameKey
	}); ok {
		choice.parent = parent.parent
		choice.newParent = parent.newParent
	}
	return choice, choice.name != ""
}

// Count purchases before filtering unchanged rows. Mixed merchants can be
// reviewed alongside a supported purpose, but cannot establish one alone.
func (b *patternBook) discoverCategories(threshold float64) {
	pools := map[string]*proposalPool{}
	order := []string{}
	add := func(g *pattern, choice proposalChoice, existing bool) {
		key := proposalPurposeKey(g)
		if key == "" {
			return
		}
		pool := pools[key]
		if pool == nil {
			pool = &proposalPool{purpose: key}
			pools[key] = pool
			order = append(order, key)
		}
		if existing {
			pool.existing = true
		}
		pool.entries = append(pool.entries, proposalEntry{g: g, choice: choice})
	}
	for _, g := range b.groups {
		if g == nil {
			continue
		}
		name, parent, newParent := b.missingCategory(g, threshold)
		if name != "" && utf8.RuneCountInString(name) <= MaxCategoryName {
			choice := proposalChoice{name: name, parent: parent, newParent: newParent}
			if reinvestName, ok := proposalReinvestmentName(g); ok && reinvestName != "" {
				choice.name = reinvestName
			}
			add(g, choice, false)
			continue
		}
		if g.verdict == nil || threshold <= 0 || g.verdict.Confidence < threshold || g.verdict.NewName != "" || g.evidenceOnly {
			continue
		}
		if g.fixed && !b.suggestOnly(g) {
			continue
		}
		slug := strings.TrimSpace(g.verdict.CategorySlug)
		if slug == "" || slug == "transfer" {
			continue
		}
		if id := b.slugs[slug]; id != 0 {
			add(g, proposalChoice{name: b.cats[id].Name, existing: id}, true)
		}
	}

	type canonicalPool struct {
		pool   *proposalPool
		choice proposalChoice
	}
	var missing []canonicalPool
	for _, key := range order {
		pool := pools[key]
		choice, ok := b.canonicalProposal(pool)
		if !ok {
			continue
		}
		if choice.existing != 0 {
			if choice.existing < 0 {
				continue
			}
			for _, entry := range pool.entries {
				b.adoptExistingProposal(entry.g, choice.existing)
			}
			continue
		}
		if id, ok := b.matchingExistingCategory(choice.name, choice.parent, choice.newParent); ok {
			for _, entry := range pool.entries {
				b.adoptExistingProposal(entry.g, id)
			}
			continue
		}
		missing = append(missing, canonicalPool{pool: pool, choice: choice})
	}

	// Normalize new parent spellings across the whole preview: names that
	// differ only by a trailing plural s share one key, and every proposal uses
	// the spelling with the highest support (rows, then groups, then lexical).
	// This keeps e.g. "Investment" rewards under the same new "Investments" root
	// as buy and sell proposals in this pass.
	if len(missing) > 0 {
		type spellingTally struct {
			raw    string
			rows   int
			groups int
		}
		spellings := map[string]map[string]*spellingTally{}
		winners := map[string]string{}
		record := func(raw string, g *pattern) {
			raw = strings.Join(strings.Fields(raw), " ")
			if raw == "" {
				return
			}
			parentKey := normalizedCategoryKey(raw)
			lower := strings.ToLower(raw)
			bucket := spellings[parentKey]
			if bucket == nil {
				bucket = map[string]*spellingTally{}
				spellings[parentKey] = bucket
			}
			tally := bucket[lower]
			if tally == nil {
				tally = &spellingTally{raw: raw}
				bucket[lower] = tally
			}
			tally.rows += voteTotal(g)
			tally.groups++
		}
		for _, result := range missing {
			for _, entry := range result.pool.entries {
				record(entry.choice.newParent, entry.g)
			}
		}
		for parentKey, bucket := range spellings {
			bestLower, bestRaw := "", ""
			bestRows, bestGroups := 0, 0
			for lower, tally := range bucket {
				if betterProposalSupport(tally.rows, tally.groups, lower, bestRows, bestGroups, bestLower, bestRaw != "") {
					bestLower, bestRaw, bestRows, bestGroups = lower, tally.raw, tally.rows, tally.groups
				}
			}
			if bestRaw != "" {
				winners[parentKey] = bestRaw
			}
		}
		for i := range missing {
			result := &missing[i]
			for j := range result.pool.entries {
				entry := &result.pool.entries[j]
				raw := strings.Join(strings.Fields(entry.choice.newParent), " ")
				if raw != "" {
					if canonical := winners[normalizedCategoryKey(raw)]; canonical != "" {
						entry.choice.newParent = canonical
					}
				}
			}
			raw := strings.Join(strings.Fields(result.choice.newParent), " ")
			if raw != "" {
				if canonical := winners[normalizedCategoryKey(raw)]; canonical != "" {
					result.choice.newParent = canonical
				}
			}
		}
	}

	// Combine proposals only after each purpose has one canonical name and
	// parent. Distinct purposes that land on the same name need the same
	// hierarchy, direction and shared support to become one new category;
	// otherwise the ambiguity stays an explicit conflict. Existing categories
	// already adopted above are shared normally and never conflict.
	byName := map[string][]canonicalPool{}
	nameOrder := []string{}
	for _, result := range missing {
		key := slugify(result.choice.name)
		if _, ok := byName[key]; !ok {
			nameOrder = append(nameOrder, key)
		}
		byName[key] = append(byName[key], result)
	}
	for _, nameKey := range nameOrder {
		results := byName[nameKey]
		first := results[0].choice
		directions := map[string]bool{}
		var allEntries []proposalEntry
		for _, result := range results {
			allEntries = append(allEntries, result.pool.entries...)
			for _, entry := range result.pool.entries {
				directions[entry.g.Direction] = true
			}
		}
		if len(directions) > 1 {
			// Only opposite directions keep a shared proposed name in conflict.
			// Name the distinct proposals, or name › parent when the spelling
			// matches, so the conflict is not reduced to one meaningless name.
			namesByLower := map[string]string{}
			name := strings.Join(strings.Fields(first.name), " ")
			for _, result := range results {
				raw := strings.Join(strings.Fields(result.choice.name), " ")
				if raw != "" {
					namesByLower[strings.ToLower(raw)] = raw
				}
			}
			var descriptors []string
			if len(namesByLower) > 1 {
				for _, raw := range namesByLower {
					descriptors = append(descriptors, raw)
				}
				slices.Sort(descriptors)
			} else {
				parentsByLower := map[string]string{}
				for _, result := range results {
					label := b.parentChoiceLabel(result.choice.parent, result.choice.newParent)
					desc := name
					if label != "" {
						desc += " › " + label
					}
					parentsByLower[strings.ToLower(desc)] = desc
				}
				if len(parentsByLower) > 1 {
					for _, desc := range parentsByLower {
						descriptors = append(descriptors, desc)
					}
					slices.Sort(descriptors)
				} else {
					base := name
					if label := b.parentChoiceLabel(first.parent, first.newParent); label != "" {
						base += " › " + label
					}
					byDirection := map[string]string{}
					for _, result := range results {
						for _, entry := range result.pool.entries {
							byDirection[entry.g.Direction] = base + " (" + entry.g.Direction + ")"
						}
					}
					for _, desc := range byDirection {
						descriptors = append(descriptors, desc)
					}
					slices.Sort(descriptors)
				}
			}
			for _, result := range results {
				for _, entry := range result.pool.entries {
					entry.g.proposalConflict = true
					entry.g.proposalConflictNames = descriptors
				}
			}
			continue
		}
		chosenName := first.name
		if len(results) > 1 {
			type nameTally struct {
				raw    string
				rows   int
				groups int
			}
			tallies := map[string]*nameTally{}
			var best nameTally
			bestKey := ""
			for _, entry := range allEntries {
				if slugify(entry.choice.name) != nameKey {
					continue
				}
				raw := strings.Join(strings.Fields(entry.choice.name), " ")
				if raw == "" {
					continue
				}
				key := strings.ToLower(raw)
				tally := tallies[key]
				if tally == nil {
					tally = &nameTally{raw: raw}
					tallies[key] = tally
				}
				tally.rows += voteTotal(entry.g)
				tally.groups++
				if betterProposalSupport(tally.rows, tally.groups, key, best.rows, best.groups, bestKey, bestKey != "") {
					best = *tally
					bestKey = key
				}
			}
			if bestKey != "" {
				chosenName = best.raw
			}
		}
		parent, _ := b.bestProposalParent(allEntries, func(c proposalChoice) bool {
			return slugify(c.name) == nameKey
		})
		prop := &categoryProposal{name: chosenName, parent: parent.parent, newParent: parent.newParent}
		for _, result := range results {
			for _, entry := range result.pool.entries {
				g := entry.g
				if !g.mixed {
					prop.count += g.analysisCount()
				}
				prop.groups = append(prop.groups, g)
			}
		}
		minCount := 2
		invest := prop.newParent != "" || b.since != nil
		if !invest {
			for _, g := range prop.groups {
				if g.isInvestment {
					invest = true
					break
				}
			}
		}
		if invest {
			minCount = 1
		}
		if prop.count < minCount || prop.conflict || b.hasPurpose(nameKey) {
			continue
		}
		verdictParent := prop.newParent
		if verdictParent == "" && prop.parent != 0 {
			verdictParent = b.cats[prop.parent].Slug
		}
		for _, g := range prop.groups {
			g.Create = true
			g.To = prop.name
			// A bank purpose separates this group from the merchant's other
			// uses. Without one, only an uncategorized flow starts selected.
			// A group the owner skipped before never starts selected.
			g.Reliable = !g.skipped && !b.suggestOnly(g) && (!g.mixed || g.bankDetail != "" || g.rows[0].before.CategoryID == nil)
			g.ParentNew = prop.newParent != ""
			g.newParent = prop.newParent
			if prop.newParent != "" {
				g.Parent = prop.newParent
				g.parentID = nil
			} else if prop.parent != 0 {
				g.Parent = b.cats[prop.parent].Name
				g.parentID = &prop.parent
			} else {
				g.Parent = ""
				g.parentID = nil
			}
			if g.verdict != nil {
				g.verdict.NewName = prop.name
				g.verdict.Parent = verdictParent
				g.verdict.CategorySlug = ""
			}
		}
	}
}

func (b *patternBook) hasPurpose(key string) bool {
	for _, c := range b.cats {
		if c.Slug == key || slugify(c.Name) == key {
			return true
		}
	}
	return false
}
