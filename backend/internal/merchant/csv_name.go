package merchant

import (
	"regexp"
	"slices"
	"strings"
)

// What a readable CSV name must say (ADR 0058). The model writes the name;
// these rules check it and tell which names stand for the same thing.

func wordSet(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(s) {
		set[w] = true
	}
	return set
}

var (
	letters = regexp.MustCompile(`[\pL]+`)
	word    = regexp.MustCompile(`\b[A-Za-z]{2,}\b`)

	// generic words say how money moved, never with whom or what for.
	generic = wordSet(`a ach an and at atm auto autopay bank banking bill billpay by card cash check co company corp
		crd credit debit deposit direct electronic epay for from funds in inc incoming into llc llp ltd money mobile
		monthly of on online out outgoing paid pay payment payments paypal pmt pmts pos ppd purchase pymt received
		recurring sent system the to trade transaction transfer transfers trnsfr venmo via web wire with withdrawal
		xfer your zelle`)

	// acronyms are written in capitals although they can be read as a word.
	acronyms = wordSet("aaa aarp atm irs llc llp ssa ups usa usaa usps")
	// abbreviated words have no vowel but are not written in capitals.
	abbreviated = wordSet("blvd dr ft hwy jr ltd mr mrs ms mt pkwy rd sr st vs")
	// ambiguous state codes are also words or names.
	ambiguous = wordSet("al co de hi id in la ma me mi mo oh ok or pa")
)

// FixCapitals writes abbreviations in capitals again after title case:
// "Irs", "Wf" and "Wa" become IRS, WF and WA. Everything else stays as it is.
func FixCapitals(name string) string {
	return word.ReplaceAllStringFunc(name, func(w string) string {
		lower, upper := strings.ToLower(w), strings.ToUpper(w)
		if w != upper[:1]+lower[1:] {
			return w
		}
		switch {
		case abbreviated[lower]:
			return w
		case acronyms[lower], usStates[upper] && !ambiguous[lower], len(w) <= 6 && !strings.ContainsAny(lower, "aeiouy"):
			return upper
		}
		return w
	})
}

// subjects are the words of a text that tell with whom or what for.
func subjects(s string) []string {
	var out []string
	for _, w := range letters.FindAllString(strings.ToLower(s), -1) {
		if len([]rune(w)) > 1 && !generic[w] {
			out = append(out, w)
		}
	}
	return out
}

// NamesCSVSubject reports whether a name still tells with whom or what for the
// money moved. One that dropped every such word of the bank's text would make
// different payees look the same. Spelled-out abbreviations count: "Wells
// Fargo" names "WF".
func NamesCSVSubject(input, name string) bool {
	asked := subjects(input)
	words := letters.FindAllString(strings.ToLower(name), -1)
	return len(asked) == 0 || slices.ContainsFunc(asked, func(s string) bool { return names(words, s) })
}

func names(words []string, subject string) bool {
	for i, w := range words {
		if len(w) > 2 && strings.Contains(subject, w) && !generic[w] {
			return true
		}
		if w[0] != subject[0] {
			continue
		}
		initials := ""
		for _, next := range words[i:] {
			initials += next[:1]
		}
		// "chk" is in "checking", "wf" in the initials of "Wells Fargo" and
		// the initials of "Goldman Sachs" start "gsbank".
		if subsequence(subject, strings.Join(words[i:], "")) || len(initials) > 1 && strings.HasPrefix(subject, initials[:2]) {
			return true
		}
	}
	return false
}

func subsequence(short, long string) bool {
	for i := 0; i < len(long) && short != ""; i++ {
		if long[i] == short[0] {
			short = short[1:]
		}
	}
	return short == ""
}

// purposes keep money of a different nature apart, whatever name it got.
var purposes = []struct {
	name string
	said *regexp.Regexp
}{
	{"benefit", regexp.MustCompile(`(?i)benefit`)},
	{"dividend", regexp.MustCompile(`(?i)dividend`)},
	{"fee", regexp.MustCompile(`(?i)\bfees?\b`)},
	{"insurance", regexp.MustCompile(`(?i)insurance|\bins\b`)},
	{"interest", regexp.MustCompile(`(?i)\binterest\b`)},
	{"loan", regexp.MustCompile(`(?i)\bloans?\b`)},
	{"mortgage", regexp.MustCompile(`(?i)mortgage|\bmtg`)},
	{"payroll", regexp.MustCompile(`(?i)payroll|salary`)},
	{"refund", regexp.MustCompile(`(?i)refund|reversal`)},
	{"reimbursement", regexp.MustCompile(`(?i)reimb`)},
	{"rent", regexp.MustCompile(`(?i)\b(rent|housing)\b`)},
	{"tax", regexp.MustCompile(`(?i)tax(es|pymt|pmt|payment)?\b`)},
}

// CSVSubject tells which rows show the same thing under one name: the words to
// compare and the purpose the bank's text gives. A name that only says how
// money moved, such as "Transfer out", is no evidence that two rows belong
// together, so the bank's text decides.
func CSVSubject(description, name string) (string, string) {
	input := CSVDisplayInput(description)
	var purpose []string
	for _, p := range purposes {
		if p.said.MatchString(input) {
			purpose = append(purpose, p.name)
		}
	}
	if len(subjects(name)) == 0 {
		name = input
	}
	return name, strings.Join(purpose, " ")
}
