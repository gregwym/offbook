package mcptools

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/mcpscope"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

type accountFilter struct {
	mcpserver.Page
	Type        string `json:"account_type,omitempty"`
	Institution string `json:"institution_slug,omitempty"`
	Active      *bool  `json:"is_active,omitempty" jsonschema:"false lists the hidden accounts instead, without amounts."`
}

type positionFilter struct {
	mcpserver.Page
	AccountID mcpserver.ID `json:"account_id,omitempty"`
}

// position adds today's value to a holding.
type position struct {
	model.Position
	Symbol                 string           `json:"symbol"`
	Kind                   string           `json:"kind"`
	Value                  *decimal.Decimal `json:"value"`
	Currency               string           `json:"value_currency"`
	BalanceUnconfirmed     bool             `json:"balance_unconfirmed"`
	VestedQuantity         *decimal.Decimal `json:"vested_quantity,omitempty"`
	UnvestedQuantity       *decimal.Decimal `json:"unvested_quantity,omitempty"`
	UnknownVestingQuantity *decimal.Decimal `json:"unknown_vesting_quantity,omitempty"`
	VestingState           string           `json:"vesting_state,omitempty"`
	VestingReason          string           `json:"vesting_reason,omitempty"`
}

type priceFilter struct {
	mcpserver.Page
	days
	AssetID mcpserver.ID `json:"asset_id"`
	QuoteID mcpserver.ID `json:"quote_asset_id,omitempty" jsonschema:"The currency of the price. Your primary currency when left out."`
}

type transactionFilter struct {
	mcpserver.Page
	days
	AccountID      mcpserver.ID   `json:"account_id,omitempty"`
	AssetID        mcpserver.ID   `json:"asset_id,omitempty" jsonschema:"Needs account_id."`
	CategoryID     mcpserver.ID   `json:"category_id,omitempty"`
	Uncategorized  bool           `json:"uncategorized,omitempty"`
	Method         string         `json:"categorization_method,omitempty" jsonschema:"How it got its category: manual, rule, history (an earlier choice for the merchant), plaid_default (the bank), ai or guess."`
	Unsettled      bool           `json:"unsettled,omitempty" jsonschema:"Only entries whose category is missing or a guess, the ones Organize asks about."`
	Search         string         `json:"search,omitempty" jsonschema:"Part of the description or merchant name."`
	Tag            string         `json:"tag,omitempty"`
	GroupTrades    bool           `json:"group_trades,omitempty" jsonschema:"Count both sides of a trade as one row of the page."`
	Spending       bool           `json:"spending,omitempty" jsonschema:"Only what spending reports count, with spend_total for all matches."`
	Merchant       string         `json:"merchant,omitempty" jsonschema:"Exact merchant label. Needs spending."`
	SubcategoryIDs []mcpserver.ID `json:"subcategory_ids,omitempty" jsonschema:"Also match these with category_id. Needs spending."`
	Currency       string         `json:"currency,omitempty" jsonschema:"Fiat currency of spend_total, such as USD or CAD. Your primary currency when left out or unknown. Only with spending."`
}

type reconciliationFilter struct {
	mcpserver.Page
	days
	AccountID mcpserver.ID `json:"account_id"`
	AssetID   mcpserver.ID `json:"asset_id,omitempty"`
}

