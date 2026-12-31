package ingestion

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shopspring/decimal"
)

// Errors an Extractor may return; handlers map them to HTTP codes. CSV's
// parser returns its own (ErrEmptyFile, *UnmappableError); these cover the AI
// document extractor.
var (
	// ErrUnsupportedMediaType: the document's MIME is one the extractor cannot
	// process (e.g. a zip). → 415.
	ErrUnsupportedMediaType = errors.New("ingestion: unsupported document media type")
	// ErrEmptyExtraction: the extractor returned no usable rows (blank scan,
	// non-statement document). → 422, "try a clearer file".
	ErrEmptyExtraction      = errors.New("ingestion: extractor returned no rows")
	ErrIncompleteExtraction = errors.New("the provider stopped before finishing this statement; try importing fewer pages at a time")
)

// Document is a raw uploaded statement awaiting extraction. Data holds the
// full bytes (not a stream) because non-CSV extractors — the AI vision path in
// ADR-0019 phase 2 — need the whole document, and re-reading a multipart
// stream is awkward.
type Document struct {
	Filename string
	MIME     string
	Data     []byte
	// ChosenAt is when the owner chose the file. A list of holdings without a
	// date of its own is of that day.
	ChosenAt time.Time
	// CSVMapping is an optional per-import column override, honored only by the
	// CSV extractor (columns are auto-detected when it is zero). Other
	// extractors ignore it.
	CSVMapping ColumnMapping
	// CSVActivities maps a source line to an activity the owner confirmed or
	// the AI explained in the preview. Only the CSV extractor reads it, and it
	// only names the activity; all values still come from the file.
	CSVActivities map[int]string
	// Prepared local facts (#960): set only for the duration of one extraction
	// request. They come from bundled poppler tools, never from the model.
	PDF        *PDFAnalysis
	PageImages [][]byte
	TargetHost string
	Model      string
	Effort     string
	// Progress, when set, hears how many pages of the document were read, or how
	// many lines of a CSV.
	Progress func(done, total int)
	// BeforeSend, when set, runs ahead of every request about the document. An
	// error ends the reading.
	BeforeSend func(ctx context.Context) error
	// Answered, when set, runs once the recipient answered for the whole
	// document and before its answer is checked.
	Answered func()
	// LocalLog, when set, hears about a local PDF step that failed or was
	// reduced: the step name and the kind of error. It never receives the file
	// name, the content or extracted text, so callers can log it safely.
	LocalLog func(step, kind string)
}

