package merchant

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// CSV display names (#1117) are derived only from an imported row's own
// description and direction. The raw ledger description is never rewritten.

var (
	emailNoise  = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	urlNoise    = regexp.MustCompile(`(?i)https?://\S+`)
	secretNoise = regexp.MustCompile(`(?i)\b(?:account|acct|iban|routing|ssn|password|passcode|otp|pin)\b(?:\s*[:#=]\s*\S+|\s+[A-Z0-9@._+\-]{3,})`)
	dateRange   = regexp.MustCompile(`(?i)\b(?:from|between)\s+\d{1,2}/\d{1,2}(?:/\d{2,4})?\s+(?:to|through|and)\s+\d{1,2}/\d{1,2}(?:/\d{2,4})?\b`)
	dateToken   = regexp.MustCompile(`\b(?:\d{1,2}/\d{1,2}(?:/\d{2,4})?|\d{4}-\d{2}-\d{2})\b`)
	maskedDigit = regexp.MustCompile(`^[#*xX]*\d{4,}$`)
	digitHeavy  = regexp.MustCompile(`\d{4,}`)
	channel     = regexp.MustCompile(`(?i)\b(?:internet|online|mobile|web)\s+banking\b`)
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
// used to group identical templates. It reuses CleanDescription and removes
// channel boilerplate, dates, references and long account-like numbers.
func CSVDisplayInput(description string) string {
	raw := strings.TrimSpace(description)
	if raw == "" {
		return ""
	}
	raw = emailNoise.ReplaceAllString(raw, " ")
	raw = urlNoise.ReplaceAllString(raw, " ")
	raw = secretNoise.ReplaceAllString(raw, " ")
	raw = dateRange.ReplaceAllString(raw, " ")
	s := CleanDescription(raw)
	s = channel.ReplaceAllString(s, " ")
	s = dateToken.ReplaceAllString(s, " ")
	tokens := strings.Fields(s)
	out := make([]string, 0, len(tokens))
	skipNext := false
	for _, token := range tokens {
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
		// Keep short numeric brand tokens such as 7-Eleven or 24 Hour. Drop
		// standalone long numbers and masked account-like tokens.
		if isLongNumberToken(clean) || maskedDigit.MatchString(clean) || digitHeavy.MatchString(clean) && isMostlyDigits(clean) {
			continue
		}
		out = append(out, clean)
	}
	result := strings.Join(strings.Fields(strings.Join(out, " ")), " ")
	result = edgePunct.ReplaceAllString(result, "")
	result = strings.TrimSpace(result)
	if result == "" {
		// Nothing safe remains to ask about (for example only an account
		// number). Callers fall back to the existing display name locally and
		// this row is not sent to the model.
		return ""
	}
	return truncateRunes(result, 80)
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

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:max]))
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
// model is off, unavailable or has not answered a row yet. It is derived from
// CSVDisplayInput, so original spelling from CleanDescription is kept.
func LocalCSVDisplayName(description string) string {
	return CSVDisplayInput(description)
}
