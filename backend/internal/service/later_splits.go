package service

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// SettleSplits brings the splits that no source listed in line with a person's
// ledger. It writes an entry for each one that the market names and the bank's
// report proves, and takes an earlier one back once the split is listed after
// all. Everything that changes a holding or learns of a split ends with it, in
// the same transaction and with the ledger locked, so running it again changes
// nothing.
func SettleSplits(ctx context.Context, tx *gorm.DB, userID int64) error {
	changed, err := repository.WithdrawSplits(ctx, tx, userID)
	if err != nil {
		return fmt.Errorf("withdraw splits: %w", err)
	}
	missing, err := repository.MissingSplits(ctx, tx, userID)
	if err != nil {
		return fmt.Errorf("missing splits: %w", err)
	}
	if len(missing) > 0 {
		rows := make([]model.Transaction, len(missing))
		for i, m := range missing {
			rows[i] = splitEntry(model.Transaction{
				UserID: m.UserID, AccountID: m.AccountID, AssetID: m.AssetID, Amount: m.Units, TransactionDate: m.Day, CausedByObservationID: &missing[i].ReportID,
			}, SplitRatio{m.After, m.Before})
			changed = append(changed, repository.AccountAssetPair{AccountID: m.AccountID, AssetID: m.AssetID})
		}
		if err := saveSplits(ctx, tx, rows); err != nil {
			return err
		}
	}
	done := map[repository.AccountAssetPair]bool{}
	for _, holding := range changed {
		if done[holding] {
			continue
		}
		done[holding] = true
		if _, err := RefreshCost(ctx, tx, userID, holding.AccountID, holding.AssetID); err != nil {
			return err
		}
	}
	return nil
}

// SettleAllSplits does it for everyone with a split to add, after the market's
// splits were saved.
func SettleAllSplits(ctx context.Context, db *gorm.DB) error {
	missing, err := repository.MissingSplits(ctx, db)
	if err != nil {
		return fmt.Errorf("missing splits: %w", err)
	}
	done := map[int64]bool{}
	for _, m := range missing {
		if done[m.UserID] {
			continue
		}
		done[m.UserID] = true
		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := repository.LockLedger(ctx, tx, m.UserID); err != nil {
				return err
			}
			return SettleSplits(ctx, tx, m.UserID)
		}); err != nil {
			return err
		}
	}
	return nil
}

// SplitRatio is how many units take the place of how many.
type SplitRatio struct {
	After  decimal.Decimal `json:"after"`
	Before decimal.Decimal `json:"before"`
}

func splitEntry(t model.Transaction, ratio SplitRatio) model.Transaction {
	t.Kind, t.Source = model.KindFlow, "system"
	t.Description = new(fmt.Sprintf("%s-for-%s stock split", ratio.After, ratio.Before))
	t.CategorizationMethod = new(MethodBank)
	return t
}

func saveSplits(ctx context.Context, tx *gorm.DB, rows []model.Transaction) error {
	var category int64
	if err := tx.WithContext(ctx).Model(&model.Category{}).Where("slug = ?", model.StockSplitsCategorySlug).Pluck("id", &category).Error; err != nil {
		return fmt.Errorf("split category: %w", err)
	}
	for i := range rows {
		rows[i].CategoryID = &category
	}
	if err := tx.WithContext(ctx).Create(&rows).Error; err != nil {
		return fmt.Errorf("save splits: %w", err)
	}
	return nil
}

// priceWindow is how old a bank's price can be for the report it came with.
const priceWindow = 7 * 24 * time.Hour

