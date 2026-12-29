package merchant

import (
	"regexp"
	"strings"
)

// incomeKinds are the activities that an account earns, and how a description
// says so itself.
var incomeKinds = map[string]struct {
	label string
	said  *regexp.Regexp
}{
	"dividend": {"Dividend", regexp.MustCompile(`(?i)\b(dividends?|div)\b`)},
	"interest": {"Interest", regexp.MustCompile(`(?i)\binterest\b`)},
	"reward":   {"Reward", regexp.MustCompile(`(?i)\b(rewards?|bonus|rebates?|cash ?back)\b`)},
}

// movedWords only say that money moved.
var movedWords = regexp.MustCompile(`(?i)\b(transfers?|xfer|trnsfr|deposits?)\b`)

// CSVNameText is the text that an imported row is named by: its description,
// and what the row earned when only its activity says it. "Transfer from
// Example Bank" that is interest reads "Interest from Example Bank". activity
// is one of ingestion.ActivityChoices, or "".
func CSVNameText(description, activity string, debit bool) string {
	kind, earned := incomeKinds[activity]
	if !earned || debit || strings.TrimSpace(description) == "" || kind.said.MatchString(description) {
		return description
	}
	text := kind.label + " from " + description
	if at := movedWords.FindStringIndex(description); at != nil {
		text = description[:at[0]] + kind.label + description[at[1]:]
	}
	if !hasLower(description) {
		return strings.ToUpper(text)
	}
	return text
}
