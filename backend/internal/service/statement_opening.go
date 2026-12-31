package service

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// StatementDifference is a printed statement balance that the ledger does not
// add up to on that day. Difference is reported less ledger, the amount an
// adjustment adds to bring the ledger to the printed figure.
type StatementDifference struct {
	Day         time.Time       `json:"day"`
	Kind        string          `json:"kind,omitempty"`
	Reported    decimal.Decimal `json:"reported"`
	Ledger      decimal.Decimal `json:"ledger"`
	Difference  decimal.Decimal `json:"difference"`
	MissingFrom *time.Time      `json:"missing_from,omitempty"`
	MissingTo   *time.Time      `json:"missing_to,omitempty"`
}

type depositStatement struct {
	Opening, Closing decimal.Decimal
	Start, End       time.Time
}

func dayTime(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// printedDepositOpening returns the printed opening and closing of a deposit
// account's statement when its own rows add up to the printed change.
func printedDepositOpening(ext *ingestion.Extraction, accountType string) (depositStatement, bool) {
	if ext == nil || ext.Statement == nil {
		return depositStatement{}, false
	}
	kind := strings.ToLower(strings.TrimSpace(accountType))
	if model.IsPortfolioAccountType(kind) || model.IsLiabilityAccountType(kind) {
		return depositStatement{}, false
	}
	start, err := time.Parse(time.DateOnly, strings.TrimSpace(ext.Statement.PeriodStart))
	if err != nil {
		return depositStatement{}, false
	}
	endText := cmp.Or(strings.TrimSpace(ext.Statement.PeriodEnd), strings.TrimSpace(ext.Statement.ClosingDate))
	end, err := time.Parse(time.DateOnly, endText)
	if err != nil || end.Before(start) {
		return depositStatement{}, false
	}
	for _, c := range ingestion.CheckAssets(ext) {
		if c.Asset == "" && c.Symbol == "" && c.State == ingestion.AssetMatched && c.Opening != nil && c.Closing != nil {
			return depositStatement{Opening: *c.Opening, Closing: *c.Closing, Start: dayTime(start), End: dayTime(end)}, true
		}
	}
	return depositStatement{}, false
}

func hasBalanceReport(reports []model.AccountBalanceObservation, kind string, day time.Time, quantity decimal.Decimal) bool {
	for _, o := range reports {
		if o.Source == "statement" && o.ReportKind == kind && dayOf(o.AsOf) == dayOf(day) && o.ObservedQuantity.Equal(quantity) {
			return true
		}
	}
	return false
}

func hasStatementOpening(reports []model.AccountBalanceObservation, assetID int64) bool {
	for _, o := range reports {
		if o.Source == "statement" && o.ReportKind == "opening" && (assetID == 0 || o.AssetID == 0 || o.AssetID == assetID) {
			return true
		}
	}
	return false
}

func statementCheckpointDay(o model.AccountBalanceObservation) time.Time {
	if o.ReportKind == "opening" {
		return dayTime(o.AsOf).AddDate(0, 0, -1)
	}
	return dayTime(o.AsOf)
}

func sameStatementOpening(reports []model.AccountBalanceObservation, o model.AccountBalanceObservation) bool {
	if o.ImportJobID == nil {
		return false
	}
	for _, r := range reports {
		if r.Source == "statement" && r.ReportKind == "opening" && r.ImportJobID != nil && *r.ImportJobID == *o.ImportJobID {
			return true
		}
	}
	return false
}

// missingSpan names the days between the previous statement and this balance
// that no statement covers, when the ledger calls for one.
func missingSpan(reports []model.AccountBalanceObservation, rows []model.Transaction, o model.AccountBalanceObservation) (*time.Time, *time.Time) {
	target := statementCheckpointDay(o)
	if o.ReportKind == "closing" && sameStatementOpening(reports, o) {
		return nil, nil
	}
	var prev *time.Time
	for _, r := range reports {
		if r.ID == o.ID || r.Source != "statement" || (r.ReportKind != "opening" && r.ReportKind != "closing") {
			continue
		}
		if o.AssetID != 0 && r.AssetID != 0 && r.AssetID != o.AssetID {
			continue
		}
		day := statementCheckpointDay(r)
		if !day.Before(target) {
			continue
		}
		if prev == nil || day.After(*prev) {
			d := day
			prev = &d
		}
	}
	if prev == nil {
		return nil, nil
	}
	from := prev.AddDate(0, 0, 1)
	to := target
	if o.ReportKind == "closing" {
		var earliest *time.Time
		for _, r := range rows {
			if r.Pending || r.DeletedAt.Valid || r.Kind == model.KindOpeningBalance || r.Kind == model.KindAdjustment {
				continue
			}
			day := dayTime(r.TransactionDate)
			if !day.After(*prev) || day.After(target) {
				continue
			}
			if earliest == nil || day.Before(*earliest) {
				d := day
				earliest = &d
			}
		}
		if earliest != nil {
			to = earliest.AddDate(0, 0, -1)
		} else {
			to = target.AddDate(0, 0, -1)
		}
	}
	if from.After(to) {
		return nil, nil
	}
	return &from, &to
}

func sortStatementDifferences(diffs []StatementDifference) {
	slices.SortStableFunc(diffs, func(a, b StatementDifference) int {
		if c := a.Day.Compare(b.Day); c != 0 {
			return c
		}
		return cmp.Compare(a.Kind, b.Kind)
	})
}

// statementDifferences lists the printed balances that a plan does not match
// without its adjustments.
func (b *balanceBook) statementDifferences(p *balancePlan) []StatementDifference {
	if p == nil {
		return nil
	}
	byID := map[int64]model.AccountBalanceObservation{}
	for _, o := range b.reports {
		byID[o.ID] = o
	}
	var out []StatementDifference
	for _, e := range p.adjustments {
		if e.amount.IsZero() {
			continue
		}
		o, ok := byID[e.report]
		if !ok || o.Source != "statement" || (o.ReportKind != "opening" && o.ReportKind != "closing") {
			continue
		}
		if o.ReportKind == "closing" && !hasStatementOpening(b.reports, o.AssetID) {
			continue
		}
		d := StatementDifference{Day: dayTime(o.AsOf), Kind: o.ReportKind, Reported: o.ObservedQuantity, Difference: e.amount}
		d.Ledger = d.Reported.Sub(d.Difference)
		d.MissingFrom, d.MissingTo = missingSpan(b.reports, b.rows, o)
		out = append(out, d)
	}
	sortStatementDifferences(out)
	return out
}
