package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func TestClaudeModelCatalogPaginatesEffortAndThinking(t *testing.T) {
	var afters []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("x-api-key") != "key" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("request = %s %v", r.URL.Path, r.Header)
		}
		afters = append(afters, r.URL.Query().Get("after_id"))
		if r.URL.Query().Get("after_id") == "" {
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-future","capabilities":{"effort":{"supported":true,"low":{"supported":true},"minimal":{"supported":true},"high":{"supported":false},"max":{"supported":true},"xhigh":null},"thinking":{"supported":true,"types":{"adaptive":{"supported":true},"disabled":{"supported":false},"enabled":{"supported":true}}}}},{"id":"claude-opus-5-5","capabilities":{"effort":{"supported":true,"low":{"supported":true},"medium":{"supported":true},"high":{"supported":true},"xhigh":{"supported":true},"max":{"supported":true}},"thinking":{"supported":true,"types":{"adaptive":{"supported":true},"disabled":{"supported":false}}}}}],"has_more":true,"last_id":"claude-opus-5-5"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-haiku-5-5","capabilities":{"effort":{"supported":true,"low":{"supported":true},"medium":{"supported":true},"high":{"supported":true},"xhigh":{"supported":true},"max":{"supported":true}},"thinking":{"supported":true,"types":{"adaptive":{"supported":true},"disabled":{"supported":true}}}}},{"id":"claude-null","capabilities":null},{"id":"claude-off","capabilities":{"effort":{"supported":false},"thinking":{"supported":false,"types":{}}}}],"has_more":false,"last_id":"claude-off"}`))
	}))
	defer srv.Close()
	p, err := NewClaudeProvider(ClaudeConfig{APIKey: "key", Endpoint: srv.URL + "/v1/messages"})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := p.ModelCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(afters, []string{"", "claude-opus-5-5"}) {
		t.Fatalf("after_id sequence = %v", afters)
	}
	if want := []string{"claude-future", "claude-haiku-5-5", "claude-null", "claude-off", "claude-opus-5-5"}; !slices.Equal(catalog.Models, want) {
		t.Fatalf("models = %v, want %v", catalog.Models, want)
	}
	future := catalog.Capability("claude-future")
	if future.Status != categorization.EffortStatusSupported || !slices.Equal(future.Options, []string{"minimal", "low", "max"}) || future.Supports("none") || future.Supports("high") || future.Supports("xhigh") {
		t.Fatalf("future capability = %+v", future)
	}
	opus := catalog.Capability("claude-opus-5-5")
	if opus.Status != categorization.EffortStatusSupported || slices.Contains(opus.Options, "none") || !slices.Contains(opus.Options, "max") {
		t.Fatalf("opus capability = %+v", opus)
	}
	haiku := catalog.Capability("claude-haiku-5-5")
	if haiku.Status != categorization.EffortStatusSupported || !slices.Equal(haiku.Options, []string{"none", "low", "medium", "high", "xhigh", "max"}) {
		t.Fatalf("haiku capability = %+v", haiku)
	}
	nullCap := catalog.Capability("claude-null")
	if nullCap.Status != categorization.EffortStatusUnknown || len(nullCap.Options) != 0 {
		t.Fatalf("null capability = %+v", nullCap)
	}
	off := catalog.Capability("claude-off")
	if off.Status != categorization.EffortStatusUnsupported || len(off.Options) != 0 {
		t.Fatalf("off capability = %+v", off)
	}
}

func TestClaudeModelCatalogCancelledReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	p, _ := NewClaudeProvider(ClaudeConfig{APIKey: "key", Endpoint: srv.URL + "/v1/messages"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.ModelCatalog(ctx); err == nil {
		t.Fatal("cancelled model catalog returned nil error")
	}
}

func TestOpenAIModelCatalogExactDocsAndUnknown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-6-luna"},{"id":"gpt-6.2-sol"},{"id":"gpt-5.6"},{"id":"gpt-4o-mini"},{"id":"proxy-custom"}]}`))
	}))
	defer srv.Close()
	catalog, err := NewOpenAIProvider(OpenAIConfig{BaseURL: srv.URL}).ModelCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	luna := catalog.Capability("gpt-6-luna")
	if luna.Status != categorization.EffortStatusSupported || !luna.Supports("none") || !luna.Supports("xhigh") || !luna.Supports("max") {
		t.Fatalf("luna capability = %+v", luna)
	}
	sol := catalog.Capability("gpt-6.2-sol")
	if sol.Status != categorization.EffortStatusSupported || sol.Supports("none") || !slices.Equal(sol.Options, []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Fatalf("sol capability = %+v", sol)
	}
	alias := catalog.Capability("gpt-5.6")
	if alias.Status != categorization.EffortStatusSupported || !alias.Supports("none") || !alias.Supports("max") {
		t.Fatalf("alias capability = %+v", alias)
	}
	for _, unknown := range []string{"gpt-4o-mini", "proxy-custom"} {
		cap := catalog.Capability(unknown)
		if cap.Status != categorization.EffortStatusUnknown || cap.Options == nil || len(cap.Options) != 0 {
			t.Fatalf("%s capability = %+v", unknown, cap)
		}
		if !slices.Contains(catalog.Models, unknown) {
			t.Fatalf("unknown model %q was filtered out of models", unknown)
		}
	}
}

