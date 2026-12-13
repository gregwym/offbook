package plaid

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	plaidapi "github.com/plaid/plaid-go/v40/plaid"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

type bankBackfillAccount struct {
	AccountID, AssetID, ReplacementID, LinkID int64
	ExternalID, Currency, ActiveAccountID     string
}

// ArchivedBankPreview estimates an append-only recovery from retired source
// records. Its scope is independent of the ordinary source preview.
type ArchivedBankPreview struct {
	ReplacementID int64                `json:"replacement_id,omitempty"`
	Sources       int                  `json:"sources"`
	Ambiguous     int                  `json:"ambiguous_sources,omitempty"`
	Changes       []SourcePreviewEntry `json:"changes"`
	Balances      []SourceBalancePoint `json:"balances"`
	Reason        string               `json:"reason,omitempty"`
	Digest        string               `json:"preview,omitempty"`
}

func (s *SourceService) PreviewArchivedBankHistory(ctx context.Context, userID, accountID int64, from, to string) (ArchivedBankPreview, error) {
	ctx = logging.WithPrivateLogs(ctx)
	out := ArchivedBankPreview{Changes: []SourcePreviewEntry{}, Balances: []SourceBalancePoint{}}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		account, err := repository.NewAccountRepository(tx).GetByID(ctx, userID, accountID)
		if err != nil {
			return err
		}
		if account.PlaidItemID == nil {
			out.Reason = "no_active_source"
			return nil
		}
		item, err := repository.NewPlaidItemRepository(tx).GetByPlaidItemID(ctx, userID, *account.PlaidItemID)
		if errors.Is(err, repository.ErrNotFound) {
			out.Reason = "no_active_source"
			return nil
		}
		if err != nil {
			return err
		}
		binding, err := retiredBankBinding(tx, item, accountID, true)
		if err != nil {
			return err
		}
		if binding == nil {
			out.Reason = "no_unique_retired_source"
			return nil
		}
		out.ReplacementID = binding.ReplacementID
		plan, reason, err := planArchivedBankHistory(ctx, tx, item, *binding, bankSourceScope{from: from, to: to})
		if err != nil {
			return err
		}
		out.Reason = reason
		out.Sources = plan.sources
		if out.Sources != 0 {
			out.Digest, err = archivePlanDigest(*binding, plan)
			if err != nil {
				return err
			}
		}
		out.Ambiguous = plan.ambiguous
		out.Changes = plan.previewEntries(binding.Currency)
		for _, balance := range plan.balances {
			balance.Symbol = binding.Currency
			out.Balances = append(out.Balances, balance)
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return out, err
}

func archivedPreviewLine(row *model.Transaction, symbol string) *SourcePreviewLine {
	if row == nil {
		return nil
	}
	kind := row.Kind
	if kind == "" {
		kind = model.KindFlow
	}
	return &SourcePreviewLine{ID: row.ID, Symbol: symbol, Date: row.TransactionDate.Format(time.DateOnly), Kind: kind,
		Amount: row.Amount, Description: sourceText(row.Description), Merchant: sourceText(row.MerchantName),
		PostedDate: optionalPreviewDate(row.PostedDate)}
}

// Range recovery requires transaction links. Explicit selection must check
// uniqueness across all matching replacements, including those without drafts.
func retiredBankBinding(tx *gorm.DB, item *model.PlaidItem, accountID int64, requireLinks bool) (*bankBackfillAccount, error) {
	var accounts []bankBackfillAccount
	err := tx.Raw(`
		WITH bindings AS (
			SELECT a.id AS account_id, a.primary_quote_asset_id AS asset_id,
				retired.plaid_item_id AS replacement_id, retired.id AS link_id, retired.external_id,
				retired.currency, a.plaid_account_id AS active_account_id,
				count(*) OVER (PARTITION BY a.id) AS replacement_count
			FROM accounts AS a
			JOIN assets AS quote ON quote.id = a.primary_quote_asset_id
			JOIN plaid_account_links AS active ON active.user_id = a.user_id AND active.account_id = a.id
				AND active.plaid_item_id = @original AND active.external_id = a.plaid_account_id AND NOT active.retired
				AND (active.relinked_at IS NULL OR active.history_verified)
			JOIN plaid_account_links AS retired ON retired.user_id = a.user_id AND retired.account_id = a.id
				AND retired.retired AND NOT retired.confirmed_new AND retired.relinked_at IS NOT NULL AND NOT retired.history_verified
				AND retired.institution = active.institution AND retired.institution <> ''
				AND retired.currency = quote.symbol AND retired.account_type = a.account_type
			JOIN plaid_items AS older ON older.id = retired.plaid_item_id AND older.user_id = a.user_id
				AND older.deleted_at IS NOT NULL AND coalesce(older.cursor, '') = '' AND older.created_at >= @created
			WHERE a.user_id = @user AND a.id = @account AND a.plaid_item_id = @provider AND a.is_active AND a.deleted_at IS NULL
				AND a.account_type IN ('checking', 'savings', 'credit_card', 'loan')
				AND (NOT @require_links OR EXISTS (SELECT 1 FROM plaid_transaction_links d
					WHERE d.user_id = a.user_id AND d.account_link_id = retired.id))
		)
		SELECT account_id, asset_id, replacement_id, link_id, external_id, currency, active_account_id
		FROM bindings WHERE replacement_count = 1 ORDER BY account_id
	`, map[string]any{"user": item.UserID, "original": item.ID, "provider": item.PlaidItemID, "created": item.CreatedAt, "account": accountID, "require_links": requireLinks}).Scan(&accounts).Error
	if err != nil || len(accounts) != 1 {
		return nil, err
	}
	return &accounts[0], nil
}

type archivedBankPlan struct {
	inputs        map[int64]PlaidTransaction
	ledger        []model.Transaction
	observations  []model.AccountBalanceObservation
	protectedFrom string
	sources       int
	ambiguous     int
	entries       []sourceLedgerChange
	balances      []SourceBalancePoint
}

func (plan archivedBankPlan) previewEntries(currency string) []SourcePreviewEntry {
	entries := make([]SourcePreviewEntry, 0, len(plan.entries))
	for _, change := range plan.entries {
		entries = append(entries, SourcePreviewEntry{
			SourceID: change.sourceID,
			Before:   archivedPreviewLine(change.before, currency),
			After:    archivedPreviewLine(change.after, currency),
		})
	}
	return entries
}

func planArchivedBankHistory(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, account bankBackfillAccount,
	scope bankSourceScope,
) (archivedBankPlan, string, error) {
	var plan archivedBankPlan
	obs, err := repository.NewBalanceObservationRepository(tx).ListByAccountAsset(ctx, item.UserID, account.AccountID, account.AssetID)
	if err != nil {
		return plan, "", err
	}
	if len(obs) == 0 {
		return plan, "no_balance_observation", nil
	}
	firstObservation := obs[len(obs)-1]
	if firstObservation.Source != "plaid" || firstObservation.ImportJobID != nil ||
		(len(obs) > 1 && obs[len(obs)-2].AsOf.Equal(firstObservation.AsOf)) {
		return plan, "balance_anchor_unverified", nil
	}
	var first string
	covered := tx.Model(&model.Transaction{}).Unscoped().
		Where("user_id = ? AND account_id = ? AND NOT pending AND kind NOT IN ?", item.UserID, account.AccountID,
			[]string{model.KindOpeningBalance, model.KindAdjustment})
	// Earlier batches from this same replacement must not move the
	// protection date backward and strand later arrivals in the gap.
	if scope.automatic() {
		covered = covered.Where(`NOT EXISTS (SELECT FROM plaid_source_rows s
   WHERE s.user_id = transactions.user_id AND s.account_id = transactions.account_id
    AND s.plaid_item_id = ? AND s.provider_account_id = ? AND s.product = 'bank'
    AND s.transaction_id = transactions.id AND s.outcome = 'booked' AND s.reason = 'archived_history')`,
			account.ReplacementID, account.ExternalID)
	}
	err = covered.Select("COALESCE(MIN(transaction_date)::text, '')").Scan(&first).Error
	if err != nil {
		return plan, "", err
	}
	if first == "" {
		return plan, "no_covered_history", nil
	}
	before := min(first, firstObservation.AsOf.UTC().Format(time.DateOnly))
	var anchors []model.Transaction
	err = tx.Where("user_id = ? AND account_id = ? AND asset_id = ? AND kind IN ?",
		item.UserID, account.AccountID, account.AssetID, []string{model.KindOpeningBalance, model.KindAdjustment}).
		Order("transaction_date, id").Find(&anchors).Error
	if err != nil {
		return plan, "", err
	}
	openings := slices.DeleteFunc(slices.Clone(anchors), func(row model.Transaction) bool {
		return row.Kind != model.KindOpeningBalance
	})
	if len(openings) > 1 || len(openings) == 1 && (openings[0].Source != "system" || openings[0].ImportJobID != nil ||
		openings[0].CausedByObservationID == nil || *openings[0].CausedByObservationID != firstObservation.ID ||
		openings[0].TransactionDate.Format(time.DateOnly) > first) {
		return plan, "balance_anchor_unverified", nil
	}

	scope.before = before
	if scope.automatic() && first == before {
		scope.includeFirst, err = firstDayCovered(tx, item.UserID, account, scope)
		if err != nil {
			return plan, "", err
		}
	}
	plan, reason, err := bankSourceCandidates(ctx, tx, item, account, scope)
	if err != nil || plan.sources == 0 || scope.automatic() {
		return plan, reason, err
	}
	var ledger []model.Transaction
	err = tx.Where("user_id = ? AND account_id = ? AND asset_id = ?", item.UserID, account.AccountID, account.AssetID).
		Order("transaction_date, id").Find(&ledger).Error
	if err != nil {
		return archivedBankPlan{}, "", err
	}
	balances := previewBalancePoints(account.AssetID, ledger, obs, plan.entries, before)
	// Recover original movements only. Any discrepancy remains visible.
	plan.balances = balances
	plan.ledger, plan.observations, plan.protectedFrom = ledger, obs, before
	return plan, "", nil
}

type bankSourceScope struct {
	from, to, before        string
	readyOnly, includeFirst bool
	live                    map[bankProviderKey]string
	sourceID                int64
}

func (s bankSourceScope) automatic() bool { return s.readyOnly || s.live != nil }

// Require positive evidence for every existing first-day movement. Matching
// dates and amounts alone cannot establish identity after an ID change.
func firstDayCovered(tx *gorm.DB, userID int64, account bankBackfillAccount, scope bankSourceScope) (bool, error) {
	var rows []struct{ ProviderID, PayloadDigest string }
	err := tx.Raw(`SELECT s.provider_id,s.payload_digest FROM transactions t
		LEFT JOIN plaid_source_rows s ON s.user_id = t.user_id AND s.product = 'bank'
			AND s.plaid_item_id = @item AND s.provider_account_id = @external AND s.account_id = t.account_id
			AND s.transaction_id = t.id AND s.provider_id = t.plaid_transaction_id AND s.booked_date = @day
			AND s.event = 'added' AND s.reason <> 'cursor_already_advanced'
			AND t.deleted_at IS NULL AND NOT t.pending AND t.source = 'plaid'
			AND NOT EXISTS (SELECT FROM plaid_source_rows other WHERE other.user_id = s.user_id
				AND other.plaid_item_id = s.plaid_item_id AND other.product = 'bank' AND other.provider_id = s.provider_id
				AND other.id <> s.id AND other.reason <> 'cursor_already_advanced')
		WHERE t.user_id = @user AND t.account_id = @account AND t.transaction_date = @day
			AND t.kind NOT IN ('opening_balance', 'adjustment')`, map[string]any{"user": userID, "account": account.AccountID,
		"item": account.ReplacementID, "external": account.ExternalID, "day": scope.before}).Scan(&rows).Error
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.ProviderID == "" || (scope.live != nil && scope.live[bankProviderKey{account.ExternalID, row.ProviderID}] != row.PayloadDigest) {
			return false, nil
		}
	}
	return len(rows) > 0, nil
}