func (src Sources) ledgerViews() []View {
	return []View{
		view("accounts", "Your accounts with balances, bank sync status and the last balance report. On a card, open_difference is what the bank reports less the ledger; it waits for this period's statement and is not an error.", "accounts",
			func(ctx context.Context, userID int64, in accountFilter) (Result, error) {
				f := repository.AccountFilter{
					AccountType: in.Type, InstitutionSlug: in.Institution, Limit: in.Size(), Offset: in.Skip(),
				}
				if in.Active != nil && !*in.Active {
					rows, total, err := src.Accounts.ListHidden(ctx, userID, f)
					return Result{Data: rows, Total: &total}, err
				}
				rows, total, err := src.Accounts.ListResponse(ctx, userID, f)
				return Result{Data: rows, Total: &total}, err
			}),
		view("account", "One account, with its holdings.", "accounts", func(ctx context.Context, userID int64, in accountID) (Result, error) {
			return one(src.Accounts.GetResponse(ctx, userID, int64(in.AccountID)))
		}),
		view("balance_at", "What an account held and was worth at the end of a past day, worked out from the ledger and saved prices. A null balance means there is no history that far back.", "accounts",
			src.balanceAt),
		view("loan", "One loan account: its effective terms, term history, payment breakdowns, remaining principal, past balance curve and projected payoff, remaining interest and schedule. Nothing here is saved except the term and payment rows.", "accounts",
			func(ctx context.Context, userID int64, in accountID) (Result, error) {
				if src.Loans == nil {
					return Result{}, errors.New("loans are not available")
				}
				out, err := src.Loans.View(ctx, userID, int64(in.AccountID))
				return Result{Data: out}, err
			}),
		view("positions", "Your holdings with quantity, cost basis and today's value in your primary currency.", "investments", src.positions),
		view("prices", "Saved prices of one asset.", "investments", src.prices),
		view("transactions", "Ledger entries, newest first: bank entries, trades, openings and adjustments, with splits, tags, notes and links to their source.", "transactions",
			src.transactions),
		view("transaction", "One ledger entry.", "transactions", func(ctx context.Context, userID int64, in struct {
			ID mcpserver.ID `json:"transaction_id"`
		}) (Result, error) {
			id := int64(in.ID)
			rows, _, err := src.Transactions.List(ctx, userID, repository.TransactionFilter{
				TransactionID: &id, Limit: 1, OnlyCash: !allows(ctx, mcpscope.Investments),
			})
			if err != nil {
				return Result{}, err
			}
			if len(rows) == 0 {
				return Result{}, repository.ErrNotFound
			}
			wrapped, err := src.withAccountNames(ctx, userID, rows)
			if err != nil {
				return Result{}, err
			}
			return one(wrapped[0], nil)
		}),
		view("tags", "Your tags and how many entries use each.", "transactions", func(ctx context.Context, userID int64, _ none) (Result, error) {
			if allows(ctx, mcpscope.Investments) {
				return one(src.Transactions.ListTags(ctx, userID))
			}
			return one(src.Transactions.ListTagsCash(ctx, userID))
		}),
		view("reconciliation", "Every balance report for an account next to what the ledger said at that time, and the adjustments that explain the difference. open_difference on a card waits for this period's statement.", "source_records",
			src.reconciliation),
	}
}

