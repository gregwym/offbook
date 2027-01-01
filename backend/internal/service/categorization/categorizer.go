package categorization

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// CategoryOption is one candidate category a Categorizer may choose from.
type CategoryOption struct {
	ID     int64  `json:"-"`
	Slug   string `json:"slug"`
	Name   string `json:"name,omitempty"`
	Parent string `json:"parent,omitempty"`
	Count  int    `json:"count,omitempty"`
}

type ChoiceHistory struct {
	Category  string `json:"category"`
	Count     int    `json:"count,omitempty"`
	Source    string `json:"source,omitempty"`
	Direction string `json:"direction,omitempty"`
	Corrected bool   `json:"corrected,omitempty"`
}

// HistoryExample is one account-scoped, sanitized prior transaction. Model predictions can appear as
// examples but are always labelled as predictions, never user confirmation.
type HistoryExample struct {
	MerchantName    string `json:"merchant,omitempty"`
	TransactionName string `json:"transaction_name,omitempty"`
	Category        string `json:"category,omitempty"`
	Direction       string `json:"direction,omitempty"`
	Source          string `json:"source,omitempty"`
	Corrected       bool   `json:"corrected,omitempty"`
}

type ProposalSummary struct {
	Category string `json:"category,omitempty"`
	Name     string `json:"name,omitempty"`
	Parent   string `json:"parent,omitempty"`
	Count    int    `json:"count,omitempty"`
}

// Candidate is the wire projection of a group (ADR 0043). Optional fields
// carry useful classification context; zero values stay off the wire so old
// callers and saved snippets keep their exact shape.
type Candidate struct {
	// Ref is an opaque per-call index the categorizer must echo back in
	// Verdict.Ref so the caller can rejoin verdicts to rows. It carries no
	// meaning outside one Categorize call — it is NOT a transaction ID.
	Ref          int     `json:"ref"`
	MerchantName *string `json:"merchant"`
	Count        int     `json:"count"`
	Current      string  `json:"current,omitempty"`
	Bank         string  `json:"bank,omitempty"`
	// AmountSign is "debit" (money out) or "credit" (money in).
	AmountSign string `json:"direction"`
	// Optional classification context (issue #977). Never include local IDs,
	// full source payloads, contact details or another user's data.
	AccountID       int64             `json:"-"`
	AccountType     string            `json:"account_type,omitempty"`
	Institution     string            `json:"institution,omitempty"`
	AccountCurrency string            `json:"account_currency,omitempty"`
	TransactionName string            `json:"transaction_name,omitempty"`
	Descriptions    []string          `json:"descriptions,omitempty"`
	BankPrimary     string            `json:"bank_primary,omitempty"`
	BankKind        string            `json:"bank_kind,omitempty"`
	BankSubtype     string            `json:"bank_subtype,omitempty"`
	BankConfidence  string            `json:"bank_confidence,omitempty"`
	Amounts         []string          `json:"amounts,omitempty"`
	Dates           []string          `json:"dates,omitempty"`
	Currency        string            `json:"currency,omitempty"`
	History         []ChoiceHistory   `json:"history,omitempty"`
	Examples        []HistoryExample  `json:"examples,omitempty"`
	PriorProposals  []ProposalSummary `json:"prior_proposals,omitempty"`
}

const (
	AmountSignDebit  = "debit"
	AmountSignCredit = "credit"
)

// Verdict is one categorization decision for a Candidate, matched back by
// Ref. Confidence is the model's self-reported certainty, 0..1.
type Verdict struct {
	Ref          int     `json:"ref"`
	CategorySlug string  `json:"category_slug"`
	Confidence   float64 `json:"confidence"`
	NewName      string  `json:"new_name,omitempty"`
	Parent       string  `json:"parent,omitempty"`
	Reason       string  `json:"reason,omitempty"`
}

// NoSuggestionReason stands in when the model gave neither a category nor a
// reason.
const NoSuggestionReason = "AI did not suggest a category"

// Categorizer is the AI transaction-categorization capability (ADR 0043),
// implemented per-provider in internal/service/ai (kept here, not in ai, so
// ai — which already imports the top-level service package — can implement
// this interface without an import cycle back from service).
type Categorizer interface {
	// Categorize proposes a category for each candidate it can. A CategorySlug
	// is always one of options; an empty one means no listed category fits and
	// NewName (with an optional Parent) names the missing category. With neither,
	// the categorizer answered that it has no suggestion. A partial result with
	// AnalysisInvalid contains only verified answers; omitted refs stay pending.
	// A Candidate with no confident guess may be omitted from the result
	// entirely; callers must not assume len(result) == len(candidates).
	Categorize(ctx context.Context, candidates []Candidate, options []CategoryOption) ([]Verdict, error)
}

// NormalizeMerchantKey is a local grouping key only.
func NormalizeMerchantKey(merchantName, descriptionClean *string) string {
	for _, p := range []*string{merchantName, descriptionClean} {
		if p == nil {
			continue
		}
		if v := Words(*p); v != "" {
			return v
		}
	}
	return ""
}

// labeledReference is a code that a bank prints after saying that it is one.
// It can be all letters, so it does not always look like a number.
var labeledReference = regexp.MustCompile(`(?i)\b(conf(irmation)?|ref(erence)?|trace|trans(action)?)\b\s*(id|no\.?|number|code)?\s*[#:]+\s*[\pL\pN-]+`)

// accountEnding is the end of an account number, which says where money went.
var accountEnding = regexp.MustCompile(`(\.{2,}|[X*]{2,}|\b(?:CHK|SAV|CHECKING|SAVINGS|ACCT|ACCOUNT)\b[ #.:]*)(\d{3,5})\b`)

// Words normalizes a name so that every transaction with one merchant compares
// the same. It drops what differs each time: references, store numbers, share
// counts and prices. The end of an account number stays.
func Words(s string) string {
	split := func(s string) []string {
		return strings.FieldsFunc(strings.ToUpper(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	}
	named := strings.ToUpper(labeledReference.ReplaceAllString(s, " "))
	var endings []string
	for _, m := range accountEnding.FindAllStringSubmatch(named, -1) {
		endings = append(endings, m[2])
	}
	kept := slices.DeleteFunc(split(accountEnding.ReplaceAllString(named, "$1 $2")), func(w string) bool {
		return strings.ContainsFunc(w, unicode.IsDigit) && !slices.Contains(endings, w)
	})
	if len(kept) == 0 || onlyCheck(kept) {
		kept = split(s)
	}
	return strings.Join(kept, " ")
}

// onlyCheck reports whether nothing is left that says who was paid. The number
// is then all that tells one check from another.
func onlyCheck(words []string) bool {
	check := false
	for _, w := range words {
		switch w {
		case "CHECK", "CHECKS", "CHEQUE":
			check = true
		case "PAID", "PAYMENT", "WITHDRAWAL", "CLEARED", "NO", "NUMBER":
		default:
			return false
		}
	}
	return check
}
