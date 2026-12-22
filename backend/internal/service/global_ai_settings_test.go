package service_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// aiSettingsFixture is the settings service inside a rolled-back transaction,
// with an administrator and no connections.
func aiSettingsFixture(t *testing.T) (*service.GlobalAISettingsService, *gorm.DB, int64) {
	t.Helper()
	g := openTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	for _, table := range []string{"ai_use_cases", "ai_connections"} {
		if err := g.Exec("DELETE FROM " + table).Error; err != nil {
			t.Fatal(err)
		}
	}
	key := sha256.Sum256([]byte("synthetic-ai-settings"))
	box, err := crypto.NewSecretBox(key[:])
	if err != nil {
		t.Fatal(err)
	}
	admin := model.User{
		Email: fmt.Sprintf("ai-settings-%d@example.test", time.Now().UnixNano()), PasswordHash: "x", IsAdmin: true,
		PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, g), LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	if err := g.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	svc := service.NewGlobalAISettingsService(g, box).WithClassificationSample(ai.NewPatternCategorizerWithTransport, nil)
	return svc, g, admin.ID
}

func saveAIUseCase(t *testing.T, svc *service.GlobalAISettingsService, uid int64, key, protocol, endpoint, modelID, effort string) int64 {
	t.Helper()
	conn, err := svc.CreateConnection(t.Context(), uid, service.CreateAIConnectionInput{Name: protocol + " " + key, Protocol: protocol, Endpoint: endpoint, APIKey: "synthetic-key"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveUseCase(t.Context(), uid, key, service.SaveAIUseCaseInput{ConnectionID: &conn.ID, Model: modelID, Effort: &effort}); err != nil {
		t.Fatal(err)
	}
	return conn.ID
}

// Each use case resolves to its own saved connection, model and depth, and a
// depth this version has never heard of reaches the provider as saved.
func TestAIUseCaseRouting(t *testing.T) {
	svc, _, uid := aiSettingsFixture(t)
	depths := map[string]string{
		model.AIUseCaseCategorization:      "high",
		model.AIUseCaseStatementExtraction: "",
		model.AIUseCasePersonalQA:          "future-level",
		model.AIUseCaseHouseholdQA:         "",
	}
	for key, depth := range depths {
		saveAIUseCase(t, svc, uid, key, "openai", "https://"+strings.ReplaceAll(key, "_", "-")+".example.test/v1", "model-for-"+key, depth)
	}
	for key, depth := range depths {
		p, err := svc.Resolve(t.Context(), key)
		if err != nil || p == nil || p.Model != "model-for-"+key || p.Effort != depth || p.Token != "synthetic-key" ||
			p.Host != strings.ReplaceAll(key, "_", "-")+".example.test" {
			t.Fatalf("%s resolves to %+v, err=%v", key, p, err)
		}
	}

	before, err := svc.ResolveCategorization(t.Context())
	if err != nil || before.Since == nil {
		t.Fatalf("categorization=%+v err=%v", before, err)
	}
	if _, err := svc.SaveUseCase(t.Context(), uid, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{ConnectionID: &before.ConnectionID, Model: "another-model"}); err != nil {
		t.Fatal(err)
	}
	after, err := svc.ResolveCategorization(t.Context())
	if err != nil || after.Model != "another-model" || after.Effort != "" || after.Since == nil || !after.Since.Equal(*before.Since) {
		t.Fatalf("a model switch must keep the start: before=%+v after=%+v err=%v", before, after, err)
	}
	if _, err := svc.SaveUseCase(t.Context(), uid, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{}); err != nil {
		t.Fatal(err)
	}
	if off, err := svc.ResolveCategorization(t.Context()); err != nil || off != nil {
		t.Fatalf("turned off = %+v, err=%v", off, err)
	}
}

// The test classification works with whatever connection, model and depth are
// saved, and sends only the made-up merchant.
func TestClassificationSampleAnyTarget(t *testing.T) {
	verdict := `{"verdicts":[{"ref":0,"category_slug":"coffee","confidence":0.97,"reason":"Coffee in the name"}]}`
	envelopes := map[string]any{
		"openai": map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": verdict}, "finish_reason": "stop"}}},
		"claude": map[string]any{"content": []any{map[string]any{"type": "text", "text": verdict}}, "stop_reason": "end_turn"},
		"ollama": map[string]any{"message": map[string]any{"role": "assistant", "content": verdict}, "done": true, "done_reason": "stop"},
	}
	for _, tc := range []struct{ protocol, model, effort, path string }{
		{"openai", "unpriced-model", "", "/custom/v1/chat/completions"},
		{"openai", "future-model", "future-level", "/custom/v1/chat/completions"},
		{"claude", "claude-any", "high", "/custom/v1/messages"},
		{"ollama", "local-model", "", "/custom/v1/api/chat"},
	} {
		t.Run(tc.protocol+" "+tc.model, func(t *testing.T) {
			svc, g, uid := aiSettingsFixture(t)
			var calls int
			var path, body string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				calls, path, body = calls+1, r.URL.Path, string(raw)
				_ = json.NewEncoder(w).Encode(envelopes[tc.protocol])
			}))
			defer upstream.Close()
			endpoint := upstream.URL + "/custom/v1"
			if tc.protocol == "claude" {
				endpoint += "/messages"
			}
			saveAIUseCase(t, svc, uid, model.AIUseCaseCategorization, tc.protocol, endpoint, tc.model, tc.effort)
			acct := model.Account{UserID: uid, Name: "Private account", InstitutionSlug: "fixture", AccountType: "checking", PrimaryQuoteAssetID: testutil.LookupUSDAssetID(t, g), IsActive: true}
			if err := g.Create(&acct).Error; err != nil {
				t.Fatal(err)
			}
			mkTxn(t, g, uid, acct.ID, func(t *model.Transaction) { t.MerchantName = new("Private Merchant") })

			got, err := svc.PreviewCategorizationSample(t.Context(), uid)
			if err != nil || got.CategorySlug != "coffee" || got.CategoryName != "Coffee" || got.Confidence != .97 || got.Reason == "" {
				t.Fatalf("sample=%+v err=%v", got, err)
			}
			if calls != 1 || path != tc.path || !strings.Contains(body, `"model":"`+tc.model+`"`) || !strings.Contains(body, tc.effort) {
				t.Fatalf("calls=%d path=%q body=%s", calls, path, body)
			}
			if !strings.Contains(body, service.AIClassificationSampleMerchant) || strings.Contains(body, "Private") {
				t.Fatalf("the test must send only the made-up merchant: %s", body)
			}
		})
	}
}