func (src Sources) positions(ctx context.Context, userID int64, in positionFilter) (Result, error) {
	held, err := src.Positions.ListIn(ctx, repository.ShownAccounts(userID))
	if err != nil {
		return Result{}, err
	}
	if in.AccountID != 0 {
		held = slices.DeleteFunc(held, func(p model.Position) bool { return p.AccountID != int64(in.AccountID) })
	}
	user, err := src.Users.GetByID(ctx, userID)
	if err != nil {
		return Result{}, err
	}
	assets, err := src.Assets.List(ctx)
	if err != nil {
		return Result{}, err
	}
	byID := make(map[int64]model.Asset, len(assets))
	for _, a := range assets {
		byID[a.ID] = a
	}
	now := time.Now().UTC()
	assetIDs := make([]int64, 0, len(held))
	costPositions := make([]model.Position, 0, len(held))
	for _, p := range held {
		assetIDs = append(assetIDs, p.AssetID)
		if byID[p.AssetID].Kind != model.AssetKindFiat && p.AssetID != user.PrimaryCurrencyAssetID {
			costPositions = append(costPositions, p)
		}
	}
	val, err := service.PreloadValuation(ctx, src.DB, src.Valuation, assetIDs, []int64{user.PrimaryCurrencyAssetID}, now, now)
	if err != nil {
		return Result{}, err
	}
	_, values, err := val.ValuePositionsWithDetails(ctx, held, now, user.PrimaryCurrencyAssetID)
	if err != nil {
		return Result{}, err
	}
	var costBatch *service.PositionCostBatch
	if len(costPositions) > 0 {
		if costBatch, err = service.NewPositionCostBatch(ctx, src.DB, userID, costPositions, user.PrimaryCurrencyAssetID); err != nil {
			return Result{}, err
		}
	}
	rows := make([]position, 0, len(held))
	for i, p := range held {
		row := position{Position: p, Symbol: byID[p.AssetID].Symbol, Kind: byID[p.AssetID].Kind,
			Currency: byID[user.PrimaryCurrencyAssetID].Symbol, BalanceUnconfirmed: p.BalanceUnconfirmed}
		if p.VestingTracked {
			row.VestingState, row.VestingReason = p.VestingState, p.VestingReason
			if p.VestingState == model.VestingComplete {
				vested, unvested, unknown := p.VestedQuantity, p.UnvestedQuantity, p.UnknownVestingQuantity
				row.VestedQuantity, row.UnvestedQuantity, row.UnknownVestingQuantity = &vested, &unvested, &unknown
			} else {
				if p.VestedQuantity.IsPositive() {
					vested := p.VestedQuantity
					row.VestedQuantity = &vested
				}
				if p.UnvestedQuantity.IsPositive() {
					unvested := p.UnvestedQuantity
					row.UnvestedQuantity = &unvested
				}
				if p.UnknownVestingQuantity.IsPositive() {
					unknown := p.UnknownVestingQuantity
					row.UnknownVestingQuantity = &unknown
				}
			}
		}
		if values[i] != nil {
			row.Value = &values[i].Value
		}
		if byID[p.AssetID].Kind != model.AssetKindFiat && p.AssetID != user.PrimaryCurrencyAssetID {
			row.CostBasis, err = costBatch.Cost(ctx, p)
			if err != nil {
				return Result{}, err
			}
		}
		rows = append(rows, row)
	}
	return page(rows, in.Page, nil)
}

func (src Sources) prices(ctx context.Context, userID int64, in priceFilter) (Result, error) {
	from, until, err := in.period()
	if err != nil {
		return Result{}, err
	}
	quote := int64(in.QuoteID)
	if quote == 0 {
		user, err := src.Users.GetByID(ctx, userID)
		if err != nil {
			return Result{}, err
		}
		quote = user.PrimaryCurrencyAssetID
	}
	rows, err := src.PriceHistory.ListHistory(ctx, int64(in.AssetID), quote, from, until)
	return page(rows, in.Page, err)
}

func (src Sources) transactions(ctx context.Context, userID int64, in transactionFilter) (Result, error) {
	from, to, err := in.bounds()
	switch {
	case err != nil:
		return Result{}, err
	case in.AssetID != 0 && in.AccountID == 0:
		return Result{}, service.NewInputError("asset_id needs account_id")
	case in.Uncategorized && in.CategoryID != 0:
		return Result{}, service.NewInputError("choose category_id or uncategorized")
	case !in.Spending && (in.Merchant != "" || len(in.SubcategoryIDs) > 0):
		return Result{}, service.NewInputError("merchant and subcategory_ids need spending")
	case in.Method != "" && !slices.Contains([]string{"manual", "rule", "history", "plaid_default", "ai", "guess"}, in.Method):
		return Result{}, service.NewInputError("categorization_method must be manual, rule, history, plaid_default, ai or guess")
	}
	f := repository.TransactionFilter{
		AccountID: optional(in.AccountID), AssetID: optional(in.AssetID), CategoryID: optional(in.CategoryID),
		UncategorizedOnly: in.Uncategorized, CategorizationMethod: in.Method, Unsettled: in.Unsettled,
		From: from, To: to, Search: in.Search, Tag: in.Tag, Spending: in.Spending, Merchant: in.Merchant,
		GroupTrades: in.GroupTrades && in.AssetID == 0 && !in.Spending, Limit: in.Size(), Offset: in.Skip(),
	}
	if in.Spending {
		f.Currency = in.Currency
	}
	for _, id := range in.SubcategoryIDs {
		f.SubcategoryIDs = append(f.SubcategoryIDs, int64(id))
	}
	f.OnlyCash = !allows(ctx, mcpscope.Investments)
	rows, total, err := src.Transactions.List(ctx, userID, f)
	if err != nil {
		return Result{Total: &total}, err
	}
	wrapped, err := src.withAccountNames(ctx, userID, rows)
	out := Result{Data: wrapped, Total: &total}
	if err != nil || !in.Spending {
		return out, err
	}
	spent, err := src.Transactions.SpendTotal(ctx, userID, f)
	if err != nil {
		return out, err
	}
	out.SpendTotal = new(spent.Amount.String())
	out.SpendCurrency = new(spent.Currency)
	out.SpendComplete = new(spent.Complete)
	return out, nil
}

