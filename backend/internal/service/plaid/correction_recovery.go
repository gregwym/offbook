package plaid

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// RecoveryRejection contains only fixed explanations for owned originals.
// Writes treat it like any other invalid selection.
type RecoveryRejection string

func (r RecoveryRejection) Error() string { return string(r) }
func (r RecoveryRejection) Unwrap() error { return ErrCorrectionSelection }

// Use the owner's current account as the anchor. A retired item must be the
// unique matching replacement, even if the last draft is gone.
func recoveryBinding(tx *gorm.DB, current *model.PlaidItem, source plaidsource.Row) (*bankBackfillAccount, error) {
	if current.ID != source.PlaidItemID {
		return retiredBankBinding(tx, current, *source.AccountID, false)
	}
	// A rotated active link can have an empty currency. Always compare the
	// original payload's explicit ISO code to the account's quote asset.
	var binding bankBackfillAccount
	err := tx.Raw(`SELECT a.id AS account_id,a.primary_quote_asset_id AS asset_id,
		l.plaid_item_id AS replacement_id, l.id AS link_id, l.external_id, q.symbol AS currency, a.plaid_account_id AS active_account_id
		FROM accounts a JOIN assets q ON q.id=a.primary_quote_asset_id
		JOIN plaid_account_links l ON l.account_id=a.id AND l.user_id=a.user_id
			AND l.external_id=a.plaid_account_id AND (l.currency='' OR l.currency=q.symbol) AND l.account_type=a.account_type
		WHERE a.user_id=? AND a.id=? AND a.plaid_item_id=? AND a.deleted_at IS NULL AND a.is_active
			AND a.account_type IN ('checking','savings','credit_card','loan')
			AND l.plaid_item_id=? AND NOT l.retired AND (l.relinked_at IS NULL OR l.history_verified)`,
		current.UserID, *source.AccountID, current.PlaidItemID, current.ID).Scan(&binding).Error
	return &binding, err
}

// Keep mapped rows local to one preview or write. They can contain private text.
type bankRecoveryPlan struct {
	mapper *CategoryMapper
	rules  []categorization.CompiledRule
	rows   map[int64]model.Transaction
}

