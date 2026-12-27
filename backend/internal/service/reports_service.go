package service

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/repository"
)

// Groupings a Reports summary may aggregate its lines by. A shared household
// book only groups by category.
const (
	ReportByCategory = repository.ReportByCategory
	ReportByMerchant = repository.ReportByMerchant
	ReportByAccount  = repository.ReportByAccount
)

// ReportFilter narrows which lines a report reads. Values in one field are
// alternatives; different fields all apply. Uncategorized includes lines with
// no category alongside CategoryIDs. A household book accepts categories only.
type ReportFilter struct {
	AccountIDs    []int64  `json:"account_ids,omitempty"`
	CategoryIDs   []int64  `json:"category_ids,omitempty"`
	Uncategorized bool     `json:"uncategorized,omitempty"`
	Merchants     []string `json:"merchants,omitempty"`
	Tags          []string `json:"tags,omitempty"`
}

// ReportQuery asks for the summary of one book over the days [From, To) in
// steps of Every (day, week, month or quarter).
type ReportQuery struct {
	From, To time.Time
	Every    string
	GroupBy  string
	Filter   ReportFilter
}

// ReportGroup is one category, merchant or account of a report. Income is
// money in and Spending is money out, both positive in their own direction;
// Spending is negative for a net refund. Complete is false when a line on
// that side had no exchange rate and was left out. Count is present for a
// personal book only and counts distinct priced transactions with a line in
// this group.
type ReportGroup struct {
	Key              string `json:"key"`
	ID               *int64 `json:"id,omitempty"`
	Name             string `json:"name"`
	Color            string `json:"color,omitempty"`
	Income           string `json:"income"`
	Spending         string `json:"spending"`
	IncomeComplete   bool   `json:"income_complete"`
	SpendingComplete bool   `json:"spending_complete"`
	Count            int64  `json:"count,omitempty"`
}

// ReportTrendPart is one group's amounts within one trend bucket, in the same
// sign conventions as ReportGroup.
type ReportTrendPart struct {
	Key              string `json:"key"`
	Income           string `json:"income"`
	Spending         string `json:"spending"`
	IncomeComplete   bool   `json:"income_complete"`
	SpendingComplete bool   `json:"spending_complete"`
}

// ReportTrendBucket is one step of the trend. Net is Income minus Spending,
// so it is negative for a shortfall. Parts splits the bucket by group.
type ReportTrendBucket struct {
	From             string            `json:"from"`
	To               string            `json:"to"`
	Income           string            `json:"income"`
	Spending         string            `json:"spending"`
	Net              string            `json:"net"`
	IncomeComplete   bool              `json:"income_complete"`
	SpendingComplete bool              `json:"spending_complete"`
	Parts            []ReportTrendPart `json:"parts"`
}

// ReportMissing is money left out of converted totals because it had no
// exchange rate on its trade day, summed in its own currency. Income is money
// in and Spending is money out; Spending is negative for a net refund. It is
// present for a personal book only.
type ReportMissing struct {
	Currency string `json:"currency"`
	Income   string `json:"income"`
	Spending string `json:"spending"`
	Count    int64  `json:"count,omitempty"`
}

// ReportSummary is the read-only Reports aggregate of one book: totals,
// groups and trend buckets of the same lines, plus what was left out for a
// missing exchange rate. A household (shared) summary carries no transaction
// count, missing-rate currency detail or non-category grouping.
type ReportSummary struct {
	From             string `json:"from"`
	To               string `json:"to"`
	Every            string `json:"every"`
	GroupBy          string `json:"group_by"`
	Currency         string `json:"currency"`
	Income           string `json:"income"`
	Spending         string `json:"spending"`
	Net              string `json:"net"`
	IncomeComplete   bool   `json:"income_complete"`
	SpendingComplete bool   `json:"spending_complete"`
	Complete         bool   `json:"complete"`
	// HistoryFrom is the day of the first ledger entry of the book and
	// FlowsFrom that of its first income or spending, both nil when there is
	// none. Like Insights, they read only accounts that share their
	// transactions, so a balance-only household has neither. Unlike Insights,
	// HistoryFrom leaves hidden rows out and FlowsFrom follows the summary's
	// line rules: transfer-only, hidden, non-flow and zero rows do not start it.
	HistoryFrom *string             `json:"history_from"`
	FlowsFrom   *string             `json:"flows_from"`
	Count       int64               `json:"count,omitempty"`
	Groups      []ReportGroup       `json:"groups"`
	Trend       []ReportTrendBucket `json:"trend"`
	Missing     []ReportMissing     `json:"missing,omitempty"`
}

