package mcptools

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

// savedOriginals names the source of records Offbook kept from past syncs.
const savedOriginals = "plaid_saved_by_offbook_sync"

type linkFilter struct {
	mcpserver.Page
	ItemID    string       `json:"item_id" jsonschema:"From the sync.connections view."`
	AccountID mcpserver.ID `json:"account_id,omitempty"`
}

type originalFilter struct {
	mcpserver.Page
	days
	AccountID     mcpserver.ID `json:"account_id"`
	ProviderID    string       `json:"plaid_transaction_id,omitempty"`
	TransactionID mcpserver.ID `json:"transaction_id,omitempty" jsonschema:"The ledger entry it became."`
	Unbooked      bool         `json:"unbooked_only,omitempty" jsonschema:"Only originals that are not in the ledger."`
}

type currentFilter struct {
	mcpserver.Page
	days
	AccountID     mcpserver.ID `json:"account_id"`
	Records       string       `json:"records" jsonschema:"holdings, bank_transactions or investment_transactions."`
	TransactionID string       `json:"plaid_transaction_id,omitempty" jsonschema:"Give days too, unless Offbook already has this record."`
}

func (src Sources) bankViews() []View {
	return []View{
		view("sync.connections", "Your bank connections and their sync status.", func(ctx context.Context, userID int64, _ none) (Result, error) {
			return one(src.Plaid.ListItemsWithSyncErrors(ctx, userID))
		}),
		view("sync.errors", "Bank records a connection could not import.", src.syncErrors),
		view("sync.account_links", "Which bank account each of your accounts follows, now and before.", src.accountLinks),
		view("sync.transaction_links", "Bank transaction IDs that belong to an entry imported under another ID.", src.transactionLinks),
		view("bank.current", "What the bank connection reports right now, with its own signs. The answer comes from Plaid, not from Offbook.",
			func(ctx context.Context, userID int64, in currentFilter) (Result, error) {
				from, to, err := in.bounds()
				if err != nil {
					return Result{}, err
				}
				out, err := src.Plaid.ReadLive(ctx, userID, plaid.LiveQuery{
					AccountID: int64(in.AccountID), View: in.Records, From: from, To: to,
					Limit: int32(in.Size()), Offset: int32(min(in.Skip(), 1<<30)), TransactionID: in.TransactionID, //nolint:gosec // both are bounded
				})
				return Result{Source: "plaid_current", Data: out, Total: out.Total}, err
			}),
		view("bank.originals", "Bank records exactly as Offbook received them while syncing, and the entries they became.",
			func(ctx context.Context, userID int64, in originalFilter) (Result, error) {
				if _, _, err := in.bounds(); err != nil {
					return Result{}, err
				}
				rows, total, err := src.Originals.List(ctx, userID, int64(in.AccountID), plaidsource.Filter{
					From: iso(in.From), To: iso(in.To), ProviderID: in.ProviderID, TransactionID: int64(in.TransactionID),
					Unbooked: in.Unbooked, Limit: in.Size(), Offset: in.Skip(),
				})
				return Result{Source: savedOriginals, Data: rows, Total: &total}, err
			}),
		view("bank.original", "One saved bank record in full.", func(ctx context.Context, userID int64, in struct {
			accountID
			ID mcpserver.ID `json:"source_id" jsonschema:"From the bank.originals view."`
		}) (Result, error) {
			row, err := src.Originals.Original(ctx, userID, int64(in.AccountID), int64(in.ID))
			return Result{Source: savedOriginals, Data: row}, err
		}),
		view("bank.replay", "What booking the saved bank records of a period again would change. Nothing is written.", func(ctx context.Context, userID int64, in struct {
			accountID
			From mcpserver.Day `json:"from"`
			To   mcpserver.Day `json:"to"`
		}) (Result, error) {
			data, err := src.Originals.Preview(ctx, userID, int64(in.AccountID), iso(in.From), iso(in.To))
			return Result{Source: savedOriginals, Data: data}, err
		}),
		view("imports", "Statements and files imported into an account.", func(ctx context.Context, userID int64, in accountID) (Result, error) {
			return one(src.Transactions.ListImportHistory(ctx, userID, int64(in.AccountID)))
		}),
		view("imports.jobs", "Every import attempt for an account, with row counts and checks.", func(ctx context.Context, userID int64, in struct {
			mcpserver.Page
			accountID
		}) (Result, error) {
			return stored[importJob](src.importJobs(ctx, userID, in.AccountID), "ingestion_jobs.id DESC", in.Page)
		}),
		view("imports.rows", "What was read from one statement.", src.importRows),
	}
}

func iso(d mcpserver.Day) string {
	if d.IsZero() {
		return ""
	}
	return d.Format(time.DateOnly)
}

func (src Sources) syncErrors(ctx context.Context, userID int64, in struct {
	mcpserver.Page
	ItemID     string `json:"item_id" jsonschema:"From the sync.connections view."`
	Unresolved bool   `json:"unresolved_only,omitempty"`
}) (Result, error) {
	query := src.DB.WithContext(ctx).Model(&model.PlaidSyncError{}).Select("plaid_sync_errors.*").
		Joins("JOIN plaid_items i ON i.id = plaid_sync_errors.plaid_item_id AND i.user_id = plaid_sync_errors.user_id").
		Where("plaid_sync_errors.user_id = ? AND i.plaid_item_id = ?", userID, in.ItemID)
	if in.Unresolved {
		query = query.Where("resolved_at IS NULL")
	}
	return stored[model.PlaidSyncError](query, "occurred_at DESC, plaid_sync_errors.id DESC", in.Page)
}