func TestClassificationSampleFailures(t *testing.T) {
	reply := func(content string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}, "finish_reason": "stop"}}})
		}
	}
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		want    error
	}{
		"unusable answer":  {reply("not a classification"), service.ErrAISampleInvalidResponse},
		"unknown category": {reply(`{"verdicts":[{"ref":0,"category_slug":"rent","confidence":0.9}]}`), service.ErrAISampleInvalidResponse},
		"provider timeout": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGatewayTimeout) }, service.ErrAISampleTimeout},
		"rejected key":     {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }, service.ErrAISampleFailed},
	} {
		t.Run(name, func(t *testing.T) {
			svc, _, uid := aiSettingsFixture(t)
			upstream := httptest.NewServer(tc.handler)
			defer upstream.Close()
			saveAIUseCase(t, svc, uid, model.AIUseCaseCategorization, "openai", upstream.URL+"/v1", "any-model", "")
			if got, err := svc.PreviewCategorizationSample(t.Context(), uid); !errors.Is(err, tc.want) || got != nil {
				t.Fatalf("sample=%+v err=%v, want %v", got, err, tc.want)
			}
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		svc, _, uid := aiSettingsFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			cancel()
			<-r.Context().Done()
		}))
		defer upstream.Close()
		saveAIUseCase(t, svc, uid, model.AIUseCaseCategorization, "openai", upstream.URL+"/v1", "any-model", "")
		if got, err := svc.PreviewCategorizationSample(ctx, uid); !errors.Is(err, service.ErrAISampleCancelled) || got != nil {
			t.Fatalf("sample=%+v err=%v", got, err)
		}
	})
	t.Run("turned off", func(t *testing.T) {
		svc, _, uid := aiSettingsFixture(t)
		if got, err := svc.PreviewCategorizationSample(t.Context(), uid); !errors.Is(err, service.ErrCategorizationSettings) || got != nil {
			t.Fatalf("sample=%+v err=%v", got, err)
		}
	})
}
