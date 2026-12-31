package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// DocumentExtractor has a model read a PDF or a photo of a statement. It sends
// the whole document, which is gated by per-import consent and audited at the
// call site (ADR-0019). The importer re-parses every row that a model proposes,
// so the deterministic validators decide what is admitted.
type DocumentExtractor struct{ target service.ResolvedProvider }

func NewDocumentExtractor(p *service.ResolvedProvider) (ingestion.Extractor, error) {
	if p == nil {
		return nil, nil
	}
	if p.Provider == "claude" && p.Token == "" {
		return nil, errors.New("claude connection has no usable key")
	}
	if _, err := newFileClient(p, ingestion.Document{}); err != nil {
		return nil, err
	}
	return &DocumentExtractor{*p}, nil
}

// Name is persisted in ingestion_jobs.provider.
func (e *DocumentExtractor) Name() string { return e.target.Provider }

func (e *DocumentExtractor) Handles(mime string) bool {
	switch ingestion.MediaType(mime, "") {
	case "application/pdf", "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// Extract reads the document in as many requests as its length needs.
func (e *DocumentExtractor) Extract(ctx context.Context, doc ingestion.Document) (*ingestion.Extraction, error) {
	mime := ingestion.MediaType(doc.MIME, "")
	if !e.Handles(mime) {
		return nil, fmt.Errorf("%w: %q", ingestion.ErrUnsupportedMediaType, doc.MIME)
	}
	source, method := "photo", "photo"
	files := []content{{mime: mime, data: doc.Data}}
	if mime == "application/pdf" {
		source, method = "pdf", "native_pdf"
		if len(doc.PageImages) > 0 {
			method, files = "page_images", pageImages(doc)
		} else if e.target.Provider == "ollama" {
			return nil, ingestion.ErrUnsupportedMediaType // it takes no PDF
		}
	}
	c, err := newFileClient(&e.target, doc)
	if err != nil {
		return nil, err
	}
	r := &statementReader{client: c, files: files, progress: doc.Progress}
	return r.statement(ctx, doc, source, method)
}

// pageImages shows every page next to its readable text.
func pageImages(doc ingestion.Document) []content {
	var out []content
	for i, img := range doc.PageImages {
		text := ""
		if doc.PDF != nil && i < len(doc.PDF.Pages) {
			text = strings.TrimSpace(doc.PDF.Pages[i].Text)
		}
		label := fmt.Sprintf("Page %d image. ", i+1)
		if text != "" {
			label += "Readable text from this page:\n" + text
		} else {
			label += "This page has no readable text layer; read the image and mark it image-only."
		}
		out = append(out, content{text: label}, content{mime: "image/png", data: img})
	}
	return out
}

func isOfficialOpenAIEndpoint(endpoint string) bool {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if ep == "" {
		return true
	}
	u, err := url.Parse(ep)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "api.openai.com") && (u.Path == "" || u.Path == "/v1")
}

// ExtractionUsesPageImages reports whether PDF pages have to be turned into
// images on this server first. Official OpenAI and Claude take the original PDF.
func ExtractionUsesPageImages(p *service.ResolvedProvider) bool {
	switch p.Provider {
	case "claude":
		return false
	case "openai":
		return !isOfficialOpenAIEndpoint(p.Endpoint)
	}
	return true
}

// parseExtractionJSON tolerates a Markdown fence and stray prose around the
// answer.
func parseExtractionJSON(text string) (*documentExtraction, error) {
	if strings.TrimSpace(text) == "" {
		return nil, ingestion.ErrEmptyExtraction
	}
	var out documentExtraction
	if err := json.Unmarshal([]byte(object(unfence(text))), &out); err != nil {
		return nil, fmt.Errorf("ai: extractor returned non-JSON: %w", err)
	}
	return &out, nil
}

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
	// A split prints either the units it added or took away, or the units
	// before and after. A trade may print its gross amount and fees apart.
	SplitBefore string   `json:"split_before"`
	SplitAfter  string   `json:"split_after"`
	TradeAmount string   `json:"trade_amount"`
	TradeFees   []string `json:"trade_fees"`
	TradeTaxes  []string `json:"trade_taxes"`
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

type documentLoan struct {
	Rate                 string                `json:"rate"`
	RateType             string                `json:"rate_type"`
	RateChangesOn        string                `json:"rate_changes_on"`
	PrincipalAndInterest string                `json:"principal_and_interest"`
	NextPrincipal        string                `json:"next_principal"`
	NextInterest         string                `json:"next_interest"`
	Escrow               string                `json:"escrow"`
	PMI                  string                `json:"pmi"`
	NextPaymentTotal     string                `json:"next_payment_total"`
	EffectiveOn          string                `json:"effective_on"`
	MaturesOn            string                `json:"matures_on"`
	InterestOnlyUntil    string                `json:"interest_only_until"`
	OpenedOn             string                `json:"opened_on"`
	OriginalAmount       string                `json:"original_amount"`
	CreditLimit          string                `json:"credit_limit"`
	EscrowBalance        string                `json:"escrow_balance"`
	PaidInPeriod         *documentLoanPeriod   `json:"paid_in_period"`
	Payments             []documentLoanPayment `json:"payments"`
}

type documentLoanPeriod struct {
	Total     string `json:"total"`
	Principal string `json:"principal"`
	Interest  string `json:"interest"`
	Escrow    string `json:"escrow"`
	Fees      string `json:"fees"`
	Unapplied string `json:"unapplied"`
}

type documentLoanPayment struct {
	Date      string `json:"date"`
	Total     string `json:"total"`
	Principal string `json:"principal"`
	Interest  string `json:"interest"`
	Escrow    string `json:"escrow"`
	PMI       string `json:"pmi"`
	Fees      string `json:"fees"`
	Unapplied string `json:"unapplied"`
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
	Loan       *documentLoan                `json:"loan"`
	DocTotals  []string                     `json:"doc_totals"`
	Notes      string                       `json:"notes"`
	// Positions, ClosingBalance and StatementDate are the #375 additions
	// (brokerage holdings + reported balance). All optional. PositionTotals are
	// the printed quantity totals for a symbol, copied as printed.
	Positions      []extractedPosition      `json:"positions"`
	PositionTotals []extractedPositionTotal `json:"position_totals"`
	ClosingBalance string                   `json:"closing_balance"`
	StatementDate  string                   `json:"statement_date"`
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
	Lot        string  `json:"lot"`      // printed lot or plan name or number
	Opening    string  `json:"opening"`  // units at the start of the period
	Unvested   string  `json:"unvested"` // units promised but not owned yet
	Confidence float64 `json:"confidence"`
}

// extractedPositionTotal is the quantity total a statement prints for one
// symbol, copied by the model and checked by the code against the lots.
type extractedPositionTotal struct {
	Symbol   string `json:"symbol"`
	Quantity string `json:"quantity"`
}