// Extraction is the neutral, source-tagged output every Extractor produces:
// the rows to import plus optional CSV echo metadata for the column-mapping
// fallback UI. Source is the value written to transactions.source.
type Extraction struct {
	Source string `json:"source"`
	// CSV is the file itself, for a CSV that waits for its owner. Its rows are
	// read again from there for every look, so they are not kept.
	CSV *CSVSource `json:"csv,omitempty"`
	// Rows serializes: the AI import path stages an Extraction as JSONB in
	// ingestion_jobs and rehydrates it on commit (ADR-0019 §7). Extraction is
	// an internal type — the API surface is ImportResult, not this.
	Rows []ParsedRow `json:"rows"`
	// Notes are the lines of a CSV that are no transaction.
	Notes []NoteLine `json:"notes,omitempty"`
	// Repeats are rows that tell the event of another one. They count for
	// nothing. Saving keeps them, so that the same file read again finds them.
	Repeats []RepeatedRow `json:"repeats,omitempty"`
	Mapping ColumnMapping `json:"mapping"`
	Headers []string      `json:"headers"`
	// Names are what a CSV calls each symbol.
	Names map[string]string `json:"names,omitempty"`
	// Samples are a few data records aligned to the headers, for the manual
	// column mapper and for AI.
	Samples []SampleRow `json:"samples,omitempty"`
	// Currencies are the codes a CSV prints without saying whether one of them
	// is the currency of the money.
	Currencies []string `json:"-"`
	// OnlyIn: no amount of a CSV says that money went out.
	OnlyIn bool `json:"-"`
	// DocTotals are statement totals an extractor detected (e.g. a closing
	// balance or "total debits") used to reconcile the row sum (ADR-0019 §3).
	// Empty for CSV, which carries no document-level total. decimal strings.
	DocTotals []string `json:"doc_totals,omitempty"`
	// Positions are holdings read from a brokerage statement (#375) or a
	// holdings export (#720). Re-validated like Rows.
	Positions []ParsedPosition `json:"positions,omitempty"`
	// Vesting carries the vested/unvested split printed by an equity plan
	// statement. It never adds holdings or ledger rows.
	Vesting []ParsedVesting `json:"vesting,omitempty"`
	// HoldingsAt is the day of a holdings export, which lists an account's
	// holdings instead of its activity.
	HoldingsAt *time.Time `json:"holdings_at,omitempty"`
	// ClosingBalance is the statement's reported account balance (signed
	// account value: negative for amounts owed, positive for a liability in
	// credit) with its date. Nil when
	// absent. Reconciled against the account's cash asset on commit.
	ClosingBalance   *decimal.Decimal `json:"closing_balance,omitempty"`
	ClosingBalanceAt *time.Time       `json:"closing_balance_at,omitempty"`
	// ClosingBalanceUnsigned is set when the file does not show whether the
	// balance is held or owed. The account type decides.
	ClosingBalanceUnsigned bool `json:"closing_balance_unsigned,omitempty"`
	// Statement carries non-ledger metadata and source checks for the preview
	// (#960). It never writes account profile fields.
	Statement *StatementMetadata `json:"statement,omitempty"`
	// Loan carries the terms and payment breakdowns printed on a loan or line
	// of credit statement (#1242). Nil for other statements.
	Loan *LoanDetails `json:"loan,omitempty"`
}

// LoanDetails is what a loan statement prints about its terms and payments.
// Nil fields were not printed or could not be read and stay unknown.
type LoanDetails struct {
	EffectiveOn          *time.Time       `json:"effective_on,omitempty"`
	Rate                 *decimal.Decimal `json:"rate,omitempty"`
	RateType             string           `json:"rate_type,omitempty"`
	RateChangesOn        *time.Time       `json:"rate_changes_on,omitempty"`
	PrincipalAndInterest *decimal.Decimal `json:"principal_and_interest,omitempty"`
	Escrow               *decimal.Decimal `json:"escrow,omitempty"`
	NextPaymentTotal     *decimal.Decimal `json:"next_payment_total,omitempty"`
	MaturesOn            *time.Time       `json:"matures_on,omitempty"`
	InterestOnlyUntil    *time.Time       `json:"interest_only_until,omitempty"`
	OpenedOn             *time.Time       `json:"opened_on,omitempty"`
	OriginalAmount       *decimal.Decimal `json:"original_amount,omitempty"`
	CreditLimit          *decimal.Decimal `json:"credit_limit,omitempty"`
	EscrowBalance        *decimal.Decimal `json:"escrow_balance,omitempty"`
	PaidInPeriod         *LoanPeriod      `json:"paid_in_period,omitempty"`
	Payments             []LoanPayment    `json:"payments,omitempty"`
	// UnsplitPeriod is the part of PaidInPeriod left for payments that have
	// no breakdown of their own, worked out once when an import is prepared
	// (#1247). It is not read from the document.
	UnsplitPeriod *LoanPeriod `json:"-"`
}

// LoanPeriod is how all payments a statement period received were applied
// together, when the statement prints only a period total. It is copied from
// the document and used only to complete payments that lack their own split.
type LoanPeriod struct {
	Total     *decimal.Decimal `json:"total,omitempty"`
	Principal *decimal.Decimal `json:"principal,omitempty"`
	Interest  *decimal.Decimal `json:"interest,omitempty"`
	Escrow    *decimal.Decimal `json:"escrow,omitempty"`
	Fees      *decimal.Decimal `json:"fees,omitempty"`
	Unapplied *decimal.Decimal `json:"unapplied,omitempty"`
}