func TestOllamaModelCatalogReadsShowBooleanNamedAndUnknown(t *testing.T) {
	var mu sync.Mutex
	shown := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"bool-model"},{"name":"named-model"},{"name":"off-model"},{"name":"empty-model"}]}`))
		case "/api/show":
			var body struct {
				Model string `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			mu.Lock()
			shown[body.Model] = true
			mu.Unlock()
			switch body.Model {
			case "bool-model":
				_, _ = w.Write([]byte(`{"thinking":{"values":[true,false],"default":true}}`))
			case "named-model":
				_, _ = w.Write([]byte(`{"thinking":{"values":["medium","low","max"],"default":"medium"}}`))
			case "off-model":
				_, _ = w.Write([]byte(`{"thinking":{"values":[false],"default":false}}`))
			default:
				_, _ = w.Write([]byte(`{"capabilities":["completion"]}`))
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	catalog, err := NewOllamaProvider(OllamaConfig{BaseURL: srv.URL}).ModelCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bool-model", "empty-model", "named-model", "off-model"}; !slices.Equal(catalog.Models, want) {
		t.Fatalf("models = %v, want %v", catalog.Models, want)
	}
	boolCap := catalog.Capability("bool-model")
	if boolCap.Status != categorization.EffortStatusSupported || !slices.Equal(boolCap.Options, []string{"bool:false", "bool:true"}) {
		t.Fatalf("bool capability = %+v", boolCap)
	}
	named := catalog.Capability("named-model")
	if named.Status != categorization.EffortStatusSupported || !slices.Equal(named.Options, []string{"low", "medium", "max"}) {
		t.Fatalf("named capability = %+v", named)
	}
	off := catalog.Capability("off-model")
	if off.Status != categorization.EffortStatusUnsupported || len(off.Options) != 0 {
		t.Fatalf("off capability = %+v", off)
	}
	empty := catalog.Capability("empty-model")
	if empty.Status != categorization.EffortStatusUnknown || len(empty.Options) != 0 {
		t.Fatalf("empty capability = %+v", empty)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(shown) != 4 {
		t.Fatalf("show calls = %v, want all four tags", shown)
	}
}

func TestOllamaModelCatalogFailsWhenShowFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			_, _ = w.Write([]byte(`{"models":[{"name":"broken"}]}`))
			return
		}
		http.Error(w, "bad", http.StatusBadGateway)
	}))
	defer srv.Close()
	if _, err := NewOllamaProvider(OllamaConfig{BaseURL: srv.URL}).ModelCatalog(t.Context()); err == nil {
		t.Fatal("show failure returned nil error")
	}
}
