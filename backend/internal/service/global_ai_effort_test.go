package service_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

type fakeModelCatalogReader struct {
	catalog     categorization.ModelCatalog
	err         error
	calls       int
	gotProtocol string
	gotEndpoint string
	gotToken    string
}

func (r *fakeModelCatalogReader) ReadModelCatalog(_ context.Context, protocol, endpoint, token string) (categorization.ModelCatalog, error) {
	r.calls++
	r.gotProtocol, r.gotEndpoint, r.gotToken = protocol, endpoint, token
	if r.err != nil {
		return categorization.ModelCatalog{}, r.err
	}
	return r.catalog, nil
}

func catalogFor(models map[string][]string) categorization.ModelCatalog {
	caps := make(map[string]categorization.ModelCapability, len(models))
	ids := make([]string, 0, len(models))
	for id, options := range models {
		ids = append(ids, id)
		caps[id] = categorization.ModelCapability{Effort: categorization.SupportedEffortCapability(options...)}
	}
	return categorization.NormalizeModelCatalog(categorization.ModelCatalog{Models: ids, Capabilities: caps})
}

// TestGlobalAIUseCaseEffortCapabilities checks the server-owned contract for a
// model outside every built-in name list: metadata from the existing
// connection authorizes a new protocol level without a code release, invalid
// or unknown values are rejected, and an unchanged saved choice survives a
// later metadata outage.
func TestGlobalAIUseCaseEffortCapabilities(t *testing.T) {
	g := sampleDB(t)
	transport := sampleRTFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("save validation unexpectedly sent an inference request")
		return nil, nil
	})
	svc, uid := sampleNewService(t, g, transport, nil, 0)
	reader := &fakeModelCatalogReader{catalog: catalogFor(map[string][]string{
		"future-model": {"minimal", "xhigh", "max", "future-level"},
	})}
	svc.WithModelCatalogReader(reader)
	ctx := t.Context()
	conn, err := svc.CreateConnection(ctx, uid, service.CreateAIConnectionInput{
		Name: "Proxy", Protocol: "claude", Endpoint: "https://proxy.example.test/v1/messages", APIKey: "sk-reader-secret",
	})
	if err != nil {
		t.Fatal(err)
	}

	future := "future-level"
	view, err := svc.SaveUseCase(ctx, uid, model.AIUseCasePersonalQA, service.SaveAIUseCaseInput{
		ConnectionID: &conn.ID, Model: "future-model", Effort: &future,
	})
	if err != nil {
		t.Fatalf("SaveUseCase future level: %v", err)
	}
	if reader.calls != 1 || reader.gotProtocol != "claude" || reader.gotEndpoint != "https://proxy.example.test/v1/messages" || reader.gotToken != "sk-reader-secret" {
		t.Fatalf("reader call = calls %d protocol %q endpoint %q token %q", reader.calls, reader.gotProtocol, reader.gotEndpoint, reader.gotToken)
	}
	uc := useCaseViewForTest(view, model.AIUseCasePersonalQA)
	if uc == nil || uc.Effort == nil || *uc.Effort != future {
		t.Fatalf("saved use case = %+v", uc)
	}
	resolved, err := svc.Resolve(ctx, model.AIUseCasePersonalQA)
	if err != nil || resolved == nil || resolved.Effort != future || resolved.Model != "future-model" {
		t.Fatalf("resolved = %+v, err=%v", resolved, err)
	}

	// An unknown model or a level not returned by this connection is rejected
	// even if it is a level another protocol/model supports.
	high := "high"
	if _, err := svc.SaveUseCase(ctx, uid, model.AIUseCaseHouseholdQA, service.SaveAIUseCaseInput{
		ConnectionID: &conn.ID, Model: "future-model", Effort: &high,
	}); !errors.Is(err, service.ErrReasoningEffort) {
		t.Fatalf("unsupported level err = %v, want ErrReasoningEffort", err)
	}
	if _, err := svc.SaveUseCase(ctx, uid, model.AIUseCaseHouseholdQA, service.SaveAIUseCaseInput{
		ConnectionID: &conn.ID, Model: "unknown-model", Effort: &future,
	}); !errors.Is(err, service.ErrReasoningEffort) {
		t.Fatalf("unknown model level err = %v, want ErrReasoningEffort", err)
	}

	// All four use cases resolve their own saved depth independently.
	for _, key := range []string{model.AIUseCaseCategorization, model.AIUseCaseStatementExtraction, model.AIUseCaseHouseholdQA} {
		if _, err := svc.SaveUseCase(ctx, uid, key, service.SaveAIUseCaseInput{
			ConnectionID: &conn.ID, Model: "future-model", Effort: &future, Confirm: true,
		}); err != nil {
			t.Fatalf("SaveUseCase %s: %v", key, err)
		}
		p, err := svc.Resolve(ctx, key)
		if err != nil || p == nil || p.Effort != future {
			t.Fatalf("Resolve %s = %+v, err=%v", key, p, err)
		}
	}

	// A metadata outage blocks a changed target with an explicit level, but
	// re-saving the unchanged saved target/effort still succeeds and preserves
	// the stored value instead of clearing or downgrading it.
	current, err := svc.Get(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	cat := useCaseViewForTest(current, model.AIUseCaseCategorization)
	if cat == nil {
		t.Fatal("categorization view missing")
	}
	reader.err = errors.New("provider metadata down")
	again, err := svc.SaveUseCase(ctx, uid, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{
		ConnectionID: &conn.ID, Model: "future-model", Effort: &future, ExpectedRevision: cat.Revision, Confirm: true,
	})
	if err != nil {
		t.Fatalf("unchanged save during outage: %v", err)
	}
	if got := useCaseViewForTest(again, model.AIUseCaseCategorization); got == nil || got.Effort == nil || *got.Effort != future {
		t.Fatalf("unchanged save changed effort: %+v", got)
	}
	if _, err := svc.SaveUseCase(ctx, uid, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{
		ConnectionID: &conn.ID, Model: "future-model-2", Effort: &future, ExpectedRevision: cat.Revision + 1, Confirm: true,
	}); !errors.Is(err, service.ErrAIModelListUnavailable) {
		t.Fatalf("changed target during outage err = %v, want ErrAIModelListUnavailable", err)
	}
}

