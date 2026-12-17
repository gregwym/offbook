package service_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type sampleRTFunc func(*http.Request) (*http.Response, error)

func (f sampleRTFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func sampleChatResponse(content string) *http.Response {
	body, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
	})
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}
}

const sampleValidContent = `{"verdicts":[{"ref":0,"category_slug":"coffee","confidence":0.97,"reason":"Example Coffee is a coffee shop"}]}`

func sampleNewService(t *testing.T, g *gorm.DB, transport http.RoundTripper, price func(string, string) (categorization.Price, bool), budgetMicro int64) (*service.GlobalAISettingsService, int64) {
	t.Helper()
	if err := g.Exec("DELETE FROM ai_use_cases").Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Exec("DELETE FROM ai_connections").Error; err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("synthetic-sample-session"))
	box, err := crypto.NewSecretBox(sum[:])
	if err != nil {
		t.Fatal(err)
	}
	usd := testutil.LookupUSDAssetID(t, g)
	admin := model.User{
		Email: fmt.Sprintf("sample-svc-%d@example.test", time.Now().UnixNano()), PasswordHash: "x", IsAdmin: true,
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	if err := g.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	svc := service.NewGlobalAISettingsService(
		repository.NewGlobalAISettingsRepository(g),
		repository.NewUserSettingsRepository(g),
		repository.NewUserRepository(g),
		box,
	).WithDB(g).WithClassificationSample(service.ClassificationSampleKit{
		NewCategorizer: ai.NewPatternCategorizerWithTransport,
		RequestBound:   ai.CategorizeRequestBound,
		Transport:      transport,
	})
	if price != nil || budgetMicro != 0 {
		svc.WithClassificationSamplePricing(price, budgetMicro)
	}
	return svc, admin.ID
}

func sampleConfigure(t *testing.T, svc *service.GlobalAISettingsService, uid int64, endpoint, modelID string, effort *string) string {
	t.Helper()
	ctx := t.Context()
	conn, err := svc.CreateConnection(ctx, uid, service.CreateAIConnectionInput{Name: "Sample", Protocol: "openai", Endpoint: endpoint, APIKey: "sk-sample-secret-key"})
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	if _, err := svc.SaveUseCase(ctx, uid, model.AIUseCaseCategorization, service.SaveAIUseCaseInput{
		ConnectionID: &conn.ID, Model: modelID, Effort: effort, ExpectedRevision: 0, Confirm: true,
	}); err != nil {
		t.Fatalf("SaveUseCase: %v", err)
	}
	view, err := svc.Get(ctx, uid)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return view.Version
}

func sampleDB(t *testing.T) *gorm.DB {
	t.Helper()
	g := openTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	return g
}