// LoanPayment is one payment and the parts the statement says it paid.
type LoanPayment struct {
	Date      time.Time        `json:"date"`
	Total     *decimal.Decimal `json:"total,omitempty"`
	Principal *decimal.Decimal `json:"principal,omitempty"`
	Interest  *decimal.Decimal `json:"interest,omitempty"`
	Escrow    *decimal.Decimal `json:"escrow,omitempty"`
	Fees      *decimal.Decimal `json:"fees,omitempty"`
	Unapplied *decimal.Decimal `json:"unapplied,omitempty"`
}

// CSVSource is a CSV and what is known about it apart from its values.
type CSVSource struct {
	Data     []byte    `json:"data"`
	ChosenAt time.Time `json:"chosen_at"`
	// Chosen are the columns that the owner chose. Mapping are those in use.
	Chosen  ColumnMapping `json:"chosen"`
	Mapping ColumnMapping `json:"mapping"`
	// Open is set while the owner has to choose columns. There is no preview yet.
	Open *UnmappableError `json:"open,omitempty"`
	// Activities, Kinds and Same are what AI read: the activity of a line, the
	// asset type of a symbol and the symbols that are one security. None of them
	// is a value of the file.
	Activities map[int]string    `json:"activities,omitempty"`
	Kinds      map[string]string `json:"kinds,omitempty"`
	Same       []SameSecurity    `json:"same,omitempty"`
	// AIFailed says that AI gave no answer for "all" or "part" of the file, and
	// AIFailure why.
	AIFailed  string `json:"ai_failed,omitempty"`
	AIFailure string `json:"ai_failure,omitempty"`
}

// SameSecurity is a security that a file prints under two symbols.
type SameSecurity struct {
	Old string `json:"old"`
	Now string `json:"now"`
}

// Lines are all rows that were read, the repeats last.
func (e *Extraction) Lines() []ParsedRow {
	out := slices.Clone(e.Rows)
	for _, r := range e.Repeats {
		out = append(out, r.ParsedRow)
	}
	return out
}

// RepeatedRow tells the event of the row with the line Of.
type RepeatedRow struct {
	ParsedRow
	Of int `json:"of"`
}

// ParsedVesting is one security's statement-reported vesting split at the
// period end. VestedQuantity is the statement's holding total; UnvestedQuantity
// is the sum of Share Units Outstanding across its grants.
type ParsedVesting struct {
	Symbol           string          `json:"symbol"`
	Name             string          `json:"name,omitempty"`
	VestedQuantity   decimal.Decimal `json:"vested_quantity"`
	UnvestedQuantity decimal.Decimal `json:"unvested_quantity"`
	AsOf             time.Time       `json:"as_of"`
}

// StatementIssue is one thing the source checks noticed. It tells the owner
// what to look at in the preview; it never stops an import.
type StatementIssue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Page    int    `json:"page,omitempty"`
}