func (p *bankRecoveryPlan) line(ctx context.Context, tx *gorm.DB, userID int64, item CorrectionItem) (CorrectionLine, error) {
	var source plaidsource.Row
	if err := tx.Where("user_id=? AND id=? AND product='bank'", userID, item.SourceID).Find(&source).Error; err != nil {
		return CorrectionLine{}, err
	}
	if source.AccountID == nil || source.BookedDate == "" {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	account, err := repository.NewAccountRepository(tx).GetByID(ctx, userID, *source.AccountID)
	if err != nil {
		return CorrectionLine{}, err
	}
	if account.PlaidItemID == nil {
		return CorrectionLine{}, RecoveryRejection("The account has no current bank connection.")
	}
	current, err := repository.NewPlaidItemRepository(tx).GetByPlaidItemID(ctx, userID, *account.PlaidItemID)
	if err != nil {
		return CorrectionLine{}, err
	}
	if current.Status != "active" {
		return CorrectionLine{}, RecoveryRejection("The bank connection is inactive.")
	}
	binding, err := recoveryBinding(tx, current, source)
	if err != nil {
		return CorrectionLine{}, err
	}
	if binding == nil || binding.LinkID == 0 {
		return CorrectionLine{}, RecoveryRejection("No single eligible account link was found for this original.")
	}
	if binding.ReplacementID != source.PlaidItemID || binding.ExternalID != source.ProviderAccountID {
		return CorrectionLine{}, RecoveryRejection("The saved connection or source account differs from the matching account link.")
	}
	scope := bankSourceScope{from: source.BookedDate, to: source.BookedDate, before: source.BookedDate, sourceID: item.SourceID}
	var decision transactionLink
	if item.ResolveConfirmedNew {
		if current.ID == source.PlaidItemID {
			return CorrectionLine{}, RecoveryRejection("Only retired replacements can resolve a confirmed original.")
		}
		err := tx.Select("id, date::text AS date, amount").Where("user_id=? AND account_link_id=? AND external_id=? AND confirmed_new AND transaction_id IS NULL AND canonical_id IS NULL",
			userID, binding.LinkID, source.ProviderID).Find(&decision).Error
		if err != nil {
			return CorrectionLine{}, err
		}
		if decision.ID == 0 {
			return CorrectionLine{}, RecoveryRejection("No unmatched confirmed-new decision exists for this original.")
		}
		scope.confirmedNewLinkID = decision.ID
	}
	plan, _, err := bankSourceCandidates(ctx, tx, current, *binding, scope)
	if err != nil {
		return CorrectionLine{}, err
	}
	input, ok := plan.inputs[source.ID]
	if !ok {
		return CorrectionLine{}, RecoveryRejection("Select the latest unbooked bank version awaiting review.")
	}
	if decision.ID != 0 && (decision.Date != input.Date || !decision.Amount.Equal(input.Amount.Neg())) {
		return CorrectionLine{}, RecoveryRejection("The confirmed date or amount differs from the original.")
	}
	if input.PendingTransactionID != "" {
		return CorrectionLine{}, RecoveryRejection("The original references a pending transaction.")
	}
	// Check the entire ledger, including user deletions, pending rows, and
	// paired transfers. A review decision or earlier linked version wins.
	var conflict string
	err = tx.Raw(`SELECT CASE
		WHEN EXISTS (SELECT FROM transactions WHERE user_id=@user AND account_id=@account AND external_id=@provider)
			THEN 'The account already references this external ID, possibly in a deleted entry.'
		WHEN EXISTS (SELECT FROM transactions WHERE user_id=@user AND account_id=@account AND
			asset_id=@asset AND transaction_date=@day AND amount=@amount AND kind='flow')
			THEN 'A flow has the same amount on the same day in this account, possibly in a deleted entry.'
		WHEN EXISTS (SELECT FROM plaid_transaction_links WHERE user_id=@user AND canonical_id=@provider)
			THEN 'Another transaction uses this bank ID as its canonical match.'
		WHEN EXISTS (SELECT FROM plaid_transaction_links WHERE user_id=@user AND external_id=@provider AND account_link_id<>@link)
			THEN 'Another account link references this bank ID.'
		WHEN EXISTS (SELECT FROM plaid_source_rows WHERE user_id=@user AND product='bank' AND provider_id=@provider
			AND reason NOT IN ('cursor_already_advanced','history_capture') AND (transaction_id IS NOT NULL OR cash_transaction_id IS NOT NULL))
			THEN 'A saved version of this original already has a ledger link.'
		WHEN EXISTS (SELECT FROM plaid_source_rows WHERE user_id=@user AND product='bank' AND provider_id=@provider
			AND reason NOT IN ('cursor_already_advanced','history_capture') AND (plaid_item_id<>@item OR provider_account_id<>@external))
			THEN 'This bank ID appears on another connection or source account.'
		ELSE '' END`, map[string]any{"user": userID, "account": account.ID, "provider": source.ProviderID, "asset": binding.AssetID, "day": source.BookedDate,
		"amount": input.Amount.Neg(), "link": binding.LinkID, "item": source.PlaidItemID, "external": source.ProviderAccountID}).Scan(&conflict).Error
	if err != nil {
		return CorrectionLine{}, err
	}
	if conflict != "" {
		return CorrectionLine{}, RecoveryRejection(conflict)
	}
	if input.Amount.IsZero() {
		return CorrectionLine{}, RecoveryRejection("The original amount is zero.")
	}
	if p.mapper == nil {
		p.mapper, err = NewCategoryMapper(ctx, repository.NewPlaidCategoryMapRepository(tx))
		if err != nil {
			return CorrectionLine{}, err
		}
		rules, err := repository.NewCategorizationRuleRepository(tx).List(ctx, userID)
		if err != nil {
			return CorrectionLine{}, err
		}
		p.rules = categorization.Compile(rules)
		p.rows = make(map[int64]model.Transaction)
	}
	mapped, err := MapPlaidTransaction(input, userID, account.ID, binding.AssetID, p.mapper, p.rules)
	if err != nil {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	// Bind the effective mapping without exporting provider text, user tags or
	// the wall-clock timestamps generated by hide and review rules.
	evidence, err := json.Marshal([]any{binding, current.ID, source.PayloadDigest, source.Event, source.Reason, mapped.MerchantName,
		mapped.Tags, mapped.CategorizationRuleID, mapped.CategorizationMethod})
	if err != nil {
		return CorrectionLine{}, err
	}
	p.rows[source.ID] = mapped
	return CorrectionLine{ConfirmedNewLinkID: decision.ID, Action: item.Action, SourceID: source.ID, AccountID: account.ID, AssetID: binding.AssetID, Date: source.BookedDate, UpdatedAt: source.FirstSeenAt.UTC(),
		CategoryID: mapped.CategoryID, Hidden: mapped.HiddenAt != nil, Reviewed: mapped.ReviewedAt != nil, Delta: mapped.Amount, Evidence: fmt.Sprintf("%x", sha256.Sum256(evidence))}, nil
}

// Reuse the archive writer and undo path once per account. Only bank entries
// in the account's quote asset reach this path. Never touch its opening.
func (p *bankRecoveryPlan) apply(ctx context.Context, tx *gorm.DB, userID int64, plan CorrectionPreview) ([]CorrectionChange, error) {
	byAccount := make(map[int64][]CorrectionLine)
	for _, line := range plan.Lines {
		byAccount[line.AccountID] = append(byAccount[line.AccountID], line)
	}
	booked := make(map[int64]archivedRecoveryEntry)
	undo := plan.UndoOf != 0
	for _, pos := range plan.Positions {
		account := archivedRecoveryAccount{AccountID: pos.AccountID}
		var rows []model.Transaction
		var ids []int64
		for _, line := range byAccount[pos.AccountID] {
			if undo {
				account.Entries = append(account.Entries, archivedRecoveryEntry{SourceID: line.SourceID, TransactionID: line.TransactionID, UpdatedAt: line.UpdatedAt})
			} else {
				rows = append(rows, p.rows[line.SourceID])
				ids = append(ids, line.SourceID)
			}
		}
		if undo {
			if err := undoArchivedBankAccount(tx, userID, account); err != nil {
				return nil, err
			}
			continue
		}
		binding := bankBackfillAccount{AccountID: pos.AccountID, AssetID: pos.AssetID}
		result, err := storeRecoveredEntries(ctx, tx, userID, binding, rows, ids)
		if err != nil {
			return nil, err
		}
		for _, entry := range result.Entries {
			booked[entry.SourceID] = entry
		}
	}
	// RETURNING has no guaranteed order. Keep changes in approval order.
	var changes []CorrectionChange
	for _, line := range plan.Lines {
		ch := CorrectionChange{ConfirmedNewLinkID: line.ConfirmedNewLinkID, Action: "recover_source", SourceID: line.SourceID, AccountID: line.AccountID, AssetID: line.AssetID}
		if undo {
			ch.TransactionID = line.TransactionID
			ch.Before = &CorrectionValue{Date: line.Date, Amount: &line.OriginalAmount, Version: &line.UpdatedAt}
		} else {
			entry := booked[line.SourceID]
			evidence, err := recoveredEvidence(tx, userID, line.SourceID)
			if err != nil {
				return nil, err
			}
			ch.TransactionID = entry.TransactionID
			ch.After = &CorrectionValue{Date: line.Date, Amount: &line.Delta, Version: &entry.UpdatedAt, Evidence: evidence}
		}
		if ch.ConfirmedNewLinkID != 0 {
			q := tx.Model(&transactionLink{}).Where("user_id=? AND id=? AND canonical_id IS NULL", userID, ch.ConfirmedNewLinkID)
			var res *gorm.DB
			if undo {
				res = q.Where("NOT confirmed_new AND transaction_id=?", ch.TransactionID).
					Updates(map[string]any{"confirmed_new": true, "transaction_id": nil})
			} else {
				res = q.Where("confirmed_new AND transaction_id IS NULL").
					Updates(map[string]any{"confirmed_new": false, "transaction_id": ch.TransactionID})
			}
			if res.Error != nil {
				return nil, res.Error
			}
			if res.RowsAffected != 1 {
				return nil, ErrCorrectionConflict
			}
		}
		changes = append(changes, ch)
	}
	return changes, nil
}

// A cancellation can lack both the bank account and the ledger link.
// Include every effective revision of this provider ID, even unlinked ones.
func recoveredEvidence(tx *gorm.DB, userID, sourceID int64) (string, error) {
	var evidence string
	err := tx.Raw(`SELECT jsonb_agg(jsonb_build_array(s.id,s.account_id,s.plaid_item_id,s.provider_account_id,
		s.event,s.outcome,s.reason,s.transaction_id,s.payload_digest,s.booked_date) ORDER BY s.id)::text
		FROM plaid_source_rows r JOIN plaid_source_rows s ON s.user_id=r.user_id
			AND s.product=r.product AND s.provider_id=r.provider_id
		WHERE r.user_id=? AND r.id=? AND s.reason NOT IN ('cursor_already_advanced','history_capture')`, userID, sourceID).Scan(&evidence).Error
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(evidence))), nil
}

