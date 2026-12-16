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
	name     string
	parent   int64
	count    int
	conflict bool
	groups   []*pattern
}

// Daily runs defer a valid new category for a repeated individual pattern.
// Only the interactive organizer combines evidence across patterns.
func (b *patternBook) needsCategoryReview(g *pattern) bool {
	v := g.verdict
	name := strings.TrimSpace(v.NewName)
	return g.Direction == categorization.AmountSignDebit && g.Count > 1 && name != "" &&
		utf8.RuneCountInString(name) <= MaxCategoryName && (v.Parent == "" || b.canParent(b.slugs[v.Parent])) &&
		!slices.ContainsFunc(b.options, func(o categorization.CategoryOption) bool { return strings.EqualFold(o.Name, name) })
}

func (b *patternBook) missingCategory(g *pattern, threshold float64) (string, int64) {
	if g.Direction != categorization.AmountSignDebit {
		return "", 0
	}
	if g.fixed && !b.suggestOnly(g) {
		if g.bankDetail != "" && (trusted(g.bank.Confidence) || g.bank.Confidence == "MEDIUM") {
			return g.bankDetail, g.mapped
		}
		return "", 0
	}
	v := g.verdict
	if v == nil || threshold <= 0 || v.Confidence < threshold {
		return "", 0
	}
	id := b.cache[g.cacheKey].CategoryID
	from := value(g.rows[0].before.CategoryID)
	if b.cats[id].ID == 0 || g.mapped != 0 && g.mapped != id || from != 0 && from != id {
		return "", 0
	}
	name := strings.Join(strings.Fields(v.NewName), " ")
	parent := b.slugs[v.Parent]
	if g.bankDetail != "" {
		if g.bank.Confidence != "MEDIUM" || name != "" && (parent != id || !strings.EqualFold(name, g.bankDetail)) {
			return "", 0
		}
		return g.bankDetail, id
	}
	// The closest existing category can be a sibling of the proposed child.
	if v.Parent != "" && (!b.canParent(parent) || parent != id && parent != value(b.cats[id].ParentID)) {
		return "", 0
	}
	return name, parent
}

// Count purchases before filtering unchanged rows. Mixed merchants can be
// reviewed alongside a supported purpose, but cannot establish one alone.
func (b *patternBook) discoverCategories(threshold float64) {
	proposals := map[string]*categoryProposal{}
	for _, g := range b.groups {
		name, parent := b.missingCategory(g, threshold)
		if name == "" || utf8.RuneCountInString(name) > MaxCategoryName {
			continue
		}
		key := slugify(name)
		prop := proposals[key]
		if prop == nil {
			prop = &categoryProposal{name: name, parent: parent}
			proposals[key] = prop
		}
		if prop.parent != parent {
			prop.conflict = true
		}
		if !g.mixed {
			prop.count += g.Count
		}
		prop.groups = append(prop.groups, g)
	}
	for key, prop := range proposals {
		if prop.count < 2 || prop.conflict || b.hasPurpose(key) {
			continue
		}
		for _, g := range prop.groups {
			g.Create = true
			g.To = prop.name
			// A bank purpose separates this group from the merchant's other
			// uses. Without one, only an uncategorized flow starts selected.
			// A group the owner skipped before never starts selected.
			g.Reliable = !g.skipped && !b.suggestOnly(g) && (!g.mixed || g.bankDetail != "" || g.rows[0].before.CategoryID == nil)
			if prop.parent != 0 {
				g.Parent = b.cats[prop.parent].Name
				g.parentID = &prop.parent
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