func useCaseViewForTest(v *service.GlobalAISettingsView, key string) *service.GlobalAIUseCaseView {
	if v == nil {
		return nil
	}
	for i := range v.UseCases {
		if v.UseCases[i].Key == key {
			cp := v.UseCases[i]
			return &cp
		}
	}
	return nil
}

func TestOpenAIEffortDocsExactCoverage(t *testing.T) {
	sol := categorization.OpenAIEffortCapability("gpt-6.2-sol")
	if sol.Status != categorization.EffortStatusSupported || sol.Supports(categorization.EffortNone) || !slices.Equal(sol.Options, []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Fatalf("gpt-6.2-sol capability = %+v", sol)
	}
	for _, id := range []string{"gpt-6-luna", "gpt-6.2-sol", "gpt-6.1-terra", "gpt-5.6", "gpt-5.5", "gpt-5.4-mini", "gpt-5.2"} {
		cap := categorization.OpenAIEffortCapability(id)
		if cap.Status != categorization.EffortStatusSupported || len(cap.Options) == 0 {
			t.Fatalf("%s capability = %+v", id, cap)
		}
	}
	for _, id := range []string{"gpt-6.2-sol-preview", "gpt-6.2", "custom/gpt-6-luna", "gpt-5.5-pro"} {
		if cap := categorization.OpenAIEffortCapability(id); cap.Status != categorization.EffortStatusUnknown || len(cap.Options) != 0 {
			t.Fatalf("non-exact id %q = %+v", id, cap)
		}
	}
}

// TestGlobalAIReanalysisEstimateUsesSavedEffort checks a newer server-approved
// level reaches the re-analysis estimate, its priced token allowance, and the
// matching execution key without a static model-name table.
func TestGlobalAIReanalysisEstimateUsesSavedEffort(t *testing.T) {
	_, uid, acct, _, g := newRuleApplySvc(t)
	if err := g.Model(&model.User{}).Where("id = ?", uid).Update("is_admin", true).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = g.Exec("DELETE FROM ai_use_cases").Error
		_ = g.Exec("DELETE FROM ai_connections").Error
	})
	_ = g.Exec("DELETE FROM ai_use_cases").Error
	_ = g.Exec("DELETE FROM ai_connections").Error
	box, err := crypto.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	global := service.NewGlobalAISettingsService(
		repository.NewGlobalAISettingsRepository(g),
		repository.NewUserSettingsRepository(g),
		repository.NewUserRepository(g),
		box,
	).WithDB(g)
	ctx := t.Context()
	conn, err := global.CreateConnection(ctx, uid, service.CreateAIConnectionInput{
		Name: "Official", Protocol: "openai", Endpoint: "https://api.openai.com/v1", APIKey: "fixture-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	level := categorization.EffortXHigh
	if _, err := global.SaveUseCase(ctx, uid, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{
		ConnectionID: &conn.ID, Model: "gpt-6-luna", Effort: &level, Confirm: true,
	}); err != nil {
		t.Fatal(err)
	}
	fake := &fakeCategorizer{respond: groceryAnswer}
	svc := service.NewCategorizationRuleService(
		repository.NewCategorizationRuleRepository(g),
		repository.NewCategoryRepository(g),
	).WithBulkApply(repository.NewTransactionRepository(g), g).WithVerdictThreshold(.6).
		WithGlobalPatterns(global, func(*service.ResolvedProvider) (categorization.Categorizer, error) { return fake, nil }, 20)
	mkTxn(t, g, uid, acct, merchant("Cafe"))
	start, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || start.Estimate == nil || start.ReanalyzeSince == nil {
		t.Fatalf("organize start = %+v, err=%v", start, err)
	}
	e := start.Estimate
	if e.Effort != level || e.Calls != 2 || e.OutputTokens != categorization.EstimatedOutputPerPattern+2*categorization.ReasoningAllowance(level)+categorization.EstimatedCategoryReviewOutput || e.USD == nil || *e.USD <= 0 {
		t.Fatalf("estimate = %+v, want effort %s and priced allowance", e, level)
	}
	run, err := svc.Organize(ctx, uid, true, service.PatternRequest{
		Reanalyze: true, Since: start.ReanalyzeSince, Analyze: true, AnalysisKey: start.AnalysisKey,
	})
	if err != nil || run.Calls != 1 || fake.calls != 1 {
		t.Fatalf("execution = %+v, fake calls=%d, err=%v", run, fake.calls, err)
	}
}
