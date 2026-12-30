package ingestion

import (
	"regexp"
	"strings"
)

// internalFieldRE matches schema field names and dotted paths that belong to
// the extractor's JSON, not to words a person should see in a preview notice.
var internalFieldRE = regexp.MustCompile(`(\b(?:loan|statement|summary|balances|credit_card|positions|rows|pages)\.[A-Za-z_]+|\b[a-z]+_[a-z_]+\b)`)

// CleanStatementNote removes a model's free-form note when it exposes internal
// schema names. A note with nothing left to say returns "".
func CleanStatementNote(note string) string {
	text := strings.TrimSpace(note)
	if text == "" || internalFieldRE.MatchString(text) {
		return ""
	}
	return text
}