// A completed live fetch can cover a sibling account in full while
// another account holds the cursor. Such a sibling has no draft.
// Only the automatic path may include a proven first day in a range.
func bankSourceCandidates(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, account bankBackfillAccount, scope bankSourceScope) (archivedBankPlan, string, error) {
	var plan archivedBankPlan
	// Older captures may have lost their correction label on a retry.
	// A sole correction can supersede additions only if it is the last distinct
	// payload saved. Distinct corrections and removals have no safe replay here.
	var rows []struct {
		plaidsource.Row `gorm:"embedded"`
		EventVersions   int
		NewestPayloadID int64
		LegacyRetry     bool
		Blocked         string
	}
	err := tx.Raw(`
		WITH revisions AS (
			SELECT s.*,
				count(*) OVER (PARTITION BY provider_id, event) AS event_versions,
				max(id) OVER (PARTITION BY provider_id) AS newest_payload_id,
				bool_or(event = 'added' AND replay_seen_at IS DISTINCT FROM first_seen_at)
					OVER (PARTITION BY provider_id) AS legacy_retry,
				row_number() OVER (PARTITION BY provider_id ORDER BY (event = 'modified') DESC, id DESC) AS revision
			FROM plaid_source_rows s
			WHERE user_id = @user AND plaid_item_id = @replacement AND product = 'bank'
				AND provider_account_id = @external AND reason <> 'cursor_already_advanced'
				AND event IN ('added', 'modified')
		)
		SELECT r.*, CASE
			WHEN draft.confirmed_new IS TRUE THEN 'This original was already confirmed as new.'
			WHEN draft.transaction_id IS NOT NULL THEN 'This original is already matched to a ledger entry.'
			WHEN draft.canonical_id IS NOT NULL THEN 'This original already has a canonical match.'
			WHEN EXISTS (SELECT 1 FROM plaid_source_rows removed
				WHERE removed.user_id = @user AND removed.product = 'bank' AND removed.provider_id = r.provider_id
					AND removed.event = 'removed' AND removed.reason <> 'cursor_already_advanced'
					AND ((removed.plaid_item_id = @replacement AND removed.provider_account_id IN ('', @external))
						OR (removed.plaid_item_id = @original AND removed.provider_account_id IN ('', @active_account)))) THEN 'The bank reported a removal.'
			WHEN EXISTS (SELECT 1 FROM transactions t
				WHERE t.user_id = @user AND t.plaid_transaction_id = r.provider_id) THEN 'The ledger already references this bank ID, possibly in a deleted entry.'
			ELSE '' END AS blocked
		FROM revisions r
		LEFT JOIN plaid_transaction_links draft ON draft.user_id = r.user_id AND draft.account_link_id = @link
			AND draft.external_id = r.provider_id
		WHERE ((@selected = 0 AND (draft.id IS NOT NULL OR @live)
			AND (r.booked_date < @before OR (@include_first AND r.booked_date = @before)))
			OR (@selected > 0 AND r.id = @selected))
			AND r.revision = 1 AND r.account_id = @account
			AND r.outcome = 'pending_review'
			AND (r.reason = @ready OR (NOT @ready_only AND r.reason = 'account_or_history_review'))
			AND r.transaction_id IS NULL AND r.cash_transaction_id IS NULL AND r.provider_id <> '' AND r.booked_date BETWEEN @from AND @to
		ORDER BY r.booked_date, r.provider_id
	`, map[string]any{"user": item.UserID, "original": item.ID, "active_account": account.ActiveAccountID, "account": account.AccountID,
		"replacement": account.ReplacementID, "external": account.ExternalID, "link": account.LinkID, "before": scope.before,
		"from": scope.from, "to": scope.to, "ready": archivedHistoryReady, "ready_only": scope.readyOnly,
		"live": scope.live != nil, "include_first": scope.includeFirst, "selected": scope.sourceID}).Scan(&rows).Error
	if err != nil {
		return plan, "", err
	}
	pii := repository.NewPIIRepository(tx)
	var changes []sourceLedgerChange
	plan.inputs = make(map[int64]PlaidTransaction)
	var blocked RecoveryRejection
	for _, row := range rows {
		// Exclude resolved rows before counting ambiguous revisions in a range.
		if scope.live != nil && scope.live[bankProviderKey{row.ProviderAccountID, row.ProviderID}] != row.PayloadDigest {
			continue
		}
		if row.Blocked != "" {
			blocked = RecoveryRejection(row.Blocked)
			continue
		}
		if row.EventVersions != 1 || row.ID != row.NewestPayloadID || (row.Event == "modified" && row.LegacyRetry) {
			plan.ambiguous++
			blocked = "The saved revisions are ambiguous."
			continue
		}
		raw, err := pii.Get(ctx, "plaid_source_row", row.ID, "payload")
		if errors.Is(err, repository.ErrNotFound) {
			blocked = "The original bank payload is missing."
			continue
		}
		if err != nil {
			return plan, "", err
		}
		var original plaidapi.Transaction
		if err := json.Unmarshal([]byte(raw), &original); err != nil {
			blocked = "The original bank payload cannot be decoded."
			continue
		}
		input := convertPlaidTransaction(original, []byte(raw))
		if input.Pending {
			blocked = "The original is still pending."
			continue
		}
		if input.PlaidAccountID != account.ExternalID || input.PlaidTransactionID != row.ProviderID ||
			original.GetIsoCurrencyCode() != account.Currency || input.Date != row.BookedDate {
			blocked = "The original does not match the saved account, transaction ID, currency or date."
			continue
		}
		mapped, err := MapPlaidTransaction(input, item.UserID, account.AccountID, account.AssetID, nil, nil)
		if err != nil {
			blocked = "The original cannot be mapped to a ledger entry."
			continue
		}
		if scope.automatic() {
			if input.PendingTransactionID != "" || input.Amount.IsZero() {
				continue
			}
			conflict, err := bankConflict(tx, item.UserID, account, row.Row, input)
			if err != nil {
				return plan, "", err
			}
			if conflict != "" {
				continue
			}
		}
		mapped.Kind = model.KindFlow
		plan.inputs[row.ID] = input
		changes = append(changes, sourceLedgerChange{ledgerPreviewChange{after: &mapped}, row.ID})
	}
	if len(changes) == 0 {
		if scope.sourceID > 0 && blocked != "" {
			return plan, "", blocked
		}
		return plan, "no_eligible_sources", nil
	}
	plan.sources = len(changes)
	plan.entries = changes
	return plan, "", nil
}
