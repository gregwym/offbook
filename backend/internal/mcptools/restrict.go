package mcptools

import (
	"context"
	"encoding/json"

	"github.com/gregwym/offbook/backend/internal/mcpscope"
)

// asJSON turns a typed result into generic JSON so fields of another category
// can be removed without changing the web API's structs.
func asJSON(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return v
	}
	return out
}

func dropFields(v any, fields ...string) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	for _, f := range fields {
		delete(m, f)
	}
}

func eachObject(v any, fn func(map[string]any)) {
	switch t := v.(type) {
	case []any:
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				fn(m)
			}
		}
	case map[string]any:
		fn(t)
	}
}

// restrictViewData removes fields that belong to a category the key was not
// granted. It only affects limited keys; full access and the web API are unchanged.
func restrictViewData(ctx context.Context, book, name string, data any) any {
	access := AccessFrom(ctx)
	investments := access.Can(book, mcpscope.Investments)
	spending := access.Can(book, mcpscope.Spending)
	accounts := access.Can(book, mcpscope.Accounts)
	budgets := access.Can(book, mcpscope.Budgets)
	switch name {
	case "category_usage":
		if budgets {
			return data
		}
		out := asJSON(data)
		dropFields(out, "budgets")
		return out
	case "improvements":
		if budgets {
			return data
		}
		out := asJSON(data)
		eachObject(out, func(m map[string]any) {
			delete(m, "budget_moves")
			delete(m, "budgets")
		})
		return out
	case "reports.summary":
		if spending && investments {
			return data
		}
		out := asJSON(data)
		if m, ok := out.(map[string]any); ok {
			if !spending {
				delete(m, "by_category")
			}
			if !investments {
				delete(m, "net_worth_unpriced")
				// After-tax totals stay; the holdings lists, gains, rates and
				// taxed amounts belong to Investments.
				if afterTax, ok := m["after_tax"].(map[string]any); ok {
					keep := map[string]bool{
						"currency": true, "net_worth": true, "estimated_tax": true,
						"after_tax": true, "needs_rates": true, "complete": true,
					}
					for field := range afterTax {
						if !keep[field] {
							delete(afterTax, field)
						}
					}
				}
			}
		}
		return out
	case "reports.net_worth":
		if accounts && investments {
			return data
		}
		out := asJSON(data)
		eachObject(out, func(point map[string]any) {
			joined, _ := point["joined"].([]any)
			for _, item := range joined {
				if j, ok := item.(map[string]any); ok {
					if !accounts {
						delete(j, "account_id")
						delete(j, "name")
					}
					if !investments {
						delete(j, "kind")
					}
				}
			}
		})
		return out
	case "settings":
		if investments {
			return data
		}
		out := asJSON(data)
		if m, ok := out.(map[string]any); ok {
			if prefs, ok := m["preferences"].(map[string]any); ok {
				delete(prefs, "long_term_tax_rate")
				delete(prefs, "short_term_tax_rate")
			}
		}
		return out
	case "accounts":
		if investments {
			return data
		}
		out := asJSON(data)
		eachObject(out, func(m map[string]any) {
			dropFields(m, "positions", "holding_sources", "holdings_gain", "unpriced_assets", "tax_treatment",
				"holdings_notice", "vesting_reason")
		})
		return out
	case "account":
		if investments {
			return data
		}
		out := asJSON(data)
		dropFields(out, "positions", "holding_sources", "holdings_gain", "unpriced_assets", "tax_treatment",
			"holdings_notice", "vesting_reason")
		return out
	case "reports.portfolio":
		if accounts {
			return data
		}
		out := asJSON(data)
		if m, ok := out.(map[string]any); ok {
			delete(m, "accounts")
			delete(m, "limited_by")
			if holdings, ok := m["holdings"].([]any); ok {
				for _, h := range holdings {
					if hm, ok := h.(map[string]any); ok {
						delete(hm, "accounts")
					}
				}
			}
			if activity, ok := m["activity"].([]any); ok {
				for _, a := range activity {
					if am, ok := a.(map[string]any); ok {
						delete(am, "account_id")
					}
				}
			}
			stripJoined(m["shared"], accounts, investments)
		}
		return out
	case "reports.portfolio_activity":
		if accounts {
			return data
		}
		out := asJSON(data)
		eachObject(out, func(m map[string]any) { delete(m, "account_id") })
		return out
	}
	return data
}

// stripJoined removes account names/codes from joined net worth points inside
// another report (reports.portfolio.shared.points).
func stripJoined(v any, accounts, investments bool) {
	if accounts && investments {
		return
	}
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	points, _ := m["points"].([]any)
	for _, item := range points {
		p, ok := item.(map[string]any)
		if !ok {
			continue
		}
		joined, _ := p["joined"].([]any)
		for _, ji := range joined {
			if j, ok := ji.(map[string]any); ok {
				if !accounts {
					delete(j, "account_id")
					delete(j, "name")
				}
				if !investments {
					delete(j, "kind")
				}
			}
		}
	}
}
