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

func recoveryLine(ctx context.Context, tx *gorm.DB, userID int64, item CorrectionItem) (CorrectionLine, error) {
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
		return CorrectionLine{}, ErrCorrectionSelection
	}
	current, err := repository.NewPlaidItemRepository(tx).GetByPlaidItemID(ctx, userID, *account.PlaidItemID)
	if err != nil {
		return CorrectionLine{}, err
	}
	if current.Status != "active" {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	binding, err := recoveryBinding(tx, current, source)
	if err != nil {
		return CorrectionLine{}, err
	}
	if binding == nil || binding.LinkID == 0 || binding.ReplacementID != source.PlaidItemID || binding.ExternalID != source.ProviderAccountID {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	scope := bankSourceScope{from: source.BookedDate, to: source.BookedDate, before: source.BookedDate, sourceID: item.SourceID}
	plan, _, err := bankSourceCandidates(ctx, tx, current, *binding, scope)
	if err != nil {
		return CorrectionLine{}, err
	}
	input, ok := plan.inputs[source.ID]
	if !ok || input.PendingTransactionID != "" {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	// Check the entire ledger, including user deletions, pending rows, and
	// paired transfers. A review decision or earlier linked version wins.
	var conflict bool
	err = tx.Raw(`SELECT EXISTS(
		SELECT FROM transactions WHERE user_id=@user AND account_id=@account AND
			(external_id=@provider OR (asset_id=@asset AND transaction_date=@day AND amount=@amount AND kind='flow'))
		UNION ALL SELECT FROM plaid_transaction_links WHERE user_id=@user AND
			(canonical_id=@provider OR (external_id=@provider AND account_link_id<>@link))
		UNION ALL SELECT FROM plaid_source_rows WHERE user_id=@user AND product='bank' AND provider_id=@provider
			AND reason<>'cursor_already_advanced' AND (transaction_id IS NOT NULL OR cash_transaction_id IS NOT NULL OR plaid_item_id<>@item OR provider_account_id<>@external)
 )`, map[string]any{"user": userID, "account": account.ID, "provider": source.ProviderID, "asset": binding.AssetID, "day": source.BookedDate,
		"amount": input.Amount.Neg(), "link": binding.LinkID, "item": source.PlaidItemID, "external": source.ProviderAccountID}).Scan(&conflict).Error
	if err != nil {
		return CorrectionLine{}, err
	}
	if conflict || input.Amount.IsZero() {
		return CorrectionLine{}, ErrCorrectionSelection
	}
	mapper, err := NewCategoryMapper(ctx, repository.NewPlaidCategoryMapRepository(tx))
	if err != nil {
		return CorrectionLine{}, err
	}
	rules, err := repository.NewCategorizationRuleRepository(tx).List(ctx, userID)
	if err != nil {
		return CorrectionLine{}, err
	}
	mapped, err := MapPlaidTransaction(input, userID, account.ID, binding.AssetID, mapper, categorization.Compile(rules))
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
	return CorrectionLine{CorrectionItem: item, AccountID: account.ID, AssetID: binding.AssetID, Date: source.BookedDate, UpdatedAt: source.FirstSeenAt.UTC(),
		CategoryID: mapped.CategoryID, Hidden: mapped.HiddenAt != nil, Reviewed: mapped.ReviewedAt != nil, Delta: mapped.Amount, Evidence: fmt.Sprintf("%x", sha256.Sum256(evidence))}, nil
}
