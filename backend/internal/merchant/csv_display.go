package merchant

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
)

// Display names (#1117, #1333) are derived only from a row's own description
// and direction. The raw ledger description is never rewritten.

var (
	emailNoise = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	urlNoise   = regexp.MustCompile(`(?i)https?://\S+`)
	// "Account" and "pin" are also ordinary words: "Account transfer fee" and
	// "Pin Oak" name no number.
	secretNoise = regexp.MustCompile(`(?i)\b(?:account|acct|iban|routing|ssn|password|passcode|otp|pin)\b\s*[:#=]\s*\S+` +
		`|\b(?:iban|routing|ssn|password|passcode|otp)\s+[A-Z0-9@._+\-]{3,}` +
		`|\b(?:account|acct|pin)\s+[A-Z@._+\-]*\d[A-Z0-9@._+\-]*`)
	dateRange   = regexp.MustCompile(`(?i)\b(?:from|between)\s+\d{1,2}/\d{1,2}(?:/\d{2,4})?\s+(?:to|thru|through|and)\s+\d{1,2}/\d{1,2}(?:/\d{2,4})?\b`)
	dateToken   = regexp.MustCompile(`(?i)(?:\bon\s+)?\b(?:\d{1,2}/\d{1,2}(?:/\d{2,4})?|\d{4}-\d{2}-\d{2})\b`)
	maskedDigit = regexp.MustCompile(`^[#*xX]*\d{4,}$`)
	digitHeavy  = regexp.MustCompile(`\d{4,}`)
	channel     = regexp.MustCompile(`(?i)\b(?:(?:internet|online|mobile|web)\s+banking|system\s+generated)\b`)
	edgePunct   = regexp.MustCompile(`^[[:punct:]\s]+|[[:punct:]\s]+$`)
)

// spelledOutChannel removes the channel boilerplate left after
// CleanDescription: "INTERNET BANKING", "ONLINE BANKING" and the standalone
// channel words and ACH entry classes that do not tell what the money was for.
var channelWords = map[string]bool{
	"internet": true, "online": true, "mobile": true, "web": true,
	"banking": true, "pos": true, "ach": true, "ppd": true, "ccd": true,
}

// referenceWords drop themselves and the code after them: reference numbers
// are not part of a merchant or purpose.
var referenceWords = map[string]bool{
	"ref": true, "reference": true, "refid": true, "id": true, "trace": true, "trc": true,
	"auth": true, "authorization": true, "conf": true, "confirmation": true, "confirm": true,
	"txn": true, "transaction": true, "seq": true, "sequence": true, "terminal": true, "term": true,
}

// referenceEnd finds where the reference that starts at token i ends: "Conf#
// k9qwertyz", "REF # 1234" and "Reference Number: 1234", but nothing in
// "Foreign transaction fee" or "Term loan". It returns i when there is none.
func referenceEnd(tokens []string, i int) int {
	label, code, glued := strings.Cut(tokens[i], ":")
	word := func(s string) string { return strings.ToLower(strings.Trim(s, tokenEdge+".-#*")) }
	if !referenceWords[word(label)] {
		return i
	}
	if glued && code != "" {
		if countDigits(code) > 0 {
			return i + 1
		}
		return i
	}
	// A mark says that a code follows, also one without digits.
	marked := strings.ContainsAny(tokens[i], "#:")
	next := i + 1
	for ; next < len(tokens); next++ {
		w := word(tokens[next])
		if w != "" && w != "number" && w != "num" && w != "nbr" && w != "no" {
			break
		}
		marked = marked || strings.ContainsAny(tokens[next], "#:")
	}
	switch {
	case next == len(tokens):
		// The code was last and is gone already. "ID" can end a name too.
		if marked || word(label) != "id" {
			return next
		}
		return i
	case marked || strings.HasPrefix(tokens[next], "#") || countDigits(tokens[next]) >= 3:
		return next + 1
	}
	return i
}

const tokenEdge = " \t\r\n,;:()[]{}<>\"'"

