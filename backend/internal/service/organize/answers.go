package organize

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// resolve turns saved answers into suggestions against today's categories.
// The model names missing categories freely, so answers that mean the same
// new category are given one spelling and one parent, and equal questions
// from different accounts get one answer.
func (b *book) resolve() map[string]suggestion {
	out := map[string]suggestion{}
	weight := map[string]int{}
	same := map[string][]string{}
	for _, g := range b.groups {
		a, ok := b.answers[g.question]
		if !ok || a.Unusable || !g.ask {
			continue
		}
		weight[g.question] += len(g.items)
		if _, done := out[g.question]; done {
			continue
		}
		out[g.question] = b.read(a)
		r := g.first()
		key := digest(r.trade(), r.Amount.IsNegative(), words(g.merchant), words(transactionName(&r.Transaction)), r.bank.Detailed, r.bank.Kind, r.bank.Subtype)
		same[key] = append(same[key], g.question)
	}
	questions := make([]string, 0, len(out))
	for q := range out {
		questions = append(questions, q)
	}
	slices.Sort(questions)
	// One spelling per new category name, then one parent per name.
	parentNames, names, parents := vote{}, vote{}, vote{}
	for _, q := range questions {
		if s := out[q]; s.creates() {
			parentNames.add(nameKey(s.newParent), s.newParent, weight[q])
			names.add(nameKey(s.name), s.name, weight[q])
		}
	}
	type parent struct {
		id   int64
		name string
	}
	byLabel := map[string]parent{}
	for _, q := range questions {
		if s := out[q]; s.creates() {
			if s.newParent != "" {
				s.newParent = parentNames.winner(nameKey(s.newParent))
			}
			label := s.newParent
			if s.parent != 0 {
				label = b.cats.byID[s.parent].Name
			}
			byLabel[label] = parent{s.parent, s.newParent}
			parents.add(nameKey(s.name), label, weight[q])
		}
	}
	for _, q := range questions {
		if s := out[q]; s.creates() {
			key := nameKey(s.name)
			p := byLabel[parents.winner(key)]
			s.name, s.parent, s.newParent = names.winner(key), p.id, p.name
			out[q] = s
		}
	}
	for _, group := range same {
		if len(group) < 2 {
			continue
		}
		best := slices.MaxFunc(group, func(x, y string) int {
			return cmp.Or(cmp.Compare(boolInt(out[x].category != 0), boolInt(out[y].category != 0)),
				cmp.Compare(out[x].confidence, out[y].confidence), cmp.Compare(weight[x], weight[y]), cmp.Compare(y, x))
		})
		for _, q := range group {
			if !out[best].empty() {
				out[q] = out[best]
			}
		}
	}
	return out
}

// read turns one answer into a suggestion. A new name that already exists in
// the same place is that category.
func (b *book) read(a model.ClassificationAnswer) suggestion {
	s := suggestion{source: fromAI, confidence: a.Confidence, reason: a.Reason}
	if id := value(a.CategoryID); id != 0 {
		if _, ok := b.cats.byID[id]; ok {
			s.category = id
		}
		return s
	}
	name, parentName := squash(a.NewName), squash(a.NewParent)
	if name == "" || utf8.RuneCountInString(name) > service.MaxCategoryName {
		return s
	}
	if parentName != "" {
		parent := b.cats.bySlug[parentName]
		if parent == 0 {
			parent = b.cats.find(parentName, 0)
		}
		switch {
		case parent != 0:
			if v := b.cats.byID[parent]; v.ParentID != nil {
				parent = *v.ParentID
			}
			if b.cats.canParent(parent) {
				s.parent = parent
			}
		case nameKey(parentName) != nameKey(name) && utf8.RuneCountInString(parentName) <= service.MaxCategoryName:
			s.newParent = parentName
		}
	}
	if s.newParent == "" {
		if id := b.cats.find(name, s.parent); id != 0 {
			s.category = id
			return s
		}
		if s.parent != 0 && nameKey(b.cats.byID[s.parent].Name) == nameKey(name) {
			s.category = s.parent
			s.parent = 0
			return s
		}
	}
	s.name = name
	return s
}

// vote picks the most used spelling per key; ties go to the first in
// alphabetical order, so reopening gives the same result.
type vote map[string]map[string]int

func (v vote) add(key, spelling string, n int) {
	if v[key] == nil {
		v[key] = map[string]int{}
	}
	v[key][spelling] += n
}

func (v vote) winner(key string) string {
	best, most := "", 0
	for spelling, n := range v[key] {
		if n > most || n == most && spelling < best {
			best, most = spelling, n
		}
	}
	return best
}

// settledSummary tells the model what it already suggested, so later batches
// reuse the same categories.
func (b *book) settledSummary() []categorization.ProposalSummary {
	counts := map[categorization.ProposalSummary]int{}
	seen := map[string]bool{}
	for _, g := range b.groups {
		a, ok := b.answers[g.question]
		if !ok || !g.ask || a.Unusable || seen[g.question] {
			continue
		}
		seen[g.question] = true
		p := categorization.ProposalSummary{Name: squash(a.NewName), Parent: squash(a.NewParent)}
		if p.Name == "" {
			p = categorization.ProposalSummary{Category: b.cats.byID[value(a.CategoryID)].Slug}
		}
		if p.Name != "" || p.Category != "" {
			counts[p] += len(g.items)
		}
	}
	out := make([]categorization.ProposalSummary, 0, len(counts))
	for p, n := range counts {
		p.Count = n
		out = append(out, p)
	}
	slices.SortFunc(out, func(x, y categorization.ProposalSummary) int {
		return cmp.Or(cmp.Compare(boolInt(y.Name != ""), boolInt(x.Name != "")), cmp.Compare(y.Count, x.Count),
			strings.Compare(x.Name+x.Category, y.Name+y.Category), strings.Compare(x.Parent, y.Parent))
	})
	return out[:min(len(out), 24)]
}
