package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// Model lists back the Settings model picker (#954) and its server-owned
// effort capabilities (#970). Neither list endpoint reports prices. Errors
// carry only the status code: the response body of a proxy can echo request
// headers.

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

// ModelCatalog returns the connection's exact IDs with documented Chat
// Completions effort metadata for matching IDs. Unknown IDs stay selectable
// with unknown capabilities; family names and prefixes are never guessed.
func (p *OpenAIProvider) ModelCatalog(ctx context.Context) (categorization.ModelCatalog, error) {
	ids, err := p.Models(ctx)
	if err != nil {
		return categorization.ModelCatalog{}, err
	}
	caps := make(map[string]categorization.ModelCapability, len(ids))
	for _, id := range ids {
		caps[id] = categorization.ModelCapability{Effort: categorization.OpenAIEffortCapability(id)}
	}
	return categorization.NormalizeModelCatalog(categorization.ModelCatalog{Models: ids, Capabilities: caps}), nil
}

type claudeModelInfo struct {
	ID           string          `json:"id"`
	Capabilities json.RawMessage `json:"capabilities"`
}

func (p *ClaudeProvider) listModels(ctx context.Context) ([]claudeModelInfo, error) {
	base := strings.TrimSuffix(strings.TrimRight(p.endpoint, "/"), "/messages") + "/models"
	var out []claudeModelInfo
	after := ""
	for range maxModelPages {
		q := url.Values{"limit": {"1000"}}
		if after != "" {
			q.Set("after_id", after)
		}
		var body struct {
			Data    []claudeModelInfo `json:"data"`
			HasMore bool              `json:"has_more"`
			LastID  string            `json:"last_id"`
		}
		if err := getModels(ctx, p.http, base+"?"+q.Encode(), func(r *http.Request) {
			r.Header.Set("x-api-key", p.apiKey)
			r.Header.Set("anthropic-version", anthropicVersion)
		}, &body); err != nil {
			return nil, err
		}
		out = append(out, body.Data...)
		if !body.HasMore || body.LastID == "" {
			break
		}
		after = body.LastID
	}
	return out, nil
}

// Models returns the model IDs from Anthropic's GET /v1/models, following
// after_id while has_more is set. The list URL sits beside the configured
// Messages URL.
func (p *ClaudeProvider) Models(ctx context.Context) ([]string, error) {
	items, err := p.listModels(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(items))
	for _, m := range items {
		ids = append(ids, m.ID)
	}
	return sortedIDs(ids), nil
}

// ModelCatalog keeps each page's per-model capabilities while following the
// same pagination as Models. An effort level is offered only when the API
// reports that level supported and the thinking mode this app pairs with it
// is also supported: adaptive for explicit levels, disabled + low for none.
func (p *ClaudeProvider) ModelCatalog(ctx context.Context) (categorization.ModelCatalog, error) {
	items, err := p.listModels(ctx)
	if err != nil {
		return categorization.ModelCatalog{}, err
	}
	ids := make([]string, 0, len(items))
	caps := make(map[string]categorization.ModelCapability, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
		caps[item.ID] = categorization.ModelCapability{Effort: claudeEffortCapability(item.Capabilities)}
	}
	return categorization.NormalizeModelCatalog(categorization.ModelCatalog{Models: ids, Capabilities: caps}), nil
}

func claudeEffortCapability(raw json.RawMessage) categorization.EffortCapability {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return categorization.UnknownEffortCapability()
	}
	var caps map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &caps); err != nil {
		return categorization.UnknownEffortCapability()
	}
	effortRaw, ok := caps["effort"]
	if !ok {
		return categorization.UnknownEffortCapability()
	}
	var effort map[string]json.RawMessage
	if err := json.Unmarshal(effortRaw, &effort); err != nil || effort == nil {
		return categorization.UnknownEffortCapability()
	}
	var effortSupported bool
	if err := json.Unmarshal(effort["supported"], &effortSupported); err != nil {
		return categorization.UnknownEffortCapability()
	}
	if !effortSupported {
		return categorization.UnsupportedEffortCapability()
	}
	thinkingRaw, ok := caps["thinking"]
	if !ok {
		return categorization.UnknownEffortCapability()
	}
	var thinking map[string]json.RawMessage
	if err := json.Unmarshal(thinkingRaw, &thinking); err != nil || thinking == nil {
		return categorization.UnknownEffortCapability()
	}
	var types map[string]json.RawMessage
	if rawTypes, ok := thinking["types"]; !ok || json.Unmarshal(rawTypes, &types) != nil || types == nil {
		return categorization.UnknownEffortCapability()
	}
	typeSupported := func(name string) bool {
		var s struct {
			Supported bool `json:"supported"`
		}
		raw, ok := types[name]
		return ok && json.Unmarshal(raw, &s) == nil && s.Supported
	}
	levelSupported := func(name string) bool {
		var s struct {
			Supported bool `json:"supported"`
		}
		raw, ok := effort[name]
		return ok && json.Unmarshal(raw, &s) == nil && s.Supported
	}
	adaptive, disabled := typeSupported("adaptive"), typeSupported("disabled")
	var options []string
	// Explicit none sends thinking disabled paired with the lowest effort.
	if disabled && levelSupported("low") {
		options = append(options, categorization.EffortNone)
	}
	if adaptive {
		for level := range effort {
			if level == "supported" || level == categorization.EffortNone {
				continue
			}
			if levelSupported(level) {
				options = append(options, level)
			}
		}
	}
	if len(options) == 0 {
		return categorization.UnsupportedEffortCapability()
	}
	return categorization.SupportedEffortCapability(options...)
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

