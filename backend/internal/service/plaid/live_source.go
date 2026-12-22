package plaid

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service"
)

var (
	ErrSourceUnavailable    = service.NewInputError("no active Plaid connection is available for this account")
	ErrSourceBusy           = service.NewInputError("this connection is syncing; try again when it finishes")
	ErrSourceProduct        = service.NewInputError("this connection does not already use the Plaid product this read needs")
	ErrSourceMissingAccount = service.NewInputError("Plaid did not return this account in its current holdings")
	ErrSourceDates          = service.NewInputError("give both dates; Offbook has no date for that Plaid transaction ID")
)

type LiveQuery struct {
	AccountID     int64
	View          string
	From, To      *time.Time
	Limit, Offset int32
	TransactionID string
}

type cardAccess struct {
	Billed    bool  `json:"liabilities_billed"`
	Consented *bool `json:"liabilities_consented"`
}

type LiveResult struct {
	CardAccess      *cardAccess `json:"card_access,omitempty"`
	AccountID       int64       `json:"offbook_account_id"`
	Endpoint        string      `json:"endpoint"`
	LastPlaidUpdate *time.Time  `json:"plaid_last_successful_update"`
	Data            any         `json:"records"`
	Total           *int64      `json:"plaid_total,omitempty"`
	NextOffset      *int32      `json:"next_offset,omitempty"`
}

type liveBankTransaction struct {
	sourceTransaction
	OffbookIDs []int64 `json:"offbook_transaction_ids"`
}

type liveInvestmentTransaction struct {
	sourceInvestmentTransaction
	OffbookIDs []int64 `json:"offbook_transaction_ids"`
}

type liveInvestmentPage struct {
	Rows       []liveInvestmentTransaction `json:"investment_transactions"`
	Securities []sourceSecurity            `json:"securities"`
	Total      int64                       `json:"total_investment_transactions"`
}

type sourceClient interface {
	readItem(context.Context, string) (sourceItem, error)
	readHoldings(context.Context, string, string) (sourceHoldingBatch, error)
	readBankPage(context.Context, string, string, sourceWindow) (sourceBankPage, error)
	readInvestmentPage(context.Context, string, string, sourceWindow) (sourceInvestmentPage, error)
}

