package service

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// AIClassificationSampleMerchant is the made-up merchant the test classifies.
const AIClassificationSampleMerchant = "Example Coffee"

var sampleOptions = []categorization.CategoryOption{
	{Slug: "coffee", Name: "Coffee"},
	{Slug: "groceries", Name: "Groceries"},
}

var (
	ErrAISampleTimeout         = errors.New("the test request timed out; it may have been charged and was not retried")
	ErrAISampleInvalidResponse = errors.New("the test response was not a single valid classification; it may have been charged and was not retried")
	ErrAISampleFailed          = errors.New("the test request failed; it may have been charged if it reached the provider and was not retried")
	ErrAISampleCancelled       = errors.New("the test request was cancelled; it may have been charged if it reached the provider and was not retried")
)

// AIClassificationSamplePreview is the answer to the test. CategoryName comes
// from the fixed options, never from the model response.
type AIClassificationSamplePreview struct {
	CategorySlug string  `json:"category_slug"`
	CategoryName string  `json:"category_name"`
	Confidence   float64 `json:"confidence"`
	Reason       string  `json:"reason,omitempty"`
}

// SampleCategorizerFactory builds the real categorizer on a given transport.
type SampleCategorizerFactory func(*ResolvedProvider, http.RoundTripper) (categorization.Categorizer, error)

// WithClassificationSample wires the test classification. A nil transport is
// the default one.
func (s *GlobalAISettingsService) WithClassificationSample(factory SampleCategorizerFactory, transport http.RoundTripper) *GlobalAISettingsService {
	s.sampleFactory, s.sampleTransport = factory, transport
	return s
}

// PreviewCategorizationSample sends one made-up merchant through the normal
// classification request with the saved connection, model and depth. It reads
// no ledger data and stores nothing.
func (s *GlobalAISettingsService) PreviewCategorizationSample(ctx context.Context, userID int64) (*AIClassificationSamplePreview, error) {
	if err := s.requireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	p, err := s.ResolveCategorization(ctx)
	if err != nil {
		return nil, err
	}
	if p == nil || s.sampleFactory == nil {
		return nil, ErrCategorizationSettings
	}
	categorizer, err := s.sampleFactory(p, s.sampleTransport)
	if err != nil {
		return nil, err
	}
	merchant := AIClassificationSampleMerchant
	verdicts, err := categorizer.Categorize(ctx, []categorization.Candidate{{
		MerchantName: &merchant, Count: 1, AmountSign: categorization.AmountSignDebit,
	}}, sampleOptions)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return nil, ErrAISampleCancelled
	case errors.Is(err, AnalysisTimeout):
		return nil, ErrAISampleTimeout
	case errors.Is(err, AnalysisInvalid), errors.Is(err, AnalysisTruncated):
		return nil, ErrAISampleInvalidResponse
	default:
		return nil, ErrAISampleFailed
	}
	if len(verdicts) != 1 {
		return nil, ErrAISampleInvalidResponse
	}
	v := verdicts[0]
	i := slices.IndexFunc(sampleOptions, func(o categorization.CategoryOption) bool { return o.Slug == v.CategorySlug })
	if i < 0 || v.Ref != 0 || !(v.Confidence >= 0 && v.Confidence <= 1) {
		return nil, ErrAISampleInvalidResponse
	}
	reason := []rune(strings.TrimSpace(v.Reason))
	return &AIClassificationSamplePreview{
		CategorySlug: sampleOptions[i].Slug, CategoryName: sampleOptions[i].Name,
		Confidence: v.Confidence, Reason: string(reason[:min(len(reason), 280)]),
	}, nil
}
