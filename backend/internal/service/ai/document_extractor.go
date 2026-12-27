package ai

import (
	"strconv"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// This file holds the wire shape the document extractors parse provider
// responses into. The extractor *interface* is ingestion.Extractor (shared with
// the deterministic CSV extractor) — keeping it in ingestion avoids an import
// cycle, since service depends on ingestion but ai depends on service.
//
// The extractors send a whole statement to the provider. That is gated by
// per-import consent and audited at the call site (ADR-0019).

// extractedRow is one candidate transaction the model proposes. Every field is
// a raw string: the extractor re-parses Date/Amount through ingestion's
// deterministic validators (ingestion.NewRow) before any row is admitted, so a
// hallucinated value becomes an error row rather than a transaction
// (ADR-0019 §3).
type extractedRow struct {
	Currency      string   `json:"currency"`
	Activity      string   `json:"activity"`
	Symbol        string   `json:"symbol"`
	AssetKind     string   `json:"asset_kind"`
	Quantity      string   `json:"quantity"`
	Reference     string   `json:"reference"`
	Date          string   `json:"date"`        // ideally YYYY-MM-DD; re-parsed downstream
	PostedDate    string   `json:"posted_date"` // optional posting date
	Amount        string   `json:"amount"`      // signed; negative = money out
	Description   string   `json:"description"` // merchant / memo
	Confidence    float64  `json:"confidence"`  // 0–1, model's certainty in this row
	Page          int      `json:"page"`        // 1-based source page
	SourceText    string   `json:"source_text"`
	SourceLocator string   `json:"source_locator"`
	MemoLines     []string `json:"memo_lines"`
	BalanceAfter  string   `json:"balance_after"`
}

// count is a number that a model may leave out. An empty text is no reason to
// refuse the whole reading.
type count int

func (c *count) UnmarshalJSON(raw []byte) error {
	n, _ := strconv.Atoi(strings.Trim(string(raw), `"`))
	*c = count(n)
	return nil
}

type documentStatement struct {
	Institution        string   `json:"institution"`
	AccountType        string   `json:"account_type"`
	AccountLastFour    string   `json:"account_last4"`
	Currency           string   `json:"currency"`
	PeriodStart        string   `json:"period_start"`
	PeriodEnd          string   `json:"period_end"`
	ClosingDate        string   `json:"closing_date"`
	InstitutionAddress string   `json:"institution_address"`
	HolderNames        []string `json:"holder_names"`
	PageCount          count    `json:"page_count"`
}

type documentPage struct {
	Page       int    `json:"page"`
	Kind       string `json:"kind"`
	Rows       int    `json:"rows_count"`
	Complete   bool   `json:"complete"`
	NoActivity string `json:"note,omitempty"`
}

type documentSummary struct {
	Debits      string `json:"debits"`
	Credits     string `json:"credits"`
	Net         string `json:"net"`
	Opening     string `json:"opening"`
	Closing     string `json:"closing"`
	DebitCount  count  `json:"debit_count"`
	CreditCount count  `json:"credit_count"`
}

type documentCreditCard struct {
	StatementBalance string `json:"statement_balance"`
	MinimumPayment   string `json:"minimum_payment"`
	DueDate          string `json:"due_date"`
}

// documentExtraction is a provider's structured output for one document.
// DocTotals are statement totals (closing balance, total debits, …) used to
// reconcile the row sum. Notes is free-form model commentary, for debugging.
type documentExtraction struct {
	Rows       []extractedRow               `json:"rows"`
	Statement  documentStatement            `json:"statement"`
	Pages      []documentPage               `json:"pages"`
	Summary    documentSummary              `json:"summary"`
	Balances   []ingestion.StatementBalance `json:"balances"`
	CreditCard *documentCreditCard          `json:"credit_card"`
	DocTotals  []string                     `json:"doc_totals"`
	Notes      string                       `json:"notes"`
	// Positions, ClosingBalance and StatementDate are the #375 additions
	// (brokerage holdings + reported balance). All optional.
	Positions      []extractedPosition `json:"positions"`
	ClosingBalance string              `json:"closing_balance"`
	StatementDate  string              `json:"statement_date"`
	// Repeats answers the comparison of rows that were read in parts. It is nil
	// when the answer says nothing about it.
	Repeats []repeatedRow `json:"repeats"`
	// leftOut are the rows, by index, that repeat another one. They keep their
	// numbers, so that the numbers of the others do not depend on this answer.
	leftOut map[int]int
}

// extractedPosition is one holding the model proposes from a brokerage
// statement (#375); raw strings, re-parsed by ingestion.NewPosition.
type extractedPosition struct {
	Symbol     string  `json:"symbol"`
	Name       string  `json:"name"`
	AssetKind  string  `json:"asset_kind"`
	Quantity   string  `json:"quantity"`
	Price      string  `json:"price"`
	Value      string  `json:"value"`
	AsOf       string  `json:"as_of"`
	Opening    string  `json:"opening"`  // units at the start of the period
	Unvested   string  `json:"unvested"` // units promised but not owned yet
	Confidence float64 `json:"confidence"`
}
