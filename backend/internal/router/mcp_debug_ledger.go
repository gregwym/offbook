package router

import (
	"context"
	"errors"
	"time"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

type debugDateRange struct {
	From string `json:"from,omitempty" jsonschema:"Inclusive start date (YYYY-MM-DD)."`
	To   string `json:"to,omitempty" jsonschema:"Inclusive end date (YYYY-MM-DD)."`
}

func (in debugDateRange) parse() (*time.Time, *time.Time, error) {
	date := func(value string) (*time.Time, error) {
		if value == "" {
			return nil, nil
		}
		day, err := time.Parse(time.DateOnly, value)
		if err != nil {
			return nil, mcpserver.DebugError("Dates must use YYYY-MM-DD.")
		}
		return &day, nil
	}
	from, err := date(in.From)
	if err != nil {
		return nil, nil, err
	}
	to, err := date(in.To)
	if err != nil {
		return nil, nil, err
	}
	if from != nil && to != nil && to.Before(*from) {
		return nil, nil, mcpserver.DebugError("The end date comes before the start date.")
	}
	return from, to, nil
}

type debugPage struct {
	Limit  int `json:"limit,omitempty" jsonschema:"Page size (default 50, maximum 200)."`
	Offset int `json:"offset,omitempty" jsonschema:"Number of matching records to skip."`
}

func (p debugPage) validate() error {
	if p.Limit < 0 || p.Offset < 0 {
		return mcpserver.DebugError("The page size and offset cannot be negative.")
	}
	return nil
}

func (p debugPage) size() int {
	if p.Limit == 0 {
		return 50
	}
	return min(p.Limit, 200)
}

func debugListPage[T any](rows []T, p debugPage) mcpserver.DebugResult {
	if rows == nil {
		rows = []T{}
	}
	total := int64(len(rows))
	offset := min(p.Offset, len(rows))
	count := min(p.size(), len(rows)-offset)
	return mcpserver.DebugResult{Data: rows[offset : offset+count], Total: &total}
}

type debugPositionInput struct {
	debugPage
	AccountID int64 `json:"account_id,omitempty" jsonschema:"Limit to this Offbook account ID."`
}

type debugPosition struct {
	model.Position
	BalanceUnconfirmed bool `json:"balance_unconfirmed"`
}

type debugPriceInput struct {
	debugDateRange
	debugPage
	AccountID int64 `json:"account_id" jsonschema:"Offbook account ID supplying the quote currency."`
	AssetID   int64 `json:"asset_id" jsonschema:"Asset held in the account or present in its ledger."`
}

func registerDebugPrices(t *mcpserver.DebugTools, accounts *service.AccountService, positions repository.PositionRepository, prices repository.PriceRepository, transactions *service.TransactionService) {
	mcpserver.AddDebugTool(t, "offbook_positions", "Read your current holding quantities, recorded cost basis, and whether a balance remains unconfirmed.",
		func(ctx context.Context, userID int64, in debugPositionInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.AccountID < 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide a positive account ID, or omit it.")
			}
			var positionsView []model.Position
			var err error
			if in.AccountID == 0 {
				positionsView, err = positions.ListByUserID(ctx, userID)
			} else {
				positionsView, err = positions.ListByAccountID(ctx, userID, in.AccountID)
			}
			rows := make([]debugPosition, 0, len(positionsView))
			for _, p := range positionsView {
				rows = append(rows, debugPosition{Position: p, BalanceUnconfirmed: p.BalanceUnconfirmed})
			}
			return debugListPage(rows, in.debugPage), err
		})
	mcpserver.AddDebugTool(t, "offbook_prices", "Read existing Offbook price history for an asset in your account's holdings or ledger, quoted in the account currency. Both dates are required.",
		func(ctx context.Context, userID int64, in debugPriceInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.AccountID <= 0 || in.AssetID <= 0 || in.From == "" || in.To == "" {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide positive account and asset IDs and both dates.")
			}
			from, to, err := in.parse()
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			account, err := accounts.Get(ctx, userID, in.AccountID)
			if errors.Is(err, service.ErrAccountNotFound) {
				return mcpserver.DebugResult{}, mcpserver.DebugError("No account with that ID is available.")
			}
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.AssetID != account.PrimaryQuoteAssetID {
				held, err := positions.ListByAccountID(ctx, userID, in.AccountID)
				if err != nil {
					return mcpserver.DebugResult{}, err
				}
				known := false
				for _, p := range held {
					known = known || p.AssetID == in.AssetID
				}
				if !known {
					_, total, err := transactions.List(ctx, userID, repository.TransactionFilter{AccountID: &in.AccountID, AssetID: &in.AssetID, Limit: 1})
					if err != nil {
						return mcpserver.DebugResult{}, err
					}
					if total == 0 {
						return mcpserver.DebugResult{}, mcpserver.DebugError("No holding or ledger entry for that asset is available in this account.")
					}
				}
			}
			rows, err := prices.ListHistory(ctx, in.AssetID, account.PrimaryQuoteAssetID, *from, to.AddDate(0, 0, 1))
			return debugListPage(rows, in.debugPage), err
		})
}