func (src Sources) accountLinks(ctx context.Context, userID int64, in linkFilter) (Result, error) {
	query := src.DB.WithContext(ctx).Table("plaid_account_links").
		Select("plaid_account_links.id, plaid_account_links.account_id, external_id, plaid_account_links.account_type, currency, confirmed_new, retired, relinked_at, history_verified").
		Joins("JOIN plaid_items i ON i.id = plaid_account_links.plaid_item_id AND i.user_id = plaid_account_links.user_id").
		Where("plaid_account_links.user_id = ? AND i.plaid_item_id = ?", userID, in.ItemID)
	if in.AccountID != 0 {
		query = query.Where("plaid_account_links.account_id = ?", in.AccountID)
	}
	return stored[struct {
		ID              int64      `json:"id"`
		AccountID       *int64     `json:"account_id"`
		ExternalID      string     `json:"plaid_account_id"`
		AccountType     string     `json:"account_type"`
		Currency        string     `json:"currency"`
		ConfirmedNew    bool       `json:"confirmed_new"`
		Retired         bool       `json:"retired"`
		RelinkedAt      *time.Time `json:"relinked_at"`
		HistoryVerified bool       `json:"history_verified"`
	}](query, "plaid_account_links.id", in.Page)
}

func (src Sources) transactionLinks(ctx context.Context, userID int64, in linkFilter) (Result, error) {
	query := src.DB.WithContext(ctx).Table("plaid_transaction_links").
		Select("plaid_transaction_links.id, account_link_id, transaction_id, plaid_transaction_links.external_id, canonical_id, plaid_transaction_links.confirmed_new, date, amount, description").
		Joins("JOIN plaid_account_links a ON a.id = plaid_transaction_links.account_link_id AND a.user_id = plaid_transaction_links.user_id").
		Joins("JOIN plaid_items i ON i.id = a.plaid_item_id AND i.user_id = a.user_id").
		Where("plaid_transaction_links.user_id = ? AND i.plaid_item_id = ?", userID, in.ItemID)
	if in.AccountID != 0 {
		query = query.Where("a.account_id = ?", in.AccountID)
	}
	return stored[struct {
		ID            int64           `json:"id"`
		AccountLinkID int64           `json:"account_link_id"`
		TransactionID *int64          `json:"transaction_id"`
		ExternalID    string          `json:"plaid_transaction_id"`
		CanonicalID   *string         `json:"canonical_plaid_transaction_id"`
		ConfirmedNew  bool            `json:"confirmed_new"`
		Date          string          `json:"date"`
		Amount        decimal.Decimal `json:"amount"`
		Description   string          `json:"description"`
	}](query, "plaid_transaction_links.id", in.Page)
}

type importJob struct {
	ID            int64            `json:"id"`
	Source        string           `json:"source"`
	Extractor     *string          `json:"extractor"`
	Provider      *string          `json:"provider"`
	Status        string           `json:"status"`
	RowsTotal     *int             `json:"rows_total"`
	RowsImported  *int             `json:"rows_imported"`
	RowsDuplicate *int             `json:"rows_duplicate"`
	RowsError     *int             `json:"rows_error"`
	RowSum        *decimal.Decimal `json:"row_sum"`
	Reconciled    *bool            `json:"reconciled"`
	CreatedAt     time.Time        `json:"created_at"`
	CompletedAt   *time.Time       `json:"completed_at"`
	UndoneAt      *time.Time       `json:"undone_at"`
	RowsUndone    *int             `json:"rows_undone"`
}

func (src Sources) importJobs(ctx context.Context, userID int64, account mcpserver.ID) *gorm.DB {
	return src.DB.WithContext(ctx).Model(&model.IngestionJob{}).
		Joins("JOIN accounts a ON a.id = ingestion_jobs.account_id AND a.user_id = ingestion_jobs.user_id").
		Where("ingestion_jobs.user_id = ? AND ingestion_jobs.account_id = ?", userID, account)
}

func (src Sources) importRows(ctx context.Context, userID int64, in struct {
	mcpserver.Page
	accountID
	JobID mcpserver.ID `json:"job_id"`
}) (Result, error) {
	var saved []json.RawMessage
	err := src.importJobs(ctx, userID, in.AccountID).Where("ingestion_jobs.id = ?", in.JobID).
		Pluck("ingestion_jobs.extraction", &saved).Error
	if err != nil {
		return Result{}, err
	}
	if len(saved) == 0 || len(saved[0]) == 0 {
		return Result{}, service.NewInputError("nothing is saved for that import")
	}
	var statement struct {
		Rows             []ingestion.ParsedRow      `json:"rows"`
		Positions        []ingestion.ParsedPosition `json:"positions,omitempty"`
		ClosingBalance   *decimal.Decimal           `json:"closing_balance,omitempty"`
		ClosingBalanceAt *time.Time                 `json:"closing_balance_at,omitempty"`
		DocTotals        []string                   `json:"doc_totals,omitempty"`
	}
	if err := json.Unmarshal(saved[0], &statement); err != nil {
		return Result{}, err
	}
	rows, err := page(statement.Rows, in.Page, nil)
	statement.Rows = rows.Data.([]ingestion.ParsedRow)
	return Result{Data: statement, Total: rows.Total}, err
}
