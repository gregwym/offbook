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

	// generic words say how money moved or are a courtesy, never with whom or
	// what for.
	generic = wordSet(`a ach an and at atm auto autopay bank banking bill billpay by card cash check co company corp
		crd credit debit deposit direct electronic epay expense for from funds in inc incoming into llc llp ltd money mobile
		monthly of on online out outgoing paid pay payment payments paypal pmt pmts pos ppd purchase pymt received
		recurring sent system thank thanks the to trade transaction transfer transfers trnsfr venmo via web wire with
		withdrawal xfer you your zelle`)

	// acronyms are written in capitals. Longer words without a vowel are as
	// often shortened ones, such as BTL or MKT, so only known ones count.
	acronyms = wordSet("aaa aarp atm cvs dmv hsbc irs kfc llc llp nyc pnc ssa tsa ups usa usaa usps")
	// abbreviated words have two consonants but are not written in capitals.
	abbreviated = wordSet("dr ft jr mr ms mt rd sr st vs")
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
		case acronyms[lower], usStates[upper] && !ambiguous[lower], len(w) == 2 && !strings.ContainsAny(lower, "aeiouy"):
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

// payees are the subjects that are not a purpose: "Rent payment" names nobody.
func payees(s string) []string {
	return slices.DeleteFunc(subjects(s), isPurpose)
}

func isPurpose(word string) bool { return len(purposesOf(word)) > 0 }

// NamesCSVSubject reports whether a name still tells with whom the money moved,
// or what for when the bank's text names nobody. One that dropped it would make
// different payees look the same.
func NamesCSVSubject(input, name string) bool {
	if whom := payees(input); len(whom) > 0 {
		return slices.ContainsFunc(whom, func(s string) bool { return namesPayee(name, s) })
	}
	asked := subjects(input)
	return len(asked) == 0 || slices.ContainsFunc(asked, func(s string) bool {
		return names(name, s, func(w string) bool { return !generic[w] })
	})
}

// KeepsCSVName reports whether a saved name still passes the checks a new
// answer has to pass. One that does not is asked about again.
func KeepsCSVName(input, name string) bool {
	return FixCapitals(name) == name && NamesCSVSubject(input, name)
}

// namesPayee takes no purpose for a payee: "Rent payment" does not name "Renton".
func namesPayee(name, payee string) bool {
	return names(name, payee, func(w string) bool { return !generic[w] && !isPurpose(w) })
}

// names reports whether a name has a word of the bank's text, whole or spelled
// out. Only words that tell something count as evidence.
func names(name, subject string, tells func(string) bool) bool {
	words := letters.FindAllString(strings.ToLower(name), -1)
	for i, w := range words {
		if len(w) > 2 && tells(w) && strings.Contains(subject, w) || spells(words[i:], subject, tells, false) {
			return true
		}
		// The initials of "Goldman Sachs" start "gsbank".
		if i+1 < len(words) && tells(w) && tells(words[i+1]) && strings.HasPrefix(subject, w[:1]+words[i+1][:1]) {
			return true
		}
	}
	return false
}

// spells reports whether the words abbreviate to short, each giving its first
// letter and maybe more: "chk" for "checking", "wf" for "Wells Fargo", "bofa"
// for "Bank of America". One of them must tell something.
func spells(words []string, short string, tells func(string) bool, told bool) bool {
	if short == "" {
		return told
	}
	if len(words) == 0 {
		return false
	}
	w, rest := words[0], short
	if w[0] == short[0] {
		for i := 0; i < len(w) && rest != ""; i++ {
			if w[i] != rest[0] {
				continue
			}
			rest = rest[1:]
			if spells(words[1:], rest, tells, told || tells(w)) {
				return true
			}
		}
	}
	return generic[w] && spells(words[1:], short, tells, told)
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

func purposesOf(s string) []string {
	var out []string
	for _, p := range purposes {
		if p.said.MatchString(s) {
			out = append(out, p.name)
		}
	}
	return out
}

// CSVSubject tells which rows show the same thing under one name: the words to
// compare and the purpose the bank's text gives. Only a name that says whom the
// bank's text names first is evidence that two rows belong together. For any
// other, such as "Transfer out" or "Rent payment", the bank's text decides.
func CSVSubject(description, name string) (string, string) {
	input := CSVDisplayInput(description)
	whom := payees(input)
	if len(whom) == 0 || !namesPayee(name, whom[0]) {
		name = input
	}
	return name, strings.Join(purposesOf(input), " ")
}
