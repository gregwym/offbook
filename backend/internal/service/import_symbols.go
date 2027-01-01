package service

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// A company can change its ticker. Then a file sells under one symbol what it
// bought under another, and the two are one asset. Only the names tell that, so
// AI reads them; the numbers decide whether to follow it (ADR 0032).

// SymbolRename is a symbol of a file whose lines go to another symbol.
type SymbolRename struct {
	Symbol string `json:"symbol"`
	To     string `json:"to"`
	// Old and Now say which of the two the security goes by today, if known.
	Old string `json:"old,omitempty"`
	Now string `json:"now,omitempty"`
	// Merged is false for a pair that AI read but the numbers do not need.
	Merged bool `json:"merged"`
	FromAI bool `json:"from_ai,omitempty"`
}

// Oversold is a security that an import takes below zero.
type Oversold struct {
	Symbol string          `json:"symbol"`
	After  decimal.Decimal `json:"after"`
	// Settled: the owner said that this is right.
	Settled bool `json:"settled,omitempty"`
	// Same are the symbols that hold enough to be the same security.
	Same []SymbolRename `json:"same,omitempty"`
}

// booked reports whether the ledger has entries under a symbol.
func (b accountBook) booked(symbol string) bool {
	return slices.ContainsFunc(b.Rows, func(t model.Transaction) bool { return b.Symbols[t.AssetID] == symbol })
}

// labelledMoney is the asset that a connection booked a coin under as if it were
// a currency, or 0. The account keeps one asset for it, so the lines of a file
// belong there too. The account's own currency is money and no coin.
func (b accountBook) labelledMoney(symbol string, currency int64) int64 {
	var found int64
	for id, s := range b.Symbols {
		if s != symbol {
			continue
		}
		if !b.Money[id] || id == currency {
			return 0
		}
		found = id
	}
	return found
}

// merge says which of two symbols takes the lines of the other: the one of
// today, unless only the other has entries already. Two symbols that both have
// some stay apart, because an import moves no entry to another asset.
func (b accountBook) merge(old, now string) (SymbolRename, bool) {
	out := SymbolRename{Symbol: old, To: now, Old: old, Now: now, Merged: true}
	if b.booked(old) {
		out.Symbol, out.To = now, old
		return out, !b.booked(now)
	}
	return out, true
}

// renames lists the symbols of a file that stand for another one: what the
// owner chose in this preview, or else what an earlier file was imported as.
func (b accountBook) renames(ext *ingestion.Extraction, choices map[string]string) ([]SymbolRename, map[string]string) {
	to := map[string]string{}
	for _, e := range b.Links {
		if e.Source != "csv" || e.Original.Symbol == "" || e.AssetID == 0 {
			continue
		}
		if symbol := b.Symbols[e.AssetID]; symbol != "" && symbol != e.Original.Symbol && !b.booked(e.Original.Symbol) {
			to[e.Original.Symbol] = symbol
		}
	}
	for from, symbol := range choices {
		if symbol = strings.ToUpper(strings.TrimSpace(symbol)); symbol != "" {
			to[strings.ToUpper(strings.TrimSpace(from))] = symbol
		}
	}
	maps.DeleteFunc(to, func(from, symbol string) bool {
		return from == symbol || !slices.ContainsFunc(ext.Rows, func(r ingestion.ParsedRow) bool { return r.Symbol == from })
	})
	for from := range to { // a security can change its symbol twice
		for range to {
			if next := to[to[from]]; next != "" && next != from {
				to[from] = next
			}
		}
	}
	var out []SymbolRename
	for _, from := range slices.Sorted(maps.Keys(to)) {
		out = append(out, SymbolRename{Symbol: from, To: to[from], Merged: true})
	}
	return out, to
}

// crumb is what adding up rounded units can leave of a holding that was sold: a
// millionth of a unit. It is our own choice.
var crumb = decimal.New(-1, -6)

