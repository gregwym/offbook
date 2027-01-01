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
	db       *gorm.DB
	accounts repository.AccountRepository
	assets   repository.AssetRepository
	batched  bool
}

func NewTradeService(db *gorm.DB, accounts repository.AccountRepository, assets repository.AssetRepository) *TradeService {
	return &TradeService{db: db, accounts: accounts, assets: assets}
}

// InBatch leaves SettleSplits to the caller, as in TransactionService.
func (s *TradeService) InBatch() *TradeService {
	s.batched = true
	return s
}

func (s *TradeService) settle(ctx context.Context, tx *gorm.DB, userID int64) error {
	if s.batched {
		return nil
	}
	return SettleSplits(ctx, tx, userID)
}

// Record validates the input, writes the paired transaction rows in one
// DB transaction, updates the security + cash positions, and recomputes
// cost basis on the security position from the full trade history. The
// invariant from ADR-0013 — "the app never invents transactions" — still
// holds: this method is itself a real event (the user typed it).
//
// What was paid stays in the two entries and gives the cost. What the security
// is worth comes from `prices`, which a trade never writes to.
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
	if !model.IsPortfolioAccountType(acct.AccountType) {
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
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		txRepo := repository.NewTransactionRepository(tx)

		if err := txRepo.CreateTradePair(ctx, secLeg, cashLeg); err != nil {
			return fmt.Errorf("create trade pair: %w", err)
		}

		// The trade can be what a split was waiting for.
		if err := s.settle(ctx, tx, userID); err != nil {
			return err
		}
		secPos, err := RefreshTraded(ctx, tx, userID, accountID, in.AssetID)
		if err != nil {
			return err
		}
		cashPos, err := RefreshTraded(ctx, tx, userID, accountID, acct.PrimaryQuoteAssetID)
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
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		leg, err := repository.NewTransactionRepository(tx).GetWithHidden(ctx, userID, id)
		if errors.Is(err, repository.ErrNotFound) || err == nil && (leg.Kind != model.KindTradeLeg || leg.TransferPairID == nil) {
			return ErrTradeNotFound
		}
		if err != nil {
			return err
		}
		if err := deleteTrade(ctx, tx, leg); err != nil {
			return err
		}
		return s.settle(ctx, tx, userID)
	})
}

// deleteTrade removes a side of a trade and the other one if it is there.
func deleteTrade(ctx context.Context, tx *gorm.DB, leg *model.Transaction) error {
	txns := repository.NewTransactionRepository(tx)
	legs := []*model.Transaction{leg}
	if leg.TransferPairID != nil {
		other, err := txns.GetWithHidden(ctx, leg.UserID, *leg.TransferPairID)
		if err == nil {
			legs = append(legs, other)
		} else if !errors.Is(err, repository.ErrNotFound) {
			return fmt.Errorf("trade: load the other side: %w", err)
		}
	}
	for _, t := range legs {
		if err := txns.SoftDelete(ctx, t.UserID, t.ID); err != nil {
			return fmt.Errorf("trade: delete: %w", err)
		}
	}
	for _, t := range legs {
		if _, err := RefreshTraded(ctx, tx, t.UserID, t.AccountID, t.AssetID); err != nil {
			return err
		}
	}
	return nil
}

// RefreshTraded works the quantity and cost out from the whole history rather
// than from deltas. A sale larger than the recorded holding leaves it negative
// until the missing purchase is added. An account's own cash has no cost basis.
func RefreshTraded(ctx context.Context, tx *gorm.DB, userID, accountID, assetID int64) (*model.Position, error) {
	user, err := repository.NewUserRepository(tx).GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("trade: load user: %w", err)
	}
	result, err := valuation.Recompute(ctx, repository.NewTransactionRepository(tx), repository.NewPriceRepository(tx), userID, accountID, assetID, user.PrimaryCurrencyAssetID)
	if err != nil {
		return nil, fmt.Errorf("trade: recompute position: %w", err)
	}
	var cash int64
	if err := tx.Unscoped().Model(&model.Account{}).Where("id = ?", accountID).Pluck("primary_quote_asset_id", &cash).Error; err != nil {
		return nil, fmt.Errorf("trade: load account currency: %w", err)
	}
	position := &model.Position{UserID: userID, AccountID: accountID, AssetID: assetID, Quantity: result.Quantity}
	if assetID != cash {
		bank, err := repository.ReportedCost(ctx, tx, accountID, assetID, result.Quantity)
		if err != nil {
			return nil, fmt.Errorf("trade: reported cost: %w", err)
		}
		switch {
		case bank != nil:
			position.CostBasis = bank
		case result.HasCostBasis:
			cb := result.CostBasis
			position.CostBasis = &cb
		}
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