func (src Sources) reconciliation(ctx context.Context, userID int64, in reconciliationFilter) (Result, error) {
	from, to, err := in.bounds()
	if err != nil {
		return Result{}, err
	}
	report, err := src.Reconcile.Report(ctx, userID, int64(in.AccountID))
	if err != nil {
		return Result{}, err
	}
	report.Checkpoints = slices.DeleteFunc(report.Checkpoints, func(c service.ReconciliationCheckpoint) bool {
		return in.AssetID != 0 && c.AssetID != int64(in.AssetID) ||
			from != nil && c.AsOf.Before(*from) || to != nil && !c.AsOf.Before(to.AddDate(0, 0, 1))
	})
	rows, err := page(report.Checkpoints, in.Page, nil)
	report.Checkpoints = rows.Data.([]service.ReconciliationCheckpoint)
	return Result{Data: report, Total: rows.Total}, err
}

type heldThen struct {
	AssetID                int64            `json:"asset_id"`
	Quantity               decimal.Decimal  `json:"quantity"`
	VestedQuantity         *decimal.Decimal `json:"vested_quantity,omitempty"`
	UnvestedQuantity       *decimal.Decimal `json:"unvested_quantity,omitempty"`
	UnknownVestingQuantity *decimal.Decimal `json:"unknown_vesting_quantity,omitempty"`
	VestingState           string           `json:"vesting_state,omitempty"`
	VestingReason          string           `json:"vesting_reason,omitempty"`
	Value                  *decimal.Decimal `json:"value"`
}

type balanceThen struct {
	AccountID      int64            `json:"account_id"`
	Currency       string           `json:"currency"`
	Balance        *decimal.Decimal `json:"balance"`
	PricesComplete bool             `json:"prices_complete"`
	Positions      []heldThen       `json:"positions"`
}

