package plaid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/plaid/plaid-go/v40/plaid"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// FetchInvestmentTransactions pulls /investments/transactions/get for
// the date window and paginates until the response totals are
// exhausted. Plaid limits one response to 500 rows; we use 250 to stay
// well under and tolerate occasional slow pages. The transactions and
// securities slices come back flattened across all pages.
func (c *SDKClient) FetchInvestmentTransactions(ctx context.Context, accessToken string, accountIDs []string, from, to time.Time) (InvestmentTransactionsResult, error) {
	const pageSize = int32(250)
	startDate := from.UTC().Format("2006-01-02")
	endDate := to.UTC().Format("2006-01-02")

	var out InvestmentTransactionsResult
	seenSecurities := map[string]struct{}{}
	rawSecurities := map[string]json.RawMessage{}
	var offset, total int32
	for {
		req := plaid.NewInvestmentsTransactionsGetRequest(accessToken, startDate, endDate)
		opts := plaid.NewInvestmentsTransactionsGetRequestOptions()
		opts.SetCount(pageSize)
		opts.SetOffset(offset)
		opts.SetAccountIds(accountIDs)
		req.SetOptions(*opts)

		resp, httpResponse, err := c.api.PlaidApi.InvestmentsTransactionsGet(ctx).
			InvestmentsTransactionsGetRequest(*req).Execute()
		if err != nil {
			return InvestmentTransactionsResult{}, fmt.Errorf("plaid: investments/transactions/get: %w", err)
		}
		if offset == 0 {
			total = resp.GetTotalInvestmentTransactions()
		}
		page := resp.GetInvestmentTransactions()
		if total < 0 || resp.GetTotalInvestmentTransactions() != total ||
			int32(len(page)) != min(pageSize, total-offset) {
			return InvestmentTransactionsResult{}, errors.New("plaid: investment history changed during pagination")
		}
		// This SDK version decodes null money and quantities as zero. Check
		// the source fields to distinguish missing values and keep decimal precision.
		var raw struct {
			Rows       []json.RawMessage `json:"investment_transactions"`
			Securities []json.RawMessage `json:"securities"`
		}
		err = json.NewDecoder(httpResponse.Body).Decode(&raw)
		_ = httpResponse.Body.Close()
		if err != nil || len(raw.Rows) != len(page) || len(raw.Securities) != len(resp.GetSecurities()) {
			return InvestmentTransactionsResult{}, errors.New("plaid: invalid investment source rows")
		}
		received := time.Now().UTC()
		for i, it := range page {
			row := convertPlaidInvestmentTransaction(it)
			if err := readInvestmentAmounts(raw.Rows[i], &row); err != nil {
				return InvestmentTransactionsResult{}, errors.New("plaid: invalid investment amounts")
			}
			row.source = newSourceCapture("investment", "investment", row.PlaidAccountID, row.PlaidTransactionID, row.Date, resp.GetRequestId(), received, raw.Rows[i])
			out.Transactions = append(out.Transactions, row)
		}
		for i, s := range resp.GetSecurities() {
			id := s.GetSecurityId()
			if _, dup := seenSecurities[id]; dup {
				continue
			}
			seenSecurities[id] = struct{}{}
			rawSecurities[id] = raw.Securities[i]
			out.Securities = append(out.Securities, convertPlaidSecurity(s))
		}

		offset += int32(len(page))
		if offset >= total {
			break
		}
	}
	for _, row := range out.Transactions {
		if row.PlaidSecurityID != nil {
			row.source.security = rawSecurities[*row.PlaidSecurityID]
		}
	}
	return out, nil
}

func readInvestmentAmounts(raw json.RawMessage, row *PlaidInvestmentTransaction) error {
	var known struct {
		Amount   *decimal.Decimal `json:"amount"`
		Quantity *decimal.Decimal `json:"quantity"`
		Fees     *decimal.Decimal `json:"fees"`
	}
	if err := json.Unmarshal(raw, &known); err != nil {
		return err
	}
	row.MissingAmount = known.Amount == nil
	row.MissingQuantity = known.Quantity == nil
	row.MissingFees = known.Fees == nil
	if known.Fees != nil {
		row.Fees = *known.Fees
	}
	if known.Amount != nil {
		row.Amount = *known.Amount
	}
	if known.Quantity != nil {
		row.Quantity = *known.Quantity
	}
	return nil
}

