package service

import (
	"context"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// AccountBalance is one account of a book, valued in its own currency.
type AccountBalance struct {
	AccountID        int64      `json:"account_id"`
	Name             string     `json:"name"`
	AccountType      string     `json:"account_type"`
	Currency         string     `json:"currency"`
	Balance          string     `json:"balance"`
	Complete         bool       `json:"complete"`
	PricesFrom       *time.Time `json:"prices_from,omitempty"`
	BalanceCheckedOn *string    `json:"balance_checked_on,omitempty"`
	OwnerUserID      int64      `json:"owner_user_id"`
	Visibility       string     `json:"visibility"`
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
	out := make([]AccountBalance, 0, len(accounts))
	for _, a := range accounts {
		worth, err := s.value(ctx, book, held[a.ID], s.now(), model.Asset{ID: a.CurrencyID, Symbol: a.Currency})
		if err != nil {
			return nil, err
		}
		visibility := model.VisibilityBalanceOnly
		if book.NamesHoldings(a.ID) {
			visibility = model.VisibilityBalanceAndTxns
		}
		out = append(out, AccountBalance{
			AccountID: a.ID, Name: a.Name, AccountType: a.AccountType, Currency: a.Currency,
			Balance: worth.total.String(), Complete: worth.complete && !a.HoldingsPending, PricesFrom: worth.oldestPrice,
			BalanceCheckedOn: a.BalanceCheckedOn, OwnerUserID: a.OwnerUserID, Visibility: visibility,
		})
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
