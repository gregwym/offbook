package plaid

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

var ErrCorrectionSelection = errors.New("correction selection is unavailable or inconsistent")

type CorrectionItem struct {
	ResolveConfirmedNew bool `json:"resolve_confirmed_new,omitempty" jsonschema:"Only for recover_source. Resolve an unposted confirmed-new decision on a retired replacement by matching it to the recovered entry."`

	Statement     *StatementWindow `json:"statement,omitempty"`
	Action        string           `json:"action" jsonschema:"offset adds an opposite adjustment for a posted flow. withdraw_adjustment removes a system adjustment. recover_source projects an unbooked bank original. revise_opening and withdraw_opening require the existing bank opening ID and a confirmed statement."`
	TransactionID int64            `json:"transaction_id,omitempty" jsonschema:"Required except for recover_source."`
	SourceID      int64            `json:"source_id,omitempty" jsonschema:"For recover_source only, select one saved bank original by ID."`
}

type CorrectionLine = correctionFields[decimal.Decimal]

// Field order is part of the receipt digest. Keep it independent of the preview selector.
type correctionFields[T any] struct {
	ConfirmedNewLinkID int64 `json:"confirmed_new_link_id,omitempty"`

	OriginalID     int64     `json:"original_id,omitempty"`
	Evidence       string    `json:"evidence,omitempty"`
	Action         string    `json:"action"`
	TransactionID  int64     `json:"transaction_id,omitempty"`
	AccountID      int64     `json:"account_id"`
	AssetID        int64     `json:"asset_id"`
	SourceID       int64     `json:"source_id,omitempty"`
	CategoryID     *int64    `json:"category_id,omitempty"`
	Hidden         bool      `json:"hidden,omitempty"`
	Reviewed       bool      `json:"reviewed,omitempty"`
	ObservationID  *int64    `json:"observation_id,omitempty"`
	Date           string    `json:"date"`
	UpdatedAt      time.Time `json:"updated_at"`
	OriginalAmount T         `json:"original_amount"`
	Delta          T         `json:"delta"`

	// Only opening corrections carry the signed first-period totals.
	Statement *StatementWindow `json:"statement,omitempty"`
}

type CorrectionPosition struct {
	AccountID              int64            `json:"account_id"`
	AssetID                int64            `json:"asset_id"`
	Symbol                 string           `json:"symbol"`
	PostedBefore           decimal.Decimal  `json:"posted_before"`
	PostedAfter            decimal.Decimal  `json:"posted_after"`
	IncludingPendingBefore decimal.Decimal  `json:"including_pending_before"`
	IncludingPendingAfter  decimal.Decimal  `json:"including_pending_after"`
	HasOpening             bool             `json:"has_opening"`
	LatestObservationID    *int64           `json:"latest_observation_id,omitempty"`
	ReportedAt             *time.Time       `json:"reported_at,omitempty"`
	ReportedQuantity       *decimal.Decimal `json:"reported_quantity"`
	UnitPrice              *decimal.Decimal `json:"unit_price"`
	NetWorthDelta          *decimal.Decimal `json:"net_worth_delta"`
}

type CorrectionPreview struct {
	UndoOf       int64                `json:"undo_of,omitempty"`
	Lines        []CorrectionLine     `json:"lines"`
	Positions    []CorrectionPosition `json:"positions"`
	QuoteAssetID int64                `json:"quote_asset_id"`
	Digest       string               `json:"digest,omitempty"`
}

func (s *CorrectionReceipts) Preview(ctx context.Context, userID int64, items []CorrectionItem, undoOf int64) (CorrectionPreview, error) {
	for _, item := range items {
		if item.Action != "recover_source" && (item.SourceID != 0 || item.ResolveConfirmedNew) {
			return CorrectionPreview{}, ErrCorrectionSelection
		}
	}
	ctx = logging.WithPrivateLogs(ctx)
	var result CorrectionPreview
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = previewCorrections(ctx, tx, userID, items, undoOf, &bankRecoveryPlan{})
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return result, err
}

