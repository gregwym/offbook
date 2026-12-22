package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// Domain errors for the trade entry surface.
var (
	ErrInvalidTradeKind    = inputError("trade kind must be 'buy' or 'sell'")
	ErrTradeNotFound       = inputError("trade not found")
	ErrInvalidQuantity     = inputError("quantity must be > 0")
	ErrInvalidPrice        = inputError("price must be > 0")
	ErrUnsupportedAccount  = inputError("trades may only be recorded on brokerage-type accounts")
	ErrUnknownAsset        = inputError("asset not found")
	ErrCashAssetMismatch   = inputError("cash leg must be in the account's primary quote asset")
	ErrSecurityEqualsQuote = inputError("trade asset must differ from the account's cash asset")
)

// priceSourceTrade tags price observations derived from a user-entered
// trade (Tier-1 manual price entry, ADR-0013 §5). Distinct from provider
// sources ('coingecko', 'frankfurter') and 'manual' (the standalone
// set-price surface, #373) so provenance stays inspectable.
const priceSourceTrade = "trade"

// Brokerage-style accounts are the only ones that accept trades. The
// list mirrors the position-model intent: bank-style accounts hold a
// single cash position and don't need trade pairing.
var brokerageAccountTypes = map[string]struct{}{
	"investment": {},
	"crypto":     {},
}

// RecordTradeInput is the validated payload for POST /accounts/:id/trades.
// Kind ∈ {"buy", "sell"}. Quantity and Price are always supplied positive;
// the service handles sign and pairing.
//
// Price is denominated in the parent account's primary quote asset
// (i.e. the cash sleeve). Multi-currency trades (security price quoted
// in a non-account currency) are out of scope for the manual form —
// users can record them by entering the cash leg manually.
type RecordTradeInput struct {
	Kind      string          // "buy" | "sell"
	AssetID   int64           // security being traded
	Quantity  decimal.Decimal // always positive; service flips sign per kind
	Price     decimal.Decimal // per-unit, in account's quote currency
	TradeDate time.Time
	Notes     *string
}

// TradeRecord bundles the persisted pair + updated positions so the
// handler can return both in a single response without extra fetches.
type TradeRecord struct {
	SecurityLeg      *model.Transaction `json:"security_leg"`
	CashLeg          *model.Transaction `json:"cash_leg"`
	SecurityPosition *model.Position    `json:"security_position"`
	CashPosition     *model.Position    `json:"cash_position"`
}

// TradeService owns the manual "Record a trade" flow and is the entry
// point for future ingestion sources that want to write paired-row
// trades (e.g. Plaid investment-transactions, CSV imports).
type TradeService struct {
	db        *gorm.DB
	accounts  repository.AccountRepository
	assets    repository.AssetRepository
	txns      repository.TransactionRepository
	positions repository.PositionRepository
	prices    repository.PriceRepository
	users     repository.UserRepository
}

func NewTradeService(
	db *gorm.DB,
	accounts repository.AccountRepository,
	assets repository.AssetRepository,
	txns repository.TransactionRepository,
	positions repository.PositionRepository,
	prices repository.PriceRepository,
	users repository.UserRepository,
) *TradeService {
	return &TradeService{
		db:        db,
		accounts:  accounts,
		assets:    assets,
		txns:      txns,
		positions: positions,
		prices:    prices,
		users:     users,
	}
}

