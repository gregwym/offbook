package plaid

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// StatementWindow contains only owner-confirmed totals in signed ledger units.
type StatementWindow struct {
	From          string `json:"from" jsonschema:"First covered day YYYY-MM-DD."`
	Through       string `json:"through" jsonschema:"Inclusive closing day YYYY-MM-DD."`
	OpeningAmount string `json:"opening_amount" jsonschema:"Signed decimal before activity on the first day. Zero requires withdraw_opening."`
	ClosingAmount string `json:"closing_amount" jsonschema:"Signed decimal after all posted activity through the closing day."`
}

// Plain decimal strings matching the ledger's NUMERIC(30,18) precision.
var statementAmount = regexp.MustCompile(`^-?[0-9]{1,12}(\.[0-9]{1,18})?$`)

func (s *CorrectionReceipts) ReviseOpening(ctx context.Context, userID int64, order CorrectionOrder) (CorrectionReceipt, error) {
	return s.applyOrder(ctx, userID, order, 0, "revise_opening")
}

func (s *CorrectionReceipts) WithdrawOpening(ctx context.Context, userID int64, order CorrectionOrder) (CorrectionReceipt, error) {
	return s.applyOrder(ctx, userID, order, 0, "withdraw_opening")
}

func openingLine(tx *gorm.DB, userID int64, account *model.Account, row *model.Transaction, line CorrectionLine) (CorrectionLine, error) {
	w := line.Statement
	if w == nil || row.TransferPairID != nil || row.Pending ||
		row.Kind != model.KindOpeningBalance || row.Source != "system" || row.ImportJobID != nil ||
		row.CausedByObservationID == nil || len(row.Splits) != 0 || row.AssetID != account.PrimaryQuoteAssetID {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	switch account.AccountType {
	case "checking", "savings", "credit_card", "loan":
	default:
		return CorrectionLine{}, ErrCorrectionSelection
	}
	// Dates define the first covered period. Never infer an opening from a later report.
	from, e1 := time.Parse(time.DateOnly, w.From)
	_, e2 := time.Parse(time.DateOnly, w.Through)
	if e1 != nil || e2 != nil || from.Year() == 0 || w.Through < w.From ||
		!statementAmount.MatchString(w.OpeningAmount) || !statementAmount.MatchString(w.ClosingAmount) {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	start, err := decimal.NewFromString(w.OpeningAmount)
	if err != nil || (line.Action != "restore_opening" && start.IsZero() != (line.Action == "withdraw_opening")) {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	closeBalance, err := decimal.NewFromString(w.ClosingAmount)
	if err != nil {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	var obs model.AccountBalanceObservation
	if err := tx.Where("id=? AND account_id=? AND asset_id=? AND user_id=? AND source='plaid' AND import_job_id IS NULL", *row.CausedByObservationID, account.ID, row.AssetID, userID).Take(&obs).Error; err != nil {
		return CorrectionLine{}, err
	}
	// A later report may have caused the incorrect opening even when the
	// first balance needed no entry. Do not let the window omit that first report.
	var first model.AccountBalanceObservation
	if err := tx.Where("user_id=? AND account_id=? AND asset_id=?", userID, account.ID, row.AssetID).
		Order("as_of, id").Take(&first).Error; err != nil {
		return CorrectionLine{}, err
	}
	if from.After(first.AsOf) {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	// Validate the entire period, including earlier activity accidentally excluded
	// by the proposed start. The original opening is replaced, never added twice.
	var totals struct {
		Count    int
		Openings int
		Invalid  bool
		Sum      decimal.Decimal
		Versions string
	}
	err = tx.Raw(`SELECT count(*) FILTER (WHERE kind='flow') AS count, count(*) FILTER (WHERE kind='opening_balance') AS openings,
        bool_or(kind<>'opening_balance' AND (transaction_date<?::date OR pending OR kind<>'flow')) AS invalid,
        COALESCE(sum(amount) FILTER (WHERE kind='flow' AND NOT pending),0) AS sum,
        (jsonb_agg(jsonb_build_array(t.id,t.updated_at,t.transaction_date,t.amount,t.transfer_pair_id,
            (SELECT jsonb_agg(s.id ORDER BY s.id) FROM transaction_splits s WHERE s.transaction_id=t.id AND s.user_id=t.user_id))
            ORDER BY t.id) FILTER (WHERE kind='flow'))::text AS versions
        FROM transactions t WHERE user_id=? AND account_id=? AND asset_id=? AND deleted_at IS NULL
        AND (transaction_date<=?::date OR kind='opening_balance')`,
		w.From, userID, account.ID, row.AssetID, w.Through).Scan(&totals).Error
	if err != nil {
		return CorrectionLine{}, err
	}
	expectedOpenings := 1
	if row.DeletedAt.Valid {
		expectedOpenings = 0
	}
	if totals.Count == 0 || totals.Openings != expectedOpenings || totals.Invalid || !start.Add(totals.Sum).Equal(closeBalance) {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	line.Delta = start.Sub(row.Amount)
	if line.Action != "restore_opening" && line.Delta.IsZero() && line.Date == w.From {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	// A bank may omit both account and ledger references on a later removal.
	// Limit the comparison to provider IDs connected to the statement window.
	var sources string
	err = tx.Raw(`WITH ids AS (
        SELECT DISTINCT r.plaid_item_id,r.provider_id FROM transactions t
        JOIN plaid_source_rows r ON r.user_id=t.user_id AND r.transaction_id=t.id AND r.product='bank'
        WHERE t.user_id=? AND t.account_id=? AND t.asset_id=? AND t.deleted_at IS NULL
        AND t.kind='flow' AND t.transaction_date BETWEEN ?::date AND ?::date AND r.provider_id<>''
    )
    SELECT COALESCE(jsonb_agg(jsonb_build_array(s.id,s.account_id,s.transaction_id,
        s.booked_date,s.event,s.payload_digest,s.outcome,s.reason) ORDER BY s.replay_seen_at DESC NULLS LAST,s.id DESC),'[]')::text
    FROM ids JOIN plaid_source_rows s USING(plaid_item_id, provider_id)
    WHERE s.user_id=? AND s.product='bank' AND s.reason<>'cursor_already_advanced'`,
		userID, account.ID, row.AssetID, w.From, w.Through, userID).Scan(&sources).Error
	if err != nil {
		return CorrectionLine{}, err
	}
	raw, err := json.Marshal([]any{obs.ID, obs.AsOf, obs.ObservedQuantity, first.ID, first.AsOf, first.ObservedQuantity,
		account.AccountType, totals.Versions, sources})
	if err != nil {
		return CorrectionLine{}, err
	}
	line.Evidence = fmt.Sprintf("%x", sha256.Sum256(raw))
	return line, nil
}

func openingUndo(tx *gorm.DB, userID int64, changes []CorrectionChange) ([]CorrectionLine, error) {
	var lines []CorrectionLine
	for _, ch := range changes {
		if ch.Action != "opening" || ch.Before == nil || ch.Statement == nil || ch.Before.Version == nil {
			return nil, ErrCorrectionConflict
		}
		var row model.Transaction
		if err := tx.Unscoped().Where("id=? AND user_id=? AND account_id=? AND asset_id=?", ch.TransactionID, userID, ch.AccountID, ch.AssetID).Take(&row).Error; err != nil {
			return nil, err
		}
		account, err := repository.NewAccountRepository(tx).GetByID(tx.Statement.Context, userID, row.AccountID)
		if err != nil {
			return nil, err
		}
		var split bool
		if err := tx.Raw("SELECT EXISTS(SELECT FROM transaction_splits WHERE transaction_id=? AND user_id=?)", row.ID, userID).Scan(&split).Error; err != nil {
			return nil, err
		}
		if !account.IsActive || split {
			return nil, ErrCorrectionConflict
		}
		// A withdrawn opening keeps its previous value in a soft-deleted row.
		actual, expected := row.Amount, ch.After
		if expected == nil {
			if !row.DeletedAt.Valid || row.DeletedBy == nil || *row.DeletedBy != model.DeletedByUser ||
				ch.Before.RemovedAt == nil || !row.DeletedAt.Time.Equal(*ch.Before.RemovedAt) {
				return nil, ErrCorrectionConflict
			}
			actual, expected = decimal.Zero, ch.Before
		} else if row.DeletedAt.Valid {
			return nil, ErrCorrectionConflict
		}
		if expected.Version == nil || !row.UpdatedAt.Equal(*expected.Version) ||
			!row.Amount.Equal(*expected.Amount) || row.TransactionDate.Format(time.DateOnly) != expected.Date {
			return nil, ErrCorrectionConflict
		}
		line := CorrectionLine{Action: "restore_opening", TransactionID: row.ID, AccountID: row.AccountID, AssetID: row.AssetID,
			ObservationID: row.CausedByObservationID, UpdatedAt: row.UpdatedAt.UTC(), Date: ch.Before.Date,
			OriginalAmount: actual, Statement: ch.Statement}
		checked, e := openingLine(tx, userID, account, &row, line)
		if e != nil || checked.Evidence != ch.Before.Evidence {
			return nil, ErrCorrectionConflict
		}
		line.Evidence = checked.Evidence
		line.Delta = ch.Before.Amount.Sub(actual)
		lines = append(lines, line)
	}
	return lines, nil
}

func changeOpening(tx *gorm.DB, userID int64, line CorrectionLine) (CorrectionChange, error) {
	ch := CorrectionChange{Action: "opening", TransactionID: line.TransactionID, AccountID: line.AccountID, AssetID: line.AssetID, Statement: line.Statement}
	var current model.Transaction
	if err := tx.Unscoped().Where("id=? AND user_id=?", line.TransactionID, userID).Take(&current).Error; err != nil {
		return ch, err
	}
	if !current.DeletedAt.Valid {
		ch.Before = &CorrectionValue{Date: current.TransactionDate.Format(time.DateOnly), Amount: &current.Amount, Version: &current.UpdatedAt, Evidence: line.Evidence}
	}
	upd := tx.Unscoped().Model(&model.Transaction{}).Where("user_id=? AND id=? AND updated_at=?", userID, line.TransactionID, line.UpdatedAt)
	// Keep the observation, notes, and original ID. A restore updates the row
	// version so approvals from before the withdrawal cannot be reused.
	if line.Action == "withdraw_opening" {
		removed := time.Now().UTC().Truncate(time.Microsecond)
		ch.Before.RemovedAt = &removed
		upd = upd.UpdateColumns(map[string]any{"deleted_at": removed, "deleted_by": model.DeletedByUser})
	} else {
		date := line.Statement.From
		if line.Action == "restore_opening" {
			date = line.Date
		}
		v := line.OriginalAmount.Add(line.Delta)
		upd = upd.Updates(map[string]any{"amount": v, "transaction_date": date, "deleted_by": nil, "deleted_at": nil})
	}
	if upd.Error != nil {
		return ch, upd.Error
	}
	if upd.RowsAffected != 1 {
		return ch, ErrCorrectionConflict
	}
	if line.Action != "withdraw_opening" {
		var after model.Transaction
		if err := tx.Where("user_id=? AND id=?", userID, line.TransactionID).Take(&after).Error; err != nil {
			return ch, err
		}
		ch.After = &CorrectionValue{Date: after.TransactionDate.Format(time.DateOnly), Amount: &after.Amount, Version: &after.UpdatedAt}
	}
	return ch, nil
}
