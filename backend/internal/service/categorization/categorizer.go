package categorization

import (
	"context"
	"strings"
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
	Category   string `json:"category"`
	Count      int    `json:"count,omitempty"`
	Source     string `json:"source,omitempty"`
	Direction  string `json:"direction,omitempty"`
	Correction bool   `json:"correction,omitempty"`
}

// HistoryExample is one account-scoped, sanitized prior transaction used as a
// positive, negative or correction example. Model predictions can appear as
// examples but are always labelled as predictions, never user confirmation.
type HistoryExample struct {
	Relation        string `json:"relation,omitempty"`
	MerchantName    string `json:"merchant,omitempty"`
	TransactionName string `json:"transaction_name,omitempty"`
	Category        string `json:"category,omitempty"`
	Direction       string `json:"direction,omitempty"`
	Source          string `json:"source,omitempty"`
	Correction      bool   `json:"correction,omitempty"`
}

type ProposalSummary struct {
	Category string `json:"category,omitempty"`
	Name     string `json:"name,omitempty"`
	Parent   string `json:"parent,omitempty"`
	Count    int    `json:"count,omitempty"`
}

// Candidate is the wire projection of a group (ADR 0035). Optional fields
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
	Asset           string            `json:"asset,omitempty"`
	Pending         bool              `json:"pending,omitempty"`
	Kind            string            `json:"kind,omitempty"`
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
	// AnalyzedCount lets a later batch summarize earlier suggestions without
	// storing a second copy of the ledger. Optional for old cached rows.
	AnalyzedCount int `json:"analyzed_count,omitempty"`
	// GuidanceDigest identifies the effective guidance version. Guidance keeps
	// the shared default or per-scan text traceable with the saved verdict.
	GuidanceDigest string `json:"guidance_digest,omitempty"`
	Guidance       string `json:"guidance,omitempty"`
}

// NoSuggestionReason is stored when the model refused or omitted a verdict
// without giving any explanation, so the refusal still counts as an analyzed
// result instead of an empty cache entry that would be sent again.
const NoSuggestionReason = "AI did not suggest a category"

// HasUsableContent reports whether a saved verdict names a category, proposes
// a new category, or explains why it has no suggestion.
func (v Verdict) HasUsableContent() bool {
	return strings.TrimSpace(v.CategorySlug) != "" || strings.TrimSpace(v.NewName) != "" || strings.TrimSpace(v.Reason) != ""
}

// EnsureNoSuggestionReason fills the fixed refusal reason when the model
// returned no category, no new-category name and no reason.
func (v *Verdict) EnsureNoSuggestionReason() {
	if !v.HasUsableContent() {
		v.Reason = NoSuggestionReason
	}
}

// Categorizer is the AI transaction-categorization capability (ADR-0022),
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
	// Name is a short stable identifier ("claude") persisted as the verdict
	// cache's provenance (ai_categorization_verdicts.provider).
	Name() string
}

// NormalizeMerchantKey is a local grouping key only.
func NormalizeMerchantKey(merchantName, descriptionClean *string) string {
	for _, p := range []*string{merchantName, descriptionClean} {
		if p == nil {
			continue
		}
		v := strings.ToUpper(strings.TrimSpace(*p))
		if v != "" {
			return v
		}
	}
	return ""
}