func recoveryUndoLines(ctx context.Context, tx *gorm.DB, userID int64, changes []CorrectionChange) ([]CorrectionLine, error) {
	var lines []CorrectionLine
	for _, ch := range changes {
		if ch.Action != "recover_source" || ch.After == nil || ch.After.Version == nil || ch.SourceID <= 0 {
			return nil, ErrCorrectionConflict
		}
		// As with an offset, require an unchanged posted flow with no active offset.
		row, err := correctionLine(ctx, tx, userID, CorrectionItem{Action: "offset", TransactionID: ch.TransactionID}, false)
		if err != nil {
			return nil, err
		}
		if row.SourceID != ch.SourceID || row.AccountID != ch.AccountID || row.AssetID != ch.AssetID ||
			!row.UpdatedAt.Equal(*ch.After.Version) || !row.OriginalAmount.Equal(*ch.After.Amount) || row.Date != ch.After.Date {
			return nil, ErrCorrectionConflict
		}
		var split bool
		if err := tx.Raw("SELECT EXISTS (SELECT FROM transaction_splits WHERE transaction_id=?)", ch.TransactionID).Scan(&split).Error; err != nil {
			return nil, err
		}
		evidence, err := recoveredEvidence(tx, userID, ch.SourceID)
		if err != nil {
			return nil, err
		}
		if split || evidence != ch.After.Evidence {
			return nil, ErrCorrectionConflict
		}
		if ch.ConfirmedNewLinkID != 0 {
			var matches bool
			err := tx.Raw(`SELECT EXISTS (SELECT FROM plaid_transaction_links d
                JOIN plaid_account_links l ON l.id=d.account_link_id AND l.user_id=d.user_id
                JOIN plaid_source_rows s ON s.plaid_item_id=l.plaid_item_id AND s.user_id=l.user_id AND s.account_id=l.account_id
                AND s.provider_account_id=l.external_id AND s.provider_id=d.external_id AND s.transaction_id=d.transaction_id
                WHERE d.user_id=? AND d.id=? AND NOT d.confirmed_new AND d.canonical_id IS NULL AND l.retired
                AND d.transaction_id=? AND s.id=? AND l.account_id=? AND d.date=? AND d.amount=?)`,
				userID, ch.ConfirmedNewLinkID, ch.TransactionID, ch.SourceID, ch.AccountID, ch.After.Date, ch.After.Amount).Scan(&matches).Error
			if err != nil {
				return nil, err
			}
			if !matches {
				return nil, ErrCorrectionConflict
			}
			row.ConfirmedNewLinkID = ch.ConfirmedNewLinkID
		}
		row.Action = "undo_recovery"
		lines = append(lines, row)
	}
	return lines, nil
}
