package ai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// Connection is what an administrator saved for a provider. Its methods read
// what the provider says about its models. Errors carry only the status code:
// a proxy's reply can echo request headers.
type Connection struct {
	Protocol string // openai | claude | ollama
	Endpoint string // empty is the provider's own address
	Token    string
}

const maxModelPages = 10

// ModelCatalogReader serves Settings from the saved connections.
type ModelCatalogReader struct{}

func (ModelCatalogReader) ReadModelCatalog(ctx context.Context, protocol, endpoint, token string) (categorization.ModelCatalog, error) {
	return Connection{Protocol: protocol, Endpoint: endpoint, Token: token}.ModelCatalog(ctx)
}

// ModelCatalog lists the exact model IDs with the thinking depths each one
// supports, as far as the provider says so.
func (c Connection) ModelCatalog(ctx context.Context) (categorization.ModelCatalog, error) {
	var (
		catalog categorization.ModelCatalog
		err     error
	)
	switch c.Protocol {
	case "openai":
		catalog, err = c.openAIModels(ctx)
	case "claude":
		catalog, err = c.claudeModels(ctx)
	case "ollama":
		catalog, err = c.ollamaModels(ctx)
	default:
		err = errors.New("unsupported AI connection protocol")
	}
	if err != nil {
		return categorization.ModelCatalog{}, err
	}
	catalog.Models = slices.DeleteFunc(catalog.Models, func(id string) bool { return strings.TrimSpace(id) == "" })
	slices.Sort(catalog.Models)
	catalog.Models = slices.Compact(catalog.Models)
	return categorization.NormalizeModelCatalog(catalog), nil
}

func (c Connection) base(fallback string) string {
	return strings.TrimRight(cmp.Or(c.Endpoint, fallback), "/")
}

// openAIModels reads GET {base}/models. The list says nothing about thinking
// depth, so every model's depth stays unknown.
func (c Connection) openAIModels(ctx context.Context) (categorization.ModelCatalog, error) {
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	header := http.Header{}
	if c.Token != "" {
		header.Set("Authorization", "Bearer "+c.Token)
	}
	err := readJSON(ctx, http.MethodGet, c.base(DefaultOpenAIBaseURL)+"/models", header, nil, &body)
	var out categorization.ModelCatalog
	for _, m := range body.Data {
		out.Models = append(out.Models, m.ID)
	}
	return out, err
}

type claudeModelInfo struct {
	ID           string          `json:"id"`
	Capabilities json.RawMessage `json:"capabilities"`
}

// claudeModels follows the pages of the model list, which sits beside the
// Messages address. A depth is offered only when the API reports that level
// and the thinking mode this app pairs with it: adaptive for explicit levels,
// disabled + low for none.
func (c Connection) claudeModels(ctx context.Context) (categorization.ModelCatalog, error) {
	out := categorization.ModelCatalog{Capabilities: map[string]categorization.ModelCapability{}}
	if c.Token == "" {
		return out, errors.New("claude connection has no usable key")
	}
	base := strings.TrimSuffix(c.base(defaultClaudeEndpoint), "/messages") + "/models"
	header := http.Header{}
	header.Set("x-api-key", c.Token)
	header.Set("anthropic-version", anthropicVersion)
	query := url.Values{"limit": {"1000"}}
	for range maxModelPages {
		var page struct {
			Data    []claudeModelInfo `json:"data"`
			HasMore bool              `json:"has_more"`
			LastID  string            `json:"last_id"`
		}
		if err := readJSON(ctx, http.MethodGet, base+"?"+query.Encode(), header, nil, &page); err != nil {
			return out, err
		}
		for _, m := range page.Data {
			out.Models = append(out.Models, m.ID)
			out.Capabilities[m.ID] = categorization.ModelCapability{Effort: claudeEffortCapability(m.Capabilities)}
		}
		if !page.HasMore || page.LastID == "" {
			break
		}
		query.Set("after_id", page.LastID)
	}
	return out, nil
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

// ollamaModels reads the installed tags and what each says about itself.
func (c Connection) ollamaModels(ctx context.Context) (categorization.ModelCatalog, error) {
	out := categorization.ModelCatalog{Capabilities: map[string]categorization.ModelCapability{}}
	var body struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := readJSON(ctx, http.MethodGet, c.base(DefaultOllamaBaseURL)+"/api/tags", nil, nil, &body); err != nil {
		return out, err
	}
	for _, m := range body.Models {
		id := cmp.Or(m.Name, m.Model)
		if id == "" {
			continue
		}
		info, err := c.ollamaShow(ctx, id)
		if err != nil {
			return out, err
		}
		effort := categorization.UnknownEffortCapability()
		if info.Thinking != nil {
			effort = ollamaEffortCapability(info.Thinking.Values)
		}
		out.Models = append(out.Models, id)
		out.Capabilities[id] = categorization.ModelCapability{Effort: effort}
	}
	return out, nil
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

// ReadsImages reports whether an Ollama model says it accepts images.
func (c Connection) ReadsImages(ctx context.Context, model string) (bool, error) {
	info, err := c.ollamaShow(ctx, model)
	if err != nil {
		return false, err
	}
	return slices.Contains(info.Capabilities, "vision") || slices.Contains(info.Capabilities, "image"), nil
}

func (c Connection) ollamaShow(ctx context.Context, model string) (*ollamaShowResponse, error) {
	raw, err := json.Marshal(map[string]string{"model": model})
	if err != nil {
		return nil, err
	}
	var out ollamaShowResponse
	header := http.Header{"Content-Type": {"application/json"}}
	return &out, readJSON(ctx, http.MethodPost, c.base(DefaultOllamaBaseURL)+"/api/show", header, bytes.NewReader(raw), &out)
}

func readJSON(ctx context.Context, method, target string, header http.Header, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return fmt.Errorf("ai: model list request: %w", err)
	}
	maps.Copy(req.Header, header)
	setClientUserAgent(req.Header)
	res, err := (&http.Client{CheckRedirect: noRedirect}).Do(req)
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