func TestAIClassificationSampleBudget(t *testing.T) {
	ctx := t.Context()
	medium := "medium"
	high := "high"
	official := "https://api.openai.com/v1"

	t.Run("at budget limit sends once", func(t *testing.T) {
		g := sampleDB(t)
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			return sampleChatResponse(sampleValidContent), nil
		})
		// Medium output cap is 8192 tokens; at $0.50/M that is exactly
		// 4096 micro-dollars. A free input rate isolates the exact limit.
		price := func(string, string) (categorization.Price, bool) {
			return categorization.Price{InputPerMillion: 0, OutputPerMillion: 0.50}, true
		}
		svc, uid := sampleNewService(t, g, transport, price, 4096)
		version := sampleConfigure(t, svc, uid, official, "gpt-6-luna", &medium)
		preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if err != nil || preview == nil || !preview.Success || preview.CategorySlug != "coffee" || preview.CategoryName != "Coffee" {
			t.Fatalf("preview=%+v err=%v", preview, err)
		}
		if got := requests.Load(); got != 1 {
			t.Fatalf("requests = %d, want 1", got)
		}
	})

	t.Run("above budget limit blocked before any request", func(t *testing.T) {
		g := sampleDB(t)
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			return sampleChatResponse(sampleValidContent), nil
		})
		price := func(string, string) (categorization.Price, bool) {
			return categorization.Price{InputPerMillion: 0, OutputPerMillion: 0.50}, true
		}
		svc, uid := sampleNewService(t, g, transport, price, 4095)
		version := sampleConfigure(t, svc, uid, official, "gpt-6-luna", &medium)
		preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if !errors.Is(err, service.ErrAISampleBudgetExceeded) || preview != nil {
			t.Fatalf("preview=%+v err=%v, want ErrAISampleBudgetExceeded", preview, err)
		}
		if got := requests.Load(); got != 0 {
			t.Fatalf("requests = %d, want 0", got)
		}
	})

	t.Run("missing price blocked before any request", func(t *testing.T) {
		g := sampleDB(t)
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			return sampleChatResponse(sampleValidContent), nil
		})
		price := func(string, string) (categorization.Price, bool) { return categorization.Price{}, false }
		svc, uid := sampleNewService(t, g, transport, price, 0)
		version := sampleConfigure(t, svc, uid, official, "gpt-6-luna", &medium)
		preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if !errors.Is(err, service.ErrAISamplePricingUnavailable) || preview != nil {
			t.Fatalf("preview=%+v err=%v, want ErrAISamplePricingUnavailable", preview, err)
		}
		if got := requests.Load(); got != 0 {
			t.Fatalf("requests = %d, want 0", got)
		}
	})

	for i, endpoint := range []string{
		"https://api.openai.com.evil.test/v1",
		"http://api.openai.com/v1",
		"https://api.openai.com/v2",
	} {
		endpoint := endpoint
		t.Run(fmt.Sprintf("non-official endpoint %d blocked before any request", i+1), func(t *testing.T) {
			g := sampleDB(t)
			var requests atomic.Int64
			transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
				requests.Add(1)
				return sampleChatResponse(sampleValidContent), nil
			})
			svc, uid := sampleNewService(t, g, transport, nil, 0)
			version := sampleConfigure(t, svc, uid, endpoint, "gpt-6-luna", &medium)
			preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
			if !errors.Is(err, service.ErrAISampleUnavailable) || preview != nil {
				t.Fatalf("%s: preview=%+v err=%v, want ErrAISampleUnavailable", endpoint, preview, err)
			}
			if got := requests.Load(); got != 0 {
				t.Fatalf("%s: requests = %d, want 0", endpoint, got)
			}
		})
	}

	t.Run("unpriced model blocked before any request", func(t *testing.T) {
		g := sampleDB(t)
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			return sampleChatResponse(sampleValidContent), nil
		})
		svc, uid := sampleNewService(t, g, transport, nil, 0)
		version := sampleConfigure(t, svc, uid, official, "gpt-4o-mini", nil)
		preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if !errors.Is(err, service.ErrAISampleUnavailable) || preview != nil {
			t.Fatalf("preview=%+v err=%v, want ErrAISampleUnavailable", preview, err)
		}
		if got := requests.Load(); got != 0 {
			t.Fatalf("requests = %d, want 0", got)
		}
	})

	t.Run("reasoning output cap is priced at the saved depth", func(t *testing.T) {
		// At $2/M output, Medium's 8192-token cap costs $0.016384, above
		// the default $0.01 limit even with free input. Ignoring reasoning
		// output would wrongly allow it.
		g := sampleDB(t)
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			return sampleChatResponse(sampleValidContent), nil
		})
		price := func(string, string) (categorization.Price, bool) {
			return categorization.Price{InputPerMillion: 0, OutputPerMillion: 2.0}, true
		}
		svc, uid := sampleNewService(t, g, transport, price, 0)
		version := sampleConfigure(t, svc, uid, official, "gpt-6-luna", &medium)
		preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if !errors.Is(err, service.ErrAISampleBudgetExceeded) || preview != nil {
			t.Fatalf("preview=%+v err=%v, want ErrAISampleBudgetExceeded", preview, err)
		}
		if got := requests.Load(); got != 0 {
			t.Fatalf("requests = %d, want 0", got)
		}
	})

	t.Run("deeper effort raises priced output cap", func(t *testing.T) {
		g := sampleDB(t)
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			return sampleChatResponse(sampleValidContent), nil
		})
		price := func(string, string) (categorization.Price, bool) {
			return categorization.Price{InputPerMillion: 0, OutputPerMillion: 0.50}, true
		}
		// High output cap is 16384 tokens = 8192 micro-dollars, above 5000.
		svc, uid := sampleNewService(t, g, transport, price, 5000)
		version := sampleConfigure(t, svc, uid, official, "gpt-6-luna", &high)
		preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if !errors.Is(err, service.ErrAISampleBudgetExceeded) || preview != nil {
			t.Fatalf("preview=%+v err=%v, want ErrAISampleBudgetExceeded", preview, err)
		}
		if got := requests.Load(); got != 0 {
			t.Fatalf("requests = %d, want 0", got)
		}
	})
}

