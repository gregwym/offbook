package ingestion

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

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

// CashMovement sums the signed cash of an extraction, with the money of trades.
func CashMovement(rows []ParsedRow) Movement {
	var m Movement
	for _, row := range rows {
		if !row.Valid() || row.Report() || row.Symbol != "" && row.Cash == nil {
			continue
		}
		if row.Cash != nil {
			row.Amount = *row.Cash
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

// AssetCheck compares what a statement prints for one asset, or for the cash
// of an account with holdings, with its rows: opening + changes = closing.
type AssetCheck struct {
	Asset   string           `json:"asset"` // empty for the cash
	Symbol  string           `json:"-"`
	Opening *decimal.Decimal `json:"opening,omitempty"`
	Changes decimal.Decimal  `json:"changes"`
	Closing *decimal.Decimal `json:"closing,omitempty"`
	// State is unchecked when the statement does not print both ends.
	State string    `json:"state"`
	Rows  int       `json:"rows"`
	To    time.Time `json:"-"`
}

// The states of an AssetCheck.
const (
	AssetMatched   = "matched"
	AssetDifferent = "different"
	AssetUnchecked = "unchecked"
)

func (c *AssetCheck) compare() {
	switch {
	case c.Opening == nil || c.Closing == nil:
		c.State = AssetUnchecked
	case c.Opening.Add(c.Changes).Equal(*c.Closing):
		c.State = AssetMatched
	default:
		c.State = AssetDifferent
	}
}

// CheckAssets checks every asset of a statement with holdings. The cash is last.
// A deposit account without holdings checks its printed cash balances too.
func CheckAssets(ext *Extraction) []AssetCheck {
	if ext.Statement == nil {
		return nil
	}
	if !holdsSecurities(ext.Statement.AccountType, ext.Positions) {
		kind := strings.ToLower(strings.TrimSpace(ext.Statement.AccountType))
		if model.IsPortfolioAccountType(kind) || model.IsLiabilityAccountType(kind) {
			return nil
		}
		opening, opens := printedAmount(ext.Statement.Summary.Opening)
		closing, closes := printedAmount(ext.Statement.Summary.Closing)
		if !opens || !closes {
			return nil
		}
		m := CashMovement(ext.Rows)
		cash := AssetCheck{Changes: m.Net, Rows: len(m.Rows), Opening: &opening, Closing: &closing}
		cash.compare()
		return []AssetCheck{cash}
	}
	var checks []AssetCheck
	find := func(symbol, name string) *AssetCheck {
		i := slices.IndexFunc(checks, func(c AssetCheck) bool { return c.Symbol == symbol })
		if i < 0 {
			i, checks = len(checks), append(checks, AssetCheck{Asset: cmp.Or(name, symbol), Symbol: symbol})
		}
		return &checks[i]
	}
	for _, p := range ext.Positions {
		if !p.Valid() {
			continue
		}
		c := find(p.Symbol, p.Security)
		if c.Closing != nil { // another lot of the same asset
			total := c.Closing.Add(p.Quantity)
			c.Closing = &total
			if c.Opening != nil && p.Opening != nil {
				total := c.Opening.Add(*p.Opening)
				c.Opening = &total
			} else {
				c.Opening = nil
			}
			continue
		}
		c.Opening, c.Closing, c.To = p.Opening, &p.Quantity, p.AsOf
	}
	for _, r := range ext.Rows {
		if r.Valid() && !r.Report() && r.Symbol != "" {
			c := find(r.Symbol, r.Security)
			c.Changes, c.Rows = c.Changes.Add(r.Amount), c.Rows+1
		}
	}
	m := CashMovement(ext.Rows)
	cash := AssetCheck{Changes: m.Net, Rows: len(m.Rows)}
	opening, opens := printedAmount(ext.Statement.Summary.Opening)
	closing, closes := printedAmount(ext.Statement.Summary.Closing)
	if opens && closes {
		cash.Opening, cash.Closing = &opening, &closing
	}
	if cash.Rows > 0 || opens && closes {
		checks = append(checks, cash)
	}
	for i := range checks {
		checks[i].compare()
	}
	return checks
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
	loanStatement := ext.Loan != nil || strings.EqualFold(strings.TrimSpace(st.AccountType), "loan")
	note := func(page int, format string, args ...any) {
		notices = append(notices, StatementIssue{Code: "unbalanced", Page: page, Message: fmt.Sprintf(format, args...)})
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

	if loanStatement {
		// A loan statement is checked by its payments and principal (#1258):
		// its summary entry counts, payment totals, fees and escrow outflows
		// are not principal rows and are never compared with them.
		if ext.Loan != nil {
			if checkLoanTotals(ext, ext.Loan, note) {
				checked = true
			}
			checkLoanNextPayment(ext.Loan, note)
		}
		if s.DebitCount > 0 || s.CreditCount > 0 {
			checked = true
		}
	} else {
		if net, ok := figure("net change", s.Net); ok && !same(m.Net, net) {
			note(0, "The rows add up to %s, but the statement lists a net change of %s: a difference of %s.", m.Net, net, m.Net.Sub(net))
		}
		if debits, ok := figure("total money out", s.Debits); ok && !debits.Abs().Equal(m.Debits) {
			note(0, "Money out adds up to %s, but the statement lists %s: a difference of %s.", m.Debits, debits.Abs(), m.Debits.Sub(debits.Abs()))
		}
		if credits, ok := figure("total money in", s.Credits); ok && !credits.Abs().Equal(m.Credits) {
			note(0, "Money in adds up to %s, but the statement lists %s: a difference of %s.", m.Credits, credits.Abs(), m.Credits.Sub(credits.Abs()))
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
	}
	var opening, closing decimal.Decimal
	var haveOpening, haveClosing bool
	if s.Opening != "" && s.Closing != "" {
		opening, haveOpening = figure("opening balance", s.Opening)
		closing, haveClosing = figure("closing balance", s.Closing)
	}
	if change := closing.Sub(opening); haveOpening && haveClosing && !same(m.Net, change) {
		gap := change.Sub(m.Net)
		if liability {
			gap = decimal.Min(gap.Abs(), change.Add(m.Net).Abs()) // the balance can be printed as what is owed
		}
		if loanStatement {
			note(0, "The balance goes from %s to %s, a change of %s, but the rows add up to %s: a difference of %s.",
				opening.StringFixed(2), closing.StringFixed(2), change.StringFixed(2), m.Net.StringFixed(2), gap.StringFixed(2))
		} else {
			note(0, "The balance goes from %s to %s, a change of %s, but the rows add up to %s: a difference of %s.", opening, closing, change, m.Net, gap)
		}
	}

	for _, c := range CheckAssets(ext) {
		if c.Asset == "" || c.State == AssetUnchecked {
			continue
		}
		checked = true
		if c.State == AssetDifferent {
			change := c.Closing.Sub(*c.Opening)
			note(0, "%s goes from %s to %s, a change of %s, but its rows add up to %s: a difference of %s.", c.Asset, c.Opening, c.Closing, change, c.Changes, change.Sub(c.Changes))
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
			note(row.Page, "Line %d prints a balance of %s, but the rows before it lead to %s: a difference of %s.", row.Line, after, lead, after.Sub(lead))
		}
		last, moved, known = after, decimal.Zero, true
	}

	// A brokerage's reported balance includes holdings, so only a cash account
	// can compare it with the summary.
	if ext.ClosingBalance != nil && !holdsSecurities(st.AccountType, ext.Positions) {
		if printed, ok := printedAmount(s.Closing); ok {
			checked = true
			if !same(*ext.ClosingBalance, printed) {
				note(0, "The statement gives two closing balances: %s and %s: a difference of %s.", *ext.ClosingBalance, printed, ext.ClosingBalance.Sub(printed))
			}
		}
	}
	return checked, notices
}

// RowsMoveDebtBackwards reports whether a card's or loan's rows say that money
// was paid while the printed debt grew by that much, or the reverse. CheckTotals
// accepts either sign for these accounts, because the debt may be printed as a
// positive or a negative number, so it does not notice rows that were all read
// the wrong way round.
func RowsMoveDebtBackwards(ext *Extraction) bool {
	st := ext.Statement
	if st == nil || !model.IsLiabilityAccountType(strings.ToLower(strings.TrimSpace(st.AccountType))) {
		return false
	}
	opening, okOpening := printedAmount(st.Summary.Opening)
	closing, okClosing := printedAmount(st.Summary.Closing)
	if !okOpening || !okClosing {
		return false
	}
	grew := closing.Sub(opening)
	if opening.Add(closing).IsNegative() {
		grew = grew.Neg()
	}
	return !grew.IsZero() && CashMovement(ext.Rows).Net.Equal(grew)
}

// loanPaymentHasBreakdown reports whether a payment prints any part of how it
// was applied.
func loanPaymentHasBreakdown(p LoanPayment) bool {
	return p.Principal != nil || p.Interest != nil || p.Escrow != nil || p.Fees != nil || p.Unapplied != nil
}

// loanPrincipalPaid is the sum of the positive principal entries read.
func loanPrincipalPaid(rows []ParsedRow) decimal.Decimal {
	paid := decimal.Zero
	for _, r := range rows {
		if r.Valid() && !r.Report() && r.Amount.IsPositive() {
			paid = paid.Add(r.Amount)
		}
	}
	return paid
}

// checkLoanTotals applies the two loan totals checks that need the printed
// period figures: the payment list adds up to the printed period totals, and
// the principal entries add up to the printed period principal. Each printed
// figure that cannot be confirmed is one notice naming the item, what the
// statement prints, what was read and the difference.
func checkLoanTotals(ext *Extraction, loan *LoanDetails, note func(int, string, ...any)) bool {
	period := loan.PaidInPeriod
	if period == nil {
		return false
	}
	allTotals, allSplit := true, true
	for _, p := range loan.Payments {
		if p.Total == nil {
			allTotals = false
		}
		if !loanPaymentHasBreakdown(p) {
			allSplit = false
		}
	}
	sum := func(get func(LoanPayment) *decimal.Decimal) decimal.Decimal {
		total := decimal.Zero
		for _, p := range loan.Payments {
			if v := get(p); v != nil {
				total = total.Add(*v)
			}
		}
		return total
	}
	fields := []struct {
		name    string
		printed *decimal.Decimal
		get     func(LoanPayment) *decimal.Decimal
		known   bool
	}{
		{"total paid in this period", period.Total, func(p LoanPayment) *decimal.Decimal { return p.Total }, allTotals},
		{"principal paid in this period", period.Principal, func(p LoanPayment) *decimal.Decimal { return p.Principal }, allSplit},
		{"interest paid in this period", period.Interest, func(p LoanPayment) *decimal.Decimal { return p.Interest }, allSplit},
		{"escrow paid in this period", period.Escrow, func(p LoanPayment) *decimal.Decimal { return p.Escrow }, allSplit},
		{"fees paid in this period", period.Fees, func(p LoanPayment) *decimal.Decimal { return p.Fees }, allSplit},
		{"unapplied amount paid in this period", period.Unapplied, func(p LoanPayment) *decimal.Decimal { return p.Unapplied }, allSplit},
	}
	for _, f := range fields {
		if f.printed == nil || !f.known {
			continue
		}
		read := sum(f.get)
		if !read.Equal(*f.printed) {
			note(0, "The statement prints %s as %s, but the payments read add up to %s: a difference of %s.",
				f.name, f.printed.StringFixed(2), read.StringFixed(2), read.Sub(*f.printed).Abs().StringFixed(2))
		}
	}
	if period.Principal != nil {
		paid := loanPrincipalPaid(ext.Rows)
		if !paid.Equal(*period.Principal) {
			note(0, "The statement prints principal paid in this period as %s, but the principal entries read add up to %s: a difference of %s.",
				period.Principal.StringFixed(2), paid.StringFixed(2), paid.Sub(*period.Principal).Abs().StringFixed(2))
		}
	}
	return true
}

// checkLoanNextPayment compares the printed regular monthly payment total
// with the next payment terms: principal and interest plus escrow. A missing
// total or any missing part skips the check, and a total that includes past
// due amounts, late fees or other fees is never copied into that field.
func checkLoanNextPayment(loan *LoanDetails, note func(int, string, ...any)) {
	if loan == nil || loan.NextPaymentTotal == nil || loan.PrincipalAndInterest == nil || loan.Escrow == nil {
		return
	}
	read := loan.PrincipalAndInterest.Add(*loan.Escrow)
	if read.Equal(*loan.NextPaymentTotal) {
		return
	}
	note(0, "The statement prints the regular monthly payment as %s, but the next payment terms read add up to %s: a difference of %s.",
		loan.NextPaymentTotal.StringFixed(2), read.StringFixed(2), read.Sub(*loan.NextPaymentTotal).Abs().StringFixed(2))
}

// loanRowsProven reports whether the loan statement's own printed principal
// proves its principal rows: either the printed principal paid this period
// matches the positive principal entries, or the printed opening and closing
// balances change by the rows' net.
func loanRowsProven(ext *Extraction) bool {
	if ext.Statement == nil {
		return false
	}
	if loan := ext.Loan; loan != nil && loan.PaidInPeriod != nil && loan.PaidInPeriod.Principal != nil {
		if loanPrincipalPaid(ext.Rows).Equal(*loan.PaidInPeriod.Principal) {
			return true
		}
	}
	s := ext.Statement.Summary
	if s.Opening == "" || s.Closing == "" {
		return false
	}
	opening, okOpen := printedAmount(s.Opening)
	closing, okClose := printedAmount(s.Closing)
	if !okOpen || !okClose {
		return false
	}
	net := CashMovement(ext.Rows).Net
	change := closing.Sub(opening)
	return net.Equal(change) || net.Neg().Equal(change)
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
	if ext.Loan != nil || strings.EqualFold(strings.TrimSpace(ext.Statement.AccountType), "loan") {
		// Summary payment totals and counts say nothing about the principal
		// rows; only the printed principal or the printed balance change does.
		return loanRowsProven(ext)
	}
	m := CashMovement(ext.Rows)
	proves := func(printed string, rows decimal.Decimal) bool {
		d, ok := printedAmount(printed)
		return ok && d.Abs().Equal(rows.Abs())
	}
	return proves(s.Net, m.Net) || s.Opening != "" && s.Closing != "" || s.Debits != "" && proves(s.Credits, m.Credits)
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
