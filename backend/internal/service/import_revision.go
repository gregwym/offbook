package service

import (
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

type ImportReceipt struct {
	Review  ImportReview    `json:"review"`
	JobID   int64           `json:"-"`
	Undone  bool            `json:"-"`
	Version string          `json:"version"`
	Booked  []BookedEntry   `json:"booked,omitempty"`
	Changes []OpeningChange `json:"changes,omitempty"`
	Removed []int64         `json:"removed,omitempty"`
	Undo    []OpeningChange `json:"undo,omitempty"`
	// Covers is the period of a card statement. LeftOut are the entries it
	// does not list that stopped counting, and Kept those the owner wants to
	// count anyway.
	Covers  *StatementPeriod `json:"covers,omitempty"`
	LeftOut []int64          `json:"left_out,omitempty"`
	Kept    []int64          `json:"kept,omitempty"`
	// OpeningBefore is the owner-confirmed opening a printed statement
	// replaced, so undoing that statement restores it.
	OpeningBefore *OpeningSnapshot `json:"opening_before,omitempty"`
}

type OpeningSnapshot struct {
	ID                    int64           `json:"id"`
	AssetID               int64           `json:"asset_id"`
	Amount                decimal.Decimal `json:"amount"`
	Day                   time.Time       `json:"day"`
	Source                string          `json:"source,omitempty"`
	Description           *string         `json:"description,omitempty"`
	ImportJobID           *int64          `json:"import_job_id,omitempty"`
	AcknowledgedAt        *time.Time      `json:"acknowledged_at,omitempty"`
	AcknowledgedNote      *string         `json:"acknowledged_note,omitempty"`
	CausedByObservationID *int64          `json:"caused_by_observation_id,omitempty"`
}

type BookedEntry struct {
	ID        int64     `json:"id"`
	Updated   time.Time `json:"updated"`
	OpeningID int64     `json:"opening_id,omitempty"`
	Anchor    time.Time `json:"anchor,omitempty"`
}

type Revision struct {
	ID     int64           `json:"id"`
	Day    time.Time       `json:"day"`
	Before decimal.Decimal `json:"before"`
	After  decimal.Decimal `json:"after"`
}

type OpeningChange struct {
	Revision
	AssetID     int64              `json:"asset_id"`
	Symbol      string             `json:"symbol,omitempty"`
	Start       time.Time          `json:"start"`
	Anchor      time.Time          `json:"anchor"`
	Proof       string             `json:"proof,omitempty"`
	Blocked     string             `json:"blocked,omitempty"`
	Adjustments []AdjustmentChange `json:"adjustments,omitempty"`
	Effects     []StatementEffect  `json:"effects"`
	Current     decimal.Decimal    `json:"current"`
	Proposed    decimal.Decimal    `json:"proposed"`
}

type AdjustmentChange struct {
	Revision
	Reason        string `json:"reason"`
	ObservationID int64  `json:"observation_id,omitempty"`
}

type StatementEffect struct {
	Revision
	Reported         decimal.Decimal `json:"reported"`
	BeforeDifference decimal.Decimal `json:"before_difference"`
	Difference       decimal.Decimal `json:"difference"`
	Original         string          `json:"original,omitempty"`
}

func revision(t model.Transaction) Revision {
	return Revision{ID: t.ID, Day: t.TransactionDate, Before: t.Amount, After: t.Amount}
}

// opening returns the opening of an asset, the day its amount speaks for, and
// whether the owner or a statement settled it. An entry before that day is part
// of the amount already.
func (b accountBook) opening(asset int64) (*model.Transaction, time.Time, bool) {
	var opening *model.Transaction
	for i := range b.Rows {
		r := &b.Rows[i]
		if r.AssetID != asset || r.Kind != model.KindOpeningBalance {
			continue
		}
		if opening != nil {
			return nil, time.Time{}, true
		}
		opening = r
	}
	if opening == nil {
		return nil, time.Time{}, false
	}
	confirmed := b.Protected[asset] || opening.Source != "system" || opening.ImportJobID != nil || opening.AcknowledgedAt != nil || opening.CausedByObservationID == nil
	anchor := opening.TransactionDate
	if !confirmed {
		// Its date is that of the first known entry. The amount is what the
		// report leaves unexplained, so it speaks for every day before the report.
		for _, r := range b.Reports {
			if day := ReportDay(r.AsOf); r.ID == *opening.CausedByObservationID && day.After(anchor) {
				anchor = day
			}
		}
	}
	for _, receipt := range b.Receipts {
		for _, t := range receipt.Booked {
			if t.OpeningID == opening.ID && b.row(t.ID) != nil && t.Anchor.After(anchor) {
				anchor = t.Anchor
			}
		}
	}
	return opening, anchor, confirmed
}

// openedOn is the day an opening had before any import moved it. Imports only
// move it back, so that is the latest day of all.
func (b accountBook) openedOn(o model.Transaction) time.Time {
	day := o.TransactionDate
	for _, receipt := range b.Receipts {
		for _, c := range receipt.Changes {
			if c.ID == o.ID && c.Day.After(day) {
				day = c.Day
			}
		}
	}
	return day
}

func (b accountBook) byAsset(asset int64) []model.Transaction {
	var rows []model.Transaction
	for _, r := range b.Rows {
		if r.AssetID == asset {
			rows = append(rows, r)
		}
	}
	return rows
}

func beforeDay(a, b time.Time) bool {
	return a.UTC().Format(time.DateOnly) < b.UTC().Format(time.DateOnly)
}

// Moving already-covered activity out of the opening and correcting a proven
// amount are independent. Only their combined change reaches a later close.
func (b accountBook) planOpening(asset int64, lines []importLine, review ImportReview) *OpeningChange {
	o, anchor, confirmed := b.opening(asset)
	if o == nil {
		return nil
	}
	v := &OpeningChange{Revision: revision(*o), AssetID: asset, Symbol: b.Symbols[asset], Start: o.TransactionDate, Anchor: anchor}
	var proof, closing *importLine
	var covered, added []model.Transaction
	var uncertain bool
	for i := range lines {
		l := &lines[i]
		if l.asset != asset {
			continue
		}
		if !l.row.Valid() {
			uncertain = true
			continue
		}
		if l.repeat {
			continue
		}
		if l.row.Activity == "opening" {
			if proof != nil || beforeDay(o.TransactionDate, l.row.Date) {
				v.Blocked = "Conflicting opening dates or values"
			}
			proof = l
			continue
		}
		if l.row.Activity == "closing" {
			if closing != nil && (!closing.row.Amount.Equal(l.row.Amount) || !closing.row.Date.Equal(l.row.Date)) {
				v.Blocked = "Check conflicting closing reports"
			}
			closing = l
		}
		if l.row.Report() {
			continue
		}
		if l.result.Status == ImportReviewRow {
			uncertain = true
			continue
		}
		if l.result.Status != ImportNew {
			continue
		}
		t := l.tx
		added = append(added, t)
		if slices.Contains(review.Excluded, l.row.Line) {
			continue
		}
		if beforeDay(t.TransactionDate, anchor) {
			covered = append(covered, t)
			v.After = v.After.Sub(t.Amount)
			if beforeDay(t.TransactionDate, v.Start) {
				v.Start = t.TransactionDate
			}
		}
	}
	derive := review.Derive && proof == nil && closing != nil
	if derive {
		derived := *closing
		derived.row.Date = v.Start
		v.Proof = fmt.Sprintf("Derived from the closing report on %s", closing.row.Date.Format(time.DateOnly))
		if !review.Complete || uncertain || !beforeDay(v.Start, closing.row.Date) {
			v.Blocked = "Verify the complete posted interval through the closing report"
		}
		included := map[int64]bool{}
		count := 0
		for _, l := range lines {
			if l.asset != asset || l.row.Report() || !l.row.Valid() || beforeDay(l.row.Date, v.Start) || beforeDay(closing.row.Date, l.row.Date) {
				continue
			}
			if l.result.Status == ImportNew || l.result.Match > 0 {
				count++
				derived.row.Amount = derived.row.Amount.Sub(l.row.Amount)
				included[l.result.Match] = true
			}
		}
		if count == 0 {
			v.Blocked = "A closing total alone cannot establish an opening"
		}
		for _, r := range b.Rows {
			if r.AssetID == asset && r.Kind != model.KindOpeningBalance && !r.Pending && !beforeDay(r.TransactionDate, v.Start) && !beforeDay(closing.row.Date, r.TransactionDate) && !included[r.ID] {
				v.Blocked = "Match each posted entry in the interval first"
			}
		}
		proof = &derived
	}
	if proof == nil && len(covered) == 0 {
		return nil
	}
	if proof != nil {
		if v.Proof == "" {
			v.Proof = fmt.Sprintf("Opening reported on line %d", proof.row.Line)
			if proof.row.Line < 1 {
				v.Proof = "Opening of the statement period"
			}
		}
		if uncertain || beforeDay(v.Start, proof.row.Date) {
			v.Blocked = "Resolve incomplete activity before revising this opening"
		}
		if beforeDay(proof.row.Date, o.TransactionDate) && !review.Complete {
			v.Blocked = "Verify the entire interval back to this opening"
		}
		for _, r := range b.Reports {
			if r.AssetID == asset && r.ReportKind == "opening" && r.AsOf.Equal(proof.row.Date) && !r.ObservedQuantity.Equal(proof.row.Amount) {
				v.Blocked = "Conflicting dated opening reports"
			}
		}
		for _, r := range b.Receipts {
			if r.Undone {
				continue
			}
			for _, c := range r.Changes {
				if c.ID == o.ID && c.Proof != "" && c.Start.Equal(proof.row.Date) && !c.After.Equal(proof.row.Amount) {
					v.Blocked = "Conflicting dated opening reports"
				}
			}
		}
		v.Start, v.After = proof.row.Date, proof.row.Amount
	} else if confirmed {
		v.Blocked = "This starting balance was confirmed before. Only a statement that shows its own opening balance can change it"
	}
	if closing != nil {
		for _, r := range b.Reports {
			if r.AssetID == asset && (r.ReportKind == "closing" || r.CardResolution != nil) && r.AsOf.UTC().Format(time.DateOnly) == closing.row.Date.Format(time.DateOnly) && !r.ObservedQuantity.Equal(closing.row.Amount) {
				v.Blocked = "Conflicting statement balances at the same cutoff"
			}
		}
	}
	b.effects(v, added, review)
	if proof != nil && closing != nil && !derive && !beforeDay(closing.row.Date, v.Start) {
		projected := v.After
		for _, t := range append(b.byAsset(asset), added...) {
			if t.Kind == model.KindOpeningBalance || t.Pending || beforeDay(closing.row.Date, t.TransactionDate) {
				continue
			}
			projected = projected.Add(t.Amount)
		}
		for _, adj := range v.Adjustments {
			if !beforeDay(closing.row.Date, adj.Day) {
				projected = projected.Sub(adj.Before).Add(adj.After)
			}
		}
		if !projected.Equal(closing.row.Amount) {
			v.Blocked = "Opening and posted entries do not explain the closing report"
		}
	}
	if v.Blocked != "" {
		for i := range lines {
			l := &lines[i]
			depends := beforeDay(l.row.Date, anchor) && !slices.Contains(review.Excluded, l.row.Line)
			if derive && !beforeDay(l.row.Date, v.Start) && !beforeDay(closing.row.Date, l.row.Date) {
				depends = true
			}
			if l.asset == asset && l.result.Status == ImportNew && depends {
				l.result.Status = ImportReviewRow
				l.result.Error = v.Blocked
			}
		}
	}
	return v
}

func (v OpeningChange) changed() bool {
	return !v.Before.Equal(v.After) || !v.Start.Equal(v.Day) ||
		slices.ContainsFunc(v.Adjustments, func(a AdjustmentChange) bool { return !a.Before.Equal(a.After) })
}

// through is how much the change moves what was held at the end of a day. An
// opening counts for every day.
func (v OpeningChange) through(day time.Time) decimal.Decimal {
	moved := v.After.Sub(v.Before)
	for _, a := range v.Adjustments {
		if !beforeDay(day, a.Day) {
			moved = moved.Add(a.After.Sub(a.Before))
		}
	}
	return moved
}

func (b accountBook) effects(v *OpeningChange, added []model.Transaction, review ImportReview) {
	old := b.byAsset(v.AssetID)
	next := append(slices.Clone(old), added...)
	for i, r := range old {
		v.Current = v.Current.Add(r.Amount)
		if r.ID == v.ID {
			next[i].Amount = v.After
			next[i].TransactionDate = v.Start
		}
	}
	checked := map[int64]bool{}
	for _, report := range b.Reports {
		if report.AssetID != v.AssetID || beforeDay(report.AsOf, v.Start) || report.ReportKind == "opening" {
			continue
		}
		day := report.AsOf.UTC().Format(time.DateOnly)
		var excluded []int64
		if report.CardResolution != nil {
			excluded = report.CardResolution.Excluded
		}
		prior := closedLedger(old, day, excluded)
		projected := closedLedger(next, day, excluded)
		for i, r := range old {
			if r.Kind != model.KindAdjustment || r.CausedByObservationID == nil || *r.CausedByObservationID != report.ID {
				continue
			}
			checked[r.ID] = true
			adj := AdjustmentChange{Revision: revision(r), ObservationID: report.ID, Reason: "Unchanged"}
			if !projected.Equal(prior) {
				switch {
				case slices.Contains(review.Independent, r.ID):
					adj.Reason = "Separate adjustment confirmed by owner"
				case !reproducible(report, r, prior):
					adj.Reason = "Original adjustment cannot be verified"
					v.Blocked = adj.Reason
				case v.Proof == "" || !slices.Contains(review.Related, r.ID):
					adj.Reason = "Verify whether the evidence covers this adjustment"
					v.Blocked = adj.Reason
				default:
					remaining := report.ObservedQuantity.Sub(projected.Sub(r.Amount))
					// Evidence can remove some or all of a prior offset. It
					// cannot justify an opposite or larger adjustment.
					if !remaining.IsZero() && (remaining.Sign() != r.Amount.Sign() || remaining.Abs().GreaterThan(r.Amount.Abs())) {
						adj.Reason = "This would reverse or increase the old adjustment. Check the remaining difference"
						v.Blocked = adj.Reason
						break
					}
					adj.After = remaining
					adj.Reason = "Same discrepancy confirmed against the statement"
					next[i].Amount = adj.After
					projected = closedLedger(next, day, excluded)
				}
			}
			v.Adjustments = append(v.Adjustments, adj)
		}
		p := StatementEffect{Revision: Revision{ID: report.ID, Day: report.AsOf, Before: prior, After: projected}, Reported: report.ObservedQuantity, BeforeDifference: report.ObservedQuantity.Sub(prior), Difference: report.ObservedQuantity.Sub(projected)}
		if report.CardResolution != nil {
			p.Original = report.CardResolution.Action
		}
		v.Effects = append(v.Effects, p)
	}
	for _, r := range old {
		if r.Kind != model.KindAdjustment || checked[r.ID] || beforeDay(r.TransactionDate, v.Start) {
			continue
		}
		adj := AdjustmentChange{Revision: revision(r), Reason: "No verified statement link"}
		day := r.TransactionDate.Format(time.DateOnly)
		if !closedLedger(old, day, nil).Equal(closedLedger(next, day, nil)) && !slices.Contains(review.Independent, r.ID) {
			v.Blocked = adj.Reason
		}
		v.Adjustments = append(v.Adjustments, adj)
	}
	for _, r := range next {
		v.Proposed = v.Proposed.Add(r.Amount)
	}
}

func reproducible(report model.AccountBalanceObservation, r model.Transaction, prior decimal.Decimal) bool {
	if r.Source != "system" || r.AcknowledgedAt == nil || !prior.Equal(report.ObservedQuantity) ||
		r.TransactionDate.Format(time.DateOnly) != report.AsOf.UTC().Format(time.DateOnly) {
		return false
	}
	if d := report.CardResolution; d != nil {
		return d.Action == "adjustment" && d.Ledger.Add(r.Amount).Equal(report.ObservedQuantity)
	}
	return report.ReportKind == "closing" && report.Source == "statement" && r.ImportJobID != nil && report.ImportJobID != nil && *r.ImportJobID == *report.ImportJobID
}