// ReportsSummary computes the Reports aggregate of a book. It reads the same
// spend_lines and exchange rates as Insights, so the same days give the same
// income, spending and category figures. Every query takes its account set
// from the book, so private, hidden and balance-only accounts stay out of
// both scopes as the book decides.
func (s *DashboardService) ReportsSummary(ctx context.Context, book repository.Book, q ReportQuery) (*ReportSummary, error) {
	every := strings.TrimSpace(q.Every)
	groupBy := strings.TrimSpace(q.GroupBy)
	if groupBy == "" {
		groupBy = ReportByCategory
	}
	switch groupBy {
	case ReportByCategory, ReportByMerchant, ReportByAccount:
	default:
		return nil, NewInputError("group_by must be category, merchant or account")
	}
	switch every {
	case EveryDay, EveryWeek, EveryMonth, EveryQuarter:
	default:
		return nil, NewInputError("interval must be day, week, month or quarter")
	}
	if book.Shared {
		if groupBy != ReportByCategory {
			return nil, NewInputError("household reports group by category only")
		}
		if len(q.Filter.AccountIDs) > 0 || len(q.Filter.Merchants) > 0 || len(q.Filter.Tags) > 0 {
			return nil, NewInputError("household reports filter by category only")
		}
	}

	from, to := utcDay(q.From), utcDay(q.To)
	span := Span{From: from, To: to, Every: every}
	// Reports keeps the days and interval the person chose even when that
	// makes more buckets than the Insights charts allow (e.g. 3Y by day).
	steps, err := span.allSteps()
	if err != nil {
		return nil, err
	}
	currency, err := s.repo.Currency(ctx, book)
	if err != nil {
		return nil, err
	}

	filter := repository.ReportLineFilter{
		AccountIDs: q.Filter.AccountIDs, CategoryIDs: q.Filter.CategoryIDs, Uncategorized: q.Filter.Uncategorized,
		Merchants: q.Filter.Merchants, Tags: q.Filter.Tags,
	}
	if book.Shared {
		filter = repository.ReportLineFilter{CategoryIDs: q.Filter.CategoryIDs, Uncategorized: q.Filter.Uncategorized}
	}
	rows, err := s.repo.ReportDays(ctx, book, from, to, groupBy, filter)
	if err != nil {
		return nil, err
	}

	type groupAcc struct {
		group                      ReportGroup
		income, spending           decimal.Decimal
		incomeComplete, spendingOk bool
		count                      int64
	}
	groups := map[string]*groupAcc{}
	var groupOrder []string
	type partAcc struct {
		part                       ReportTrendPart
		income, spending           decimal.Decimal
		incomeComplete, spendingOk bool
	}
	type bucketAcc struct {
		bucket                     ReportTrendBucket
		income, spending           decimal.Decimal
		incomeComplete, spendingOk bool
		parts                      map[string]*partAcc
	}
	buckets := make([]*bucketAcc, len(steps))
	for i, st := range steps {
		buckets[i] = &bucketAcc{
			bucket: ReportTrendBucket{
				From: st.from.Format(time.DateOnly), To: st.to.Format(time.DateOnly),
				IncomeComplete: true, SpendingComplete: true,
			},
			incomeComplete: true, spendingOk: true, parts: map[string]*partAcc{},
		}
	}

	totalIncome, totalSpending := decimal.Zero, decimal.Zero
	totalIncomeOk, totalSpendingOk := true, true
	for _, row := range rows {
		g, ok := groups[row.Key]
		if !ok {
			g = &groupAcc{
				group:          ReportGroup{Key: row.Key, ID: row.ID, Name: row.Name, Color: row.Color},
				incomeComplete: true, spendingOk: true,
			}
			groups[row.Key] = g
			groupOrder = append(groupOrder, row.Key)
		}
		g.income = g.income.Add(row.Income)
		g.spending = g.spending.Add(row.Spending)
		g.incomeComplete = g.incomeComplete && row.IncomeComplete
		g.spendingOk = g.spendingOk && row.SpendingComplete
		g.count += row.Count

		totalIncome = totalIncome.Add(row.Income)
		totalSpending = totalSpending.Add(row.Spending)
		totalIncomeOk = totalIncomeOk && row.IncomeComplete
		totalSpendingOk = totalSpendingOk && row.SpendingComplete

		day := row.Day.UTC()
		at := sort.Search(len(steps), func(i int) bool { return steps[i].to.After(day) })
		if at >= len(buckets) || day.Before(steps[at].from) {
			continue
		}
		b := buckets[at]
		b.income = b.income.Add(row.Income)
		b.spending = b.spending.Add(row.Spending)
		b.incomeComplete = b.incomeComplete && row.IncomeComplete
		b.spendingOk = b.spendingOk && row.SpendingComplete
		p, ok := b.parts[row.Key]
		if !ok {
			p = &partAcc{part: ReportTrendPart{Key: row.Key}, incomeComplete: true, spendingOk: true}
			b.parts[row.Key] = p
		}
		p.income = p.income.Add(row.Income)
		p.spending = p.spending.Add(row.Spending)
		p.incomeComplete = p.incomeComplete && row.IncomeComplete
		p.spendingOk = p.spendingOk && row.SpendingComplete
	}

	out := &ReportSummary{
		From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Every: every, GroupBy: groupBy,
		Currency: currency.Symbol,
		Income:   totalIncome.String(), Spending: totalSpending.String(), Net: totalIncome.Sub(totalSpending).String(),
		IncomeComplete: totalIncomeOk, SpendingComplete: totalSpendingOk, Complete: totalIncomeOk && totalSpendingOk,
		Groups: make([]ReportGroup, 0, len(groupOrder)), Trend: make([]ReportTrendBucket, 0, len(buckets)),
	}
	history, err := s.repo.ReportHistoryFrom(ctx, book)
	if err != nil {
		return nil, err
	}
	flows, err := s.repo.ReportFlowsFrom(ctx, book)
	if err != nil {
		return nil, err
	}
	out.HistoryFrom, out.FlowsFrom = dateOrNil(history), dateOrNil(flows)
	if !book.Shared {
		out.Count, err = s.repo.ReportCount(ctx, book, from, to, filter)
		if err != nil {
			return nil, err
		}
		missing, err := s.repo.ReportMissing(ctx, book, from, to, filter)
		if err != nil {
			return nil, err
		}
		for _, m := range missing {
			out.Missing = append(out.Missing, ReportMissing{Currency: m.Currency, Income: m.Income.String(), Spending: m.Spending.String(), Count: m.Count})
		}
	}

	sort.Strings(groupOrder)
	for _, key := range groupOrder {
		g := groups[key]
		row := ReportGroup{
			Key: g.group.Key, ID: g.group.ID, Name: g.group.Name, Color: g.group.Color,
			Income: g.income.String(), Spending: g.spending.String(),
			IncomeComplete: g.incomeComplete, SpendingComplete: g.spendingOk,
		}
		if !book.Shared {
			row.Count = g.count
		}
		out.Groups = append(out.Groups, row)
	}
	for _, b := range buckets {
		bucket := b.bucket
		bucket.Income, bucket.Spending = b.income.String(), b.spending.String()
		bucket.Net = b.income.Sub(b.spending).String()
		bucket.IncomeComplete, bucket.SpendingComplete = b.incomeComplete, b.spendingOk
		bucket.Parts = make([]ReportTrendPart, 0, len(b.parts))
		keys := make([]string, 0, len(b.parts))
		for key := range b.parts {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			p := b.parts[key]
			bucket.Parts = append(bucket.Parts, ReportTrendPart{
				Key: p.part.Key, Income: p.income.String(), Spending: p.spending.String(),
				IncomeComplete: p.incomeComplete, SpendingComplete: p.spendingOk,
			})
		}
		out.Trend = append(out.Trend, bucket)
	}
	return out, nil
}