type debugTransactionInput struct {
	debugDateRange
	debugPage
	TransactionID int64  `json:"transaction_id,omitempty" jsonschema:"Read one ledger entry by ID."`
	AccountID     *int64 `json:"account_id,omitempty" jsonschema:"Match entries in this Offbook account."`
	AssetID       *int64 `json:"asset_id,omitempty" jsonschema:"Match this asset. Requires account_id."`
	CategoryID    *int64 `json:"category_id,omitempty" jsonschema:"Match this category ID."`
	Search        string `json:"search,omitempty" jsonschema:"Search description and merchant name."`
	Tag           string `json:"tag,omitempty" jsonschema:"Match this exact tag."`
	Reviewed      *bool  `json:"reviewed,omitempty" jsonschema:"Filter by review status."`
}

type transactionQuery struct {
	debugTransactionInput
	Spending       bool    `json:"spending,omitempty" jsonschema:"Use spending allocations and include spend_total across all matching pages."`
	Merchant       string  `json:"merchant,omitempty" jsonschema:"Exact merchant label. Requires spending."`
	SubcategoryIDs []int64 `json:"subcategory_ids,omitempty" jsonschema:"Include these subcategories with category_id in spending mode."`
	Method         string  `json:"categorization_method,omitempty" jsonschema:"Filter by manual, rule, or plaid_default."`
	Uncategorized  bool    `json:"uncategorized,omitempty" jsonschema:"Only rows without a category. Omit category_id."`
	GroupTrades    bool    `json:"group_trades,omitempty" jsonschema:"Page pairs as a single activity outside spending and single-asset views."`
}

