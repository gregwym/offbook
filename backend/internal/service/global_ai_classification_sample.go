package service

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// Fixed values for the one-call classification preview (#974). The sample,
// candidate categories and merchant are server constants: callers can only
// confirm the displayed request and its config version.
const (
	AIClassificationSampleMerchant       = "Example Coffee"
	AIClassificationSampleBudgetMicroUSD = 10_000 // $0.01 per confirmed call
)

var sampleCategorizationOptions = []categorization.CategoryOption{
	{Slug: "coffee", Name: "Coffee"},
	{Slug: "groceries", Name: "Groceries"},
}

func sampleCategorizationCandidate() categorization.Candidate {
	merchant := AIClassificationSampleMerchant
	return categorization.Candidate{
		Ref:          0,
		MerchantName: &merchant,
		Count:        1,
		AmountSign:   categorization.AmountSignDebit,
	}
}

func sampleCategoryOption(slug string) (categorization.CategoryOption, bool) {
	for _, o := range sampleCategorizationOptions {
		if o.Slug == slug {
			return o, true
		}
	}
	return categorization.CategoryOption{}, false
}

var (
	ErrAISampleConfirmRequired    = errors.New("confirm the fixed test classification before sending")
	ErrAISampleBusy               = errors.New("a test classification is already in progress; wait for it to finish")
	ErrAISampleUnavailable        = errors.New("the saved categorization target cannot run the fixed test")
	ErrAISamplePricingUnavailable = errors.New("the saved categorization target has no verified price; nothing was sent")
	ErrAISampleBudgetExceeded     = errors.New("the test classification could cost more than the $0.01 limit; nothing was sent")
	ErrAISampleTimeout            = errors.New("the test request timed out; it may have been charged and was not retried")
	ErrAISampleInvalidResponse    = errors.New("the test response was not a single valid classification; it may have been charged and was not retried")
	ErrAISamplePossiblyCharged    = errors.New("the test request failed; it may have been charged if it reached the provider and was not retried")
	ErrAISampleCancelled          = errors.New("the test request was cancelled; it may have been charged if it reached the provider and was not retried")
)

type AIClassificationSampleInput struct {
	Confirm               bool
	ExpectedConfigVersion string
}

// AIClassificationSamplePreview is the only data returned from a successful
// preview. CategoryName comes from the fixed server options, never from the
// model response.
type AIClassificationSamplePreview struct {
	Success      bool    `json:"success"`
	CategorySlug string  `json:"category_slug"`
	CategoryName string  `json:"category_name"`
	Confidence   float64 `json:"confidence"`
	Reason       string  `json:"reason,omitempty"`
}

// ClassificationSampleKit wires the existing categorizer factory and request
// payload builder from the ai package (which imports service, so it cannot be
// called directly here). Production uses ai.NewPatternCategorizerWithTransport
// and ai.CategorizeRequestBound; tests may replace Transport.
type ClassificationSampleKit struct {
	NewCategorizer func(*ResolvedProvider, http.RoundTripper) (categorization.Categorizer, error)
	RequestBound   func(*ResolvedProvider, []categorization.Candidate, []categorization.CategoryOption) (int, int, error)
	Transport      http.RoundTripper
}

// WithClassificationSample wires the isolated categorizer used only by the
// synthetic preview method.
func (s *GlobalAISettingsService) WithClassificationSample(kit ClassificationSampleKit) *GlobalAISettingsService {
	s.sampleKit = &kit
	return s
}

// WithClassificationSamplePricing replaces the price table or per-call limit
// for isolated tests. Production leaves both unset and uses
// categorization.ModelPrice with AIClassificationSampleBudgetMicroUSD.
func (s *GlobalAISettingsService) WithClassificationSamplePricing(price func(provider, model string) (categorization.Price, bool), budgetMicroUSD int64) *GlobalAISettingsService {
	s.samplePrice = price
	s.sampleBudgetMicroUSD = budgetMicroUSD
	return s
}

// One preview may be in flight per process; a concurrent confirmation is
// refused before any snapshot read or provider request.
var aiClassificationSampleGate sync.Mutex

func exactOfficialOpenAISampleEndpoint(endpoint string) bool {
	raw := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if raw != defaultOpenAIBaseURL {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "https" && u.Host == "api.openai.com" && u.User == nil && u.Path == "/v1" && u.RawQuery == "" && u.Fragment == ""
}

// aiClassificationSampleCostMicro prices input and output tokens in integer
// micro-dollars, rounding each component and the rate up. ok is false when a
// rate is missing, invalid or too large to price safely.
func aiClassificationSampleCostMicro(price categorization.Price, inputTokens, outputTokens int) (int64, bool) {
	if inputTokens <= 0 || outputTokens <= 0 {
		return 0, false
	}
	for _, rate := range []float64{price.InputPerMillion, price.OutputPerMillion} {
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 1e12 {
			return 0, false
		}
	}
	cost := func(tokens int, ratePerMillion float64) (int64, bool) {
		microPerMillion := math.Ceil(ratePerMillion * 1_000_000)
		if microPerMillion <= 0 {
			return 0, true
		}
		if microPerMillion > float64(math.MaxInt64/1_000_000) {
			return 0, false
		}
		p := int64(microPerMillion)
		if p > (math.MaxInt64-999_999)/int64(tokens) {
			return 0, false
		}
		return (int64(tokens)*p + 999_999) / 1_000_000, true
	}
	in, ok := cost(inputTokens, price.InputPerMillion)
	if !ok {
		return 0, false
	}
	out, ok := cost(outputTokens, price.OutputPerMillion)
	if !ok {
		return 0, false
	}
	if in > math.MaxInt64-out {
		return 0, false
	}
	return in + out, true
}

func aiClassificationSampleFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ErrAISampleCancelled
	}
	switch {
	case errors.Is(err, AnalysisTimeout):
		return ErrAISampleTimeout
	case errors.Is(err, AnalysisInvalid), errors.Is(err, AnalysisTruncated):
		return ErrAISampleInvalidResponse
	default:
		return ErrAISamplePossiblyCharged
	}
}

