package ingestion

import (
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
)

func summaryDescription(description string) bool {
	s := strings.ToLower(strings.TrimSpace(description))
	return strings.HasSuffix(s, " balance") || s == "balance" || s == "total" || strings.HasPrefix(s, "total ") || s == "portfolio value" || s == "account value"
}

func (r ParsedRow) Report() bool {
	switch r.Activity {
	case "opening", "closing", "valuation", "position":
		return true
	}
	return false
}

// CSV and document extractors share the same validation. A value column on a
// reward or a snapshot is never a second cash movement.
func WithActivity(r ParsedRow, activity, symbol, kind, units, cash, description string) ParsedRow {
	if r.Date.IsZero() {
		return r
	}
	activity = strings.ToLower(strings.TrimSpace(activity))
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if activity == "" {
		activity = strings.ToLower(strings.TrimSpace(description))
	}
	switch activity {
	case "opening balance":
		activity = "opening"
	case "closing balance", "statement balance":
		activity = "closing"
	case "account value", "portfolio value", "total", "balance", "summary", "valuation":
		activity = "valuation"
	case "staking", "staking reward", "staking rewards":
		activity = "reward"
	case "holding":
		activity = "position"
	}
	if summaryDescription(description) && activity != "opening" && activity != "closing" && activity != "position" {
		activity = "valuation"
	}
	r.Activity = activity
	if symbol == "" && units == "" && !r.Report() {
		switch activity {
		case "buy", "sell", "reward":
			r.Err = "Asset and signed units required"
		}
		return r
	}
	r.Description = description
	r.Symbol = symbol
	r.AssetKind = strings.ToLower(strings.TrimSpace(kind))
	if r.AssetKind == "" && activity == "reward" {
		r.AssetKind = "crypto"
	}
	text := units
	if symbol == "" && units == "" {
		text = cash
	} else if symbol == "" || strings.ContainsAny(symbol, " \t\n|") || len(symbol) > 32 {
		r.Err = "Check the asset symbol and units"
		return r
	}
	q, err := parseAmount(text)
	if err != nil {
		r.Err = "Missing or invalid signed quantity"
		return r
	}
	if _, err = model.ParseLedgerAmount(q.String()); err != nil {
		r.Err = "Invalid precision"
		return r
	}
	r.Amount = q
	r.Err = ""

	if r.Report() {
		if activity == "position" && symbol == "" {
			r.Err = "Position needs an asset"
		}
		return r
	}
	if q.IsZero() {
		r.Err = "Missing signed units"
		return r
	}
	switch activity {
	case "buy", "sell":
		amount, err := parseAmount(cash)
		if err != nil || amount.Sign() != -q.Sign() || (activity == "buy") != q.IsPositive() {
			r.Err = "Check signed trade units and cash"
			return r
		}
		if _, err = model.ParseLedgerAmount(amount.String()); err != nil {
			r.Err = "Invalid cash precision"
			return r
		}
		r.Cash = &amount
	case "reward":
		if q.IsNegative() {
			r.Err = "Reward must specify positive asset units"
		}
	case "transfer", "deposit", "withdrawal":
	default:
		r.Err = "Specify buy, sell, transfer, reward or position for asset units"
	}
	return r
}