// ReadLive makes a read for one live connection on behalf of its
// owner. It deliberately bypasses all discovery, refresh and sync services.
func (s *Service) ReadLive(ctx context.Context, userID int64, in LiveQuery) (LiveResult, error) {
	ctx = logging.WithPrivateLogs(ctx)
	var out LiveResult
	client, ok := s.client.(sourceClient)
	if !ok || !s.Configured() || s.acctRepo == nil || s.db == nil {
		return out, ErrSourceUnavailable
	}
	account, err := s.acctRepo.GetByID(ctx, userID, in.AccountID)
	if errors.Is(err, repository.ErrNotFound) {
		return out, ErrSourceUnavailable
	}
	if err != nil {
		return out, err
	}
	if !account.IsActive || account.PlaidItemID == nil || account.PlaidAccountID == nil {
		return out, ErrSourceUnavailable
	}
	item, err := s.itemRepo.GetByPlaidItemID(ctx, userID, *account.PlaidItemID)
	if errors.Is(err, repository.ErrNotFound) {
		return out, ErrSourceUnavailable
	}
	if err != nil {
		return out, err
	}
	if item.Status != "active" || item.LastSyncStatus == "reauth_required" {
		return out, ErrSourceUnavailable
	}
	if item.LastSyncStatus == "syncing" {
		return out, ErrSourceBusy
	}
	switch in.View {
	case "bank_transactions":
		if !supportsBankTransactions(account.AccountType) {
			return out, ErrSourceProduct
		}
	case "investment_transactions":
		if !model.IsPortfolioAccountType(account.AccountType) || !item.InvestmentTransactionsEnabled {
			return out, ErrSourceProduct
		}
		verified, err := s.usesInvestments(ctx, userID, item.ID)
		if err != nil {
			return out, err
		}
		if !verified {
			return out, ErrSourceProduct
		}
	case "holdings":
		if !model.IsPortfolioAccountType(account.AccountType) {
			return out, ErrSourceProduct
		}
	default:
		return out, ErrSourceProduct
	}

	var window sourceWindow
	bindings := liveBindings{db: s.db.WithContext(ctx), userID: userID, itemID: item.ID, accountID: account.ID, externalAccount: *account.PlaidAccountID}
	if in.View != "holdings" {
		if in.From == nil || in.To == nil {
			if in.TransactionID == "" || in.From != nil || in.To != nil {
				return out, ErrSourceDates
			}
			product := "bank"
			if in.View == "investment_transactions" {
				product = "investment"
			}
			day, err := bindings.date(product, in.TransactionID)
			if err != nil {
				return out, err
			}
			in.From, in.To = &day, &day
		}
		window = sourceWindow{from: *in.From, to: *in.To, limit: in.Limit, offset: in.Offset}
	}
	token, err := s.box.Decrypt(item.AccessTokenEnc)
	if err != nil {
		return out, ErrSourceUnavailable
	}
	defer zeroBytes(token)
	product := "investments"
	if in.View == "bank_transactions" {
		product = "transactions"
	}
	provider, err := checkedSourceItem(ctx, client, string(token), item.PlaidItemID, product)
	if err != nil {
		return out, err
	}
	out.AccountID = account.ID
	if account.AccountType == "credit_card" {
		out.CardAccess = &cardAccess{Billed: slices.Contains(provider.Item.Billed, "liabilities")}
		if provider.Item.Consented != nil {
			consented := slices.Contains(provider.Item.Consented, "liabilities")
			out.CardAccess.Consented = &consented
		}
	}
	if provider.Status.Investments != nil {
		out.LastPlaidUpdate = provider.Status.Investments.LastSuccessfulUpdate
	}
	switch in.View {
	case "holdings":
		out.Endpoint = "/investments/holdings/get"
		batch, err := client.readHoldings(ctx, string(token), bindings.externalAccount)
		if err != nil {
			return out, err
		}
		batch.Accounts = slices.DeleteFunc(batch.Accounts, func(a sourceAccount) bool { return a.ID != bindings.externalAccount })
		if len(batch.Accounts) != 1 {
			return out, ErrSourceMissingAccount
		}
		batch.Holdings = slices.DeleteFunc(batch.Holdings, func(h sourceHolding) bool { return h.AccountID != bindings.externalAccount })
		securities := make(map[string]bool, len(batch.Holdings))
		for _, h := range batch.Holdings {
			securities[h.SecurityID] = true
		}
		batch.Securities = slices.DeleteFunc(batch.Securities, func(security sourceSecurity) bool { return !securities[security.ID] })
		out.Data = batch
	case "bank_transactions":
		out.Endpoint = "/transactions/get"
		out.LastPlaidUpdate = nil
		if provider.Status.Transactions != nil {
			out.LastPlaidUpdate = provider.Status.Transactions.LastSuccessfulUpdate
		}
		page, err := client.readBankPage(ctx, string(token), bindings.externalAccount, window)
		if err != nil {
			return out, err
		}
		out.Total, out.NextOffset = sourcePageProgress(page.Total, window.offset, len(page.Rows))
		rows := make([]liveBankTransaction, 0, len(page.Rows))
		for _, row := range page.Rows {
			if row.AccountID != bindings.externalAccount || in.TransactionID != "" && row.ID != in.TransactionID {
				continue
			}
			ids, err := bindings.ledgerIDs(row.ID, false)
			if err != nil {
				return out, err
			}
			rows = append(rows, liveBankTransaction{sourceTransaction: row, OffbookIDs: ids})
		}
		out.Data = rows
	case "investment_transactions":
		out.Endpoint = "/investments/transactions/get"
		page, err := client.readInvestmentPage(ctx, string(token), bindings.externalAccount, window)
		if err != nil {
			return out, err
		}
		out.Total, out.NextOffset = sourcePageProgress(page.Total, window.offset, len(page.Rows))
		kept := make([]liveInvestmentTransaction, 0, len(page.Rows))
		securities := make(map[string]bool)
		for _, row := range page.Rows {
			if row.AccountID != bindings.externalAccount || in.TransactionID != "" && row.ID != in.TransactionID {
				continue
			}
			id := row.ID
			if row.CancelTransactionID != nil {
				id = *row.CancelTransactionID
			}
			ids, err := bindings.ledgerIDs(id, true)
			if err != nil {
				return out, err
			}
			kept = append(kept, liveInvestmentTransaction{sourceInvestmentTransaction: row, OffbookIDs: ids})
			if row.SecurityID != nil {
				securities[*row.SecurityID] = true
			}
		}
		keptSecurities := slices.DeleteFunc(page.Securities, func(security sourceSecurity) bool { return !securities[security.ID] })
		out.Data = liveInvestmentPage{Rows: kept, Securities: keptSecurities, Total: page.Total}
	}
	return out, nil
}

func (s *Service) usesInvestments(ctx context.Context, userID, itemID int64) (bool, error) {
	// An original captured by the normal investment transaction sync also
	// confirms a prior successful request on the same Item.
	db := s.db.WithContext(ctx)
	query := db.Model(&plaidsource.Row{}).Select("1").
		Where("user_id = ? AND plaid_item_id = ? AND product = ?", userID, itemID, "investment")
	var found bool
	err := db.Raw("SELECT EXISTS (?)", query).Scan(&found).Error
	return found, err
}

func sourcePageProgress(total int64, offset int32, seen int) (*int64, *int32) {
	next := int64(offset) + int64(seen)
	if seen == 0 || next >= total || next > 2_147_483_647 {
		return &total, nil
	}
	value := int32(next)
	return &total, &value
}

func checkedSourceItem(ctx context.Context, client sourceClient, token, itemID, product string) (sourceItem, error) {
	provider, err := client.readItem(ctx, token)
	if err != nil {
		return sourceItem{}, err
	}
	if provider.Item.ID != itemID || !slices.Contains(provider.Item.Billed, product) ||
		(provider.Item.Consented != nil && !slices.Contains(provider.Item.Consented, product)) {
		return sourceItem{}, ErrSourceProduct
	}
	return provider, nil
}
