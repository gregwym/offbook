package ingestion

import (
	"strings"
	"unicode"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// ActivityChoices are the canonical transaction meanings the preview can offer
// when an activity cannot be decided locally: both for AI row interpretation
// and for the inline choice on an unresolved row.
var ActivityChoices = []string{
	"buy", "sell", "dividend", "transfer", "reward",
	"split", "fee", "interest", "deposit", "withdrawal",
}

// NormalizeActivityChoice maps an AI or owner-supplied activity onto one of
// ActivityChoices, or returns "" when it is not a supported transaction kind.
func NormalizeActivityChoice(value string) string {
	a := strings.ToLower(strings.TrimSpace(value))
	switch {
	case a == "buy" || a == "purchase" || a == "purchased" || a == "bought" || a == "reinvest" || a == "reinvestment":
		return "buy"
	case a == "sell" || a == "sale" || a == "sold":
		return "sell"
	case a == "dividend" || a == "cash dividend" || a == "qualified dividend" || a == "non-qualified dividend":
		return "dividend"
	case a == "transfer" || strings.HasPrefix(a, "transfer in") || strings.HasPrefix(a, "transfer out"):
		return "transfer"
	case a == "reward" || a == "staking" || a == "staking reward" || a == "staking rewards":
		return "reward"
	case namesSplit(a):
		return ActivitySplit
	case a == "fee" || a == "interest" || a == "deposit" || a == "withdrawal" || a == "withdraw":
		if a == "withdraw" {
			return "withdrawal"
		}
		return a
	}
	return ""
}

// ActivitySplit is a stock split or a reverse split: units are added or taken
// away and the holding is worth the same.
const ActivitySplit = "split"

func namesSplit(activity string) bool {
	switch activity {
	case "split", "stock split", "share split", "forward split", "forward stock split", "reverse split", "reverse stock split":
		return true
	}
	return false
}

func summaryDescription(description string) bool {
	s := strings.ToLower(strings.TrimSpace(description))
	return strings.HasSuffix(s, " balance") || s == "balance" || s == "total" || strings.HasPrefix(s, "total ") || s == "portfolio value" || s == "account value"
}

// Kind is which of ActivityChoices the row is, or "" when it says none of them.
func (r ParsedRow) Kind() string { return NormalizeActivityChoice(r.Activity) }

// Undecided reports whether the file gives a line of money a word that is none
// of ActivityChoices. The line can be imported as it is, but nothing says yet
// what it was.
func (r ParsedRow) Undecided() bool {
	return r.Valid() && r.Symbol == "" && !r.Report() && r.Kind() == "" && strings.ContainsFunc(r.Stated, unicode.IsLetter)
}

// TradeWithoutUnits reports whether the row buys or sells a security and the
// file prints no units for it.
func (r ParsedRow) TradeWithoutUnits() bool { return r.Err == errNoUnits }

const errNoUnits = "The file prints no units for this trade"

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
	case namesSplit(a):
		return ActivitySplit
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

// movesNoUnits reports whether a line of money prints units that say nothing: 0,
// or a count of 1 on a line without a security, as in 1 times the amount.
func movesNoUnits(activity, symbol, units, cash string) bool {
	u, err := parseAmount(units)
	if err != nil {
		return false
	}
	if c, err := parseAmount(cash); err != nil || c.IsZero() {
		return false
	}
	trade := activity == "buy" || activity == "sell" || activity == "reward"
	return u.IsZero() || symbol == "" && !trade && u.Equal(decimal.NewFromInt(1))
}

// CSV and document extractors share the same validation. A value column on a
// reward or a snapshot is never a second cash movement.
func WithActivity(r ParsedRow, activity, symbol, kind, units, cash, description string) ParsedRow {
	if r.Date.IsZero() {
		return r
	}
	r.ActivityUnresolved = false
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
	if !isReport && movesNoUnits(activity, symbol, units, cash) {
		units = ""
	}
	if symbol != "" && strings.TrimSpace(units) == "" && strings.TrimSpace(cash) != "" &&
		activity != "buy" && activity != "sell" && activity != "reward" && !isReport {
		q, err := parseAmount(cash)
		if err != nil {
			r.Err = "Missing or invalid signed quantity"
			r.ActivityUnresolved = true
			return r
		}
		if _, err = model.ParseLedgerAmount(q.String()); err != nil {
			r.Err = "Invalid precision"
			r.ActivityUnresolved = true
			return r
		}
		if q.IsZero() {
			r.Err = "Missing signed units"
			r.ActivityUnresolved = true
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
			if activity == "reward" {
				return r // a bonus paid in money
			}
			r.Err = "Asset and signed units required"
			r.ActivityUnresolved = true
		}
		return r
	}
	// Until its units are read, the amount of the line is money.
	r.Description = describeWithAsset(description, symbol)
	r.Symbol = ""
	if symbol != "" && strings.TrimSpace(units) == "" && (activity == "buy" || activity == "sell") {
		r.Err = errNoUnits
		r.ActivityUnresolved = true
		return r
	}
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
		r.ActivityUnresolved = true
		return r
	}
	if _, err = model.ParseLedgerAmount(q.String()); err != nil {
		r.Err = "Invalid precision"
		r.ActivityUnresolved = true
		return r
	}
	r.Description, r.Symbol = description, symbol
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
		r.ActivityUnresolved = true
		return r
	}
	switch activity {
	case "buy", "sell":
		amount, err := parseAmount(cash)
		if err != nil || amount.Sign() != -q.Sign() || (activity == "buy") != q.IsPositive() {
			r.Err = "Check signed trade units and cash"
			r.ActivityUnresolved = true
			return r
		}
		if _, err = model.ParseLedgerAmount(amount.String()); err != nil {
			r.Err = "Invalid cash precision"
			r.ActivityUnresolved = true
			return r
		}
		r.Cash = &amount
	case "reward":
		if q.IsNegative() {
			r.Err = "Reward must specify positive asset units"
			r.ActivityUnresolved = true
		}
	case "transfer", "deposit", "withdrawal", ActivitySplit:
	default:
		r.Err = "The file does not say what moved these units"
		r.ActivityUnresolved = true
	}
	return r
}
