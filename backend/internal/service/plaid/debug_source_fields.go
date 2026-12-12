package plaid

import "encoding/json"

// sourceNumber keeps the JSON number's decimal digits and sign in a string,
// including when an MCP client represents native JSON numbers as float64.
type sourceNumber string

func (n *sourceNumber) UnmarshalJSON(raw []byte) error {
	var value json.Number
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*n = sourceNumber(value)
	return nil
}

type sourceCurrency struct {
	ISOCurrencyCode        *string `json:"iso_currency_code"`
	UnofficialCurrencyCode *string `json:"unofficial_currency_code"`
}

type sourceSecurity struct {
	sourceCurrency
	ID           string  `json:"security_id"`
	TickerSymbol *string `json:"ticker_symbol"`
	Type         *string `json:"type"`
}

type sourceTransaction struct {
	sourceCurrency
	ID                   string          `json:"transaction_id"`
	AccountID            string          `json:"account_id"`
	Pending              *bool           `json:"pending"`
	PendingTransactionID *string         `json:"pending_transaction_id"`
	Date                 string          `json:"date"`
	AuthorizedDate       *string         `json:"authorized_date"`
	Name                 string          `json:"name"`
	MerchantName         *string         `json:"merchant_name"`
	PaymentChannel       *string         `json:"payment_channel"`
	Category             *sourceCategory `json:"personal_finance_category"`
	Amount               *sourceNumber   `json:"amount"`
	OffbookIDs           []int64         `json:"offbook_transaction_ids"`
}

type sourceCategory struct {
	Primary  string `json:"primary"`
	Detailed string `json:"detailed"`
}

type sourceInvestmentTransaction struct {
	sourceCurrency
	ID                  string        `json:"investment_transaction_id"`
	AccountID           string        `json:"account_id"`
	SecurityID          *string       `json:"security_id"`
	CancelTransactionID *string       `json:"cancel_transaction_id"`
	Date                string        `json:"date"`
	Type                string        `json:"type"`
	Subtype             string        `json:"subtype"`
	Name                string        `json:"name"`
	Amount              *sourceNumber `json:"amount"`
	Quantity            *sourceNumber `json:"quantity"`
	Price               *sourceNumber `json:"price"`
	Fees                *sourceNumber `json:"fees"`
	OffbookIDs          []int64       `json:"offbook_transaction_ids"`
}
