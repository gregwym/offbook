package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Model lists back the Settings model picker (#954). Neither list endpoint
// reports prices. Errors carry only the status code: the response body of
// a proxy can echo request headers.

const maxModelPages = 10

// Models returns the model IDs from GET {base}/models (OpenAI-compatible;
// one unpaged list).
func (p *OpenAIProvider) Models(ctx context.Context) ([]string, error) {
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := getModels(ctx, p.http, p.baseURL+"/models", func(r *http.Request) {
		if p.apiKey != "" {
			r.Header.Set("Authorization", "Bearer "+p.apiKey)
		}
	}, &body); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(body.Data))
	for _, m := range body.Data {
		ids = append(ids, m.ID)
	}
	return sortedIDs(ids), nil
}

// Models returns the model IDs from Anthropic's GET /v1/models, following
// after_id while has_more is set. The list URL sits beside the configured
// Messages URL.
func (p *ClaudeProvider) Models(ctx context.Context) ([]string, error) {
	base := strings.TrimSuffix(strings.TrimRight(p.endpoint, "/"), "/messages") + "/models"
	var ids []string
	after := ""
	for range maxModelPages {
		q := url.Values{"limit": {"1000"}}
		if after != "" {
			q.Set("after_id", after)
		}
		var body struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := getModels(ctx, p.http, base+"?"+q.Encode(), func(r *http.Request) {
			r.Header.Set("x-api-key", p.apiKey)
			r.Header.Set("anthropic-version", anthropicVersion)
		}, &body); err != nil {
			return nil, err
		}
		for _, m := range body.Data {
			ids = append(ids, m.ID)
		}
		if !body.HasMore || body.LastID == "" {
			break
		}
		after = body.LastID
	}
	return sortedIDs(ids), nil
}

// Models returns installed Ollama tags from GET /api/tags. It uses the same
// no-redirect, no-response-body error policy as the other model lists.
func (p *OllamaProvider) Models(ctx context.Context) ([]string, error) {
	var body struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := getModels(ctx, p.http, p.baseURL+"/api/tags", func(*http.Request) {}, &body); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(body.Models))
	for _, m := range body.Models {
		id := m.Name
		if id == "" {
			id = m.Model
		}
		ids = append(ids, id)
	}
	return sortedIDs(ids), nil
}

// OllamaSupportsImages reads GET {base}/api/show to decide whether the chosen
// model advertises image input. Unknown fields or an unavailable daemon are
// reported as false so the UI can explain the unsupported path without a retry.
func (p *OllamaProvider) OllamaSupportsImages(ctx context.Context, model string) (bool, error) {
	raw, err := json.Marshal(map[string]string{"model": model})
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/show", strings.NewReader(string(raw)))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	httpClient := *p.http
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return false, fmt.Errorf("ai: model info: HTTP %d", res.StatusCode)
	}
	var body struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body); err != nil {
		return false, err
	}
	return slices.Contains(body.Capabilities, "vision") || slices.Contains(body.Capabilities, "image"), nil
}

func getModels(ctx context.Context, client *http.Client, target string, auth func(*http.Request), out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("ai: model list request: %w", err)
	}
	auth(req)
	// Never forward the saved token to a redirect destination.
	httpClient := *client
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("ai: model list: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("ai: model list: HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out); err != nil {
		return fmt.Errorf("ai: model list: decode: %w", err)
	}
	return nil
}

func sortedIDs(ids []string) []string {
	ids = slices.DeleteFunc(ids, func(id string) bool { return strings.TrimSpace(id) == "" })
	slices.Sort(ids)
	return slices.Compact(ids)
}
