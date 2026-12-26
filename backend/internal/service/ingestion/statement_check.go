package ingestion

import (
	"fmt"
	"slices"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// Movement is the cash activity in a statement's readable rows. Holdings and
// reported balances are not cash movements and are left out.
type Movement struct {
	Rows                    []ParsedRow
	Net, Debits, Credits    decimal.Decimal
	DebitCount, CreditCount int
}

// CashMovement sums the signed cash rows of an extraction.
func CashMovement(rows []ParsedRow) Movement {
	var m Movement
	for _, row := range rows {
		if !row.Valid() || row.Report() || row.Symbol != "" {
			continue
		}
		m.Rows = append(m.Rows, row)
		m.Net = m.Net.Add(row.Amount)
		if row.Amount.IsNegative() {
			m.Debits = m.Debits.Add(row.Amount.Abs())
			m.DebitCount++
		} else if row.Amount.IsPositive() {
			m.Credits = m.Credits.Add(row.Amount)
			m.CreditCount++
		}
	}
	return m
}

// CheckTotals compares the readable rows with every figure the statement
// prints about them: net change, opening and closing balance, totals, counts
// and running balances. checked is false when it prints none of these. Every
// difference comes back as a notice for the owner to read.
func CheckTotals(ext *Extraction) (checked bool, notices []StatementIssue) {
	st := ext.Statement
	if st == nil {
		return false, nil
	}
	m := CashMovement(ext.Rows)
	s := st.Summary
	liability := model.IsLiabilityAccountType(strings.ToLower(strings.TrimSpace(st.AccountType)))
	note := func(page int, format string, args ...any) {
		notices = append(notices, StatementIssue{Code: "unbalanced", Page: page, Message: fmt.Sprintf(format, args...)})
	}
	// The balances of a stock plan statement include the value of its shares.
	if len(st.ShareTables) > 0 {
		checkShares(ext, note)
		return true, notices
	}
	// figure reads one printed amount. An unreadable one is itself a notice.
	figure := func(name, printed string) (decimal.Decimal, bool) {
		if strings.TrimSpace(printed) == "" {
			return decimal.Zero, false
		}
		checked = true
		d, ok := printedAmount(printed)
		if !ok {
			note(0, "The statement's %s %q could not be read as an amount.", name, printed)
		}
		return d, ok
	}
	// A card or loan may print money owed as a positive number, so its figures
	// may move opposite to the ledger's "negative = money out".
	same := func(ledger, printed decimal.Decimal) bool {
		return ledger.Equal(printed) || (liability && ledger.Neg().Equal(printed))
	}

	if net, ok := figure("net change", s.Net); ok && !same(m.Net, net) {
		note(0, "The rows add up to %s, but the statement lists a net change of %s.", m.Net, net)
	}
	var opening, closing decimal.Decimal
	var haveOpening, haveClosing bool
	if s.Opening != "" && s.Closing != "" {
		opening, haveOpening = figure("opening balance", s.Opening)
		closing, haveClosing = figure("closing balance", s.Closing)
	}
	if haveOpening && haveClosing && !same(m.Net, closing.Sub(opening)) {
		note(0, "The balance goes from %s to %s, a change of %s, but the rows add up to %s.", opening, closing, closing.Sub(opening), m.Net)
	}
	if debits, ok := figure("total money out", s.Debits); ok && !debits.Abs().Equal(m.Debits) {
		note(0, "Money out adds up to %s, but the statement lists %s.", m.Debits, debits.Abs())
	}
	if credits, ok := figure("total money in", s.Credits); ok && !credits.Abs().Equal(m.Credits) {
		note(0, "Money in adds up to %s, but the statement lists %s.", m.Credits, credits.Abs())
	}
	if s.DebitCount > 0 {
		checked = true
		if s.DebitCount != m.DebitCount {
			note(0, "The statement counts %d entries of money out, but %d were read.", s.DebitCount, m.DebitCount)
		}
	}
	if s.CreditCount > 0 {
		checked = true
		if s.CreditCount != m.CreditCount {
			note(0, "The statement counts %d entries of money in, but %d were read.", s.CreditCount, m.CreditCount)
		}
	}

	// Follow the running balance. A row that prints none still counts for the
	// next row that does.
	last, known := printedAmount(s.Opening)
	moved := decimal.Zero
	for _, row := range m.Rows {
		moved = moved.Add(row.Amount)
		if row.BalanceAfter == "" {
			continue
		}
		checked = true
		after, ok := printedAmount(row.BalanceAfter)
		if !ok {
			note(row.Page, "Line %d has a running balance that could not be read.", row.Line)
			continue
		}
		if known && !same(moved, after.Sub(last)) {
			lead := last.Add(moved)
			if liability && last.IsPositive() {
				lead = last.Sub(moved)
			}
			note(row.Page, "Line %d prints a balance of %s, but the rows before it lead to %s.", row.Line, after, lead)
		}
		last, moved, known = after, decimal.Zero, true
	}

	// A brokerage's reported balance includes holdings, so only a cash account
	// can compare it with the summary.
	if ext.ClosingBalance != nil && !holdsSecurities(st.AccountType, ext.Positions) {
		if printed, ok := printedAmount(s.Closing); ok {
			checked = true
			if !same(*ext.ClosingBalance, printed) {
				note(0, "The statement gives two closing balances: %s and %s.", *ext.ClosingBalance, printed)
			}
		}
	}
	return checked, notices
}

// RowsAddUp reports whether the statement's own figures prove that every line
// of this account was read: they state how the balance moved, and the rows say
// the same.
func RowsAddUp(ext *Extraction) bool {
	if ext.Statement != nil && slices.ContainsFunc(ext.Statement.Issues, func(i StatementIssue) bool {
		return i.Code == "account_mismatch" || i.Code == "currency_mismatch"
	}) {
		return false
	}
	if slices.ContainsFunc(ext.Rows, func(r ParsedRow) bool { return !r.Valid() }) {
		return false
	}
	if checked, notices := CheckTotals(ext); !checked || len(notices) > 0 {
		return false
	}
	s := ext.Statement.Summary
	return s.Net != "" || s.Opening != "" && s.Closing != "" || s.Debits != "" && s.Credits != ""
}

func holdsSecurities(accountType string, positions []ParsedPosition) bool {
	// "brokerage" is what a statement calls its own account.
	kind := strings.ToLower(strings.TrimSpace(accountType))
	return kind == "brokerage" || model.IsPortfolioAccountType(kind) || len(positions) > 0
}

func printedAmount(s string) (decimal.Decimal, bool) {
	d, err := decimal.NewFromString(strings.ReplaceAll(strings.TrimSpace(s), ",", ""))
	return d, err == nil
}
