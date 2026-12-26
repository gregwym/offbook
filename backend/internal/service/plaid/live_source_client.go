package plaid

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/plaid/plaid-go/v40/plaid"
)

type sourceBalances struct {
	sourceCurrency
	Available *sourceNumber `json:"available"`
	Current   *sourceNumber `json:"current"`
	Limit     *sourceNumber `json:"limit"`
}

type sourceAccount struct {
	ID       string         `json:"account_id"`
	Type     string         `json:"type,omitempty"`
	Subtype  string         `json:"subtype,omitempty"`
	Balances sourceBalances `json:"balances"`
}

type sourceHolding struct {
	sourceCurrency
	AccountID            string        `json:"account_id"`
	SecurityID           string        `json:"security_id"`
	Quantity             *sourceNumber `json:"quantity"`
	InstitutionValue     *sourceNumber `json:"institution_value"`
	InstitutionPrice     *sourceNumber `json:"institution_price"`
	InstitutionPriceAsOf *string       `json:"institution_price_as_of"`
	InstitutionPriceTime *string       `json:"institution_price_datetime"`
	CostBasis            *sourceNumber `json:"cost_basis"`
	VestedQuantity       *sourceNumber `json:"vested_quantity,omitempty"`
	VestedValue          *sourceNumber `json:"vested_value,omitempty"`
}

type sourceHoldingBatch struct {
	Accounts   []sourceAccount  `json:"accounts"`
	Holdings   []sourceHolding  `json:"holdings"`
	Securities []sourceSecurity `json:"securities"`
}

type sourceBankPage struct {
	Rows  []sourceTransaction `json:"transactions"`
	Total int64               `json:"total_transactions"`
}

type sourceInvestmentPage struct {
	Rows       []sourceInvestmentTransaction `json:"investment_transactions"`
	Securities []sourceSecurity              `json:"securities"`
	Total      int64                         `json:"total_investment_transactions"`
}

type sourceItem struct {
	Item struct {
		ID        string   `json:"item_id"`
		Billed    []string `json:"billed_products"`
		Consented []string `json:"consented_products"`
	} `json:"item"`
	Status struct {
		Transactions *struct {
			LastSuccessfulUpdate *time.Time `json:"last_successful_update"`
		} `json:"transactions"`
		Investments *struct {
			LastSuccessfulUpdate *time.Time `json:"last_successful_update"`
		} `json:"investments"`
	} `json:"status"`
}

type sourceWindow struct {
	from, to      time.Time
	limit, offset int32
}

// The generated SDK preserves the HTTP response body after it has decoded
// the response. Decode just the approved fields to retain exact decimals
// and nulls and so that an unrelated new provider field is never returned.
func readSourceBody[T any](response *http.Response, err error) (T, error) {
	var out T
	if response != nil && response.Body != nil {
		defer func() { _ = response.Body.Close() }()
	}
	if err != nil || response == nil || response.Body == nil {
		return out, errors.New("plaid source request failed")
	}
	if err := json.NewDecoder(response.Body).Decode(&out); err != nil {
		return out, errors.New("plaid returned an unreadable source response")
	}
	return out, nil
}

func (c *SDKClient) readItem(ctx context.Context, token string) (sourceItem, error) {
	req := plaid.NewItemGetRequest(token)
	_, resp, err := c.api.PlaidApi.ItemGet(ctx).ItemGetRequest(*req).Execute()
	return readSourceBody[sourceItem](resp, err)
}

func (c *SDKClient) readHoldings(ctx context.Context, token, accountID string) (sourceHoldingBatch, error) {
	req := plaid.NewInvestmentsHoldingsGetRequest(token)
	opts := plaid.NewInvestmentHoldingsGetRequestOptions()
	opts.SetAccountIds([]string{accountID})
	req.SetOptions(*opts)
	_, resp, err := c.api.PlaidApi.InvestmentsHoldingsGet(ctx).InvestmentsHoldingsGetRequest(*req).Execute()
	return readSourceBody[sourceHoldingBatch](resp, err)
}

func (c *SDKClient) readBankPage(ctx context.Context, token, accountID string, window sourceWindow) (sourceBankPage, error) {
	req := plaid.NewTransactionsGetRequest(token, window.from.Format(time.DateOnly), window.to.Format(time.DateOnly))
	opts := plaid.NewTransactionsGetRequestOptions()
	opts.SetIncludeOriginalDescription(true)
	opts.SetAccountIds([]string{accountID})
	opts.SetCount(window.limit)
	opts.SetOffset(window.offset)
	req.SetOptions(*opts)
	_, resp, err := c.api.PlaidApi.TransactionsGet(ctx).TransactionsGetRequest(*req).Execute()
	return readSourceBody[sourceBankPage](resp, err)
}

func (c *SDKClient) readInvestmentPage(ctx context.Context, token, accountID string, window sourceWindow) (sourceInvestmentPage, error) {
	req := plaid.NewInvestmentsTransactionsGetRequest(token, window.from.Format(time.DateOnly), window.to.Format(time.DateOnly))
	opts := plaid.NewInvestmentsTransactionsGetRequestOptions()
	opts.SetAccountIds([]string{accountID})
	opts.SetCount(window.limit)
	opts.SetOffset(window.offset)
	req.SetOptions(*opts)
	_, resp, err := c.api.PlaidApi.InvestmentsTransactionsGet(ctx).InvestmentsTransactionsGetRequest(*req).Execute()
	return readSourceBody[sourceInvestmentPage](resp, err)
}
