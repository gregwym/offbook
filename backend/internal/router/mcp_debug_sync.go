package router

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

type debugSyncInput struct {
	debugPage
	View           string `json:"view" jsonschema:"Select connections, errors, account_links, or transaction_links."`
	ItemID         string `json:"item_id,omitempty" jsonschema:"Plaid Item ID from connections. Required for other views."`
	AccountID      int64  `json:"account_id,omitempty" jsonschema:"Optional Offbook account ID for link history."`
	UnresolvedOnly bool   `json:"unresolved_only,omitempty" jsonschema:"Show only unresolved import errors."`
}

type debugPlaidConnection struct {
	plaid.PlaidItemSummary
	HasTransactionCursor   bool `json:"has_transaction_cursor"`
	InvestmentTransactions bool `json:"investment_transactions_enabled"`
}

type debugPlaidError struct {
	ID                       int64                   `json:"id"`
	PlaidTransactionID       *string                 `json:"plaid_transaction_id"`
	ErrorCode                string                  `json:"error_code"`
	ErrorMessage             string                  `json:"error_message"`
	OccurredAt               time.Time               `json:"occurred_at"`
	ResolvedAt               *time.Time              `json:"resolved_at"`
	Resolution               *string                 `json:"resolution"`
	PlaidSourceTransactionID string                  `json:"plaid_source_transaction_id,omitempty"`
	NormalizedTransaction    *plaid.PlaidTransaction `json:"normalized_transaction,omitempty"`
}

type debugAccountLink struct {
	ID                int64      `json:"id"`
	AccountID         *int64     `json:"account_id"`
	ExternalID        string     `json:"plaid_account_id"`
	AccountType       string     `json:"account_type"`
	Currency          string     `json:"currency"`
	ConfirmedNew      bool       `json:"confirmed_new"`
	Retired           bool       `json:"retired"`
	RelinkedAt        *time.Time `json:"relinked_at"`
	HistoryVerified   bool       `json:"history_verified"`
	PlaidPersistentID *string    `json:"current_plaid_persistent_id"`
}

type debugTransactionLink struct {
	ID            int64           `json:"id"`
	AccountLinkID int64           `json:"account_link_id"`
	TransactionID *int64          `json:"transaction_id"`
	ExternalID    string          `json:"plaid_transaction_id"`
	CanonicalID   *string         `json:"canonical_plaid_transaction_id"`
	ConfirmedNew  bool            `json:"confirmed_new"`
	Date          string          `json:"date"`
	Amount        decimal.Decimal `json:"amount"`
	Description   string          `json:"description"`
}

func registerDebugSync(t *mcpserver.DebugTools, db *gorm.DB, svc *plaid.Service) {
	mcpserver.AddDebugTool(t, "offbook_sync", "Read saved Plaid connection status, import failures and account and transaction bindings from Offbook.",
		func(ctx context.Context, userID int64, in debugSyncInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.View == "connections" {
				results, err := svc.ListItemsWithSyncErrors(ctx, userID)
				rows := make([]debugPlaidConnection, 0, len(results))
				for _, item := range results {
					if in.ItemID == "" || in.ItemID == item.PlaidItemID {
						rows = append(rows, debugPlaidConnection{item, item.Cursor != nil && *item.Cursor != "", item.InvestmentTransactionsEnabled})
					}
				}
				return debugListPage(rows, in.debugPage), err
			}
			if in.ItemID == "" || in.AccountID < 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide the Plaid Item ID and, if used, a positive account ID.")
			}
			tx := db.WithContext(ctx)
			if in.View == "errors" {
				return debugSyncErrors(tx, userID, in)
			}
			switch in.View {
			case "account_links":
				links := tx.Table("plaid_account_links").
					Select("plaid_account_links.id, plaid_account_links.account_id, external_id, plaid_account_links.account_type, currency, confirmed_new, retired, relinked_at, history_verified, a.plaid_persistent_id").
					Joins("JOIN plaid_items i ON i.id = plaid_account_links.plaid_item_id AND i.user_id = plaid_account_links.user_id").
					Joins("LEFT JOIN accounts a ON a.id = plaid_account_links.account_id AND a.user_id = plaid_account_links.user_id").
					Where("plaid_account_links.user_id = ? AND i.plaid_item_id = ?", userID, in.ItemID)
				if in.AccountID != 0 {
					links = links.Where("plaid_account_links.account_id = ?", in.AccountID)
				}
				return debugDatabasePage[debugAccountLink](links, "plaid_account_links.id", in.debugPage)
			case "transaction_links":
				links := tx.Table("plaid_transaction_links").Select("plaid_transaction_links.id, account_link_id, transaction_id, plaid_transaction_links.external_id, canonical_id, plaid_transaction_links.confirmed_new, date, amount, description").
					Joins("JOIN plaid_account_links a ON a.id = plaid_transaction_links.account_link_id AND a.user_id = plaid_transaction_links.user_id").
					Joins("JOIN plaid_items i ON i.id = a.plaid_item_id AND i.user_id = a.user_id").
					Where("plaid_transaction_links.user_id = ? AND i.plaid_item_id = ?", userID, in.ItemID)
				if in.AccountID != 0 {
					links = links.Where("a.account_id = ?", in.AccountID)
				}
				return debugDatabasePage[debugTransactionLink](links, "plaid_transaction_links.id", in.debugPage)
			default:
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose one of the connection views listed by this tool.")
			}
		})
}

func debugSyncErrors(tx *gorm.DB, userID int64, in debugSyncInput) (mcpserver.DebugResult, error) {
	query := tx.Model(&model.PlaidSyncError{}).Select("plaid_sync_errors.*").
		Joins("JOIN plaid_items i ON i.id = plaid_sync_errors.plaid_item_id AND i.user_id = plaid_sync_errors.user_id").
		Where("plaid_sync_errors.user_id = ? AND i.plaid_item_id = ?", userID, in.ItemID)
	if in.UnresolvedOnly {
		query = query.Where("resolved_at IS NULL")
	}
	page, err := debugDatabasePage[model.PlaidSyncError](query, "occurred_at DESC, plaid_sync_errors.id DESC", in.debugPage)
	if err != nil {
		return mcpserver.DebugResult{}, err
	}
	rows := page.Data.([]model.PlaidSyncError)
	out := make([]debugPlaidError, 0, len(rows))
	for _, row := range rows {
		item := debugPlaidError{
			ID: row.ID, PlaidTransactionID: row.PlaidTransactionID,
			ErrorCode: row.ErrorCode, ErrorMessage: row.ErrorMessage, OccurredAt: row.OccurredAt,
			ResolvedAt: row.ResolvedAt, Resolution: row.Resolution,
		}
		var saved struct {
			plaid.PlaidTransaction
			SourceProviderID string `json:"source_provider_id"`
		}
		if json.Unmarshal(row.RawPayload, &saved) == nil {
			item.PlaidSourceTransactionID = saved.SourceProviderID
			if saved.PlaidTransactionID != "" {
				item.NormalizedTransaction = &saved.PlaidTransaction
			}
		}
		out = append(out, item)
	}
	return mcpserver.DebugResult{Data: out, Total: page.Total, Source: "offbook_sync_error"}, nil
}