// Record validates the input, writes the paired transaction rows in one
// DB transaction, updates the security + cash positions, and recomputes
// cost basis on the security position from the full trade history. The
// invariant from ADR-0013 — "the app never invents transactions" — still
// holds: this method is itself a real event (the user typed it).
func (s *TradeService) Record(ctx context.Context, userID, accountID int64, in RecordTradeInput) (*TradeRecord, error) {
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	switch kind {
	case "buy", "sell":
	default:
		return nil, ErrInvalidTradeKind
	}
	if !in.Quantity.IsPositive() {
		return nil, ErrInvalidQuantity
	}
	if !in.Price.IsPositive() {
		return nil, ErrInvalidPrice
	}
	if in.TradeDate.IsZero() {
		return nil, ErrMissingDate
	}

	acct, err := s.accounts.GetByID(ctx, userID, accountID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrAccountNotFound
		}
		return nil, fmt.Errorf("trade: load account: %w", err)
	}
	if _, ok := brokerageAccountTypes[acct.AccountType]; !ok {
		return nil, ErrUnsupportedAccount
	}
	if in.AssetID == acct.PrimaryQuoteAssetID {
		return nil, ErrSecurityEqualsQuote
	}
	if _, err := s.assets.GetByID(ctx, in.AssetID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrUnknownAsset
		}
		return nil, fmt.Errorf("trade: load asset: %w", err)
	}

	// Derive signed amounts. Sign convention matches the rest of the app:
	// positive = inflow into the account, negative = outflow. For a buy,
	// the security flows IN, cash flows OUT. For a sell, opposite.
	cashTotal := in.Price.Mul(in.Quantity)
	var secAmount, cashAmount decimal.Decimal
	switch kind {
	case "buy":
		secAmount = in.Quantity
		cashAmount = cashTotal.Neg()
	case "sell":
		secAmount = in.Quantity.Neg()
		cashAmount = cashTotal
	}

	descSec := tradeDescription(kind, in.Quantity, in.Price)
	descCash := descSec // mirror on both legs so the transaction list reads
	method := "manual"
	source := "manual"

	secLeg := &model.Transaction{
		UserID:               userID,
		AccountID:            accountID,
		AssetID:              in.AssetID,
		Kind:                 model.KindTradeLeg,
		Amount:               secAmount,
		Description:          &descSec,
		TransactionDate:      in.TradeDate,
		Source:               source,
		CategorizationMethod: &method,
		Notes:                in.Notes,
	}
	cashLeg := &model.Transaction{
		UserID:               userID,
		AccountID:            accountID,
		AssetID:              acct.PrimaryQuoteAssetID,
		Kind:                 model.KindTradeLeg,
		Amount:               cashAmount,
		Description:          &descCash,
		TransactionDate:      in.TradeDate,
		Source:               source,
		CategorizationMethod: &method,
		Notes:                in.Notes,
	}

	var record TradeRecord
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		txRepo := repository.NewTransactionRepository(tx)
		priceRepo := repository.NewPriceRepository(tx)

		if err := txRepo.CreateTradePair(ctx, secLeg, cashLeg); err != nil {
			return fmt.Errorf("create trade pair: %w", err)
		}

		// Persist the user-supplied trade price as a Tier-1 price
		// observation (source='trade') so the security position values at
		// last-trade price with the existing staleness flagging (#352).
		// Without this, a manually tracked equity is permanently unpriceable
		// — there is no equity price provider (ADR-0014 ships crypto+FX only)
		// — and its position would value at $0-but-partial forever. The price
		// is quoted in the account's cash sleeve (in.Price is per-unit in the
		// account's primary quote asset), which is exactly the direct hop
		// valuation.Value tries first (asset → account quote → user currency).
		tradePrice := &model.Price{
			AssetID:      in.AssetID,
			QuoteAssetID: acct.PrimaryQuoteAssetID,
			AsOf:         in.TradeDate,
			Price:        in.Price,
			Source:       priceSourceTrade,
		}
		if err := priceRepo.Insert(ctx, tradePrice); err != nil {
			return fmt.Errorf("insert trade price: %w", err)
		}

		secPos, err := s.refresh(ctx, tx, userID, accountID, in.AssetID)
		if err != nil {
			return err
		}
		cashPos, err := s.refresh(ctx, tx, userID, accountID, acct.PrimaryQuoteAssetID)
		if err != nil {
			return err
		}

		record = TradeRecord{
			SecurityLeg:      secLeg,
			CashLeg:          cashLeg,
			SecurityPosition: secPos,
			CashPosition:     cashPos,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &record, nil
}

// Delete removes both sides of the trade that contains the given entry.
func (s *TradeService) Delete(ctx context.Context, userID, id int64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		txns := repository.NewTransactionRepository(tx)
		leg, err := txns.GetByID(ctx, userID, id)
		if errors.Is(err, repository.ErrNotFound) || err == nil && (leg.Kind != model.KindTradeLeg || leg.TransferPairID == nil) {
			return ErrTradeNotFound
		}
		if err != nil {
			return err
		}
		other, err := txns.GetByID(ctx, userID, *leg.TransferPairID)
		if err != nil {
			return fmt.Errorf("trade: load the other side: %w", err)
		}
		for _, t := range []*model.Transaction{leg, other} {
			if err := txns.SoftDelete(ctx, userID, t.ID); err != nil {
				return fmt.Errorf("trade: delete: %w", err)
			}
		}
		for _, t := range []*model.Transaction{leg, other} {
			if _, err := s.refresh(ctx, tx, userID, t.AccountID, t.AssetID); err != nil {
				return err
			}
		}
		return nil
	})
}

// refresh works from the whole history rather than from deltas. A sale larger
// than the recorded holding leaves it negative until the missing purchase is
// added. An account's own cash has no cost basis.
func (s *TradeService) refresh(ctx context.Context, tx *gorm.DB, userID, accountID, assetID int64) (*model.Position, error) {
	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("trade: load user: %w", err)
	}
	result, err := valuation.Recompute(ctx, repository.NewTransactionRepository(tx), s.prices, userID, accountID, assetID, user.PrimaryCurrencyAssetID)
	if err != nil {
		return nil, fmt.Errorf("trade: recompute position: %w", err)
	}
	var cash int64
	if err := tx.Unscoped().Model(&model.Account{}).Where("id = ?", accountID).Pluck("primary_quote_asset_id", &cash).Error; err != nil {
		return nil, fmt.Errorf("trade: load account currency: %w", err)
	}
	position := &model.Position{UserID: userID, AccountID: accountID, AssetID: assetID, Quantity: result.Quantity}
	if result.HasCostBasis && assetID != cash {
		position.CostBasis = &result.CostBasis
	}
	if err := repository.NewPositionRepository(tx).Upsert(ctx, position); err != nil {
		return nil, fmt.Errorf("trade: save position: %w", err)
	}
	return position, nil
}

// tradeDescription renders the canonical "Bought N AAPL @ $P" / "Sold
// …" string used on both legs. The transaction list collapses the pair
// using the matching description, so keep this stable.
func tradeDescription(kind string, qty, price decimal.Decimal) string {
	verb := "Bought"
	if kind == "sell" {
		verb = "Sold"
	}
	return fmt.Sprintf("%s %s @ %s", verb, qty.String(), price.String())
}