// FetchHoldings wraps /investments/holdings/get. One call returns the
// full snapshot — no pagination.
func (c *SDKClient) FetchHoldings(ctx context.Context, accessToken string) (HoldingsResult, error) {
	req := plaid.NewInvestmentsHoldingsGetRequest(accessToken)
	resp, httpResponse, err := c.api.PlaidApi.InvestmentsHoldingsGet(ctx).
		InvestmentsHoldingsGetRequest(*req).Execute()
	if err != nil {
		return HoldingsResult{}, fmt.Errorf("plaid: investments/holdings/get: %w", err)
	}
	holdings := resp.GetHoldings()
	// Preserve null quantities and the exact reported total. The SDK uses
	// floating point for the total, which can hide a sub-cent mismatch.
	var amounts struct {
		Accounts []struct {
			Subtype  string `json:"subtype"`
			Balances struct {
				Current decimal.NullDecimal `json:"current"`
			} `json:"balances"`
		} `json:"accounts"`
		Holdings []struct {
			Quantity       *decimal.Decimal `json:"quantity"`
			Value          *decimal.Decimal `json:"institution_value"`
			Price          decimal.Decimal  `json:"institution_price"`
			Date           string           `json:"institution_price_as_of"`
			Cost           *decimal.Decimal `json:"cost_basis"`
			VestedQuantity *decimal.Decimal `json:"vested_quantity"`
			VestedValue    *decimal.Decimal `json:"vested_value"`
		} `json:"holdings"`
	}
	err = json.NewDecoder(httpResponse.Body).Decode(&amounts)
	_ = httpResponse.Body.Close()
	if err != nil || len(amounts.Holdings) != len(holdings) || len(amounts.Accounts) != len(resp.GetAccounts()) {
		return HoldingsResult{}, errors.New("plaid: invalid investment holding amounts")
	}
	out := HoldingsResult{
		Holdings:          make([]PlaidHolding, 0, len(holdings)),
		Securities:        make([]PlaidSecurity, 0, len(resp.GetSecurities())),
		StockPlanAccounts: map[string]bool{},
	}
	for i, account := range resp.GetAccounts() {
		subtype := strings.TrimSpace(amounts.Accounts[i].Subtype)
		if subtype == "" {
			subtype = strings.TrimSpace(string(account.GetSubtype()))
		}
		if strings.EqualFold(subtype, "stock plan") {
			out.StockPlanAccounts[account.GetAccountId()] = true
		}
	}
	for i, h := range holdings {
		costBasis := decimal.Zero
		if cb := amounts.Holdings[i].Cost; cb != nil {
			costBasis = *cb
		}
		currency := ""
		if iso, ok := h.GetIsoCurrencyCodeOk(); ok && iso != nil && *iso != "" {
			currency = *iso
		}
		details, err := json.Marshal(h)
		if err != nil {
			return HoldingsResult{}, err
		}
		known := amounts.Holdings[i]
		holding := PlaidHolding{
			PlaidAccountID:   h.GetAccountId(),
			PlaidSecurityID:  h.GetSecurityId(),
			InstitutionPrice: known.Price,
			PriceDate:        known.Date,
			MissingCost:      known.Cost == nil,
			details:          string(details),
			CostBasis:        costBasis,
			IsoCurrencyCode:  currency,
			VestedQuantity:   known.VestedQuantity,
			VestedValue:      known.VestedValue,
			StockPlanAccount: out.StockPlanAccounts[h.GetAccountId()],
			MissingQuantity:  known.Quantity == nil,
			MissingValue:     known.Value == nil,
		}
		if known.Quantity != nil {
			holding.Quantity = *known.Quantity
		}
		if known.Value != nil {
			holding.InstitutionValue = *known.Value
		}
		out.Holdings = append(out.Holdings, holding)
	}
	for _, s := range resp.GetSecurities() {
		out.Securities = append(out.Securities, convertPlaidSecurity(s))
	}
	out.PortfolioBalances = make(map[string]ReportedBalances)
	for i, account := range resp.GetAccounts() {
		kind := MapAccountType(string(account.GetType()), string(account.GetSubtype()))
		if model.IsPortfolioAccountType(kind) {
			id := account.GetAccountId()
			if _, duplicate := out.PortfolioBalances[id]; duplicate {
				return HoldingsResult{}, errors.New("plaid: duplicate investment account in holdings response")
			}
			balance := readBalances(account.GetBalances())
			balance.Current = amounts.Accounts[i].Balances.Current
			out.PortfolioBalances[id] = balance
		}
	}
	return out, nil
}

func convertPlaidInvestmentTransaction(it plaid.InvestmentTransaction) PlaidInvestmentTransaction {
	out := PlaidInvestmentTransaction{
		PlaidTransactionID: it.GetInvestmentTransactionId(),
		PlaidAccountID:     it.GetAccountId(),
		Date:               it.GetDate(),
		Name:               it.GetName(),
		Price:              decimal.NewFromFloat(it.GetPrice()),
		Type:               string(it.GetType()),
		Subtype:            string(it.GetSubtype()),
	}
	if sid, ok := it.GetSecurityIdOk(); ok && sid != nil && *sid != "" {
		v := *sid
		out.PlaidSecurityID = &v
	}
	if c, ok := it.GetCancelTransactionIdOk(); ok && c != nil && *c != "" {
		v := *c
		out.CancelTransactionID = &v
	}
	if iso, ok := it.GetIsoCurrencyCodeOk(); ok && iso != nil {
		out.IsoCurrencyCode = *iso
	}
	return out
}

func convertPlaidSecurity(s plaid.Security) PlaidSecurity {
	out := PlaidSecurity{
		PlaidSecurityID: s.GetSecurityId(),
		ISIN:            s.GetIsin(), CUSIP: s.GetCusip(),
	}
	if v, ok := s.GetTickerSymbolOk(); ok && v != nil {
		out.TickerSymbol = *v
	}
	if v, ok := s.GetNameOk(); ok && v != nil {
		out.Name = *v
	}
	if v, ok := s.GetTypeOk(); ok && v != nil {
		out.Type = *v
	}
	if v, ok := s.GetIsoCurrencyCodeOk(); ok && v != nil {
		out.IsoCurrencyCode = *v
	}
	if out.IsoCurrencyCode == "" {
		out.IsoCurrencyCode = "USD"
	}
	if v, ok := s.GetIsCashEquivalentOk(); ok && v != nil {
		out.IsCashEquivalent = *v
	}
	if v, ok := s.GetClosePriceOk(); ok && v != nil {
		out.ClosePrice = decimal.NewFromFloat(*v)
	}
	return out
}
