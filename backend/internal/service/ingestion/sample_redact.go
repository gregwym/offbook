package ingestion

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const redactedSample = "[redacted]"

var sampleEmailRE = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
var sampleWordRE, digitRE = regexp.MustCompile(`\S+`), regexp.MustCompile(`[0-9]`)
var sampleIdentifierRE = regexp.MustCompile(`[0-9]([ -]?[0-9]){7,}`)

// RedactCSVSamples prepares the column headings and first sample rows for an
// AI column-mapping request. Columns that hold account/card identifiers,
// contact details or credentials are left out entirely. No other column has a
// known meaning yet, so each value is masked as RedactOtherValue does. Dates and
// money values stay so the model can read date order, sign and column meaning.
// The input is not changed.
func RedactCSVSamples(headers []string, rows [][]string) ([]string, [][]string) {
	keep := make([]int, 0, len(headers))
	outHeaders := make([]string, 0, len(headers))
	for i, h := range headers {
		if SensitiveColumn(h, rows, i) {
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
			out[pos] = RedactOtherValue(row[col])
		}
		outRows = append(outRows, out)
	}
	return outHeaders, outRows
}

// SensitiveColumn reports whether a column says who someone is instead of what
// happened. A column of currency codes, such as "Account currency", does not.
func SensitiveColumn(header string, rows [][]string, col int) bool {
	if !sensitiveSampleHeader(header) {
		return false
	}
	records := make([]csvRecord, len(rows))
	for i, row := range rows {
		records[i].fields = row
	}
	codes, _ := currencyCells(records, col)
	return len(codes) == 0
}

// RedactOtherValue is RedactSampleValue for a column without a known meaning.
// There a word or a number with five digits or more, which is no date, price or
// security number, can be an account or an order, so it is masked too.
func RedactOtherValue(value string) string {
	value = redactSampleValue(value)
	if looksLikeDateValue(value) {
		return value
	}
	return sampleWordRE.ReplaceAllStringFunc(value, func(word string) string {
		if len(digitRE.FindAllString(word, 5)) < 5 || looksLikeDateValue(word) || looksLikeFormattedMoney(word) || isISIN(word) {
			return word
		}
		return redactedSample
	})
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

func sensitiveSampleHeader(header string) bool {
	h := normalizeSampleHeader(header)
	// Only known balance headings can override an account word. A money
	// word anywhere in an identifier heading says nothing about its values.
	if slices.Contains(headerAliases[FieldBalance], h) {
		return false
	}
	for _, word := range []string{
		"account", "acct", "card", "cardholder", "iban", "bic", "swift", "routing", "transit",
		"sort code", "sortcode", "bsb", "ifsc", "ssn", "social security",
		"tax id", "tin", "ein", "passport", "driver", "license", "licence",
		"cusip", "sedol", "figi",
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
		if _, ok := readDay(s, layouts); ok {
			return true
		}
	}
	return false
}

func looksLikeFormattedMoney(s string) bool {
	if _, err := parseAmount(s); err != nil {
		return false
	}
	return strings.ContainsAny(strings.TrimSuffix(s, "."), ".,$€£()")
}

// RedactSampleValue masks emails and long numeric identifiers in one value
// while keeping dates and formatted money for an AI transaction-semantics
// request.
func RedactSampleValue(value string) string {
	return redactSampleValue(value)
}

func redactSampleValue(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || looksLikeDateValue(trimmed) {
		return value
	}
	if looksLikeFormattedMoney(trimmed) || isISIN(trimmed) {
		return value
	}
	out := sampleEmailRE.ReplaceAllString(value, redactedSample)
	return sampleIdentifierRE.ReplaceAllString(out, redactedSample)
}

var isinShape = regexp.MustCompile(`^[A-Z]{2}[A-Z0-9]{9}[0-9]$`)

// isISIN reports whether a value is the public number of a security, which some
// files print instead of a ticker. Its last digit checks the others.
func isISIN(s string) bool {
	if !isinShape.MatchString(s) {
		return false
	}
	digits := ""
	for _, r := range s {
		if r >= 'A' {
			digits += strconv.Itoa(int(r - 'A' + 10))
		} else {
			digits += string(r)
		}
	}
	sum := 0
	for i := range len(digits) {
		d := int(digits[len(digits)-1-i] - '0')
		if i%2 == 1 {
			d *= 2
		}
		sum += d/10 + d%10
	}
	return sum%10 == 0
}