func TestAIClassificationSampleFailure(t *testing.T) {
	ctx := t.Context()
	medium := "medium"
	official := "https://api.openai.com/v1"

	setup := func(t *testing.T, transport http.RoundTripper) (*service.GlobalAISettingsService, int64, string) {
		t.Helper()
		g := sampleDB(t)
		svc, uid := sampleNewService(t, g, transport, nil, 0)
		version := sampleConfigure(t, svc, uid, official, "gpt-6-luna", &medium)
		return svc, uid, version
	}

	t.Run("concurrent confirmation is refused while one is in flight", func(t *testing.T) {
		var requests atomic.Int64
		entered := make(chan struct{})
		release := make(chan struct{})
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			close(entered)
			<-release
			return sampleChatResponse(sampleValidContent), nil
		})
		svc, uid, version := setup(t, transport)
		type result struct {
			preview *service.AIClassificationSamplePreview
			err     error
		}
		first := make(chan result, 1)
		go func() {
			p, err := svc.PreviewCategorizationSample(context.Background(), uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
			first <- result{p, err}
		}()
		<-entered
		secondPreview, secondErr := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if !errors.Is(secondErr, service.ErrAISampleBusy) || secondPreview != nil {
			t.Fatalf("second preview=%+v err=%v, want ErrAISampleBusy", secondPreview, secondErr)
		}
		if got := requests.Load(); got != 1 {
			t.Fatalf("requests while first in flight = %d, want 1", got)
		}
		close(release)
		got := <-first
		if got.err != nil || got.preview == nil || !got.preview.Success {
			t.Fatalf("first preview=%+v err=%v", got.preview, got.err)
		}
		if got := requests.Load(); got != 1 {
			t.Fatalf("total requests = %d, want 1", got)
		}
	})

	t.Run("cancelled before send makes no request", func(t *testing.T) {
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			return sampleChatResponse(sampleValidContent), nil
		})
		svc, uid, version := setup(t, transport)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		preview, err := svc.PreviewCategorizationSample(cancelled, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if !errors.Is(err, service.ErrAISampleCancelled) || preview != nil {
			t.Fatalf("preview=%+v err=%v, want ErrAISampleCancelled", preview, err)
		}
		if got := requests.Load(); got != 0 {
			t.Fatalf("requests = %d, want 0", got)
		}
	})

	t.Run("cancelled during request sends at most once and reports no success", func(t *testing.T) {
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		svc, uid, version := setup(t, transport)
		requestCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		var preview *service.AIClassificationSamplePreview
		var err error
		go func() {
			preview, err = svc.PreviewCategorizationSample(requestCtx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
			close(done)
		}()
		for requests.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("cancelled request did not return")
		}
		if !errors.Is(err, service.ErrAISampleCancelled) || preview != nil {
			t.Fatalf("preview=%+v err=%v, want ErrAISampleCancelled", preview, err)
		}
		if got := requests.Load(); got != 1 {
			t.Fatalf("requests = %d, want 1", got)
		}
	})

	t.Run("redirect is not followed", func(t *testing.T) {
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			return &http.Response{
				StatusCode: http.StatusTemporaryRedirect,
				Header:     http.Header{"Location": []string{"https://evil.example/next"}},
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Request:    r,
			}, nil
		})
		svc, uid, version := setup(t, transport)
		preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if !errors.Is(err, service.ErrAISamplePossiblyCharged) || preview != nil {
			t.Fatalf("preview=%+v err=%v, want ErrAISamplePossiblyCharged", preview, err)
		}
		if got := requests.Load(); got != 1 {
			t.Fatalf("requests = %d, want 1 (redirect must not be followed)", got)
		}
	})

	t.Run("timeout reports possibly charged without retry", func(t *testing.T) {
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			return nil, context.DeadlineExceeded
		})
		svc, uid, version := setup(t, transport)
		preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if !errors.Is(err, service.ErrAISampleTimeout) || preview != nil {
			t.Fatalf("preview=%+v err=%v, want ErrAISampleTimeout", preview, err)
		}
		if !strings.Contains(err.Error(), "may have been charged") && strings.Contains(err.Error(), "not retried") {
			t.Fatalf("timeout message = %q", err.Error())
		}
		if got := requests.Load(); got != 1 {
			t.Fatalf("requests = %d, want 1", got)
		}
	})

	t.Run("rate limit fails once without retry", func(t *testing.T) {
		var requests atomic.Int64
		transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
			requests.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit_exceeded"}}`)),
			}, nil
		})
		svc, uid, version := setup(t, transport)
		preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
		if !errors.Is(err, service.ErrAISamplePossiblyCharged) || preview != nil {
			t.Fatalf("preview=%+v err=%v, want ErrAISamplePossiblyCharged", preview, err)
		}
		if got := requests.Load(); got != 1 {
			t.Fatalf("requests = %d, want 1", got)
		}
	})

	cases := []struct {
		name    string
		content string
		status  int
		rawBody string
		wantErr error
	}{
		{name: "missing row", content: `{"verdicts":[]}`, status: http.StatusOK, wantErr: service.ErrAISampleInvalidResponse},
		{name: "multiple rows", content: `{"verdicts":[{"ref":0,"category_slug":"coffee","confidence":0.9},{"ref":0,"category_slug":"groceries","confidence":0.8}]}`, status: http.StatusOK, wantErr: service.ErrAISampleInvalidResponse},
		{name: "illegal classification", content: `{"verdicts":[{"ref":0,"category_slug":"travel","confidence":0.9}]}`, status: http.StatusOK, wantErr: service.ErrAISampleInvalidResponse},
		{name: "malformed provider body", rawBody: `{"choices":[{"message":{"content":"RAW-PROVIDER-SECRET-TEXT"},"finish_reason":"stop"}]}`, status: http.StatusOK, wantErr: service.ErrAISampleInvalidResponse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int64
			transport := sampleRTFunc(func(r *http.Request) (*http.Response, error) {
				requests.Add(1)
				if tc.rawBody != "" {
					return &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.rawBody))}, nil
				}
				return sampleChatResponse(tc.content), nil
			})
			svc, uid, version := setup(t, transport)
			preview, err := svc.PreviewCategorizationSample(ctx, uid, service.AIClassificationSampleInput{Confirm: true, ExpectedConfigVersion: version})
			if !errors.Is(err, tc.wantErr) || preview != nil {
				t.Fatalf("preview=%+v err=%v, want %v", preview, err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "sk-sample-secret-key") || strings.Contains(err.Error(), "RAW-PROVIDER-SECRET-TEXT") || strings.Contains(err.Error(), "Example Coffee") {
				t.Fatalf("error leaked secret or raw text: %q", err.Error())
			}
			if got := requests.Load(); got != 1 {
				t.Fatalf("requests = %d, want 1", got)
			}
		})
	}
}
