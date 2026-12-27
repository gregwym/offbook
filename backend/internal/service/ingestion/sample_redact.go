package ingestion

import (
	"regexp"
	"strings"
	"time"
	"unicode"
)

const redactedSample = "[redacted]"

var sampleEmailRE = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

// RedactCSVSamples prepares the column headings and first sample rows for an
// AI column-mapping request. Columns that hold account/card identifiers,
// contact details or credentials are left out entirely; emails and long
// numeric identifiers elsewhere are masked. Dates and money values stay so the
// model can read date order, sign and column meaning. The input is not changed.
func RedactCSVSamples(headers []string, rows [][]string) ([]string, [][]string) {
	keep := make([]int, 0, len(headers))
	outHeaders := make([]string, 0, len(headers))
	for i, h := range headers {
		if sensitiveSampleHeader(h) {
			continue
		}
		keep = append(keep, i)
		outHeaders = append(outHeaders, h)
	}
	outRows := make([][]string, 0, len(rows))
	for _, row := range rows {
		out := make([]string, len(outHeaders))
		for pos, col := range keep {
			if col >= len(row) {
				continue
			}
			out[pos] = redactSampleValue(headers[col], row[col])
		}
		outRows = append(outRows, out)
	}
	return outHeaders, outRows
}

func normalizeSampleHeader(header string) string {
	// Split camelCase headings such as AccountNumber into words first.
	var spaced strings.Builder
	prevWord := false
	for _, r := range strings.TrimSpace(header) {
		if unicode.IsUpper(r) && prevWord {
			spaced.WriteByte(' ')
		}
		spaced.WriteRune(r)
		prevWord = unicode.IsLower(r) || unicode.IsDigit(r)
	}
	h := strings.ToLower(spaced.String())
	h = strings.NewReplacer("_", " ", "-", " ", "/", " ", ".", " ", "#", " number ", "№", " number ").Replace(h)
	return strings.Join(strings.Fields(h), " ")
}

func containsHeaderWord(header, word string) bool {
	return strings.Contains(" "+header+" ", " "+word+" ")
}

// sampleMoneyColumn marks headings whose values are money or units; shared
// words such as "Account Balance" are data, not an account identifier.
func sampleMoneyColumn(header string) bool {
	h := normalizeSampleHeader(header)
	for _, word := range []string{
		"amount", "balance", "debit", "credit", "paid", "payment", "charged", "charge",
		"price", "value", "money", "quantity", "shares", "units", "total", "withdrawal",
		"deposit", "net",
	} {
		if containsHeaderWord(h, word) {
			return true
		}
	}
	return false
}

func sensitiveSampleHeader(header string) bool {
	h := normalizeSampleHeader(header)
	if h == "" || sampleMoneyColumn(header) {
		return false
	}
	for _, word := range []string{
		"account", "acct", "card", "cardholder", "iban", "bic", "swift", "routing", "transit",
		"sort code", "sortcode", "bsb", "ifsc", "ssn", "social security",
		"tax id", "tin", "ein", "passport", "driver", "license", "licence",
		"password", "passwd", "passcode", "pin", "cvv", "cvc", "security code",
		"secret", "token", "api key", "email", "e mail", "phone", "telephone",
		"mobile", "cell", "contact", "address", "street", "city", "state", "zip", "postal",
		"holder", "beneficiary", "customer id", "customer number", "customer name",
		"member id", "member number", "user id", "client id", "birth",
	} {
		if containsHeaderWord(h, word) {
			return true
		}
	}
	return false
}

func looksLikeDateValue(s string) bool {
	if _, err := parseDate(s); err == nil {
		return true
	}
	for _, layouts := range dateFormatLayouts {
		for _, layout := range layouts {
			if _, err := time.Parse(layout, s); err == nil {
				return true
			}
		}
	}
	return false
}

func looksLikeFormattedMoney(s string) bool {
	if _, err := parseAmount(s); err != nil {
		return false
	}
	return strings.ContainsAny(s, ".,$€£()")
}

func redactSampleValue(header, value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || looksLikeDateValue(trimmed) {
		return value
	}
	if sampleMoneyColumn(header) {
		if _, err := parseAmount(trimmed); err == nil {
			return value
		}
	}
	if looksLikeFormattedMoney(trimmed) {
		return value
	}
	out := sampleEmailRE.ReplaceAllString(value, redactedSample)
	return redactLongDigitRuns(out)
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

func redactLongDigitRuns(s string) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		if !isASCIIDigit(s[i]) {
			b.WriteByte(s[i])
			i++
			continue
		}
		start := i
		digits := 1
		i++
		for i < len(s) {
			if isASCIIDigit(s[i]) {
				digits++
				i++
				continue
			}
			if (s[i] == ' ' || s[i] == '-') && i+1 < len(s) && isASCIIDigit(s[i+1]) {
				i++
				continue
			}
			break
		}
		token := s[start:i]
		next := byte(0)
		if i < len(s) {
			next = s[i]
		}
		prev := byte(0)
		if start > 0 {
			prev = s[start-1]
		}
		punctuated := next == '.' || next == ',' || next == '/' || next == ':' ||
			prev == '.' || prev == ',' || prev == '/' || prev == ':'
		if digits >= 8 && !punctuated && !looksLikeDateValue(strings.TrimSpace(token)) {
			b.WriteString(redactedSample)
		} else {
			b.WriteString(token)
		}
	}
	return b.String()
}