// likelySplits finds the differences that only a split explains, for a split
// that the market does not name. differ maps an asset to what the ledger holds
// on the day of its newest report. Between two reports in a row the units
// changed by a small ratio, the bank's price by its inverse, and the cash of
// the account not at all: a trade always moves cash. reports are those of one
// account, newest first.
func likelySplits(ctx context.Context, db *gorm.DB, account *model.Account, reports []model.AccountBalanceObservation, differ map[int64]decimal.Decimal) (map[int64]likelySplit, error) {
	if db == nil || len(differ) == 0 || !model.IsPortfolioAccountType(account.AccountType) {
		return nil, nil
	}
	cash := map[time.Time]decimal.Decimal{}
	of := map[int64][]model.AccountBalanceObservation{}
	for _, o := range reports {
		if o.Source != "plaid" {
			continue
		}
		if o.AssetID == account.PrimaryQuoteAssetID {
			cash[o.AsOf] = o.ObservedQuantity
		} else if _, ok := differ[o.AssetID]; ok {
			of[o.AssetID] = append(of[o.AssetID], o)
		}
	}
	out := map[int64]likelySplit{}
	var asked []repository.PriceAtQuery
	for asset, ledger := range differ {
		own := of[asset]
		for i := 0; i+1 < len(own); i++ {
			next, last := own[i], own[i+1]
			if next.ObservedQuantity.Equal(last.ObservedQuantity) {
				continue
			}
			before, known := cash[last.AsOf]
			after, same := cash[next.AsOf]
			ratio := smallRatio(last.ObservedQuantity, next.ObservedQuantity)
			if ratio == nil || !known || !same || !before.Equal(after) || !last.ObservedQuantity.Equal(ledger) {
				break
			}
			out[asset] = likelySplit{SplitRatio: *ratio, day: dayTime(next.AsOf)}
			pair := repository.PricePair{AssetID: asset, QuoteAssetID: account.PrimaryQuoteAssetID}
			asked = append(asked, repository.PriceAtQuery{PricePair: pair, AsOf: last.AsOf}, repository.PriceAtQuery{PricePair: pair, AsOf: next.AsOf})
			break
		}
	}
	prices, err := repository.BankPricesAt(ctx, db, asked, priceWindow)
	if err != nil {
		return nil, fmt.Errorf("bank prices: %w", err)
	}
	for i := 0; i < len(asked); i += 2 {
		asset := asked[i].AssetID
		if !inverse(prices[asked[i]], prices[asked[i+1]], out[asset].SplitRatio) {
			delete(out, asset)
		}
	}
	return out, nil
}

// likelySplitOf is likelySplits for one difference.
func likelySplitOf(ctx context.Context, db *gorm.DB, account *model.Account, latest *model.AccountBalanceObservation, ledger decimal.Decimal) (*likelySplit, error) {
	if latest.Source != "plaid" || !model.IsPortfolioAccountType(account.AccountType) {
		return nil, nil
	}
	reports, err := repository.NewBalanceObservationRepository(db).ListByAccount(ctx, account.UserID, account.ID)
	if err != nil {
		return nil, err
	}
	found, err := likelySplits(ctx, db, account, reports, map[int64]decimal.Decimal{latest.AssetID: ledger})
	if likely, ok := found[latest.AssetID]; ok && err == nil {
		return &likely, nil
	}
	return nil, err
}

type likelySplit struct {
	SplitRatio
	day time.Time
}

// smallRatio names the ratio of a split with no side above
// repository.MaxSplitSide that makes one quantity the other.
func smallRatio(before, after decimal.Decimal) *SplitRatio {
	if !before.IsPositive() || !after.IsPositive() {
		return nil
	}
	for a := int64(1); a <= repository.MaxSplitSide; a++ {
		for b := int64(1); b <= repository.MaxSplitSide; b++ {
			ratio := SplitRatio{decimal.NewFromInt(a), decimal.NewFromInt(b)}
			// The smallest sides come first, so 2 for 1 is never 4 for 2.
			if a != b && after.Mul(ratio.Before).Sub(before.Mul(ratio.After)).Abs().LessThanOrEqual(repository.UnitsTolerance.Mul(ratio.Before)) {
				return &ratio
			}
		}
	}
	return nil
}

// inverse reports whether a price moved as a split makes it move. The market
// moves it too, by up to a tenth. For a ratio near one that is as much as the
// split itself, so less is allowed there.
func inverse(before, after decimal.Decimal, ratio SplitRatio) bool {
	if !before.IsPositive() || !after.IsPositive() {
		return false
	}
	value := after.Mul(ratio.After).Div(before.Mul(ratio.Before))
	larger, smaller := decimal.Max(ratio.After, ratio.Before), decimal.Min(ratio.After, ratio.Before)
	allowed := decimal.Min(decimal.New(1, -1), larger.Div(smaller).Sub(decimal.NewFromInt(1)).Div(decimal.NewFromInt(5)))
	return value.Sub(decimal.NewFromInt(1)).Abs().LessThanOrEqual(allowed)
}