func previewCorrections(ctx context.Context, tx *gorm.DB, userID int64, items []CorrectionItem, undoOf int64, prepared *bankRecoveryPlan) (CorrectionPreview, error) {
	if undoOf < 0 || (undoOf == 0 && len(items) == 0) || (undoOf > 0 && len(items) > 0) {
		return CorrectionPreview{}, ErrCorrectionSelection
	}
	user, err := repository.NewUserRepository(tx).GetByID(ctx, userID)
	if err != nil {
		return CorrectionPreview{}, err
	}
	plan := CorrectionPreview{UndoOf: undoOf, QuoteAssetID: user.PrimaryCurrencyAssetID}
	if undoOf != 0 {
		original, err := findReceipt(tx, userID, "", undoOf)
		if err != nil {
			return CorrectionPreview{}, err
		}
		if original.UndoneBy != nil || original.UndoOf != nil {
			return CorrectionPreview{}, ErrCorrectionConflict
		}
		switch original.Changes[0].Action {
		case "opening":
			plan.Lines, err = openingUndo(tx, userID, original.Changes)
		case "recover_source":
			plan.Lines, err = recoveryUndoLines(ctx, tx, userID, original.Changes)
		case "withdraw_adjustment":
			plan.Lines, err = restoreAdjustmentLines(ctx, tx, userID, original.Changes)
		default:
			plan.Lines, err = offsetUndoLines(ctx, tx, userID, original.Changes)
		}
		if err != nil {
			return CorrectionPreview{}, err
		}
	}
	seen := map[int64]bool{}
	type candidate struct {
		account      int64
		date, amount string
	}
	selected := map[candidate]bool{}
	var keys []observedPositionKey
	deltas := map[observedPositionKey]decimal.Decimal{}
	for _, item := range items {
		if item.Statement != nil && item.Action != "revise_opening" && item.Action != "withdraw_opening" {
			return CorrectionPreview{}, ErrCorrectionSelection
		}
		if item.Action == "recover_source" {
			if item.TransactionID != 0 || item.SourceID <= 0 {
				return CorrectionPreview{}, ErrCorrectionSelection
			}
			line, err := prepared.line(ctx, tx, userID, item)
			if err != nil {
				return CorrectionPreview{}, err
			}
			k := candidate{line.AccountID, line.Date, line.Delta.String()}
			if selected[k] {
				return CorrectionPreview{}, ErrCorrectionSelection
			}
			selected[k] = true
			plan.Lines = append(plan.Lines, line)
			continue
		}
		if item.TransactionID <= 0 || seen[item.TransactionID] {
			return CorrectionPreview{}, ErrCorrectionSelection
		}
		seen[item.TransactionID] = true
		line, err := correctionLine(ctx, tx, userID, item, false)
		if err != nil {
			return CorrectionPreview{}, err
		}
		plan.Lines = append(plan.Lines, line)
	}
	for _, line := range plan.Lines {
		key := observedPositionKey{line.AccountID, line.AssetID}
		if _, ok := deltas[key]; !ok {
			keys = append(keys, key)
		}
		deltas[key] = deltas[key].Add(line.Delta)
	}
	now := time.Now().UTC()
	for _, key := range keys {
		pos, err := correctionPosition(ctx, tx, userID, key, deltas[key], plan.QuoteAssetID, now)
		if err != nil {
			return CorrectionPreview{}, err
		}
		plan.Positions = append(plan.Positions, pos)
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return CorrectionPreview{}, err
	}
	sum := sha256.Sum256(raw)
	plan.Digest = hex.EncodeToString(sum[:])
	return plan, nil
}

