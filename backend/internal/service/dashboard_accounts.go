package service

import (
	"context"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// AccountBalance is one account of a book, valued in its own currency.
// Visibility is full_read when the reader may open its transactions: it is
// their own, or shared as fully visible.
type AccountBalance struct {
	AccountID   int64  `json:"account_id"`
	Name        string `json:"name"`
	AccountType string `json:"account_type"`
	Currency    string `json:"currency"`
	// PrimaryQuoteAssetID is the account's cash asset. Public pages need it
	// to tell a cash amount from a security quantity, including on another
	// member's fully visible account.
	PrimaryQuoteAssetID int64      `json:"primary_quote_asset_id"`
	Balance             string     `json:"balance"`
	Complete            bool       `json:"complete"`
	PricesFrom          *time.Time `json:"prices_from,omitempty"`
	BalanceCheckedOn    *string    `json:"balance_checked_on,omitempty"`
	OwnerUserID         int64      `json:"owner_user_id"`
	Visibility          string     `json:"visibility"`
}

// Accounts lists the book's accounts with what they are worth now.
func (s *DashboardService) Accounts(ctx context.Context, book repository.Book) ([]AccountBalance, error) {
	accounts, err := s.repo.Accounts(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	holdings, err := s.repo.Holdings(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	held := map[int64][]repository.Holding{}
	for _, h := range holdings {
		held[h.AccountID] = append(held[h.AccountID], h)
	}
	now := s.now()
	assetIDs, quoteIDs := map[int64]bool{}, map[int64]bool{}
	for _, a := range accounts {
		quoteIDs[a.CurrencyID] = true
		for _, h := range held[a.ID] {
			assetIDs[h.AssetID] = true
		}
	}
	val, _, err := preloadValuation(ctx, s.repo.DB(), s.val, assetIDs, quoteIDs, now.UTC(), now.UTC())
	if err != nil {
		return nil, err
	}
	out := make([]AccountBalance, 0, len(accounts))
	for _, a := range accounts {
		worth, err := s.valueWith(ctx, val, held[a.ID], now, model.Asset{ID: a.CurrencyID, Symbol: a.Currency})
		if err != nil {
			return nil, err
		}
		visibility := model.VisibilityReportsOnly
		if book.Lists(a.ID) {
			visibility = model.VisibilityFullRead
		}
		out = append(out, AccountBalance{
			AccountID: a.ID, Name: a.Name, AccountType: a.AccountType, Currency: a.Currency,
			PrimaryQuoteAssetID: a.CurrencyID,
			Balance:             worth.total.String(), Complete: worth.complete && !a.HoldingsPending, PricesFrom: worth.oldestPrice,
			BalanceCheckedOn: checkedOn(a.CheckedFrom, a.CheckedTo), OwnerUserID: a.OwnerUserID, Visibility: visibility,
		})
	}
	return out, nil
}

// checkedOn is the day an account's balances were checked, when they share one.
func checkedOn(from, to *time.Time) *string {
	if from == nil || to == nil {
		return nil
	}
	day := reportedOn(*from)
	if day != reportedOn(*to) {
		return nil
	}
	return &day
}

// reportedOn is the calendar day of a report. A report for a whole day is kept
// as midnight UTC of that day. One of a moment falls on the server's day.
func reportedOn(at time.Time) string {
	if !at.Equal(at.UTC().Truncate(24 * time.Hour)) {
		at = ReportDay(at)
	}
	return at.UTC().Format(time.DateOnly)
}

// AccountChange is how far one account's balance moved, in its own currency.
type AccountChange struct {
	AccountID int64  `json:"account_id"`
	Change    string `json:"change"`
}

// AccountChanges returns what each account gained or lost since the day before
// `from` ended. It leaves out an account whose balance is not fully known on
// both days, or whose history starts later: that change would be a guess. A
// linked credit card shows its posted balance, so its change leaves out what is
// pending as well.
func (s *DashboardService) AccountChanges(ctx context.Context, book repository.Book, from time.Time) ([]AccountChange, error) {
	ctx = repository.WithLedgerDays(ctx)
	if !from.Before(s.now()) {
		return nil, NewInputError("from must be a day that has begun")
	}
	accounts, err := s.repo.Accounts(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	balances, err := s.Accounts(ctx, book)
	if err != nil {
		return nil, err
	}
	now := make(map[int64]AccountBalance, len(balances))
	for _, b := range balances {
		now[b.AccountID] = b
	}
	before := utcDay(from).Add(-time.Nanosecond)
	pending, err := s.repo.CardPendingAfter(ctx, book.Balances, before)
	if err != nil {
		return nil, err
	}
	starts, err := s.repo.EarliestEntryDatesByAccount(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	heldByAccount, err := s.repo.HoldingsByAccountAt(ctx, book.Balances, before)
	if err != nil {
		return nil, err
	}
	assetIDs, quoteIDs := map[int64]bool{}, map[int64]bool{}
	for _, a := range accounts {
		quoteIDs[a.CurrencyID] = true
		for _, h := range heldByAccount[a.ID] {
			assetIDs[h.AssetID] = true
		}
	}
	val, _, err := preloadValuation(ctx, s.repo.DB(), s.val, assetIDs, quoteIDs, before.UTC(), before.UTC())
	if err != nil {
		return nil, err
	}
	out := []AccountChange{}
	for _, a := range accounts {
		balance := now[a.ID]
		if !balance.Complete {
			continue
		}
		start, known := starts[a.ID]
		if !known || start.After(before) {
			continue
		}
		was, err := s.valueWith(ctx, val, heldByAccount[a.ID], before, model.Asset{ID: a.CurrencyID, Symbol: a.Currency})
		if err != nil {
			return nil, err
		}
		if !was.complete {
			continue
		}
		is, err := decimal.NewFromString(balance.Balance)
		if err != nil {
			return nil, err
		}
		out = append(out, AccountChange{AccountID: a.ID, Change: is.Sub(was.total).Sub(pending[a.ID]).String()})
	}
	return out, nil
}

// TradeSummary is the AI-context view of a user's trade activity over
// a window. Per-asset detail intentionally rolls up to asset kind so
// the LLM sees the shape of the portfolio's activity without per-row
// quantities or tickers — keeps the prompt budget small and shields
// fingerprintable precision from the provider.
type TradeSummary struct {
	From      time.Time           `json:"from"`
	To        time.Time           `json:"to"`
	TotalLegs int64               `json:"total_legs"`
	ByKind    []TradeKindSnapshot `json:"by_kind"`
}

// TradeKindSnapshot is one row of TradeSummary.
type TradeKindSnapshot struct {
	Kind       string `json:"kind"`
	LegCount   int64  `json:"leg_count"`
	GrossValue string `json:"gross_value"`
}

// Trades returns the trade-activity rollup over [from, to). Used by
// the AI context builder; produces aggregates only — no raw rows, no
// tickers, no per-trade quantities.
func (s *DashboardService) Trades(ctx context.Context, book repository.Book, from, to time.Time) (*TradeSummary, error) {
	if from.IsZero() {
		from = s.now().AddDate(0, -3, 0)
	}
	if to.IsZero() {
		to = s.now().AddDate(0, 0, 1)
	}
	rows, err := s.repo.TradeSummaryByKind(ctx, book, from, to)
	if err != nil {
		return nil, err
	}
	out := &TradeSummary{From: from, To: to}
	for _, r := range rows {
		out.TotalLegs += r.LegCount
		out.ByKind = append(out.ByKind, TradeKindSnapshot{
			Kind:       r.Kind,
			LegCount:   r.LegCount,
			GrossValue: r.GrossValue.String(),
		})
	}
	return out, nil
}
