package ingestion

import (
	"strings"
	"unicode"
)

// securityNames finds the column that names the securities by what it does, not
// by its heading: it says the same for each line of a symbol and something else
// for every other symbol. A column about the account or the exchange repeats
// across symbols, and an identifier or a price is mostly digits. A file with one
// symbol cannot tell.
func securityNames(rows []ParsedRow, symbol int, free []int) map[string]string {
	if symbol < 0 {
		return nil
	}
	for _, column := range free {
		names, taken, ok := map[string]string{}, map[string]bool{}, true
		for _, row := range rows {
			code, name := strings.ToUpper(field(row.Raw, symbol)), field(row.Raw, column)
			if code == "" || name == "" {
				continue
			}
			before, known := names[code]
			if ok = before == name || !known && !taken[name] && readsAsName(name); !ok {
				break
			}
			names[code], taken[name] = name, true
		}
		if ok && len(names) > 1 {
			return names
		}
	}
	return nil
}

func readsAsName(text string) bool {
	letters, digits := 0, 0
	for _, r := range text {
		if unicode.IsLetter(r) {
			letters++
		} else if unicode.IsDigit(r) {
			digits++
		}
	}
	return letters > 2 && letters > 2*digits
}
