package plaid

import (
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

func previewOpeningDates(obs []model.AccountBalanceObservation) map[int64]time.Time {
	firstIndependent := time.Time{}
	counts := make(map[time.Time]int)
	for _, o := range obs {
		at := o.AsOf.UTC()
		if o.Source == "plaid" && o.ImportJobID == nil {
			counts[at]++
		} else if firstIndependent.IsZero() || at.Before(firstIndependent) {
			firstIndependent = at
		}
	}
	dates := make(map[int64]time.Time)
	for _, o := range obs {
		at := o.AsOf.UTC()
		if o.Source == "plaid" && o.ImportJobID == nil && counts[at] == 1 &&
			(firstIndependent.IsZero() || at.Before(firstIndependent)) {
			dates[o.ID] = at.Truncate(24 * time.Hour)
		}
	}
	return dates
}

func previewBalancePoints(assetID int64, existing []model.Transaction, obs []model.AccountBalanceObservation,
	changes []sourceLedgerChange, to string,
) []SourceBalancePoint {
	existingByDay := make(map[string]decimal.Decimal)
	deltaByDay := make(map[string]decimal.Decimal)
	days := map[string]bool{to: true}
	firstAffected := ""
	post := func(row *model.Transaction, sign decimal.Decimal) {
		if row == nil || row.AssetID != assetID {
			return
		}
		day := row.TransactionDate.Format(time.DateOnly)
		deltaByDay[day] = deltaByDay[day].Add(row.Amount.Mul(sign))
		days[day] = true
		if firstAffected == "" || day < firstAffected {
			firstAffected = day
		}
	}
	anchoredObservations := previewOpeningDates(obs)
	hasAnchor := func(row *model.Transaction) bool {
		if row == nil || row.AssetID != assetID || row.Kind != model.KindOpeningBalance {
			return false
		}
		if row.Source != "system" || row.ImportJobID != nil {
			return true
		}
		if row.CausedByObservationID == nil {
			return false
		}
		_, ok := anchoredObservations[*row.CausedByObservationID]
		return ok
	}
	anchorDeltas := make(map[string]int)
	for _, change := range changes {
		if sameBalanceMovement(change.before, change.after) {
			continue
		}
		post(change.before, decimal.NewFromInt(-1))
		post(change.after, decimal.NewFromInt(1))
		if hasAnchor(change.before) {
			anchorDeltas[change.before.TransactionDate.Format(time.DateOnly)]--
		}
		if hasAnchor(change.after) {
			anchorDeltas[change.after.TransactionDate.Format(time.DateOnly)]++
		}
	}
	beforeAnchors := make(map[string]int)
	for _, row := range existing {
		day := row.TransactionDate.Format(time.DateOnly)
		existingByDay[day] = existingByDay[day].Add(row.Amount)
		if hasAnchor(&row) {
			beforeAnchors[day]++
		}
		days[day] = true
	}
	dates := make([]string, 0, len(days))
	for date := range days {
		dates = append(dates, date)
	}
	slices.Sort(dates)
	balance, diff := decimal.Zero, decimal.Zero
	beforeAnchorCount, afterAnchorCount := 0, 0
	var output []SourceBalancePoint
	for _, date := range dates {
		balance = balance.Add(existingByDay[date])
		diff = diff.Add(deltaByDay[date])
		beforeAnchorCount += beforeAnchors[date]
		afterAnchorCount += beforeAnchors[date] + anchorDeltas[date]
		if date < firstAffected {
			continue
		}
		_, changedOnDay := deltaByDay[date]
		if changedOnDay || date == to || date == dates[len(dates)-1] {
			point := SourceBalancePoint{AssetID: assetID, Date: date, Difference: diff}
			if beforeAnchorCount > 0 {
				before := balance
				point.Before = &before
			}
			if afterAnchorCount > 0 {
				after := balance.Add(diff)
				point.After = &after
			}
			output = append(output, point)
		}
	}
	return output
}