func correctionLine(ctx context.Context, tx *gorm.DB, userID int64, item CorrectionItem, checkingOffset bool) (CorrectionLine, error) {
	row, err := repository.NewTransactionRepository(tx).GetByID(ctx, userID, item.TransactionID)
	if err != nil {
		return CorrectionLine{}, err
	}
	account, err := repository.NewAccountRepository(tx).GetByID(ctx, userID, row.AccountID)
	if err != nil {
		return CorrectionLine{}, err
	}
	if !account.IsActive || row.Pending || row.TransferPairID != nil || row.Amount.IsZero() {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	// For existing rows, resolve provenance from the ledger even on approval replay.
	line := CorrectionLine{Action: item.Action, TransactionID: row.ID, AccountID: account.ID, AssetID: row.AssetID, ObservationID: row.CausedByObservationID,
		Date: row.TransactionDate.Format(time.DateOnly), UpdatedAt: row.UpdatedAt.UTC(), OriginalAmount: row.Amount, Delta: row.Amount.Neg()}
	switch item.Action {
	case "revise_opening", "withdraw_opening":
		line.Statement = item.Statement
		return openingLine(tx, userID, account, row, line)
	case "withdraw_adjustment":
		if row.Kind != model.KindAdjustment || row.Source != "system" || row.ImportJobID != nil {
			return CorrectionLine{}, ErrCorrectionSelection
		}
		err = withdrawalEvidence(tx, userID, &line)
		return line, err
	case "offset":
		if row.Kind != model.KindFlow {
			return CorrectionLine{}, ErrCorrectionSelection
		}
		if row.Source == "plaid" {
			line.SourceID, err = correctionSource(ctx, tx, account, *row)
			if err != nil {
				return CorrectionLine{}, err
			}
		}
		if checkingOffset {
			return line, nil
		}
		var active bool
		err = tx.Raw(`SELECT EXISTS (SELECT 1 FROM correction_receipts r
        WHERE r.user_id=? AND r.undo_of IS NULL AND r.changes @> ?::jsonb
        AND NOT EXISTS (SELECT FROM correction_receipts u WHERE u.user_id=r.user_id AND u.undo_of=r.id))`,
			userID, fmt.Sprintf(`[{"action":"offset","original_id":%d}]`, row.ID)).Scan(&active).Error
		if err != nil {
			return CorrectionLine{}, err
		}
		if active {
			return CorrectionLine{}, ErrCorrectionConflict
		}
	default:
		return CorrectionLine{}, ErrCorrectionSelection
	}
	return line, nil
}

// Replay ranks all revisions before filtering by day. A replacement on a
// different date must invalidate the old link even if the ledger did not move.
func correctionSource(ctx context.Context, tx *gorm.DB, account *model.Account, row model.Transaction) (int64, error) {
	day := row.TransactionDate.Format(time.DateOnly)
	sources, err := plaidsource.New(tx).Replay(ctx, row.UserID, account.ID, day, day)
	if err != nil {
		return 0, err
	}
	quote, err := repository.NewAssetRepository(tx).GetByID(ctx, account.PrimaryQuoteAssetID)
	if err != nil {
		return 0, err
	}
	account.Currency = quote.Symbol
	var id int64
	for _, source := range sources {
		if source.TransactionID == nil || *source.TransactionID != row.ID {
			continue
		}
		if source.Event == "removed" && source.Reason == "replaced_pending" {
			continue
		}
		if id != 0 || source.Outcome != "booked" || source.CashTransactionID != nil {
			return 0, ErrCorrectionSelection
		}
		changes, reason, err := previewPlaidSource(ctx, tx, source, account, row, model.Transaction{})
		if err != nil {
			return 0, err
		}
		if reason != "" || len(changes) != 0 {
			return 0, ErrCorrectionSelection
		}
		id = source.ID
	}
	if id == 0 {
		return 0, ErrCorrectionSelection
	}
	return id, nil
}

func correctionPosition(ctx context.Context, tx *gorm.DB, userID int64, key observedPositionKey, delta decimal.Decimal, quote int64, now time.Time) (CorrectionPosition, error) {
	assets := repository.NewAssetRepository(tx)
	asset, err := assets.GetByID(ctx, key.assetID)
	if err != nil {
		return CorrectionPosition{}, err
	}
	var p CorrectionPosition
	err = tx.Raw(`SELECT totals.*, o.id AS latest_observation_id,
        o.as_of AS reported_at, o.observed_quantity AS reported_quantity
        FROM (
            SELECT COALESCE(SUM(amount) FILTER (WHERE NOT pending),0) AS posted_before,
                   COALESCE(SUM(amount),0) AS including_pending_before, BOOL_OR(kind='opening_balance') AS has_opening
            FROM transactions WHERE user_id=? AND account_id=? AND asset_id=? AND deleted_at IS NULL
        ) totals LEFT JOIN (
            SELECT id, as_of, observed_quantity FROM account_balance_observations
            WHERE user_id=? AND account_id=? AND asset_id=? ORDER BY as_of DESC,id DESC LIMIT 1
        ) o ON true`, userID, key.accountID, key.assetID, userID, key.accountID, key.assetID).Scan(&p).Error
	if err != nil {
		return CorrectionPosition{}, err
	}
	p.AccountID, p.AssetID, p.Symbol = key.accountID, key.assetID, asset.Symbol
	p.PostedAfter = p.PostedBefore.Add(delta)
	p.IncludingPendingAfter = p.IncludingPendingBefore.Add(delta)
	if !fitsLedgerAmount(p.IncludingPendingAfter) {
		return CorrectionPosition{}, ErrCorrectionSelection
	}
	prices := valuation.NewService(repository.NewPositionRepository(tx), repository.NewPriceRepository(tx), assets, repository.NewAccountRepository(tx))
	unit, err := prices.Value(ctx, model.Position{AssetID: key.assetID, Quantity: decimal.NewFromInt(1)}, now, quote)
	if errors.Is(err, valuation.ErrNoPrice) {
		return p, nil
	}
	if err != nil {
		return CorrectionPosition{}, err
	}
	p.UnitPrice = &unit.Value
	change := unit.Value.Mul(delta)
	p.NetWorthDelta = &change
	return p, nil
}