func (src Sources) balanceAt(ctx context.Context, userID int64, in struct {
	accountID
	On mcpserver.Day `json:"on" jsonschema:"A past day."`
}) (Result, error) {
	end := in.On.AddDate(0, 0, 1)
	if end.After(time.Now().UTC()) {
		return Result{}, service.NewInputError("choose a past day; the account view has the balance now")
	}
	account, err := src.Accounts.Get(ctx, userID, int64(in.AccountID))
	if err != nil {
		return Result{}, err
	}
	asOf := end.Add(-time.Microsecond)
	held, err := src.Reports.HoldingsAt(ctx, repository.Accounts(account.ID), asOf)
	if err != nil {
		return Result{}, err
	}
	out := balanceThen{AccountID: account.ID, Currency: account.Currency, Positions: []heldThen{}}
	if len(held) == 0 {
		// Nothing held is a zero balance only when the ledger reaches back that far.
		_, n, err := src.Transactions.List(ctx, userID, repository.TransactionFilter{AccountID: &account.ID, To: &in.On.Time, Limit: 1})
		if err == nil && n > 0 {
			out.Balance, out.PricesComplete = new(decimal.Zero), true
		}
		return one(out, err)
	}
	assetIDs := make([]int64, 0, len(held))
	for _, h := range held {
		assetIDs = append(assetIDs, h.AssetID)
	}
	val, err := service.PreloadValuation(ctx, src.DB, src.Valuation, assetIDs, []int64{account.PrimaryQuoteAssetID}, asOf, asOf)
	if err != nil {
		return Result{}, err
	}
	total := decimal.Zero
	out.PricesComplete = true
	for _, h := range held {
		row := heldThen{AssetID: h.AssetID, Quantity: h.Quantity}
		if h.VestingTracked {
			row.VestingState, row.VestingReason = h.VestingState, h.VestingReason
			if h.VestingState == model.VestingComplete {
				vested, unvested, unknown := h.CountedQuantity, h.UnvestedQuantity, h.UnknownVestingQuantity
				row.VestedQuantity, row.UnvestedQuantity, row.UnknownVestingQuantity = &vested, &unvested, &unknown
			} else {
				if h.CountedQuantity.IsPositive() {
					vested := h.CountedQuantity
					row.VestedQuantity = &vested
				}
				if h.UnvestedQuantity.IsPositive() {
					unvested := h.UnvestedQuantity
					row.UnvestedQuantity = &unvested
				}
				if h.UnknownVestingQuantity.IsPositive() {
					unknown := h.UnknownVestingQuantity
					row.UnknownVestingQuantity = &unknown
				}
			}
		}
		v, err := val.Value(ctx, model.Position{AssetID: h.AssetID, Quantity: h.CountedQuantityValue()}, asOf, account.PrimaryQuoteAssetID)
		switch {
		case err == nil:
			row.Value = &v.Value
			total = total.Add(v.Value)
		case errors.Is(err, valuation.ErrNoPrice):
			out.PricesComplete = false
		default:
			return Result{}, err
		}
		if h.VestingPartial() {
			out.PricesComplete = false
		}
		out.Positions = append(out.Positions, row)
	}
	out.Balance = &total
	if !allows(ctx, mcpscope.Investments) {
		out.Positions = []heldThen{}
	}
	return one(out, nil)
}

// transactionRow is one entry as the assistant reads it: the account name keeps
// an entry readable even when Accounts is not granted. No balance is attached.
type transactionRow struct {
	model.Transaction
	AccountName string `json:"account_name,omitempty"`
}

func (src Sources) withAccountNames(ctx context.Context, userID int64, rows []model.Transaction) ([]transactionRow, error) {
	out := make([]transactionRow, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.AccountID)
	}
	var accounts []struct {
		ID   int64
		Name string
	}
	if err := src.DB.WithContext(ctx).Unscoped().Model(&model.Account{}).
		Select("id, name").Where("user_id = ? AND id IN ?", userID, ids).Scan(&accounts).Error; err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(accounts))
	for _, a := range accounts {
		names[a.ID] = a.Name
	}
	for _, r := range rows {
		out = append(out, transactionRow{Transaction: r, AccountName: names[r.AccountID]})
	}
	return out, nil
}

// investmentTransactionIDs returns which of ids belong to investment accounts
// or non-cash assets, the rows a Transactions-only key must not see.
func (src Sources) investmentTransactionIDs(ctx context.Context, userID int64, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	var found []int64
	err := src.DB.WithContext(ctx).Raw(`
		SELECT t.id FROM transactions t
		JOIN accounts a ON a.id = t.account_id AND a.user_id = t.user_id
		JOIN assets s ON s.id = t.asset_id
		WHERE t.user_id = ? AND t.id IN ? AND (a.account_type IN ('investment', 'crypto') OR s.kind <> 'fiat')`,
		userID, ids).Scan(&found).Error
	if err != nil {
		return nil, err
	}
	for _, id := range found {
		out[id] = true
	}
	return out, nil
}