type StatementPage struct {
	Page          int    `json:"page"`
	Kind          string `json:"kind,omitempty"`
	Rows          int    `json:"rows,omitempty"`
	Complete      bool   `json:"complete"`
	TextAvailable bool   `json:"text_available,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
}

type StatementBalance struct {
	Kind   string `json:"kind"` // opening | closing | other
	Amount string `json:"amount"`
	Date   string `json:"date,omitempty"`
	Page   int    `json:"page,omitempty"`
}

type StatementSummary struct {
	Debits      string `json:"debits,omitempty"`
	Credits     string `json:"credits,omitempty"`
	Net         string `json:"net,omitempty"`
	Opening     string `json:"opening,omitempty"`
	Closing     string `json:"closing,omitempty"`
	DebitCount  int    `json:"debit_count,omitempty"`
	CreditCount int    `json:"credit_count,omitempty"`
}

type CreditCardMetadata struct {
	StatementBalance string `json:"statement_balance,omitempty"`
	MinimumPayment   string `json:"minimum_payment,omitempty"`
	DueDate          string `json:"due_date,omitempty"`
}

// StatementMetadata is intentionally limited to statement facts needed for
// review. Model output is untrusted: fields are strings and never applied to
// the account record.
type StatementMetadata struct {
	Institution        string              `json:"institution,omitempty"`
	AccountType        string              `json:"account_type,omitempty"`
	AccountLastFour    string              `json:"account_last4,omitempty"`
	Currency           string              `json:"currency,omitempty"`
	PeriodStart        string              `json:"period_start,omitempty"`
	PeriodEnd          string              `json:"period_end,omitempty"`
	ClosingDate        string              `json:"closing_date,omitempty"`
	InstitutionAddress string              `json:"institution_address,omitempty"`
	HolderNames        []string            `json:"holder_names,omitempty"`
	PageCount          int                 `json:"page_count"`
	ProcessedPages     int                 `json:"processed_pages"`
	Pages              []StatementPage     `json:"pages,omitempty"`
	Summary            StatementSummary    `json:"summary,omitempty"`
	Balances           []StatementBalance  `json:"balances,omitempty"`
	CreditCard         *CreditCardMetadata `json:"credit_card,omitempty"`
	Issues             []StatementIssue    `json:"issues,omitempty"`
	ImageOnlyPages     []int               `json:"image_only_pages,omitempty"`
	ExtractionMethod   string              `json:"extraction_method,omitempty"`
	TargetHost         string              `json:"target_host,omitempty"`
	Model              string              `json:"model,omitempty"`
	Effort             string              `json:"effort,omitempty"`
}

// Extractor turns a Document into a neutral Extraction.
type Extractor interface {
	// Extract parses the document into rows. It returns the same domain errors
	// the underlying parser does (e.g. *UnmappableError) so the handler can map
	// them to 4xx codes.
	Extract(ctx context.Context, doc Document) (*Extraction, error)
	// Handles reports whether this extractor can process the given MIME type.
	Handles(mime string) bool
	// Name is a short stable identifier ("csv") used in logs and provenance.
	Name() string
}

// CSVExtractor adapts the deterministic CSV parser to the Extractor interface.
// Stateless.
type CSVExtractor struct{}

// Name implements Extractor.
func (CSVExtractor) Name() string { return "csv" }

// Handles matches the MIME types browsers and OSes attach to .csv uploads.
// text/plain is included because many clients send CSVs as plain text.
func (CSVExtractor) Handles(mime string) bool {
	switch MediaType(mime, "") {
	case "text/csv", "application/csv", "text/plain", "application/vnd.ms-excel":
		return true
	default:
		return false
	}
}

// Extract parses the document bytes as CSV: a list of holdings, or else
// transactions. doc.CSVMapping (when non-empty) names the columns of the latter.
func (CSVExtractor) Extract(_ context.Context, doc Document) (*Extraction, error) {
	if doc.CSVMapping == (ColumnMapping{}) {
		chosen := doc.ChosenAt
		if chosen.IsZero() {
			chosen = time.Now()
		}
		year, month, day := chosen.Date()
		if ext, ok, err := readHoldings(doc.Data, time.Date(year, month, day, 0, 0, 0, 0, time.UTC)); ok {
			return ext, err
		}
	}
	res, err := ParseWithActivities(bytes.NewReader(doc.Data), doc.CSVMapping, doc.CSVActivities)
	if err != nil {
		return nil, err
	}
	return res.Extraction(), nil
}

// Extraction wraps a parsed CSV result as the neutral extractor output.
func (res *ParseResult) Extraction() *Extraction {
	ext := &Extraction{
		Source:  "csv",
		Rows:    res.Rows,
		Notes:   res.Notes,
		Mapping: res.Mapping,
		Headers: res.Headers,
		Names:   res.Names,
		Samples: res.Samples,

		Currencies: res.Currencies,
		OnlyIn:     res.OnlyIn,
	}
	if b := res.Closing; b != nil {
		ext.ClosingBalance, ext.ClosingBalanceAt, ext.ClosingBalanceUnsigned = &b.closing, &b.at, b.unsigned
	}
	return ext
}
