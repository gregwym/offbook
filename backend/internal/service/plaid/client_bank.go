package plaid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/plaid/plaid-go/v40/plaid"
	"github.com/shopspring/decimal"
)

func (c *SDKClient) SyncTransactions(ctx context.Context, accessToken, cursor string, daysRequested int) (SyncTransactionsPage, error) {
	req := plaid.NewTransactionsSyncRequest(accessToken)
	if cursor != "" {
		req.SetCursor(cursor)
	}
	// Opt in to personal_finance_category on every row. Without this flag
	// Plaid omits PFC for new items, so MapPlaidCategory("","") returns
	// (0, false) and the row stays uncategorized — #181.
	opts := plaid.NewTransactionsSyncRequestOptions()
	opts.SetIncludePersonalFinanceCategory(true)
	opts.SetIncludeOriginalDescription(true)
	if cursor == "" && daysRequested > 0 {
		opts.SetDaysRequested(int32(daysRequested))
	}
	req.SetOptions(*opts)
	resp, httpResponse, err := c.api.PlaidApi.TransactionsSync(ctx).TransactionsSyncRequest(*req).Execute()
	if err != nil {
		return SyncTransactionsPage{}, fmt.Errorf("plaid: transactions/sync: %w", err)
	}
	var raw struct {
		Added    []json.RawMessage `json:"added"`
		Modified []json.RawMessage `json:"modified"`
		Removed  []json.RawMessage `json:"removed"`
	}
	err = json.NewDecoder(httpResponse.Body).Decode(&raw)
	_ = httpResponse.Body.Close()
	if err != nil || len(raw.Added) != len(resp.GetAdded()) || len(raw.Modified) != len(resp.GetModified()) ||
		len(raw.Removed) != len(resp.GetRemoved()) {
		return SyncTransactionsPage{}, errors.New("plaid: invalid transactions/sync source rows")
	}
	received := time.Now().UTC()

	page := SyncTransactionsPage{
		Added:      make([]PlaidTransaction, 0, len(resp.GetAdded())),
		Modified:   make([]PlaidTransaction, 0, len(resp.GetModified())),
		Removed:    make([]RemovedPlaidTransaction, 0, len(resp.GetRemoved())),
		NextCursor: resp.GetNextCursor(),
		HasMore:    resp.GetHasMore(),

		UpdateStatus: resp.GetTransactionsUpdateStatus(),
	}
	for _, account := range resp.GetAccounts() {
		if MapAccountType(string(account.GetType()), string(account.GetSubtype())) == "credit_card" {
			page.creditAccountIDs = append(page.creditAccountIDs, account.GetAccountId())
		}
	}
	for i, t := range resp.GetAdded() {
		row := convertPlaidTransaction(t, raw.Added[i])
		row.source = newSourceCapture("bank", "added", row.PlaidAccountID, row.PlaidTransactionID, row.Date, resp.GetRequestId(), received, raw.Added[i])
		page.Added = append(page.Added, row)
	}
	for i, t := range resp.GetModified() {
		row := convertPlaidTransaction(t, raw.Modified[i])
		row.source = newSourceCapture("bank", "modified", row.PlaidAccountID, row.PlaidTransactionID, row.Date, resp.GetRequestId(), received, raw.Modified[i])
		page.Modified = append(page.Modified, row)
	}
	for i, r := range resp.GetRemoved() {
		accountID, id := r.GetAccountId(), r.GetTransactionId()
		page.Removed = append(page.Removed, RemovedPlaidTransaction{
			PlaidAccountID: accountID, PlaidTransactionID: id,
			source: newSourceCapture("bank", "removed", accountID, id, "", resp.GetRequestId(), received, raw.Removed[i]),
		})
	}
	return page, nil
}

// convertPlaidTransaction uses the original decimal for sync and replay.
// The SDK rounds to float64. Keep Plaid's sign until the ledger mapper runs.
func convertPlaidTransaction(t plaid.Transaction, raw json.RawMessage) PlaidTransaction {
	var fields struct {
		Amount *decimal.Decimal `json:"amount"`
	}
	// Validate in the per-row mapper so a bad amount cannot reject a whole page.
	if err := json.Unmarshal(raw, &fields); err != nil {
		fields.Amount = nil
	}
	out := PlaidTransaction{
		PlaidTransactionID: t.GetTransactionId(),
		PlaidAccountID:     t.GetAccountId(),
		Amount:             fields.Amount,
		Currency:           t.GetIsoCurrencyCode(),
		Name:               t.GetName(),
		Date:               t.GetDate(),
		Pending:            t.GetPending(),
	}
	if out.Currency == "" {
		out.Currency = "USD"
	}
	if pid, ok := t.GetPendingTransactionIdOk(); ok && pid != nil {
		out.PendingTransactionID = *pid
	}
	if mn, ok := t.GetMerchantNameOk(); ok && mn != nil && *mn != "" {
		v := *mn
		out.MerchantName = &v
	}
	if ad, ok := t.GetAuthorizedDateOk(); ok && ad != nil && *ad != "" {
		v := *ad
		out.AuthorizedDate = &v
	}
	if pfc, ok := t.GetPersonalFinanceCategoryOk(); ok && pfc != nil {
		out.PFCConfidence = pfc.GetConfidenceLevel()
		out.PFCPrimary = pfc.GetPrimary()
		out.PFCDetailed = pfc.GetDetailed()
	}
	return out
}
