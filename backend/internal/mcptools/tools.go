// Package mcptools is what an AI client can do with a user's Offbook: read any
// view, change records, undo a change, and refresh data from outside sources.
//
// To make more data readable, add a view to views_*.go. To make another table
// editable, add it to package records.
package mcptools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/mcpscope"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/organize"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/prices"
	"github.com/gregwym/offbook/backend/internal/service/records"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// Instructions introduce Offbook to a client.
const Instructions = "Offbook is this user's personal finance ledger. Amounts are exact decimal strings; money in is positive and money out is negative. " +
	"Call read without a view to see everything that can be read, and read the records view to see what can be changed. " +
	"Use preview when you want to check a change first. Every change has a receipt, and undo takes back everything in it. " +
	"If a response is lost, send the same change again with the same operation_id."

// Sources are the services and repositories the tools read from.
type Sources struct {
	DB            *gorm.DB
	Accounts      *service.AccountService
	Transactions  *service.TransactionService
	Reconcile     *service.ReconciliationService
	Categories    *service.CategoryService
	Rules         *service.CategorizationRuleService
	Organize      *organize.Service
	Budgets       *service.BudgetService
	Goals         *service.SavingsGoalService
	Dashboard     *service.DashboardService
	Settings      *service.UserSettingsService
	Household     *household.Service
	Conversations *repository.ConversationRepository
	Plaid         *plaid.Service
	Originals     *plaid.SourceService
	Prices        *prices.Service
	Valuation     *valuation.Service
	Loans         *service.LoanService

	Users        repository.UserRepository
	Assets       repository.AssetRepository
	Positions    repository.PositionRepository
	PriceHistory repository.PriceRepository
	Reports      *repository.DashboardRepository
}

type readInput struct {
	UserID mcpserver.ID    `json:"user_id,omitempty" jsonschema:"Act as this user. Needs a Debug key. The user of the key when left out."`
	View   string          `json:"view,omitempty" jsonschema:"The view to read. Leave it out to list all views and their inputs."`
	Input  json.RawMessage `json:"input,omitempty" jsonschema:"Filters for the view."`
}

type changeInput struct {
	UserID      mcpserver.ID   `json:"user_id,omitempty" jsonschema:"Act as this user. Needs a Debug key. The user of the key when left out."`
	Edits       []records.Edit `json:"edits" jsonschema:"Applied in order. If one fails, none is kept."`
	OperationID string         `json:"operation_id,omitempty" jsonschema:"Any unique text. Sending the same request again with it returns the first receipt."`
	Preview     bool           `json:"preview,omitempty" jsonschema:"Show what would change without keeping it."`
}

type undoInput struct {
	UserID    mcpserver.ID `json:"user_id,omitempty" jsonschema:"Act as this user. Needs a Debug key. The user of the key when left out."`
	ReceiptID mcpserver.ID `json:"receipt_id"`
	Preview   bool         `json:"preview,omitempty" jsonschema:"Show what would change without keeping it."`
}

type refreshInput struct {
	UserID    mcpserver.ID `json:"user_id,omitempty" jsonschema:"Act as this user. Needs a Debug key. The user of the key when left out."`
	ItemID    string       `json:"item_id,omitempty" jsonschema:"Sync this bank connection now. IDs are in the sync.connections view."`
	AccountID mcpserver.ID `json:"account_id,omitempty" jsonschema:"Read everything the bank still has for this account again. Books what is missing and applies the bank's corrections. Your own changes and deletions stay."`
	Prices    bool         `json:"prices,omitempty" jsonschema:"Fetch current prices for your holdings."`
}

// New builds the tools.
func New(src Sources) []mcpserver.Tool {
	views := src.views()
	changes := records.New(src.DB, src.Household.Book)
	return []mcpserver.Tool{
		mcpserver.NewTool("read", "Read", "Read accounts, entries, reports, settings and bank originals. Call it without a view to list what there is.",
			mcpserver.Effect{}, func(ctx context.Context, userID int64, in readInput) (any, error) {
				userID, err := src.actsAs(ctx, userID, in.UserID)
				if err != nil {
					return nil, err
				}
				access := AccessFrom(ctx)
				if in.View == "" {
					return Result{Source: "offbook", ReadAt: time.Now().UTC(), Data: visibleViews(views, access)}, nil
				}
				i := slices.IndexFunc(views, func(v View) bool { return v.Name == in.View })
				if i < 0 {
					return nil, service.NewInputError("unknown view %q; call read without a view to list them", in.View)
				}
				v := views[i]
				if err := v.check(access, in.Input); err != nil {
					return nil, err
				}
				readCtx := withAccess(ctx, access)
				out, err := v.read(readCtx, userID, in.Input)
				if errors.Is(err, repository.ErrNotFound) {
					err = service.NewInputError("no matching record is available")
				}
				if err == nil && !access.Full() {
					book := mcpscope.Personal
					if v.shared && sharedFlag(in.Input) {
						book = mcpscope.Household
					}
					out.Data = restrictViewData(readCtx, book, v.Name, out.Data)
				}
				if out.Source == "" {
					out.Source = "offbook"
				}
				out.ReadAt = time.Now().UTC()
				return out, err
			}),
		mcpserver.NewTool("change", "Change records", "Create, update or delete accounts, entries, trades, balance reports, categories, rules, budgets, savings goals and settings. Returns a receipt with every row before and after.",
			mcpserver.Effect{Writes: true, Destroys: true}, func(ctx context.Context, userID int64, in changeInput) (any, error) {
				userID, err := src.actsAs(ctx, userID, in.UserID)
				if err != nil {
					return nil, err
				}
				return changes.Change(ctx, userID, records.Request{Edits: in.Edits, OperationID: in.OperationID, Preview: in.Preview})
			}),
		mcpserver.NewTool("undo", "Undo a change", "Return everything a receipt changed to what it was. Undo the new receipt to redo it.",
			mcpserver.Effect{Writes: true, Destroys: true, Repeats: true}, func(ctx context.Context, userID int64, in undoInput) (any, error) {
				userID, err := src.actsAs(ctx, userID, in.UserID)
				if err != nil {
					return nil, err
				}
				return changes.Undo(ctx, userID, int64(in.ReceiptID), in.Preview)
			}),
		mcpserver.NewTool("refresh", "Refresh", "Fetch new data from a bank connection or price source. Choose one input.",
			mcpserver.Effect{Writes: true, Repeats: true}, src.refresh),
		src.sqlTool(),
	}
}

func (src Sources) refresh(ctx context.Context, userID int64, in refreshInput) (any, error) {
	userID, err := src.actsAs(ctx, userID, in.UserID)
	if err != nil {
		return nil, err
	}
	in.UserID = 0
	switch {
	case in == refreshInput{Prices: true}:
		return src.Prices.RefreshForUser(ctx, userID)
	case in.AccountID != 0 && in == refreshInput{AccountID: in.AccountID}:
		return synced(map[string]mcpserver.ID{"read_again": in.AccountID}, src.Plaid.RereadHistory(ctx, userID, int64(in.AccountID)))
	case in.ItemID != "" && in == refreshInput{ItemID: in.ItemID}:
		return synced(map[string]string{"synced": in.ItemID}, src.Plaid.SyncItem(ctx, userID, in.ItemID))
	}
	return nil, service.NewInputError("choose one of item_id, account_id or prices")
}

func synced(done any, err error) (any, error) {
	var known *service.InputError
	if err == nil || errors.As(err, &known) {
		return done, err
	}
	return nil, service.NewInputError("this connection did not finish syncing; the sync.connections view shows its status")
}