// oversold lists the securities of a file that end below zero, with those that
// hold enough to be the same one under another symbol.
func (b accountBook) oversold(moved []AssetMove, lines []importLine, choices map[string]string) []Oversold {
	after := map[string]decimal.Decimal{}
	for _, t := range b.Rows {
		if symbol := b.Symbols[t.AssetID]; symbol != "" && !b.Money[t.AssetID] {
			after[symbol] = after[symbol].Add(t.Amount)
		}
	}
	securities := map[string]bool{}
	for symbol := range after {
		securities[symbol] = true
	}
	for _, l := range lines {
		if l.result.Symbol != "" {
			securities[l.result.Symbol] = true
		}
	}
	var out []Oversold
	for _, m := range moved {
		if securities[m.Symbol] {
			after[m.Symbol] = m.After
		}
	}
	for _, m := range moved {
		if !securities[m.Symbol] || m.After.GreaterThan(crumb) || m.Before.IsNegative() {
			continue
		}
		o := Oversold{Symbol: m.Symbol, After: m.After, Settled: strings.EqualFold(choices[m.Symbol], m.Symbol)}
		for _, other := range slices.Sorted(maps.Keys(after)) {
			if other == m.Symbol || after[other].Add(m.After).IsNegative() {
				continue
			}
			if same, ok := b.merge(other, m.Symbol); ok {
				o.Same = append(o.Same, same)
			}
		}
		out = append(out, o)
	}
	return out
}

// previewSymbols previews a file with what AI read about its securities, and
// returns the review that says so. Two symbols become one only if none ends below
// zero together, and either one of them would alone or trades that the ledger has
// under the other symbol are found; other pairs are listed for the owner. A type
// is used only for a symbol that nothing else settles.
func (s *TransactionService) previewSymbols(ctx context.Context, userID, accountID int64, ext *ingestion.Extraction, categories map[string]int64, kinds map[string]string, same []ingestion.SameSecurity) (*ImportResult, ImportReview, error) {
	review := s.review
	look := func(r ImportReview) (*ImportResult, error) {
		return s.Reviewing(r).importStatement(ctx, userID, accountID, ext, false, nil, categories)
	}
	res, err := look(review)
	if err != nil {
		return nil, review, err
	}
	below := func(r *ImportResult, symbols ...string) bool {
		return slices.ContainsFunc(r.Oversold, func(o Oversold) bool { return slices.Contains(symbols, o.Symbol) })
	}
	var pairs []SymbolRename
	if len(same) > 0 {
		b, err := s.readAccountBook(ctx, userID, accountID, false)
		if err != nil {
			return nil, review, err
		}
		for _, p := range same {
			m, ok := b.merge(p.Old, p.Now)
			if !ok {
				continue
			}
			m.FromAI, m.Merged = true, false
			if to, chosen := review.Symbols[m.Symbol]; chosen {
				m.Merged = to == m.To
				pairs = append(pairs, m)
				continue
			}
			next := review
			next.Symbols = with(review.Symbols, m.Symbol, m.To)
			together, err := look(next)
			if err != nil {
				return nil, review, err
			}
			if !below(together, m.Symbol, m.To) && (below(res, m.Symbol, m.To) || together.DuplicateCount > res.DuplicateCount) {
				review, res, m.Merged = next, together, true
			}
			pairs = append(pairs, m)
		}
	}
	fromAI := map[string]bool{}
	for _, t := range res.AssetTypes {
		if kind := assetKindChoice(kinds, t.Symbol); t.Kind == "" && kind != "" {
			review.AssetKinds = with(review.AssetKinds, t.Symbol, kind)
			fromAI[t.Symbol] = true
		}
	}
	if len(fromAI) > 0 {
		if res, err = look(review); err != nil {
			return nil, review, err
		}
	}
	for i := range res.AssetTypes {
		res.AssetTypes[i].FromAI = fromAI[res.AssetTypes[i].Symbol]
	}
	res.Renames = slices.DeleteFunc(res.Renames, func(r SymbolRename) bool {
		return slices.ContainsFunc(pairs, func(p SymbolRename) bool { return p.Symbol == r.Symbol })
	})
	res.Renames = append(res.Renames, pairs...)
	return res, review, nil
}

// with is a copy of m that also has the value of key.
func with[K comparable, V any](m map[K]V, key K, value V) map[K]V {
	out := make(map[K]V, len(m)+1)
	maps.Copy(out, m)
	out[key] = value
	return out
}