// ModelCatalog reads each installed tag's official /api/show metadata.
// thinking.values is preserved as boolean or named choices without guessing
// support when metadata is absent.
func (p *OllamaProvider) ModelCatalog(ctx context.Context) (categorization.ModelCatalog, error) {
	ids, err := p.Models(ctx)
	if err != nil {
		return categorization.ModelCatalog{}, err
	}
	caps := make(map[string]categorization.ModelCapability, len(ids))
	for _, id := range ids {
		info, err := p.ollamaShow(ctx, id)
		if err != nil {
			return categorization.ModelCatalog{}, err
		}
		var effort categorization.EffortCapability
		if info.Thinking == nil {
			effort = categorization.UnknownEffortCapability()
		} else {
			effort = ollamaEffortCapability(info.Thinking.Values)
		}
		caps[id] = categorization.ModelCapability{Effort: effort}
	}
	return categorization.NormalizeModelCatalog(categorization.ModelCatalog{Models: ids, Capabilities: caps}), nil
}

type ollamaShowResponse struct {
	Capabilities []string `json:"capabilities"`
	Thinking     *struct {
		Values  []json.RawMessage `json:"values"`
		Default json.RawMessage   `json:"default"`
	} `json:"thinking"`
}

func ollamaEffortCapability(values []json.RawMessage) categorization.EffortCapability {
	if len(values) == 0 {
		return categorization.UnknownEffortCapability()
	}
	hasTrue, hasFalse := false, false
	var named []string
	valid := 0
	for _, raw := range values {
		var value any
		if json.Unmarshal(raw, &value) != nil {
			continue
		}
		switch v := value.(type) {
		case bool:
			valid++
			if v {
				hasTrue = true
			} else {
				hasFalse = true
			}
		case string:
			if v == "" {
				continue
			}
			valid++
			named = append(named, v)
		}
	}
	if valid == 0 {
		return categorization.UnknownEffortCapability()
	}
	options := append([]string{}, named...)
	if hasTrue {
		options = append(options, categorization.OllamaThinkTrue)
	}
	if hasFalse && (hasTrue || len(named) > 0) {
		options = append(options, categorization.OllamaThinkFalse)
	}
	if len(options) == 0 && hasFalse {
		return categorization.UnsupportedEffortCapability()
	}
	if len(options) == 0 {
		return categorization.UnknownEffortCapability()
	}
	return categorization.SupportedEffortCapability(options...)
}

// OllamaSupportsImages reads POST {base}/api/show to decide whether the chosen
// model advertises image input. Unknown fields or an unavailable daemon are
// reported as false so the UI can explain the unsupported path without a retry.
func (p *OllamaProvider) OllamaSupportsImages(ctx context.Context, model string) (bool, error) {
	info, err := p.ollamaShow(ctx, model)
	if err != nil {
		return false, err
	}
	return slices.Contains(info.Capabilities, "vision") || slices.Contains(info.Capabilities, "image"), nil
}

func (p *OllamaProvider) ollamaShow(ctx context.Context, model string) (*ollamaShowResponse, error) {
	raw, err := json.Marshal(map[string]string{"model": model})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/show", strings.NewReader(string(raw)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	httpClient := *p.http
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ai: model info: HTTP %d", res.StatusCode)
	}
	var body ollamaShowResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body); err != nil {
		return nil, err
	}
	return &body, nil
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
