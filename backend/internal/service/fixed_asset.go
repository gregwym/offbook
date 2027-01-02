package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// fillFixedAssetSummary builds the fixed asset page detail (#1243). It reads
// the attached loans and their ledger balances in one query, values them in
// the asset's currency with the existing valuation/FX rules, and appends the
// asset's own value history.
func (s *AccountService) fillFixedAssetSummary(ctx context.Context, userID int64, r *AccountResponse) error {
	if r.Account == nil || r.AccountType != "fixed_asset" {
		return nil
	}
	summary := &FixedAssetSummary{
		Loans: []FixedAssetLoan{}, Owed: decimal.Zero, Equity: r.Balance,
		Complete: r.BalanceComplete, AsOf: time.Now().UTC().Format(time.DateOnly),
		ValueHistory: []AssetValuePoint{},
	}
	if s.db != nil {
		var rows []struct {
			ID         int64
			Name       string
			CurrencyID int64
			Currency   string
			Balance    string
		}
		err := s.db.WithContext(ctx).Raw(`
			SELECT a.id, a.name, a.primary_quote_asset_id AS currency_id, cur.symbol AS currency,
			       COALESCE(SUM(t.amount), 0)::text AS balance
			FROM accounts a
			JOIN assets cur ON cur.id = a.primary_quote_asset_id
			LEFT JOIN transactions t ON t.account_id = a.id AND t.user_id = a.user_id
			  AND t.asset_id = a.primary_quote_asset_id AND t.deleted_at IS NULL
			WHERE a.user_id = ? AND a.account_type = 'loan' AND a.fixed_asset_account_id = ?
			  AND a.deleted_at IS NULL AND a.is_active
			GROUP BY a.id, a.name, a.primary_quote_asset_id, cur.symbol
			ORDER BY a.id
		`, userID, r.ID).Scan(&rows).Error
		if err != nil {
			return fmt.Errorf("load fixed asset loans: %w", err)
		}
		now := time.Now().UTC()
		loanAssets := map[int64]bool{}
		for _, row := range rows {
			loanAssets[row.CurrencyID] = true
		}
		var convert func(assetID int64, qty decimal.Decimal) (decimal.Decimal, bool, error)
		if s.valuationSvc == nil {
			convert = func(assetID int64, qty decimal.Decimal) (decimal.Decimal, bool, error) {
				if assetID == r.PrimaryQuoteAssetID {
					return qty, true, nil
				}
				return decimal.Zero, false, nil
			}
		} else {
			val, _, err := preloadValuation(ctx, s.db, s.valuationSvc, loanAssets, map[int64]bool{r.PrimaryQuoteAssetID: true}, now, now)
			if err != nil {
				return fmt.Errorf("value fixed asset loans: %w", err)
			}
			convert = func(assetID int64, qty decimal.Decimal) (decimal.Decimal, bool, error) {
				if assetID == r.PrimaryQuoteAssetID {
					return qty, true, nil
				}
				priced, err := val.Value(ctx, model.Position{AssetID: assetID, Quantity: qty}, now, r.PrimaryQuoteAssetID)
				if err == nil {
					return priced.Value, true, nil
				}
				if errors.Is(err, valuation.ErrNoPrice) {
					return decimal.Zero, false, nil
				}
				return decimal.Zero, false, err
			}
		}
		owed := decimal.Zero
		complete := r.BalanceComplete
		for _, row := range rows {
			signed, err := decimal.NewFromString(row.Balance)
			if err != nil {
				return fmt.Errorf("parse loan %d balance: %w", row.ID, err)
			}
			owedNative := signed.Neg()
			if owedNative.IsNegative() {
				owedNative = decimal.Zero
			}
			converted, priced, err := convert(row.CurrencyID, owedNative)
			if err != nil {
				return fmt.Errorf("value loan %d: %w", row.ID, err)
			}
			if !priced {
				complete = false
			}
			owed = owed.Add(converted)
			summary.Loans = append(summary.Loans, FixedAssetLoan{
				ID: row.ID, Name: row.Name, Balance: converted, BalanceComplete: priced, Currency: r.Currency,
			})
		}
		summary.Owed = owed
		summary.Equity = r.Balance.Sub(owed)
		summary.Complete = complete
		if len(rows) > 0 && complete && r.Balance.IsPositive() {
			pct := owed.Mul(decimal.NewFromInt(100)).DivRound(r.Balance, 4)
			summary.OwedPercent = &pct
		}
		history, err := s.fixedAssetValueHistory(ctx, userID, r.ID, r.PrimaryQuoteAssetID)
		if err != nil {
			return err
		}
		summary.ValueHistory = history
	}
	r.FixedAsset = summary
	return nil
}

func (s *AccountService) fixedAssetValueHistory(ctx context.Context, userID, accountID, assetID int64) ([]AssetValuePoint, error) {
	var rows []struct {
		Day        time.Time
		AmountText string
	}
	if err := s.db.WithContext(ctx).Raw(`
		SELECT transaction_date AS day, amount::text AS amount_text
		FROM transactions
		WHERE deleted_at IS NULL AND user_id = ? AND account_id = ? AND asset_id = ?
		ORDER BY transaction_date ASC, id ASC
	`, userID, accountID, assetID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	running := decimal.Zero
	out := []AssetValuePoint{}
	for _, row := range rows {
		amt, err := decimal.NewFromString(row.AmountText)
		if err != nil {
			continue
		}
		running = running.Add(amt)
		day := row.Day.UTC().Format(time.DateOnly)
		point := AssetValuePoint{Date: day, Value: running}
		if len(out) > 0 && out[len(out)-1].Date == day {
			out[len(out)-1] = point
		} else {
			out = append(out, point)
		}
	}
	return out, nil
}
