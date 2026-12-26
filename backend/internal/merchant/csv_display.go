package merchant

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
)

// CSV display names (#1117) are derived only from an imported row's own
// description and direction. The raw ledger description is never rewritten.

var (
	emailNoise  = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	urlNoise    = regexp.MustCompile(`(?i)https?://\S+`)
	secretNoise = regexp.MustCompile(`(?i)\b(?:account|acct|iban|routing|ssn|password|passcode|otp|pin)\b(?:\s*[:#=]\s*\S+|\s+[A-Z0-9@._+\-]{3,})`)
	dateRange   = regexp.MustCompile(`(?i)\b(?:from|between)\s+\d{1,2}/\d{1,2}(?:/\d{2,4})?\s+(?:to|thru|through|and)\s+\d{1,2}/\d{1,2}(?:/\d{2,4})?\b`)
	dateToken   = regexp.MustCompile(`(?i)(?:\bon\s+)?\b(?:\d{1,2}/\d{1,2}(?:/\d{2,4})?|\d{4}-\d{2}-\d{2})\b`)
	maskedDigit = regexp.MustCompile(`^[#*xX]*\d{4,}$`)
	digitHeavy  = regexp.MustCompile(`\d{4,}`)
	channel     = regexp.MustCompile(`(?i)\b(?:(?:internet|online|mobile|web)\s+banking|system\s+generated)\b`)
	edgePunct   = regexp.MustCompile(`^[[:punct:]\s]+|[[:punct:]\s]+$`)
)

// spelledOutChannel removes the channel boilerplate left after
// CleanDescription: "INTERNET BANKING", "ONLINE BANKING" and the standalone
// channel words that do not tell what the money was for.
var channelWords = map[string]bool{
	"internet": true, "online": true, "mobile": true, "web": true,
	"banking": true, "pos": true, "ach": true,
}

// referenceWords drop themselves and the token after them: reference numbers
// are not part of a merchant or purpose.
var referenceWords = map[string]bool{
	"ref": true, "reference": true, "trace": true, "trc": true, "auth": true,
	"authorization": true, "confirmation": true, "confirm": true, "txn": true,
	"transaction": true, "seq": true, "sequence": true, "terminal": true, "term": true,
}

// CSVDisplayInput returns the short, de-identified text shown to the model and
// used to group identical templates, in the bank's own capitals. It reuses the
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
	skipNext := false
	for _, token := range strings.Fields(stripNoise(raw)) {
		clean := strings.Trim(token, " \t\r\n,;:()[]{}<>\"'")
		if clean == "" {
			continue
		}
		lower := strings.ToLower(strings.Trim(clean, ".-#*"))
		if skipNext {
			skipNext = false
			continue
		}
		if referenceWords[lower] {
			skipNext = true
			continue
		}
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
		out = append(out, clean)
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
	letters, digits, turns := 0, 0, 0
	var prev rune
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			digits++
		case unicode.IsLetter(r):
			letters++
		default:
			return false
		}
		if prev != 0 && unicode.IsDigit(prev) != unicode.IsDigit(r) {
			turns++
		}
		prev = r
	}
	return letters > 0 && (digits >= 5 || turns >= 3 && letters+digits >= 7)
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

// csvNaming is the version of the rules that make a name: the cleaning above,
// the prompt and the checks on the answer. A new version asks once more about
// every template. Until the answer is there, the old name stays.
const csvNaming = "v2:"

// CSVDisplayKey is the cache grouping key: the same account owner, direction
// and cleaned template share one analysis. The user ID is stored on the row
// separately, so a key is never reused across users.
func CSVDisplayKey(description string, debit bool) string {
	direction := "credit"
	if debit {
		direction = "debit"
	}
	sum := sha256.Sum256([]byte(direction + "\x00" + strings.ToLower(CSVDisplayInput(description))))
	return csvNaming + hex.EncodeToString(sum[:])
}

// OutdatedCSVDisplayKey reports whether a cached name was made by earlier
// naming rules. The description behind it is still the same one.
func OutdatedCSVDisplayKey(key string) bool { return key != "" && !strings.HasPrefix(key, csvNaming) }

// LocalCSVDisplayName is the trustworthy local short name used while the
// model is off, unavailable or has not answered a row yet. It is empty when
// nothing safe remains to show (for example only an account number); callers
// then fall back to the existing cleaned or raw display name.
func LocalCSVDisplayName(description string) string {
	return FixCapitals(readableCase(CSVDisplayInput(description)))
}
