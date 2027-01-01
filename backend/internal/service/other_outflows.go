package service

import (
	"context"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/repository"
)

// The places cash goes that is not spending (#1243).
const (
	// OutflowFixedAssets is cash into things the person owns, together with
	// the loans behind them. A loan whose asset is not in Offbook counts too.
	OutflowFixedAssets = "fixed_assets"
	// OutflowDebt is principal paid on loans with no asset behind them.
	OutflowDebt = "debt"
)

var outflowKinds = []struct {
	key, name string
	unsecured bool
}{
	{OutflowFixedAssets, "Fixed assets", false},
	{OutflowDebt, "Debt repayment", true},
}

// OtherOutflow is cash that left without being spending. Net subtracts it.
// The amount is negative when more came out than went in, as when a lender
// adds interest to what is owed.
type OtherOutflow struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Amount   string `json:"amount"`
	Complete bool   `json:"complete"`
}

// outflowAcc adds up the other outflows of the days of a range. A kind stays
// absent until a day has an entry of it.
type outflowAcc struct {
	kinds   map[bool]repository.PrincipalPaid
	total   decimal.Decimal
	partial bool
}

func (a *outflowAcc) add(day repository.PrincipalPaidDay) {
	if a.kinds == nil {
		a.kinds = map[bool]repository.PrincipalPaid{}
	}
	sum, ok := a.kinds[day.Unsecured]
	a.kinds[day.Unsecured] = repository.PrincipalPaid{
		Present: true, Amount: sum.Amount.Add(day.Amount), Complete: (sum.Complete || !ok) && day.Complete,
	}
	a.total = a.total.Add(day.Amount)
	a.partial = a.partial || !day.Complete
}

func (a outflowAcc) list() []OtherOutflow {
	out := make([]OtherOutflow, 0, len(a.kinds))
	for _, kind := range outflowKinds {
		if sum, ok := a.kinds[kind.unsecured]; ok {
			out = append(out, OtherOutflow{Key: kind.key, Name: kind.name, Amount: sum.Amount.String(), Complete: sum.Complete})
		}
	}
	return out
}

// outflowsFit tells whether other outflows belong in a report with this
// filter. They have no category, merchant or tag to match, so a report
// filtered by one leaves them out.
func outflowsFit(filter repository.ReportLineFilter) bool {
	return len(filter.CategoryIDs) == 0 && !filter.Uncategorized && len(filter.Merchants) == 0 && len(filter.Tags) == 0
}

// outflowLoans narrows loans to the kind of outflow with this key. An empty
// key keeps every loan.
func outflowLoans(key string, accountIDs []int64) (repository.LoanFilter, error) {
	loans := repository.LoanFilter{AccountIDs: accountIDs}
	if key == "" {
		return loans, nil
	}
	for _, kind := range outflowKinds {
		if kind.key == key {
			loans.Unsecured = new(kind.unsecured)
			return loans, nil
		}
	}
	return loans, NewInputError("group_key must be %s or %s for principal", OutflowFixedAssets, OutflowDebt)
}

// otherOutflows totals the other outflows of a book in [from, to).
func (s *DashboardService) otherOutflows(ctx context.Context, book repository.Book, from, to time.Time, accountIDs []int64) (outflowAcc, error) {
	var acc outflowAcc
	days, err := s.repo.PrincipalPaidDays(ctx, book, from, to, repository.LoanFilter{AccountIDs: accountIDs})
	for _, day := range days {
		acc.add(day)
	}
	return acc, err
}
