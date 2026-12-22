package ai

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
)

func TestOpenAIModelsListsSortedIDsWithBearer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("Authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-6-luna","object":"model"},{"id":"gpt-5.6-sol","object":"model"},{"id":"gpt-6-luna","object":"model"}]}`))
	}))
	defer srv.Close()
	got, err := Connection{Protocol: "openai", Token: "sk-test", Endpoint: srv.URL + "/v1/"}.ModelCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"gpt-5.6-sol", "gpt-6-luna"}; !slices.Equal(got.Models, want) {
		t.Fatalf("models = %v, want %v", got.Models, want)
	}
}

func TestOpenAIModelsOmitsBearerWithoutToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Header["Authorization"]; ok {
			t.Error("Authorization sent without a token")
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"local"}]}`))
	}))
	defer srv.Close()
	got, err := Connection{Protocol: "openai", Endpoint: srv.URL}.ModelCatalog(t.Context())
	if err != nil || !slices.Equal(got.Models, []string{"local"}) {
		t.Fatalf("models = %v, %v", got.Models, err)
	}
}

func TestClaudeModelsFollowsPagesBesideMessagesURL(t *testing.T) {
	var afters []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("x-api-key") != "key" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("request = %s %v", r.URL.Path, r.Header)
		}
		afters = append(afters, r.URL.Query().Get("after_id"))
		if r.URL.Query().Get("after_id") == "" {
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-5-5","type":"model"}],"has_more":true,"last_id":"claude-sonnet-5-5"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-haiku-5-5","type":"model"}],"has_more":false,"last_id":"claude-haiku-5-5"}`))
	}))
	defer srv.Close()
	p := Connection{Protocol: "claude", Token: "key", Endpoint: srv.URL + "/v1/messages"}
	got, err := p.ModelCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"claude-haiku-5-5", "claude-sonnet-5-5"}; !slices.Equal(got.Models, want) {
		t.Fatalf("models = %v, want %v", got.Models, want)
	}
	if !slices.Equal(afters, []string{"", "claude-sonnet-5-5"}) {
		t.Fatalf("after_id sequence = %v", afters)
	}
}

func TestModelsDoesNotFollowRedirectWithSavedKey(t *testing.T) {
	var leaked atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/target" {
			leaked.Store(r.Header.Get("Authorization") != "")
			_, _ = w.Write([]byte(`{"data":[{"id":"elsewhere"}]}`))
			return
		}
		http.Redirect(w, r, "/target", http.StatusFound)
	}))
	defer srv.Close()
	if _, err := (Connection{Protocol: "openai", Token: "sk-test", Endpoint: srv.URL}).ModelCatalog(t.Context()); err == nil || err.Error() != "ai: model list: HTTP 302" {
		t.Fatalf("err = %v", err)
	}
	if leaked.Load() {
		t.Fatal("token forwarded to redirect target")
	}
}

func TestModelsErrorKeepsResponseBodyOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad key sk-secret"}`))
	}))
	defer srv.Close()
	_, err := Connection{Protocol: "openai", Token: "sk-secret", Endpoint: srv.URL}.ModelCatalog(t.Context())
	if err == nil || err.Error() != "ai: model list: HTTP 401" {
		t.Fatalf("err = %v", err)
	}
}
