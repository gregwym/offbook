package merchant

import (
	"regexp"
	"strings"
)

// incomeKinds are the categories of what an account earns, by slug (ADR 0047),
// and how a description says so itself.
var incomeKinds = map[string]struct {
	label string
	said  *regexp.Regexp
}{
	"dividends": {"Dividend", regexp.MustCompile(`(?i)\b(dividends?|div)\b`)},
	"interest":  {"Interest", regexp.MustCompile(`(?i)\binterest\b`)},
	"rewards":   {"Reward", regexp.MustCompile(`(?i)\b(rewards?|bonus|rebates?|cash ?back)\b`)},
}

// movedWords only say that money moved. A deposit can also be a product, such as
// a certificate of deposit, so it counts only with where it came from.
var movedWords = regexp.MustCompile(`(?i)\b(?:transfers?|xfer|trnsfr|deposits?(\s+from))\b`)

// CSVNameText is the text that an imported row is named by: its description,
// and what the row earned when only its category says it. "Transfer from
// Example Bank" that is interest reads "Interest from Example Bank".
func CSVNameText(description, category string, debit bool) string {
	kind, earned := incomeKinds[category]
	if !earned || debit || strings.TrimSpace(description) == "" || kind.said.MatchString(description) {
		return description
	}
	text := kind.label + " from " + description
	if at := movedWords.FindStringSubmatchIndex(description); at != nil {
		end := at[1]
		if at[2] >= 0 {
			end = at[2]
		}
		text = description[:at[0]] + kind.label + description[end:]
	}
	if !hasLower(description) {
		return strings.ToUpper(text)
	}
	return text
}
