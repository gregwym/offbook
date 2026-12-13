package plaid

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	plaidapi "github.com/plaid/plaid-go/v40/plaid"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

func previewPlaidSource(ctx context.Context, tx *gorm.DB, source plaidsource.ReplayRow, account *model.Account,
	ledger, cash model.Transaction,
) ([]ledgerPreviewChange, string, error) {
	if source.Outcome == "removed" || source.Outcome == "cancelled" || source.Outcome == "pending_review" || source.Outcome == "ignored" {
		return nil, sourceOutcomeReason(source), nil
	}
	if ledger.DeletedAt.Valid || cash.DeletedAt.Valid {
		return nil, "linked_ledger_entry_deleted", nil
	}
	if source.Payload == "" {
		return nil, "missing_source_payload", nil
	}
	if source.Product == "bank" {
		var input plaidapi.Transaction
		if err := json.Unmarshal([]byte(source.Payload), &input); err != nil {
			return nil, "invalid_source_payload", nil
		}
		row, err := convertPlaidTransaction(input, []byte(source.Payload))
		if err != nil {
			return nil, "invalid_source_payload", nil
		}
		if ledger.ID != 0 && ledger.PlaidTransactionID != nil && row.Pending && *ledger.PlaidTransactionID != row.PlaidTransactionID {
			return nil, "pending_replaced_by_posted", nil
		}
		next, err := MapPlaidTransaction(row, account.UserID, account.ID, account.PrimaryQuoteAssetID, nil, nil)
		if ledger.ID != 0 {
			next, err = MergePlaidUpdate(ledger, row, account.ID, account.PrimaryQuoteAssetID, nil, nil)
		}
		if err != nil {
			return nil, "mapping_failed", nil
		}
		if next.Kind == "" {
			next.Kind = model.KindFlow
		}
		changes := diffSourceEntries(ledger, cash, []*model.Transaction{&next})
		// The old archive cannot distinguish reapplying a revision from
		// redelivering it. Keep the booked entry when the replay disagrees.
		if len(changes) != 0 && ledger.ID != 0 && source.Outcome == "booked" && source.ReplaySeenAt == nil {
			return nil, "unverified_revision_order", nil
		}
		return changes, "", nil
	}

	var input plaidapi.InvestmentTransaction
	if err := json.Unmarshal([]byte(source.Payload), &input); err != nil {
		return nil, "invalid_source_payload", nil
	}
	row := convertPlaidInvestmentTransaction(input)
	if err := readInvestmentAmounts([]byte(source.Payload), &row); err != nil {
		return nil, "invalid_source_payload", nil
	}
	if reason := investmentImportSkip(row, account.Currency); reason != "" {
		return nil, reason, nil
	}
	assetID := int64(0)
	securityTransfer := isInvestmentSecurityTransfer(row)
	if isInvestmentTrade(row) || securityTransfer {
		if source.Security == "" {
			return nil, "unresolved_security", nil
		}
		var inputSecurity plaidapi.Security
		if err := json.Unmarshal([]byte(source.Security), &inputSecurity); err != nil {
			return nil, "invalid_source_security", nil
		}
		security := convertPlaidSecurity(inputSecurity)
		resolve := true
		if securityTransfer {
			var reason string
			resolve, reason = investmentTransferAsset(row, security)
			if reason != "" {
				return nil, reason, nil
			}
		}
		if resolve {
			var err error
			assetID, err = previewSecurityAsset(ctx, tx, account, security)
			if errors.Is(err, errInvestmentAssetConflict) || errors.Is(err, repository.ErrNotFound) {
				return nil, "unresolved_security", nil
			}
			if err != nil {
				return nil, "", err
			}
			if securityTransfer && (assetID == 0 || assetID == account.PrimaryQuoteAssetID) {
				return nil, "unresolved_security", nil
			}
		}
	}
	plan, err := MapInvestmentTransaction(row, account.UserID, account.ID, account.PrimaryQuoteAssetID, assetID)
	if err != nil {
		return nil, "mapping_failed", nil
	}
	switch plan.Action {
	case ActionPair:
		return diffSourceEntries(ledger, cash, []*model.Transaction{plan.Security, plan.Cash}), "", nil
	case ActionSingleCash:
		return diffSourceEntries(ledger, cash, []*model.Transaction{plan.Cash}), "", nil
	case ActionSingleSecurity:
		return diffSourceEntries(ledger, cash, []*model.Transaction{plan.Security}), "", nil
	default:
		return nil, "no_ledger_effect", nil
	}
}

func previewSecurityAsset(ctx context.Context, tx *gorm.DB, account *model.Account, security PlaidSecurity) (int64, error) {
	symbol, kind := SecuritySymbol(security), SecurityKind(security.Type, security.IsCashEquivalent)
	if symbol == "" {
		return 0, repository.ErrNotFound
	}
	assets := repository.NewAssetRepository(tx)
	if kind == model.AssetKindCrypto || kind == model.AssetKindFiat {
		id, err := existingInvestmentAsset(ctx, tx, assets, account.UserID,
			accountRef{ID: account.ID, AssetID: account.PrimaryQuoteAssetID}, symbol, kind)
		if err != nil || id != 0 {
			return id, err
		}
	}
	asset, err := assets.GetBySymbolKind(ctx, symbol, kind)
	if err != nil {
		return 0, err
	}
	return asset.ID, nil
}

func diffSourceEntries(ledger, cash model.Transaction, next []*model.Transaction) []ledgerPreviewChange {
	before := []model.Transaction{ledger, cash}
	var changes []ledgerPreviewChange
	for i, after := range next {
		prior := before[i]
		if prior.ID == 0 {
			changes = append(changes, ledgerPreviewChange{after: after})
			continue
		}
		if after.AssetID == prior.AssetID && after.Amount.Equal(prior.Amount) &&
			after.TransactionDate.Equal(prior.TransactionDate) && after.Kind == prior.Kind && after.Pending == prior.Pending &&
			sourceText(after.Description) == sourceText(prior.Description) &&
			sourceText(after.MerchantName) == sourceText(prior.MerchantName) && samePostedDate(after.PostedDate, prior.PostedDate) {
			continue
		}
		// Project only provider-owned balance fields. The existing user's row,
		// including its source identity and all edits, remains the baseline.
		updated := prior
		updated.AssetID = after.AssetID
		updated.Amount = after.Amount
		updated.TransactionDate = after.TransactionDate
		updated.Kind = after.Kind
		updated.Pending = after.Pending
		updated.Description = after.Description
		updated.MerchantName = after.MerchantName
		updated.PostedDate = after.PostedDate
		changes = append(changes, ledgerPreviewChange{before: &prior, after: &updated})
	}
	return changes
}

func sourceOutcomeReason(source plaidsource.ReplayRow) string {
	if source.Reason != "" {
		return source.Reason
	}
	return source.Outcome
}

func sourceText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func samePostedDate(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}
