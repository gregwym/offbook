package service

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/repository"
)

// The places cash goes that is not spending (#1243).
const (
	// OutflowFixedAssets is cash into things the person owns: loan principal
	// on loans behind an asset and direct payments in the Fixed assets
	// category. A payment whose asset is not picked counts as Other fixed
	// assets.
	OutflowFixedAssets = "fixed_assets"
	// OutflowDebt is principal paid on loans with no asset behind them.
	OutflowDebt = "debt"
	// OutflowSharePrefix names one asset's part of Fixed assets:
	// fixed_assets:asset:<account id>.
	OutflowSharePrefix = OutflowFixedAssets + ":asset:"
	// OutflowOtherKey is the share of payments without an asset chosen.
	OutflowOtherKey = OutflowFixedAssets + ":other"
	// OutflowOtherName is how that share is shown.
	OutflowOtherName = "Other fixed assets"
)

var outflowKinds = []struct {
	key, name string
	unsecured bool
}{
	{OutflowFixedAssets, "Fixed assets", false},
	{OutflowDebt, "Debt repayment", true},
}

// OtherOutflowShare is one fixed asset's part of the Fixed assets outflow, or
// the part not attributed to any asset. Shares add up to their parent.
type OtherOutflowShare struct {
	Key      string `json:"key"`
	AssetID  *int64 `json:"asset_id,omitempty"`
	Name     string `json:"name"`
	Amount   string `json:"amount"`
	Complete bool   `json:"complete"`
}

// OtherOutflow is cash that left without being spending. Net subtracts it.
// The amount is negative when more came out than went in, as when a lender
// adds interest to what is owed or a fixed asset is sold. Fixed assets
// carries one share per asset and one for Other fixed assets.
type OtherOutflow struct {
	Key      string              `json:"key"`
	Name     string              `json:"name"`
	Amount   string              `json:"amount"`
	Complete bool                `json:"complete"`
	Shares   []OtherOutflowShare `json:"shares,omitempty"`
}

type outflowShareAcc struct {
	assetID  *int64
	name     string
	amount   decimal.Decimal
	complete bool
	present  bool
}

// outflowAcc adds up the other outflows of the days of a range. A kind stays
// absent until a day has an entry of it.
type outflowAcc struct {
	kinds   map[bool]repository.PrincipalPaid
	total   decimal.Decimal
	partial bool

	// shares are the Fixed assets branches by asset key (OutflowOtherKey when
	// no visible asset is picked).
	shares map[string]*outflowShareAcc

	// Loan principal on its own, for the "Principal paid" figure. Direct
	// payments never enter it.
	loanPresent  bool
	loanTotal    decimal.Decimal
	loanComplete bool
}

func outflowShareKey(id *int64) string {
	if id == nil {
		return OutflowOtherKey
	}
	return fmt.Sprintf("%s%d", OutflowSharePrefix, *id)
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

	if day.Loan {
		if !a.loanPresent {
			a.loanPresent = true
			a.loanComplete = day.Complete
		} else {
			a.loanComplete = a.loanComplete && day.Complete
		}
		a.loanTotal = a.loanTotal.Add(day.Amount)
	}
	if !day.Unsecured {
		if a.shares == nil {
			a.shares = map[string]*outflowShareAcc{}
		}
		key := outflowShareKey(day.AssetID)
		sh, ok := a.shares[key]
		if !ok {
			name := OutflowOtherName
			if day.AssetID != nil {
				name = day.AssetName
			}
			sh = &outflowShareAcc{assetID: day.AssetID, name: name, complete: day.Complete}
			a.shares[key] = sh
		} else {
			sh.complete = sh.complete && day.Complete
		}
		sh.present = true
		sh.amount = sh.amount.Add(day.Amount)
	}
}

func (a outflowAcc) list() []OtherOutflow {
	out := make([]OtherOutflow, 0, len(a.kinds))
	for _, kind := range outflowKinds {
		if sum, ok := a.kinds[kind.unsecured]; ok {
			row := OtherOutflow{Key: kind.key, Name: kind.name, Amount: sum.Amount.String(), Complete: sum.Complete}
			if !kind.unsecured {
				row.Shares = a.shareList()
			}
			out = append(out, row)
		}
	}
	return out
}

func (a outflowAcc) shareList() []OtherOutflowShare {
	keys := make([]string, 0, len(a.shares))
	for key, sh := range a.shares {
		if sh.present {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		x, y := a.shares[keys[i]], a.shares[keys[j]]
		if c := y.amount.Cmp(x.amount); c != 0 {
			return c < 0
		}
		if keys[i] == OutflowOtherKey || keys[j] == OutflowOtherKey {
			return keys[j] == OutflowOtherKey
		}
		if x.name != y.name {
			return x.name < y.name
		}
		return keys[i] < keys[j]
	})
	out := make([]OtherOutflowShare, 0, len(keys))
	for _, key := range keys {
		sh := a.shares[key]
		row := OtherOutflowShare{Key: key, Name: sh.name, Amount: sh.amount.String(), Complete: sh.complete}
		if sh.assetID != nil {
			id := *sh.assetID
			row.AssetID = &id
		}
		out = append(out, row)
	}
	return out
}

// outflowsFit tells whether other outflows belong in a report with this
// filter. They have no category, merchant or tag to match, so a report
// filtered by one leaves them out.
func outflowsFit(filter repository.ReportLineFilter) bool {
	return len(filter.CategoryIDs) == 0 && !filter.Uncategorized && len(filter.Merchants) == 0 && len(filter.Tags) == 0
}

// parseOutflowFilter reads a detail selection key. An empty key is the
// "Principal paid" figure, which is loan principal only. fixed_assets and debt
// select the two branches; fixed_assets:asset:<id> and fixed_assets:other
// select one share.
func parseOutflowFilter(key string, accountIDs []int64) (repository.OutflowFilter, error) {
	f := repository.OutflowFilter{AccountIDs: accountIDs}
	if key == "" {
		f.LoansOnly = true
		return f, nil
	}
	invalid := NewInputError("group_key must be fixed_assets, debt, fixed_assets:asset:<id> or fixed_assets:other for principal")
	switch key {
	case OutflowFixedAssets:
		f.Unsecured = new(false)
	case OutflowDebt:
		f.Unsecured = new(true)
	case OutflowOtherKey:
		f.Unsecured = new(false)
		f.Other = true
	default:
		raw, ok := strings.CutPrefix(key, OutflowSharePrefix)
		if !ok {
			return f, invalid
		}
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
			return f, invalid
		}
		f.Unsecured = new(false)
		f.AssetID = &id
	}
	return f, nil
}

// otherOutflows totals the other outflows of a book in [from, to).
func (s *DashboardService) otherOutflows(ctx context.Context, book repository.Book, from, to time.Time, accountIDs []int64) (outflowAcc, error) {
	var acc outflowAcc
	days, err := s.repo.OutflowDays(ctx, book, from, to, repository.OutflowFilter{AccountIDs: accountIDs})
	for _, day := range days {
		acc.add(day)
	}
	return acc, err
}