func countDigits(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// CSVDisplayInput returns the short, de-identified text shown to the model and
// used to group identical templates, in the bank's own capitals. Entries from a
// bank connection are named by it alone. It reuses the
// cleaning of CleanDescription and removes channel boilerplate, dates,
// references, machine codes and long account-like numbers.
func CSVDisplayInput(description string) string {
	raw := strings.TrimSpace(description)
	if raw == "" {
		return ""
	}
	for _, noise := range []*regexp.Regexp{emailNoise, urlNoise, secretNoise, dateRange, dateToken, channel} {
		raw = noise.ReplaceAllString(raw, " ")
	}
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var out []string
	tokens := strings.Fields(stripNoise(raw))
	for i := 0; i < len(tokens); i++ {
		if end := referenceEnd(tokens, i); end > i {
			i = end - 1
			continue
		}
		clean := strings.Trim(tokens[i], tokenEdge)
		if clean == "" {
			continue
		}
		lower := strings.ToLower(strings.Trim(clean, ".-#*"))
		if channelWords[lower] {
			continue
		}
		if isMachineCode(clean) {
			// A short label glued to the code goes with it: "TRN- 9058XK8".
			if n := len(out); n > 0 && codeLabel.MatchString(out[n-1]) {
				out = out[:n-1]
			}
			continue
		}
		// Keep short numeric brand tokens such as 7-Eleven or 24 Hour. Drop
		// standalone long numbers and masked account-like tokens.
		if isLongNumberToken(clean) || maskedDigit.MatchString(clean) || digitHeavy.MatchString(clean) && isMostlyDigits(clean) {
			continue
		}
		if head, tail, ok := cutLast(clean, '-'); ok && isMachineCode(tail) {
			clean = head
		}
		if head, tail, ok := cutLast(clean, ':'); ok && (isMachineCode(tail) || maskedDigit.MatchString(tail)) {
			clean = head
		}
		out = append(out, clean)
	}
	// A code with few digits looks like a brand ("STUDIO54LOUNGE"). At the end
	// it is a code when the text before it already names a payee.
	if n := len(out); n > 1 && isMixedCode(out[n-1]) && len(payees(strings.Join(out[:n-1], " "))) > 0 {
		out = out[:n-1]
	}
	if len(out) == 0 {
		return ""
	}
	// Store numbers that stood before the codes are at the end now.
	return strings.TrimSpace(edgePunct.ReplaceAllString(stripNoise(strings.Join(out, " ")), ""))
}

var codeLabel = regexp.MustCompile(`^[A-Za-z]{2,3}[-:#]$`)

// isMachineCode reports whether a token is an identifier a system made up for
// one entry: letters mixed with at least five digits ("YPEP20438"), or letters
// and digits that keep alternating ("X38VK7F9Q9"). Brands such as 1800FLOWERS,
// Forever21 or 24HourFitness are neither.
func isMachineCode(s string) bool {
	length, digits, turns := codeShape(s)
	return digits < length && (digits >= 5 || turns >= 3 && length >= 7)
}

// isMixedCode reports whether a long token has digits between letters
// ("QRS99bdfghjk").
func isMixedCode(s string) bool {
	length, _, turns := codeShape(s)
	return turns >= 2 && length >= 10
}

// codeShape counts the characters and digits of a token of only letters and
// digits, and how often it changes between the two. Any other token has none.
func codeShape(s string) (length, digits, turns int) {
	var prev rune
	for _, r := range s {
		if !unicode.IsDigit(r) && !unicode.IsLetter(r) {
			return 0, 0, 0
		}
		if unicode.IsDigit(r) {
			digits++
		}
		if prev != 0 && unicode.IsDigit(prev) != unicode.IsDigit(r) {
			turns++
		}
		length++
		prev = r
	}
	return length, digits, turns
}

func cutLast(s string, sep byte) (string, string, bool) {
	i := strings.LastIndexByte(s, sep)
	if i <= 0 {
		return s, "", false
	}
	return s[:i], s[i+1:], true
}

func isLongNumberToken(s string) bool {
	if len(s) < 4 {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func isMostlyDigits(s string) bool {
	digits, total := 0, 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			total++
			if unicode.IsDigit(r) {
				digits++
			}
		}
	}
	return total > 0 && digits*2 >= total
}

// CSVDisplayKey is the cache grouping key: the same account owner, direction
// and cleaned template share one analysis. The user ID is stored on the row
// separately, so a key is never reused across users.
func CSVDisplayKey(description string, debit bool) string {
	direction := "credit"
	if debit {
		direction = "debit"
	}
	sum := sha256.Sum256([]byte("csv-display-v1\x00" + direction + "\x00" + strings.ToLower(CSVDisplayInput(description))))
	return hex.EncodeToString(sum[:])
}

// LocalCSVDisplayName is the trustworthy local short name used while the
// model is off, unavailable or has not answered a row yet, and the name of every
// entry from a bank connection. It is empty when
// nothing safe remains to show (for example only an account number); callers
// then fall back to the existing cleaned or raw display name.
func LocalCSVDisplayName(description string) string {
	return FixCapitals(readableCase(CSVDisplayInput(description)))
}
