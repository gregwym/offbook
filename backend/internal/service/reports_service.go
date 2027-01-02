package service

import (
	"context"
	"sort"
	"strconv"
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

// Directions a report detail reads: money in, money out or their net.
const (
	ReportIncome    = repository.ReportIncome
	ReportSpending  = repository.ReportSpending
	ReportNet       = repository.ReportNet
	ReportPrincipal = "principal"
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
// steps of Every (day, week, month or quarter). ReportsSummary may use a
// coarser interval or a single whole-range bucket when the range is too wide
// for Every; the summary's Every reports the interval actually used.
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
	From             string `json:"from"`
	To               string `json:"to"`
	Income           string `json:"income"`
	Spending         string `json:"spending"`
	Net              string `json:"net"`
	IncomeComplete   bool   `json:"income_complete"`
	SpendingComplete bool   `json:"spending_complete"`
	// OtherOutflows is the bucket's part of ReportSummary.OtherOutflows.
	OtherOutflows []OtherOutflow    `json:"other_outflows"`
	Parts         []ReportTrendPart `json:"parts"`
}

// ReportMissing is money left out of converted totals because it had no
// exchange rate on its trade day, summed in its own currency. Income is money
// in and Spending is money out; Spending is negative for a net refund.
type ReportMissing struct {
	Currency string `json:"currency"`
	Income   string `json:"income"`
	Spending string `json:"spending"`
	Count    int64  `json:"count,omitempty"`
}

// ReportSummary is the read-only Reports aggregate of one book: totals,
// groups and trend buckets of the same lines, plus what was left out for a
// missing exchange rate. Every is the
// interval Trend actually used: day, week, month or quarter, or total when
// even quarterly steps exceeded the bucket budget and Trend is one whole-range
// bucket covering the full From..To.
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
	// none. Both cover every account whose numbers count in the book
	// (Balances). HistoryFrom leaves hidden rows out and
	// FlowsFrom follows the summary's line rules: transfer-only, hidden,
	// non-flow and zero rows do not start it.
	HistoryFrom *string `json:"history_from"`
	FlowsFrom   *string `json:"flows_from"`
	// OtherOutflows is cash paid out that is not spending: money into fixed
	// assets and debt repaid. Net is Income less Spending less these. It is
	// empty when the report is filtered by category, merchant or tag, which
	// they do not have.
	OtherOutflows []OtherOutflow `json:"other_outflows"`
	// PrincipalPaid is the principal of every loan payment in the range,
	// shown beside Spending. It is part of OtherOutflows and absent when the
	// range has no loan payment.
	PrincipalPaid         *string             `json:"principal_paid,omitempty"`
	PrincipalPaidComplete *bool               `json:"principal_paid_complete,omitempty"`
	Count                 int64               `json:"count,omitempty"`
	Groups                []ReportGroup       `json:"groups"`
	Trend                 []ReportTrendBucket `json:"trend"`
	Missing               []ReportMissing     `json:"missing,omitempty"`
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
	if q.From.IsZero() || q.To.IsZero() {
		return nil, NewInputError("from and to are required")
	}
	from, to := utcDay(q.From), utcDay(q.To)
	if !from.Before(to) {
		return nil, NewInputError("from must be before to")
	}
	span := Span{From: from, To: to, Every: every}
	// Reports keeps the days and interval the person chose when it fits the
	// budget (e.g. 3Y by day), falls back to the finest coarser interval that
	// covers the full range, and keeps totals and groups in one whole-range
	// bucket when even quarterly steps do not fit.
	steps, actualEvery, err := span.reportSteps()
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
		other                      outflowAcc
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

	bucketOf := func(day time.Time) *bucketAcc {
		day = day.UTC()
		at := sort.Search(len(steps), func(i int) bool { return steps[i].to.After(day) })
		if at >= len(buckets) || day.Before(steps[at].from) {
			return nil
		}
		return buckets[at]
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

		b := bucketOf(row.Day)
		if b == nil {
			continue
		}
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
		From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Every: actualEvery, GroupBy: groupBy,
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
	var other outflowAcc
	if outflowsFit(filter) {
		days, err := s.repo.OutflowDays(ctx, book, from, to, repository.OutflowFilter{AccountIDs: filter.AccountIDs})
		if err != nil {
			return nil, err
		}
		for _, day := range days {
			other.add(day)
			if b := bucketOf(day.Day); b != nil {
				b.other.add(day)
			}
		}
		if other.loanPresent {
			out.PrincipalPaid, out.PrincipalPaidComplete = new(other.loanTotal.String()), new(other.loanComplete)
		}
	}
	out.OtherOutflows = other.list()
	out.Net = totalIncome.Sub(totalSpending).Sub(other.total).String()
	out.Complete = out.Complete && !other.partial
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

	sort.Strings(groupOrder)
	for _, key := range groupOrder {
		g := groups[key]
		// A group that nets to zero in both directions (a loan payment and
		// its receipt, for example) takes no place in the ranking (#1247).
		if g.income.IsZero() && g.spending.IsZero() && g.incomeComplete && g.spendingOk {
			continue
		}
		row := ReportGroup{
			Key: g.group.Key, ID: g.group.ID, Name: g.group.Name, Color: g.group.Color,
			Income: g.income.String(), Spending: g.spending.String(),
			IncomeComplete: g.incomeComplete, SpendingComplete: g.spendingOk, Count: g.count,
		}
		out.Groups = append(out.Groups, row)
	}
	for _, b := range buckets {
		bucket := b.bucket
		bucket.Income, bucket.Spending = b.income.String(), b.spending.String()
		bucket.Net = b.income.Sub(b.spending).Sub(b.other.total).String()
		bucket.IncomeComplete, bucket.SpendingComplete = b.incomeComplete, b.spendingOk
		bucket.OtherOutflows = b.other.list()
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

// ReportAccountOption is an account a personal report can filter by.
type ReportAccountOption struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// ReportCategoryOption is a category a report can filter by. Key matches the
// category's group key in a report ("category:<id>" or "category:none");
// Uncategorized marks the entry for lines with no category.
type ReportCategoryOption struct {
	ID            *int64 `json:"id,omitempty"`
	Key           string `json:"key"`
	Name          string `json:"name"`
	Color         string `json:"color,omitempty"`
	Uncategorized bool   `json:"uncategorized,omitempty"`
}

// ReportOptions are the values the book's visible lines offer as filters,
// plus the coverage dates of its report lines. A shared household book
// carries categories and coverage only.
type ReportOptions struct {
	Currency string `json:"currency"`
	// HistoryFrom is the first day of the book's visible ledger and FlowsFrom
	// that of its first income or spending, in the summary's rules; nil when
	// the book has none. They let a client build All time before its first
	// summary query.
	HistoryFrom *string                `json:"history_from"`
	FlowsFrom   *string                `json:"flows_from"`
	Accounts    []ReportAccountOption  `json:"accounts,omitempty"`
	Categories  []ReportCategoryOption `json:"categories"`
	Merchants   []string               `json:"merchants,omitempty"`
	Tags        []string               `json:"tags,omitempty"`
}

// ReportsOptions lists the selectable filter values of a book. They come
// from the same visible lines as the summary: hidden accounts and rows,
// transfers, uncounted categories and deleted rows offer nothing.
func (s *DashboardService) ReportsOptions(ctx context.Context, book repository.Book) (*ReportOptions, error) {
	currency, err := s.repo.Currency(ctx, book)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.ReportOptions(ctx, book)
	if err != nil {
		return nil, err
	}
	history, err := s.repo.ReportHistoryFrom(ctx, book)
	if err != nil {
		return nil, err
	}
	flows, err := s.repo.ReportFlowsFrom(ctx, book)
	if err != nil {
		return nil, err
	}
	out := &ReportOptions{
		Currency:    currency.Symbol,
		HistoryFrom: dateOrNil(history),
		FlowsFrom:   dateOrNil(flows),
		Categories:  make([]ReportCategoryOption, 0, len(rows.Categories)),
	}
	for _, c := range rows.Categories {
		option := ReportCategoryOption{ID: c.ID, Key: "category:none", Name: c.Name, Color: c.Color}
		if c.ID != nil {
			option.Key = "category:" + strconv.FormatInt(*c.ID, 10)
		} else {
			option.Uncategorized = true
		}
		out.Categories = append(out.Categories, option)
	}
	out.Accounts = make([]ReportAccountOption, 0, len(rows.Accounts))
	for _, a := range rows.Accounts {
		out.Accounts = append(out.Accounts, ReportAccountOption{ID: a.ID, Name: a.Name})
	}
	out.Merchants = make([]string, 0, len(rows.Merchants))
	out.Merchants = append(out.Merchants, rows.Merchants...)
	out.Tags = make([]string, 0, len(rows.Tags))
	out.Tags = append(out.Tags, rows.Tags...)
	return out, nil
}

// ReportDetailQuery asks for one page of personal transactions behind a
// report selection. Direction is income, spending or net; GroupBy is the
// grouping the selection key came from; GroupKey is optional (the whole
// selection when empty, or a group key such as "category:12",
// "category:none", "merchant:Green Market" or "account:4").
type ReportDetailQuery struct {
	From, To      time.Time
	Direction     string
	GroupBy       string
	Filter        ReportFilter
	GroupKey      string
	Limit, Offset int
}

// ReportTransaction is one original transaction of a detail page. Amount is
// the sum of its matched lines in the selected direction: spending keeps
// money out positive and a refund negative, income keeps money in positive,
// net keeps the ledger sign. Categories names the matched lines' categories;
// Split marks that the original is split into several lines (only the matched
// lines count in Amount), Refund that all matched lines are refunds.
type ReportTransaction struct {
	TransactionID      int64    `json:"transaction_id"`
	Date               string   `json:"date"`
	Merchant           string   `json:"merchant"`
	AccountID          int64    `json:"account_id"`
	AccountName        string   `json:"account_name"`
	Amount             string   `json:"amount"`
	Categories         []string `json:"categories"`
	Refund             bool     `json:"refund"`
	PrincipalRepayment bool     `json:"principal_repayment,omitempty"`
	LoanPart           string   `json:"loan_part,omitempty"`
	Split              bool     `json:"split"`
}

// ReportDetails is one page of matched transactions with the count
// and amount sum of every page of the same selection. AmountTotal equals the
// selected summary value whenever the selection is a group or trend bucket.
type ReportDetails struct {
	From        string              `json:"from"`
	To          string              `json:"to"`
	Direction   string              `json:"direction"`
	GroupBy     string              `json:"group_by"`
	Currency    string              `json:"currency"`
	Data        []ReportTransaction `json:"data"`
	Total       int64               `json:"total"`
	Limit       int                 `json:"limit"`
	Offset      int                 `json:"offset"`
	AmountTotal string              `json:"amount_total"`
	// ReportsOnlyAmount is the part of AmountTotal that comes from household
	// accounts shared for reports only: their lines count in the selected
	// amount but are never listed. It is absent when that part is
	// zero or the book is personal.
	ReportsOnlyAmount *string `json:"reports_only_amount,omitempty"`
	// OtherOutflows is what a net selection subtracts on top of its rows. The
	// rows of a loan payment show its interest, escrow and fees, not the
	// principal.
	OtherOutflows []OtherOutflow `json:"other_outflows,omitempty"`
}

// ReportsTransactions returns a page of original transactions behind a report
// selection of a book. It applies the same date range, filter, direction and
// group selection as ReportsSummary, so the amounts over all pages add up to
// the selected summary value. In a household book Data and Total cover only
// the accounts whose transactions the reader may see (Listed); AmountTotal also
// includes the lines of accounts shared for reports only, reported separately
// as ReportsOnlyAmount.
func (s *DashboardService) ReportsTransactions(ctx context.Context, book repository.Book, q ReportDetailQuery) (*ReportDetails, error) {
	direction := strings.TrimSpace(q.Direction)
	switch direction {
	case ReportIncome, ReportSpending, ReportNet, ReportPrincipal:
	default:
		return nil, NewInputError("direction must be income, spending, net or principal")
	}
	groupBy := strings.TrimSpace(q.GroupBy)
	if groupBy == "" {
		groupBy = ReportByCategory
	}
	switch groupBy {
	case ReportByCategory, ReportByMerchant, ReportByAccount:
	default:
		return nil, NewInputError("group_by must be category, merchant or account")
	}
	if q.Offset < 0 {
		return nil, NewInputError("offset must be non-negative")
	}
	if q.From.IsZero() || q.To.IsZero() {
		return nil, NewInputError("from and to are required")
	}
	from, to := utcDay(q.From), utcDay(q.To)
	if !from.Before(to) {
		return nil, NewInputError("from must be before to")
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	// A household share for reports only counts in amounts, never in the rows.
	listed, rest := book, book
	listed.Balances, rest.Balances = book.Listed, book.ReportsOnlyAccounts()
	if direction == ReportPrincipal {
		outflow, err := parseOutflowFilter(q.GroupKey, q.Filter.AccountIDs)
		if err != nil {
			return nil, err
		}
		currency, err := s.repo.Currency(ctx, book)
		if err != nil {
			return nil, err
		}
		rows, total, amount, err := s.repo.OutflowTransactions(ctx, listed, from, to, outflow, limit, q.Offset)
		if err != nil {
			return nil, err
		}
		out := &ReportDetails{
			From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Direction: direction, GroupBy: groupBy,
			Currency: currency.Symbol, Data: make([]ReportTransaction, 0, len(rows)), Total: total,
			Limit: limit, Offset: q.Offset, AmountTotal: amount.String(),
		}
		if !rest.Balances.Empty() {
			unlisted, err := s.repo.OutflowTotal(ctx, rest, from, to, outflow)
			if err != nil {
				return nil, err
			}
			out.addUnlisted(amount, unlisted.Amount)
		}
		for _, row := range rows {
			out.Data = append(out.Data, ReportTransaction{
				TransactionID: row.TransactionID, Date: row.Date.Format(time.DateOnly), Merchant: row.Merchant,
				AccountID: row.AccountID, AccountName: row.AccountName, Amount: row.Amount.String(),
				Categories: []string(row.Categories), Refund: row.Refund, PrincipalRepayment: row.PrincipalRepayment,
				LoanPart: row.LoanPart, Split: row.Split,
			})
		}
		return out, nil
	}
	// GroupKey is not trimmed: a legacy merchant name may end with a space,
	// and its summary group key must select that exact merchant.
	selection, err := parseReportSelection(groupBy, q.GroupKey)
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
	rows, total, amountTotal, err := s.repo.ReportTransactions(ctx, listed, from, to, direction, filter, selection, limit, q.Offset)
	if err != nil {
		return nil, err
	}
	out := &ReportDetails{
		From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Direction: direction, GroupBy: groupBy,
		Currency: currency.Symbol, Data: make([]ReportTransaction, 0, len(rows)),
		Total: total, Limit: limit, Offset: q.Offset, AmountTotal: amountTotal.String(),
	}
	if !rest.Balances.Empty() {
		unlisted, err := s.repo.ReportAmount(ctx, rest, from, to, direction, filter, selection)
		if err != nil {
			return nil, err
		}
		out.addUnlisted(amountTotal, unlisted)
		amountTotal = amountTotal.Add(unlisted)
	}
	if direction == ReportNet && q.GroupKey == "" && outflowsFit(filter) {
		other, err := s.otherOutflows(ctx, book, from, to, filter.AccountIDs)
		if err != nil {
			return nil, err
		}
		out.OtherOutflows = other.list()
		out.AmountTotal = amountTotal.Sub(other.total).String()
	}
	for _, row := range rows {
		categories := append([]string(nil), row.Categories...)
		sort.Strings(categories)
		out.Data = append(out.Data, ReportTransaction{
			TransactionID: row.TransactionID, Date: row.Date.Format(time.DateOnly), Merchant: row.Merchant,
			AccountID: row.AccountID, AccountName: row.AccountName, Amount: row.Amount.String(),
			Categories: categories, Refund: row.Refund, PrincipalRepayment: row.PrincipalRepayment, Split: row.Split,
		})
	}
	return out, nil
}

// addUnlisted adds what the accounts shared for reports only bring to the sum
// of the listed rows.
func (d *ReportDetails) addUnlisted(listed, unlisted decimal.Decimal) {
	if unlisted.IsZero() {
		return
	}
	d.ReportsOnlyAmount = new(unlisted.String())
	d.AmountTotal = listed.Add(unlisted).String()
}

// parseReportSelection reads the group key of a summary or trend part back
// into a detail selection. The key has to match the grouping it came from.
func parseReportSelection(groupBy, key string) (repository.ReportSelection, error) {
	if key == "" {
		return repository.ReportSelection{}, nil
	}
	invalid := NewInputError("group_key does not match group_by")
	switch groupBy {
	case ReportByCategory:
		if key == "category:none" {
			return repository.ReportSelection{Uncategorized: true}, nil
		}
		id, ok := reportKeyID(key, "category:")
		if !ok {
			return repository.ReportSelection{}, invalid
		}
		return repository.ReportSelection{CategoryID: &id}, nil
	case ReportByMerchant:
		name, ok := strings.CutPrefix(key, "merchant:")
		if !ok || name == "" {
			return repository.ReportSelection{}, invalid
		}
		return repository.ReportSelection{Merchant: &name}, nil
	case ReportByAccount:
		id, ok := reportKeyID(key, "account:")
		if !ok {
			return repository.ReportSelection{}, invalid
		}
		return repository.ReportSelection{AccountID: &id}, nil
	}
	return repository.ReportSelection{}, invalid
}

func reportKeyID(key, prefix string) (int64, bool) {
	raw, ok := strings.CutPrefix(key, prefix)
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		return 0, false
	}
	return id, true
}
