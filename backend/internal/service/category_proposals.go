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
func (b *patternBook) needsCategoryReview(g *pattern) bool {
	v := g.verdict
	name := strings.TrimSpace(v.NewName)
	return g.Direction == categorization.AmountSignDebit && g.Count > 1 && name != "" &&
		utf8.RuneCountInString(name) <= MaxCategoryName && (v.Parent == "" || b.canParent(b.slugs[v.Parent])) &&
		!slices.ContainsFunc(b.options, func(o categorization.CategoryOption) bool { return strings.EqualFold(o.Name, name) })
}

func (b *patternBook) findCategoryByName(name string) (int64, bool) {
	var found int64
	for id, c := range b.cats {
		if id == 0 || c.ID == 0 || !strings.EqualFold(c.Name, name) {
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

// Count purchases before filtering unchanged rows. Mixed merchants can be
// reviewed alongside a supported purpose, but cannot establish one alone.
func (b *patternBook) discoverCategories(threshold float64) {
	proposals := map[string]*categoryProposal{}
	for _, g := range b.groups {
		name, parent, newParent := b.missingCategory(g, threshold)
		if name == "" || utf8.RuneCountInString(name) > MaxCategoryName {
			continue
		}
		key := slugify(name)
		prop := proposals[key]
		if prop == nil {
			prop = &categoryProposal{name: name, parent: parent, newParent: newParent}
			proposals[key] = prop
		}
		if prop.parent != parent || prop.newParent != newParent {
			prop.conflict = true
		}
		if !g.mixed {
			prop.count += g.analysisCount()
		}
		prop.groups = append(prop.groups, g)
	}
	for key, prop := range proposals {
		if prop.conflict {
			for _, g := range prop.groups {
				g.proposalConflict = true
			}
			continue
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
		if prop.count < minCount || prop.conflict || b.hasPurpose(key) {
			continue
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