func samplePreviewReason(reason string) string {
	reason = strings.TrimSpace(reason)
	runes := []rune(reason)
	if len(runes) > 280 {
		return string(runes[:280])
	}
	return reason
}

// PreviewCategorizationSample runs one fixed synthetic merchant through the
// real categorization request/response path for the saved global
// categorization target. It only reads settings and the user's admin flag:
// no ledger, category, import or verdict-cache rows are read or written.
func (s *GlobalAISettingsService) PreviewCategorizationSample(ctx context.Context, userID int64, in AIClassificationSampleInput) (*AIClassificationSamplePreview, error) {
	if _, err := s.requireAdmin(ctx, userID); err != nil {
		if ctx.Err() != nil {
			return nil, ErrAISampleCancelled
		}
		return nil, err
	}
	if !in.Confirm {
		return nil, ErrAISampleConfirmRequired
	}
	if s.sampleKit == nil || s.sampleKit.NewCategorizer == nil || s.sampleKit.RequestBound == nil {
		return nil, ErrAISampleUnavailable
	}
	if !aiClassificationSampleGate.TryLock() {
		return nil, ErrAISampleBusy
	}
	defer aiClassificationSampleGate.Unlock()

	p, version, err := s.ResolveSnapshot(ctx, model.AIUseCaseCategorization, in.ExpectedConfigVersion)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ErrAISampleCancelled
		}
		return nil, err
	}
	if p == nil || p.Since == nil {
		return nil, ErrAISampleUnavailable
	}
	if p.Provider != "openai" || p.Model != "gpt-6-luna" || !exactOfficialOpenAISampleEndpoint(p.Endpoint) || p.Token == "" {
		return nil, ErrAISampleUnavailable
	}

	priceFn := s.samplePrice
	if priceFn == nil {
		priceFn = categorization.ModelPrice
	}
	price, priced := priceFn(p.Provider, p.Model)
	if !priced {
		return nil, ErrAISamplePricingUnavailable
	}
	candidates := []categorization.Candidate{sampleCategorizationCandidate()}
	inputTokens, outputTokens, err := s.sampleKit.RequestBound(p, candidates, sampleCategorizationOptions)
	if err != nil || inputTokens <= 0 || outputTokens <= 0 {
		return nil, ErrAISamplePricingUnavailable
	}
	costMicro, costOK := aiClassificationSampleCostMicro(price, inputTokens, outputTokens)
	if !costOK {
		return nil, ErrAISamplePricingUnavailable
	}
	budget := s.sampleBudgetMicroUSD
	if budget <= 0 {
		budget = AIClassificationSampleBudgetMicroUSD
	}
	if costMicro > budget {
		return nil, ErrAISampleBudgetExceeded
	}

	// Re-check the current administrator, saved version and enabled state
	// immediately before dispatch, then send with the snapshot resolved above.
	if ctx.Err() != nil {
		return nil, ErrAISampleCancelled
	}
	if _, err := s.requireAdmin(ctx, userID); err != nil {
		if ctx.Err() != nil {
			return nil, ErrAISampleCancelled
		}
		return nil, err
	}
	snap, err := s.readSnapshot(ctx, 0, false)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ErrAISampleCancelled
		}
		return nil, err
	}
	if snap.version != version {
		return nil, ErrAIRevisionConflict
	}
	enabled := false
	for _, u := range snap.uses {
		if u.Key == model.AIUseCaseCategorization && u.ConnectionID != nil && u.ActiveSince != nil {
			enabled = true
		}
	}
	if !enabled {
		return nil, ErrAISampleUnavailable
	}

	categorizer, err := s.sampleKit.NewCategorizer(p, s.sampleKit.Transport)
	if err != nil {
		return nil, ErrAISampleUnavailable
	}
	verdicts, err := categorizer.Categorize(ctx, candidates, sampleCategorizationOptions)
	if err != nil {
		return nil, aiClassificationSampleFailure(ctx, err)
	}
	if len(verdicts) != 1 {
		return nil, ErrAISampleInvalidResponse
	}
	v := verdicts[0]
	option, known := sampleCategoryOption(v.CategorySlug)
	if !known || v.Ref != 0 || v.Confidence < 0 || v.Confidence > 1 || math.IsNaN(v.Confidence) {
		return nil, ErrAISampleInvalidResponse
	}
	return &AIClassificationSamplePreview{
		Success:      true,
		CategorySlug: option.Slug,
		CategoryName: option.Name,
		Confidence:   v.Confidence,
		Reason:       samplePreviewReason(v.Reason),
	}, nil
}
