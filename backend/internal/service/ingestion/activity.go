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

// activityAlias folds the words equity-plan and brokerage statements print for
// an activity into the ledger's small set. A grant release or vest puts units
// in the account just as a transfer does; a purchase or reinvestment is a buy
// when cash is printed, and a sale is a sell.
func activityAlias(activity string) string {
	a := strings.ToLower(strings.TrimSpace(activity))
	switch {
	case strings.HasPrefix(a, "release") || strings.HasPrefix(a, "vest") ||
		strings.HasPrefix(a, "distribution of shares"):
		return "transfer"
	case strings.HasPrefix(a, "purchase") || strings.HasPrefix(a, "bought") || strings.HasPrefix(a, "buy") ||
		strings.HasPrefix(a, "reinvest"):
		return "buy"
	case strings.HasPrefix(a, "sale") || strings.HasPrefix(a, "sold") || strings.HasPrefix(a, "sell"):
		return "sell"
	}
	return a
}

// describeWithAsset keeps the security name in a cash line that named its
// symbol only as context, such as a dividend paid by IBM.
func describeWithAsset(description, symbol string) string {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	desc := strings.TrimSpace(description)
	if sym == "" || strings.Contains(strings.ToUpper(desc), sym) {
		return desc
	}
	if desc == "" {
		return sym
	}
	return desc + " (" + sym + ")"
}

// CSV and document extractors share the same validation. A value column on a
// reward or a snapshot is never a second cash movement.
func WithActivity(r ParsedRow, activity, symbol, kind, units, cash, description string) ParsedRow {
	if r.Date.IsZero() {
		return r
	}
	rawActivity := strings.ToLower(strings.TrimSpace(activity))
	stated := rawActivity != ""
	if !stated {
		rawActivity = strings.ToLower(strings.TrimSpace(description))
	}
	activity = activityAlias(rawActivity)
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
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
	// A named symbol with cash and no units on a line that is not a trade, a
	// reward or a report is a cash movement (a dividend, withholding, fee or
	// cash transfer). Keep the security name in the description and book the
	// money to the account's cash asset.
	isReport := r.Report()
	if symbol != "" && strings.TrimSpace(units) == "" && strings.TrimSpace(cash) != "" &&
		activity != "buy" && activity != "sell" && activity != "reward" && !isReport {
		q, err := parseAmount(cash)
		if err != nil {
			r.Err = "Missing or invalid signed quantity"
			return r
		}
		if _, err = model.ParseLedgerAmount(q.String()); err != nil {
			r.Err = "Invalid precision"
			return r
		}
		if q.IsZero() {
			r.Err = "Missing signed units"
			return r
		}
		r.Description = describeWithAsset(description, symbol)
		r.Symbol = ""
		r.AssetKind = ""
		r.Amount = q
		r.Cash = nil
		r.Err = ""
		return r
	}
	if symbol == "" && units == "" && !isReport {
		switch activity {
		case "buy", "sell", "reward":
			if !stated {
				r.Activity = "" // money whose description starts like a trade
				return r
			}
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

	if isReport {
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
