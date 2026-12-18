package plaid

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

type investmentReportRow struct {
	ID     int64
	Source string
	Day    time.Time
	Action *string
}

type investmentOpeningState struct {
	report         model.AccountBalanceObservation
	opening        model.Transaction
	noActivity     bool
	localReportDay string
	reports        []investmentReportRow
	balanced       bool
}

// extendInvestmentOpenings absorbs newly booked investment activity that the
// original holdings report already included. Both legs of a trade must match
// the same report period and their automatic openings must still be intact.
func extendInvestmentOpenings(
	ctx context.Context, tx *gorm.DB, userID int64,
	accounts map[string]model.Account, holdings HoldingsReconcileResult,
	fresh map[observedPositionKey][]model.Transaction,
) error {
	if len(fresh) == 0 {
		return nil
	}
	confirmed := make(map[int64]bool, len(accounts))
	for plaidID, account := range accounts {
		if _, ok := holdings.complete[plaidID]; ok {
			confirmed[account.ID] = true
		}
	}
	freshByID := make(map[int64]model.Transaction)
	freshIDs := make(map[int64]bool)
	for _, rows := range fresh {
		for _, row := range rows {
			if row.ID != 0 {
				freshByID[row.ID] = row
				freshIDs[row.ID] = true
			}
		}
	}
	keys := make([]observedPositionKey, 0, len(fresh))
	for key := range fresh {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].accountID != keys[j].accountID {
			return keys[i].accountID < keys[j].accountID
		}
		return keys[i].assetID < keys[j].assetID
	})
	states := make(map[observedPositionKey]*investmentOpeningState)
	loadState := func(key observedPositionKey) (*investmentOpeningState, error) {
		if state, ok := states[key]; ok {
			return state, nil
		}
		state, err := loadInvestmentOpeningState(ctx, tx, userID, key.accountID, key.assetID, freshIDs)
		if err != nil {
			return nil, err
		}
		states[key] = state
		return state, nil
	}
	legAllowed := func(state *investmentOpeningState, row model.Transaction) (bool, error) {
		if state == nil || !state.balanced {
			return false, nil
		}
		day := row.TransactionDate.UTC().Format(time.DateOnly)
		if investmentReportsConflict(state.reports, state.report.ID, day) {
			return false, nil
		}
		reportDay := state.report.AsOf.UTC().Format(time.DateOnly)
		openingDay := state.opening.TransactionDate.UTC().Format(time.DateOnly)
		if state.noActivity {
			if day < state.localReportDay {
				return true, nil
			}
			if day > state.localReportDay && day > reportDay {
				return false, nil
			}
			return hasInvestmentCoverage(ctx, tx, userID, row.AccountID, state.opening.ID, day)
		}
		if day < reportDay {
			if day < openingDay {
				return true, nil
			}
			return hasInvestmentCoverage(ctx, tx, userID, row.AccountID, state.opening.ID, day)
		}
		// A covered movement on the report's UTC day is not excluded by date alone.
		if day == reportDay {
			return hasInvestmentCoverage(ctx, tx, userID, row.AccountID, state.opening.ID, day)
		}
		return false, nil
	}
	rowEligible := func(key observedPositionKey, row model.Transaction, state *investmentOpeningState) (bool, error) {
		if !confirmed[key.accountID] || row.ID == 0 || row.UserID != userID || row.AccountID != key.accountID ||
			row.AssetID != key.assetID || row.Source != "plaid" || row.PlaidTransactionID == nil ||
			*row.PlaidTransactionID == "" || row.Pending || row.DeletedAt.Valid ||
			(row.Kind != model.KindTradeLeg && row.Kind != model.KindFlow) {
			return false, nil
		}
		ok, err := legAllowed(state, row)
		if err != nil || !ok {
			return false, err
		}
		if row.Kind == model.KindTradeLeg && row.TransferPairID == nil {
			return false, nil
		}
		if row.TransferPairID == nil {
			return true, nil
		}
		partner, ok := freshByID[*row.TransferPairID]
		if !ok || partner.ID != *row.TransferPairID || partner.UserID != userID ||
			partner.AccountID != row.AccountID || partner.AssetID == row.AssetID ||
			partner.Source != "plaid" || partner.PlaidTransactionID == nil || *partner.PlaidTransactionID == "" ||
			partner.Pending || partner.DeletedAt.Valid || partner.Kind != model.KindTradeLeg ||
			partner.TransferPairID == nil || *partner.TransferPairID != row.ID ||
			partner.TransactionDate.UTC().Format(time.DateOnly) != row.TransactionDate.UTC().Format(time.DateOnly) {
			return false, nil
		}
		partnerState, err := loadState(observedPositionKey{row.AccountID, partner.AssetID})
		if err != nil || partnerState == nil {
			return false, err
		}
		return legAllowed(partnerState, partner)
	}
	for _, key := range keys {
		state, err := loadState(key)
		if err != nil {
			return err
		}
		if state == nil {
			continue
		}
		var eligible []model.Transaction
		for _, row := range fresh[key] {
			ok, err := rowEligible(key, row, state)
			if err != nil {
				return err
			}
			if ok {
				eligible = append(eligible, row)
			}
		}
		if len(eligible) == 0 {
			continue
		}
		net := decimal.Zero
		earliest := state.opening.TransactionDate
		for _, row := range eligible {
			net = net.Add(row.Amount)
			if row.TransactionDate.Before(earliest) {
				earliest = row.TransactionDate
			}
		}
		result := tx.WithContext(ctx).Model(&model.Transaction{}).
			Where("id = ? AND user_id = ? AND account_id = ? AND asset_id = ? AND kind = ? AND source = 'system' AND deleted_at IS NULL AND acknowledged_at IS NULL",
				state.opening.ID, userID, key.accountID, key.assetID, model.KindOpeningBalance).
			Updates(map[string]any{
				"amount":           gorm.Expr("amount - ?", net),
				"transaction_date": gorm.Expr("least(transaction_date, ?::date)", earliest.UTC().Format(time.DateOnly)),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("plaid: investment opening changed during sync")
		}
		ids := make([]int64, 0, len(eligible))
		for _, row := range eligible {
			ids = append(ids, row.ID)
		}
		if err := tx.WithContext(ctx).Model(&model.Transaction{}).
			Where("user_id = ? AND account_id = ? AND asset_id = ? AND id IN ? AND deleted_at IS NULL AND caused_by_observation_id IS NULL",
				userID, key.accountID, key.assetID, ids).
			Update("caused_by_observation_id", state.report.ID).Error; err != nil {
			return err
		}
	}
	return nil
}

