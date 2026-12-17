package categorization

import (
	"slices"
	"strings"
)

// Model capability contract (#970). The server owns these values: clients
// render the options it returns and never infer support from a model name.
const (
	EffortStatusSupported   = "supported"
	EffortStatusUnsupported = "unsupported"
	EffortStatusUnknown     = "unknown"

	// Ollama's /api/show returns thinking.values as booleans or model-defined
	// strings. Boolean values are stored with an explicit prefix so they can
	// never be confused with a named string level.
	OllamaThinkFalse = "bool:false"
	OllamaThinkTrue  = "bool:true"

	// OpenAIDocsChecked is the date the official Chat Completions model pages
	// were checked for the exact IDs and documented aliases below.
	OpenAIDocsChecked = "2026-12-17"
)

// EffortCapability is the server's answer for one exact model ID. Options is
// empty for unsupported and unknown models; the distinction lets the UI say
// whether the provider explicitly rejected effort or simply gave no metadata.
type EffortCapability struct {
	Status  string   `json:"status"`
	Options []string `json:"options"`
}

type ModelCapability struct {
	Effort EffortCapability `json:"effort"`
}

// ModelCatalog is the backwards-compatible model array plus optional
// capabilities keyed by exact model ID.
type ModelCatalog struct {
	Models       []string
	Capabilities map[string]ModelCapability
}

func UnknownEffortCapability() EffortCapability {
	return EffortCapability{Status: EffortStatusUnknown, Options: []string{}}
}

func UnsupportedEffortCapability() EffortCapability {
	return EffortCapability{Status: EffortStatusUnsupported, Options: []string{}}
}

func SupportedEffortCapability(options ...string) EffortCapability {
	canonical := canonicalEfforts(options)
	if len(canonical) == 0 {
		return UnsupportedEffortCapability()
	}
	return EffortCapability{Status: EffortStatusSupported, Options: canonical}
}

func (c EffortCapability) Supports(option string) bool {
	return c.Status == EffortStatusSupported && slices.Contains(c.Options, option)
}

func normalizeEffortCapability(c EffortCapability) EffortCapability {
	switch c.Status {
	case EffortStatusSupported:
		options := canonicalEfforts(c.Options)
		if len(options) == 0 {
			return UnsupportedEffortCapability()
		}
		return EffortCapability{Status: EffortStatusSupported, Options: options}
	case EffortStatusUnsupported:
		return UnsupportedEffortCapability()
	default:
		return UnknownEffortCapability()
	}
}

// NormalizeModelCatalog sorts and deduplicates IDs, guarantees every returned
// model has a capability entry, and keeps empty JSON arrays/maps non-null.
func NormalizeModelCatalog(catalog ModelCatalog) ModelCatalog {
	models := slices.Clone(catalog.Models)
	if models == nil {
		models = []string{}
	}
	slices.Sort(models)
	models = slices.Compact(models)
	caps := make(map[string]ModelCapability, len(models))
	for _, id := range models {
		cap, ok := catalog.Capabilities[id]
		if !ok {
			cap = ModelCapability{Effort: UnknownEffortCapability()}
		}
		cap.Effort = normalizeEffortCapability(cap.Effort)
		caps[id] = cap
	}
	return ModelCatalog{Models: models, Capabilities: caps}
}

func (c ModelCatalog) Capability(model string) EffortCapability {
	if cap, ok := c.Capabilities[strings.TrimSpace(model)]; ok {
		return normalizeEffortCapability(cap.Effort)
	}
	return UnknownEffortCapability()
}

func (c ModelCatalog) HasModel(model string) bool {
	return slices.Contains(c.Models, strings.TrimSpace(model))
}

func canonicalEfforts(options []string) []string {
	seen := make(map[string]bool, len(options))
	out := make([]string, 0, len(options))
	for _, raw := range options {
		if raw == "" || seen[raw] {
			continue
		}
		seen[raw] = true
		out = append(out, raw)
	}
	rank := map[string]int{
		"none": 0, "minimal": 1, "low": 2, "medium": 3, "high": 4, "xhigh": 5, "max": 6,
	}
	slices.SortStableFunc(out, func(a, b string) int {
		ra, oka := rank[a]
		rb, okb := rank[b]
		switch {
		case oka && okb:
			if ra < rb {
				return -1
			}
			if ra > rb {
				return 1
			}
			return 0
		case oka:
			return -1
		case okb:
			return 1
		default:
			return strings.Compare(a, b)
		}
	})
	return out
}

// openAIEffortDocs records effort levels supported by exact Chat Completions
// model IDs and documented aliases from official OpenAI model pages as of
// OpenAIDocsChecked. It deliberately excludes Responses-only Pro models and
// never falls back to a family/prefix match. Models outside this table remain
// selectable with unknown capabilities and only Model default.
var openAIEffortDocs = map[string][]string{
	"gpt-6.3-astra": {"low", "medium", "high", "xhigh", "max"},
	// GPT-6.2 Sol/Astra reject none; their catalog cards and migration guide
	// document low, medium, high, xhigh and max.
	"gpt-6.2-sol":             {"low", "medium", "high", "xhigh", "max"},
	"gpt-6.2-astra":           {"low", "medium", "high", "xhigh", "max"},
	"gpt-6.1-terra":           {"none", "low", "medium", "high", "xhigh", "max"},
	"gpt-6.1-sol":             {"low", "medium", "high", "xhigh", "max"},
	"gpt-6-astra":             {"low", "medium", "high", "xhigh", "max"},
	"gpt-6-sol":               {"none", "low", "medium", "high", "xhigh", "max"},
	"gpt-6-luna":              {"none", "low", "medium", "high", "xhigh", "max"},
	"gpt-5.6-sol":             {"none", "low", "medium", "high", "xhigh", "max"},
	"gpt-5.6-terra":           {"none", "low", "medium", "high", "xhigh", "max"},
	"gpt-5.6-luna":            {"none", "low", "medium", "high", "xhigh", "max"},
	"gpt-5.6":                 {"none", "low", "medium", "high", "xhigh", "max"}, // documented alias for gpt-5.6-sol
	"gpt-5.5":                 {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.5-2026-04-23":      {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.4":                 {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.4-2026-03-05":      {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.4-mini":            {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.4-mini-2026-03-17": {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.2":                 {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.2-2025-12-11":      {"none", "low", "medium", "high", "xhigh"},
}

// OpenAIEffortCapability returns the documented Chat Completions effort
// support for one exact model ID. Unknown IDs stay unknown.
func OpenAIEffortCapability(model string) EffortCapability {
	options, ok := openAIEffortDocs[strings.TrimSpace(model)]
	if !ok {
		return UnknownEffortCapability()
	}
	return SupportedEffortCapability(options...)
}