func registerDebugTransactions(t *mcpserver.DebugTools, transactions *service.TransactionService) {
	registerTransactionActions(t, transactions)
	mcpserver.AddFilteredRead(t, "offbook_transactions",
		"Read your ledger entries, including transaction splits, notes, tags, and links to imported and reconciling records. Specify a transaction ID for details, or use filters to search.",
		func(old debugTransactionInput) transactionQuery { return transactionQuery{debugTransactionInput: old} },
		func(ctx context.Context, userID int64, in transactionQuery) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			hasFilters := in.Spending || in.Merchant != "" || len(in.SubcategoryIDs) > 0 || in.Method != "" || in.Uncategorized || in.GroupTrades ||
				in.AccountID != nil || in.AssetID != nil || in.CategoryID != nil ||
				in.Search != "" || in.Tag != "" || in.Reviewed != nil || in.From != "" || in.To != "" || in.debugPage != (debugPage{})
			if in.TransactionID != 0 {
				if in.TransactionID < 0 || hasFilters {
					return mcpserver.DebugResult{}, mcpserver.DebugError("A transaction ID must be positive and used by itself.")
				}
				row, err := transactions.Get(ctx, userID, in.TransactionID)
				if errors.Is(err, service.ErrTransactionNotFound) {
					err = mcpserver.DebugError("No transaction with that ID is available.")
				}
				return mcpserver.DebugResult{Data: row}, err
			}
			for _, id := range []*int64{in.AccountID, in.AssetID, in.CategoryID} {
				if id != nil && *id <= 0 {
					return mcpserver.DebugResult{}, mcpserver.DebugError("Filter IDs must be positive.")
				}
			}
			if in.AssetID != nil && in.AccountID == nil {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Filtering by asset requires an account ID.")
			}
			from, to, err := in.parse()
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.Method != "" && in.Method != "manual" && in.Method != "rule" && in.Method != "plaid_default" {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Unknown categorization method.")
			}
			if in.Uncategorized && in.CategoryID != nil {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose a category or uncategorized.")
			}
			if in.Merchant != "" && !in.Spending {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Merchant requires spending.")
			}
			if len(in.SubcategoryIDs) > 0 && (!in.Spending || in.CategoryID == nil) {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Subcategories require spending and a category.")
			}
			for _, id := range in.SubcategoryIDs {
				if id <= 0 {
					return mcpserver.DebugResult{}, mcpserver.DebugError("Subcategory IDs must be positive.")
				}
			}
			f := repository.TransactionFilter{
				AccountID: in.AccountID, AssetID: in.AssetID, CategoryID: in.CategoryID,
				Search: in.Search, Tag: in.Tag, Reviewed: in.Reviewed, From: from, To: to, Limit: in.Limit, Offset: in.Offset,
				Spending: in.Spending, Merchant: in.Merchant, SubcategoryIDs: in.SubcategoryIDs,
				UncategorizedOnly: in.Uncategorized, CategorizationMethod: in.Method,
				GroupTrades: in.GroupTrades && in.AssetID == nil && !in.Spending,
			}
			rows, total, err := transactions.List(ctx, userID, f)
			if rows == nil {
				rows = []model.Transaction{}
			}
			out := mcpserver.DebugResult{Data: rows, Total: &total}
			if err == nil && in.Spending {
				spent, err := transactions.SpendTotal(ctx, userID, f)
				if err != nil {
					return mcpserver.DebugResult{}, err
				}
				amount := spent.String()
				out.SpendTotal = &amount
			}
			return out, err
		})
	mcpserver.AddDebugTool(t, "offbook_transaction_tags", "List your tags and how many live transactions use each one.",
		func(ctx context.Context, userID int64, _ struct{}) (mcpserver.DebugResult, error) {
			tags, err := transactions.ListTags(ctx, userID)
			return mcpserver.DebugResult{Data: tags}, err
		})
}

type debugReconciliationInput struct {
	debugDateRange
	debugPage
	AccountID int64 `json:"account_id" jsonschema:"Offbook account ID."`
	AssetID   int64 `json:"asset_id,omitempty" jsonschema:"Only checkpoints for this asset."`
}

func registerDebugReconciliation(t *mcpserver.DebugTools, reconciliations *service.ReconciliationService, corrections *plaid.CorrectionReceipts) {
	description := "Read the stored observation history for your account, including reported quantities, ledger balances before reconciliation, and linked adjustment entries."
	if t.IsUnified() {
		description += " The adjustments_to_review list covers offset IDs in the selected date and asset range, independently of checkpoint pagination."
	}
	mcpserver.AddDebugTool(t, "offbook_reconciliation", description,
		func(ctx context.Context, userID int64, in debugReconciliationInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.AccountID <= 0 || in.AssetID < 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide a positive account ID and an optional positive asset ID.")
			}
			from, to, err := in.parse()
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			report, err := reconciliations.Report(ctx, userID, in.AccountID)
			if errors.Is(err, service.ErrAccountNotFound) {
				return mcpserver.DebugResult{}, mcpserver.DebugError("No account with that ID is available.")
			}
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			rows := make([]service.ReconciliationCheckpoint, 0, len(report.Checkpoints))
			for _, row := range report.Checkpoints {
				if (in.AssetID == 0 || in.AssetID == row.AssetID) &&
					(from == nil || !row.AsOf.Before(*from)) &&
					(to == nil || row.AsOf.Before(to.AddDate(0, 0, 1))) {
					rows = append(rows, row)
				}
			}
			result := debugListPage(rows, in.debugPage)
			result.StatementStatus = report.StatementStatus
			if t.IsUnified() {
				result.AdjustmentsToReview, err = corrections.AdjustmentsToReview(ctx, userID, in.AccountID, in.AssetID, in.From, in.To)
			}
			return result, err
		})
}