// reverseInvestmentOpeningAbsorption restores the portion of an automatic
// opening that came from a transaction being withdrawn. The observation link
// on an absorbed row records which opening contains it, so cancelling a trade
// leg adds its signed amount back exactly once.
func reverseInvestmentOpeningAbsorption(ctx context.Context, tx *gorm.DB, userID int64, row model.Transaction) error {
	if row.ID == 0 || row.UserID != userID || row.DeletedAt.Valid || row.Source != "plaid" ||
		row.CausedByObservationID == nil ||
		(row.Kind != model.KindTradeLeg && row.Kind != model.KindFlow) {
		return nil
	}
	reportID := *row.CausedByObservationID
	var report model.AccountBalanceObservation
	if err := tx.WithContext(ctx).
		Where("id = ? AND user_id = ? AND account_id = ? AND asset_id = ? AND source = 'plaid'",
			reportID, userID, row.AccountID, row.AssetID).
		Take(&report).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	if report.ImportJobID != nil {
		return nil
	}
	var entries []model.Transaction
	if err := tx.Unscoped().
		Where("user_id = ? AND account_id = ? AND asset_id = ? AND kind IN ?", userID, row.AccountID, row.AssetID,
			[]string{model.KindOpeningBalance, model.KindAdjustment}).
		Order("id ASC").Find(&entries).Error; err != nil {
		return err
	}
	if len(entries) != 1 || entries[0].Kind != model.KindOpeningBalance {
		return nil
	}
	opening := entries[0]
	if opening.Source != "system" || opening.ImportJobID != nil || opening.DeletedAt.Valid ||
		opening.AcknowledgedAt != nil || opening.CausedByObservationID == nil ||
		*opening.CausedByObservationID != report.ID {
		return nil
	}
	if protected, err := investmentOpeningProtected(ctx, tx, userID, row.AccountID, opening.ID); err != nil || protected {
		return err
	}
	var remaining []time.Time
	if err := tx.WithContext(ctx).Model(&model.Transaction{}).
		Where("user_id = ? AND account_id = ? AND asset_id = ? AND id <> ? AND deleted_at IS NULL AND caused_by_observation_id = ? AND kind IN ?",
			userID, row.AccountID, row.AssetID, row.ID, report.ID,
			[]string{model.KindTradeLeg, model.KindFlow}).
		Order("transaction_date ASC").
		Pluck("transaction_date", &remaining).Error; err != nil {
		return err
	}
	date := reportLocalDay(report.AsOf)
	for _, day := range remaining {
		if day.Before(date) {
			date = day
		}
	}
	result := tx.WithContext(ctx).Model(&model.Transaction{}).
		Where("id = ? AND user_id = ? AND account_id = ? AND asset_id = ? AND kind = ? AND source = 'system' AND deleted_at IS NULL AND acknowledged_at IS NULL",
			opening.ID, userID, row.AccountID, row.AssetID, model.KindOpeningBalance).
		Updates(map[string]any{
			"amount":           gorm.Expr("amount + ?", row.Amount),
			"transaction_date": date.UTC().Format(time.DateOnly),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("plaid: investment opening changed during sync")
	}
	return nil
}

func investmentOpeningProtected(ctx context.Context, tx *gorm.DB, userID, accountID, openingID int64) (bool, error) {
	var protected bool
	if err := tx.WithContext(ctx).Raw(`SELECT EXISTS(
		SELECT 1 FROM correction_receipts r
		WHERE r.user_id = ? AND r.changes @> jsonb_build_array(
			jsonb_build_object('action', 'opening', 'transaction_id', ?::bigint)))`,
		userID, openingID).Scan(&protected).Error; err != nil || protected {
		return protected, err
	}
	if err := tx.WithContext(ctx).Raw(`SELECT EXISTS(
		SELECT 1 FROM ingestion_jobs j, jsonb_array_elements(coalesce(j.reconciliation->'changes', '[]'::jsonb)) AS change
		WHERE j.user_id = ? AND j.account_id = ? AND j.undone_at IS NULL
		  AND change->>'proof' IS NOT NULL AND change->>'id' = ?)`,
		userID, accountID, fmt.Sprint(openingID)).Scan(&protected).Error; err != nil || protected {
		return protected, err
	}
	return protected, nil
}

func loadInvestmentOpeningState(
	ctx context.Context, tx *gorm.DB, userID, accountID, assetID int64,
	freshIDs map[int64]bool,
) (*investmentOpeningState, error) {
	var report model.AccountBalanceObservation
	err := tx.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND asset_id = ? AND source = 'plaid'", userID, accountID, assetID).
		Order("id ASC").First(&report).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if report.ImportJobID != nil {
		return nil, nil
	}
	var entries []model.Transaction
	if err := tx.Unscoped().
		Where("user_id = ? AND account_id = ? AND asset_id = ? AND kind IN ?", userID, accountID, assetID,
			[]string{model.KindOpeningBalance, model.KindAdjustment}).
		Order("id ASC").Find(&entries).Error; err != nil {
		return nil, err
	}
	if len(entries) != 1 || entries[0].Kind != model.KindOpeningBalance {
		return nil, nil
	}
	opening := entries[0]
	if opening.Source != "system" || opening.ImportJobID != nil || opening.DeletedAt.Valid ||
		opening.AcknowledgedAt != nil || opening.CausedByObservationID == nil ||
		*opening.CausedByObservationID != report.ID {
		return nil, nil
	}
	protected, err := investmentOpeningProtected(ctx, tx, userID, accountID, opening.ID)
	if err != nil {
		return nil, err
	}
	if protected {
		return nil, nil
	}
	var reports []struct {
		ID     int64
		Source string
		Day    time.Time
		Action *string
	}
	if err := tx.WithContext(ctx).Raw(`SELECT id, source, (as_of AT TIME ZONE 'UTC')::date AS day,
		card_resolution->>'action' AS action
		FROM account_balance_observations
		WHERE user_id = ? AND account_id = ? AND asset_id = ?`,
		userID, accountID, assetID).Scan(&reports).Error; err != nil {
		return nil, err
	}
	reportRows := make([]investmentReportRow, 0, len(reports))
	for _, row := range reports {
		reportRows = append(reportRows, investmentReportRow{ID: row.ID, Source: row.Source, Day: row.Day, Action: row.Action})
	}
	noActivity := report.ReportKind == service.ReportKindHolding
	if !noActivity && report.ReportKind == "" {
		var prior bool
		if err := tx.WithContext(ctx).Raw(`SELECT EXISTS(
			SELECT 1 FROM transactions t
			WHERE t.user_id = ? AND t.account_id = ? AND t.asset_id = ?
			  AND t.source = 'plaid' AND t.plaid_transaction_id IS NOT NULL
			  AND t.kind IN ('flow', 'trade_leg') AND t.id < ?)`,
			userID, accountID, assetID, opening.ID).Scan(&prior).Error; err != nil {
			return nil, err
		}
		noActivity = !prior
	}
	state := &investmentOpeningState{
		report: report, opening: opening, noActivity: noActivity,
		localReportDay: reportLocalDay(report.AsOf).UTC().Format(time.DateOnly), reports: reportRows, balanced: true,
	}
	if noActivity {
		balanced, err := investmentOpeningBalanced(ctx, tx, userID, accountID, assetID, opening, report, freshIDs)
		if err != nil {
			return nil, err
		}
		state.balanced = balanced
	}
	return state, nil
}

func investmentOpeningBalanced(
	ctx context.Context, tx *gorm.DB, userID, accountID, assetID int64,
	opening model.Transaction, report model.AccountBalanceObservation, freshIDs map[int64]bool,
) (bool, error) {
	reportDay := report.AsOf.UTC().Format(time.DateOnly)
	var rows []struct {
		ID     int64
		Amount string
	}
	if err := tx.WithContext(ctx).Raw(`SELECT id, amount::text AS amount
		FROM transactions
		WHERE user_id = ? AND account_id = ? AND asset_id = ? AND deleted_at IS NULL
		  AND kind NOT IN ('opening_balance', 'adjustment')
		  AND transaction_date <= ?::date`, userID, accountID, assetID, reportDay).Scan(&rows).Error; err != nil {
		return false, err
	}
	sum := opening.Amount
	for _, row := range rows {
		if freshIDs[row.ID] {
			continue
		}
		amount, err := decimal.NewFromString(row.Amount)
		if err != nil {
			return false, err
		}
		sum = sum.Add(amount)
	}
	return sum.Equal(report.ObservedQuantity), nil
}

func investmentReportsConflict(reports []investmentReportRow, reportID int64, day string) bool {
	for _, report := range reports {
		if report.Source == "plaid" {
			continue
		}
		action := ""
		if report.Action != nil {
			action = *report.Action
		}
		if action != "match" || report.ID < reportID || day >= report.Day.UTC().Format(time.DateOnly) {
			return true
		}
	}
	return false
}

func hasInvestmentCoverage(ctx context.Context, tx *gorm.DB, userID, accountID, openingID int64, day string) (bool, error) {
	var covered bool
	err := tx.WithContext(ctx).Raw(`SELECT EXISTS (
		SELECT FROM ingestion_jobs j, jsonb_array_elements(coalesce(j.reconciliation->'booked', '[]'::jsonb)) AS entry
		JOIN transactions covered ON covered.id = (entry->>'id')::bigint AND covered.deleted_at IS NULL
		WHERE j.user_id = ? AND j.account_id = ?
		  AND entry->>'opening_id' = ? AND ?::date < NULLIF(entry->>'anchor', '')::date
	)`, userID, accountID, fmt.Sprint(openingID), day).Scan(&covered).Error
	return covered, err
}
