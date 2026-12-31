package service

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// LoanTermParts are one set of loan terms on a day. Empty values are unknown
// and inherit from earlier rows.
type LoanTermParts struct {
	Rate                 *decimal.Decimal
	RateType             string
	RateChangesOn        *time.Time
	PrincipalAndInterest *decimal.Decimal
	Escrow               *decimal.Decimal
	MaturesOn            *time.Time
	InterestOnlyUntil    *time.Time
	OpenedOn             *time.Time
	OriginalAmount       *decimal.Decimal
	CreditLimit          *decimal.Decimal
	EscrowBalance        *decimal.Decimal
}

// LoanTermDay is one day whose effective terms differ from the day before.
type LoanTermDay struct {
	EffectiveOn string        `json:"effective_on"`
	Terms       LoanTermParts `json:"terms"`
	Changed     []string      `json:"changed,omitempty"`
}

type loanTermRank struct {
	day     time.Time
	byOwner bool
	id      int64
}

func loanRank(r model.LoanTerm) loanTermRank {
	return loanTermRank{day: r.EffectiveOn, byOwner: r.ByOwner(), id: r.ID}
}

func (a loanTermRank) after(b loanTermRank) bool {
	if !a.day.Equal(b.day) {
		return a.day.After(b.day)
	}
	if a.byOwner != b.byOwner {
		return a.byOwner
	}
	return a.id > b.id
}

// EffectiveLoanTerms takes each field from the latest non-empty row effective
// on or before day, with the owner's row winning a tie on the same day.
func EffectiveLoanTerms(rows []model.LoanTerm, day time.Time) LoanTermParts {
	return effectiveLoanTerms(rows, day, false)
}

// CurrentLoanTerms is what the loan page shows today. A statement row, corrected
// or not, prints the terms in force now even when its effective day is the next
// due date still ahead; a hand-entered row waits for its effective day.
func CurrentLoanTerms(rows []model.LoanTerm, day time.Time) LoanTermParts {
	return effectiveLoanTerms(rows, day, true)
}

func effectiveLoanTerms(rows []model.LoanTerm, day time.Time, includeFuturePrinted bool) LoanTermParts {
	var out LoanTermParts
	rank := map[string]loanTermRank{}
	take := func(field string, r model.LoanTerm, ok bool, apply func()) {
		if !ok {
			return
		}
		n := loanRank(r)
		if cur, seen := rank[field]; !seen || n.after(cur) {
			rank[field] = n
			apply()
		}
	}
	for _, r := range rows {
		if r.EffectiveOn.After(day) && (!includeFuturePrinted || !r.Printed()) {
			continue
		}
		take("rate", r, r.Rate != nil, func() { out.Rate = r.Rate })
		take("rate_type", r, r.RateType != nil && *r.RateType != "", func() { out.RateType = *r.RateType })
		take("rate_changes_on", r, r.RateChangesOn != nil, func() { out.RateChangesOn = r.RateChangesOn })
		take("principal_and_interest", r, r.PrincipalAndInterest != nil, func() { out.PrincipalAndInterest = r.PrincipalAndInterest })
		take("escrow", r, r.Escrow != nil, func() { out.Escrow = r.Escrow })
		take("matures_on", r, r.MaturesOn != nil, func() { out.MaturesOn = r.MaturesOn })
		take("interest_only_until", r, r.InterestOnlyUntil != nil, func() { out.InterestOnlyUntil = r.InterestOnlyUntil })
		take("opened_on", r, r.OpenedOn != nil, func() { out.OpenedOn = r.OpenedOn })
		take("original_amount", r, r.OriginalAmount != nil, func() { out.OriginalAmount = r.OriginalAmount })
		take("credit_limit", r, r.CreditLimit != nil, func() { out.CreditLimit = r.CreditLimit })
		take("escrow_balance", r, r.EscrowBalance != nil, func() { out.EscrowBalance = r.EscrowBalance })
	}
	return out
}

// LoanTermHistory lists only the days where some term changed. It depends on
// the rows only, never on the order they were imported.
func LoanTermHistory(rows []model.LoanTerm) []LoanTermDay {
	days := map[string]time.Time{}
	for _, r := range rows {
		key := r.EffectiveOn.Format(time.DateOnly)
		days[key] = r.EffectiveOn
	}
	keys := make([]string, 0, len(days))
	for k := range days {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []LoanTermDay
	var prev *LoanTermParts
	for _, key := range keys {
		cur := EffectiveLoanTerms(rows, days[key])
		if prev == nil {
			out = append(out, LoanTermDay{EffectiveOn: key, Terms: cur, Changed: presentLoanTermFields(&cur)})
		} else if changed := loanTermFields(prev, &cur); len(changed) > 0 {
			out = append(out, LoanTermDay{EffectiveOn: key, Terms: cur, Changed: changed})
		}
		c := cur
		prev = &c
	}
	return out
}

// loanTermFields lists the term fields present on both sides whose values
// differ. A field that first appears or stops being printed is not a change,
// and escrow_balance is a balance that moves monthly, not a term.
func loanTermFields(a, b *LoanTermParts) []string {
	if a == nil || b == nil {
		return nil
	}
	var out []string
	diff := func(name string, changed bool) {
		if changed {
			out = append(out, name)
		}
	}
	dec := func(x, y *decimal.Decimal) bool {
		return x != nil && y != nil && !x.Equal(*y)
	}
	day := func(x, y *time.Time) bool {
		return x != nil && y != nil && x.Format(time.DateOnly) != y.Format(time.DateOnly)
	}
	str := func(x, y string) bool {
		return x != "" && y != "" && x != y
	}
	diff("rate", dec(a.Rate, b.Rate))
	diff("rate_type", str(a.RateType, b.RateType))
	diff("rate_changes_on", day(a.RateChangesOn, b.RateChangesOn))
	diff("principal_and_interest", dec(a.PrincipalAndInterest, b.PrincipalAndInterest))
	diff("escrow", dec(a.Escrow, b.Escrow))
	diff("matures_on", day(a.MaturesOn, b.MaturesOn))
	diff("interest_only_until", day(a.InterestOnlyUntil, b.InterestOnlyUntil))
	diff("opened_on", day(a.OpenedOn, b.OpenedOn))
	diff("original_amount", dec(a.OriginalAmount, b.OriginalAmount))
	diff("credit_limit", dec(a.CreditLimit, b.CreditLimit))
	return out
}

// presentLoanTermFields lists every term value then in force. It is the first
// history period's baseline, which has no earlier terms to compare against.
func presentLoanTermFields(p *LoanTermParts) []string {
	if p == nil {
		return nil
	}
	var out []string
	add := func(name string, present bool) {
		if present {
			out = append(out, name)
		}
	}
	add("rate", p.Rate != nil)
	add("rate_type", p.RateType != "")
	add("rate_changes_on", p.RateChangesOn != nil)
	add("principal_and_interest", p.PrincipalAndInterest != nil)
	add("escrow", p.Escrow != nil)
	add("matures_on", p.MaturesOn != nil)
	add("interest_only_until", p.InterestOnlyUntil != nil)
	add("opened_on", p.OpenedOn != nil)
	add("original_amount", p.OriginalAmount != nil)
	add("credit_limit", p.CreditLimit != nil)
	add("escrow_balance", p.EscrowBalance != nil)
	return out
}

// AmortRow is one monthly payment in a projected schedule.
type AmortRow struct {
	Date      string          `json:"date"`
	Rate      decimal.Decimal `json:"rate"`
	Payment   decimal.Decimal `json:"payment"`
	Interest  decimal.Decimal `json:"interest"`
	Principal decimal.Decimal `json:"principal"`
	Extra     decimal.Decimal `json:"extra,omitempty"`
	Balance   decimal.Decimal `json:"balance"`
}

// LoanProjection is what the terms say about the loan from a balance onward.
type LoanProjection struct {
	PayoffDate        *string         `json:"payoff_date,omitempty"`
	PaidOff           bool            `json:"paid_off,omitempty"`
	Estimated         bool            `json:"estimated,omitempty"`
	RemainingInterest decimal.Decimal `json:"remaining_interest"`
	TotalMonths       int             `json:"total_months"`
	Missing           []string        `json:"missing,omitempty"`
	Note              string          `json:"note,omitempty"`
	Schedule          []AmortRow      `json:"schedule,omitempty"`
}

// ProjectionParams is the state a projection starts from.
type ProjectionParams struct {
	Balance      decimal.Decimal // what is owed, positive
	Today        time.Time
	Terms        []model.LoanTerm
	ExtraMonthly decimal.Decimal
	ExtraOnceDay *time.Time
	ExtraOnce    decimal.Decimal
}

func roundMoney(d decimal.Decimal) decimal.Decimal { return d.Round(2) }

func monthsBetween(from, to time.Time) int {
	return int(to.Year()-from.Year())*12 + int(to.Month()-from.Month())
}

func addMonthsClamped(day time.Time, months int) time.Time {
	y, m, d := day.Date()
	total := int(m) - 1 + months
	ny := y + total/12
	nm := total%12 + 1
	if total%12 < 0 {
		ny--
		nm += 12
	}
	last := time.Date(ny, time.Month(nm)+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if d > last {
		d = last
	}
	return time.Date(ny, time.Month(nm), d, 0, 0, 0, 0, time.UTC)
}

func amortizedPayment(balance, rate decimal.Decimal, months int) decimal.Decimal {
	if months <= 0 {
		return balance
	}
	r := rate.Div(decimal.NewFromInt(1200)).InexactFloat64()
	if r == 0 {
		return roundMoney(balance.Div(decimal.NewFromInt(int64(months))))
	}
	f := balance.InexactFloat64() * r / (1 - math.Pow(1+r, -float64(months)))
	return roundMoney(decimal.NewFromFloat(f))
}

func (a loanTermRank) equal(b loanTermRank) bool {
	return a.day.Equal(b.day) && a.byOwner == b.byOwner && a.id == b.id
}

// latestPaymentRow picks the row that states the monthly payment in force on
// day, ordered like the terms: latest effective day, the owner's row wins a tie.
func latestPaymentRow(rows []model.LoanTerm, day time.Time) *model.LoanTerm {
	var best *model.LoanTerm
	var bestRank loanTermRank
	for i := range rows {
		r := &rows[i]
		if r.EffectiveOn.After(day) || r.PrincipalAndInterest == nil {
			continue
		}
		n := loanRank(*r)
		if best == nil || n.after(bestRank) {
			best, bestRank = r, n
		}
	}
	return best
}

// NextPaymentDay picks the next monthly due day from the statement rows (whose
// effective day is the printed due date), moved forward to today when past.
func NextPaymentDay(rows []model.LoanTerm, today time.Time) time.Time {
	var start time.Time
	for _, r := range rows {
		if r.Printed() && r.EffectiveOn.After(start) {
			start = r.EffectiveOn
		}
	}
	if start.IsZero() {
		y, m, _ := today.Date()
		return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0)
	}
	for start.Before(today) {
		start = addMonthsClamped(start, 1)
	}
	return start
}

// ProjectLoan projects from balance and next due day monthly. It returns the
// reason in Missing or Note instead of looping forever when a payoff cannot be
// worked out.
func ProjectLoan(p ProjectionParams) LoanProjection {
	if p.Balance.Sign() <= 0 {
		return LoanProjection{PaidOff: true}
	}
	today := p.Today
	if today.IsZero() {
		today = time.Now().UTC()
	}
	start := NextPaymentDay(p.Terms, today)
	eff := EffectiveLoanTerms(p.Terms, start)
	var missing []string
	if eff.Rate == nil {
		missing = append(missing, "interest rate")
	}
	if eff.PrincipalAndInterest == nil && (eff.InterestOnlyUntil == nil || eff.CreditLimit != nil) && eff.MaturesOn == nil {
		missing = append(missing, "monthly payment")
	}
	if eff.CreditLimit != nil && eff.PrincipalAndInterest == nil {
		missing = append(missing, "monthly payment (a line of credit has no fixed payment)")
	}
	if len(missing) > 0 {
		return LoanProjection{Missing: missing}
	}
	if eff.PrincipalAndInterest == nil && eff.InterestOnlyUntil == nil {
		return LoanProjection{Missing: []string{"monthly payment"}}
	}
	rate := *eff.Rate
	balance := roundMoney(p.Balance)
	scheduled := eff.PrincipalAndInterest
	estimated := eff.MaturesOn == nil
	var prevRate *decimal.Decimal
	wasIO := eff.InterestOnlyUntil != nil && !start.After(*eff.InterestOnlyUntil)
	var lastPayment loanTermRank
	hasPayment := false
	var onceDone bool
	var rowsOut []AmortRow
	totalInterest := decimal.Zero
	payoff := time.Time{}
	note := ""
	for n := 0; n < 1200; n++ {
		day := addMonthsClamped(start, n)
		cur := EffectiveLoanTerms(p.Terms, day)
		if cur.Rate == nil {
			return LoanProjection{Missing: []string{"interest rate (none from " + day.Format(time.DateOnly) + ")"}}
		}
		rate = *cur.Rate
		matures := cur.MaturesOn
		iou := cur.InterestOnlyUntil
		ioActive := iou != nil && !day.After(*iou)
		paymentTermChanged := false
		if row := latestPaymentRow(p.Terms, day); row != nil {
			rank := loanRank(*row)
			if !hasPayment || !rank.equal(lastPayment) {
				paymentTermChanged = true
				scheduled = row.PrincipalAndInterest
				lastPayment, hasPayment = rank, true
			}
		}
		rateChanged := prevRate != nil && !rate.Equal(*prevRate)
		if cur.PrincipalAndInterest != nil && scheduled == nil {
			scheduled = cur.PrincipalAndInterest
		}
		recast := func() {
			if matures == nil {
				return
			}
			rem := monthsBetween(day, *matures)
			if rem < 1 {
				rem = 1
			}
			pay := amortizedPayment(balance, rate, rem)
			scheduled = &pay
		}
		if wasIO && !ioActive {
			if !paymentTermChanged {
				recast()
				if scheduled == nil || (cur.PrincipalAndInterest != nil && scheduled.Equal(*cur.PrincipalAndInterest)) {
					if matures == nil {
						scheduled = cur.PrincipalAndInterest
					}
				}
			}
		} else if rateChanged && !paymentTermChanged {
			recast()
		}
		if scheduled == nil && !ioActive {
			if cur.PrincipalAndInterest != nil {
				scheduled = cur.PrincipalAndInterest
			} else {
				return LoanProjection{Missing: []string{"monthly payment"}}
			}
		}
		interest := roundMoney(balance.Mul(rate).Div(decimal.NewFromInt(1200)))
		var payment decimal.Decimal
		if ioActive {
			payment = interest
		} else {
			payment = *scheduled
			if payment.LessThan(interest) {
				return LoanProjection{Note: fmt.Sprintf("The monthly payment of %s does not cover the interest of %s for this balance. Payoff date cannot be worked out.", payment, interest), Missing: []string{"monthly payment above interest"}}
			}
			if payment.Equal(interest) && matures == nil {
				return LoanProjection{Note: "The monthly payment only covers the interest, so the loan never pays off.", Missing: []string{"monthly payment above interest"}}
			}
		}
		extra := decimal.Zero
		if p.ExtraMonthly.IsPositive() {
			extra = extra.Add(p.ExtraMonthly)
		}
		if !onceDone && p.ExtraOnce.IsPositive() && p.ExtraOnceDay != nil && !day.Before(*p.ExtraOnceDay) {
			extra = extra.Add(p.ExtraOnce)
			onceDone = true
		}
		principal := payment.Sub(interest)
		if principal.IsNegative() {
			principal = decimal.Zero
		}
		if ioActive {
			principal = decimal.Zero
		}
		totalPrincipal := principal.Add(extra)
		if totalPrincipal.GreaterThanOrEqual(balance) {
			principal = balance.Sub(extra)
			if principal.IsNegative() {
				principal = decimal.Zero
				extra = balance
			}
			payment = interest.Add(principal)
			balance = decimal.Zero
		} else {
			balance = balance.Sub(totalPrincipal)
			if matures != nil && !day.Before(*matures) {
				// Balloon: the maturity payment clears what is left.
				extra = extra.Add(balance)
				payment = interest.Add(principal)
				balance = decimal.Zero
			}
		}
		totalInterest = totalInterest.Add(interest)
		rowsOut = append(rowsOut, AmortRow{Date: day.Format(time.DateOnly), Rate: rate, Payment: payment, Interest: interest, Principal: principal, Extra: extra, Balance: balance})
		if balance.IsZero() {
			payoff = day
			break
		}
		prev := rate
		prevRate = &prev
		wasIO = ioActive
		if n == 1199 {
			return LoanProjection{Note: "The loan does not pay off within 100 years at this payment.", Missing: []string{"payoff date"}}
		}
	}
	out := LoanProjection{
		RemainingInterest: totalInterest, TotalMonths: len(rowsOut), Schedule: rowsOut,
		Estimated: estimated, Note: note, Missing: nil,
	}
	if !payoff.IsZero() {
		s := payoff.Format(time.DateOnly)
		out.PayoffDate = &s
	}
	return out
}

// LoanExtraSummary compares two projections for the extra-payment calculator.
type LoanExtraSummary struct {
	Projection    LoanProjection  `json:"projection"`
	InterestSaved decimal.Decimal `json:"interest_saved"`
	MonthsEarlier int             `json:"months_earlier"`
	PayoffDate    *string         `json:"payoff_date,omitempty"`
}

func paydayMonths(a, b *string) int {
	if a == nil || b == nil {
		return 0
	}
	da, errA := time.Parse(time.DateOnly, *a)
	db, errB := time.Parse(time.DateOnly, *b)
	if errA != nil || errB != nil {
		return 0
	}
	return monthsBetween(da, db)
}

// ProjectLoanWithExtras returns the projection with extra payments and how it
// compares with the unchanged schedule.
func ProjectLoanWithExtras(p ProjectionParams) LoanExtraSummary {
	baseParams := p
	baseParams.ExtraMonthly, baseParams.ExtraOnce, baseParams.ExtraOnceDay = decimal.Zero, decimal.Zero, nil
	base := ProjectLoan(baseParams)
	with := ProjectLoan(p)
	saved := base.RemainingInterest.Sub(with.RemainingInterest)
	if saved.IsNegative() {
		saved = decimal.Zero
	}
	earlier := paydayMonths(with.PayoffDate, base.PayoffDate)
	if earlier < 0 {
		earlier = 0
	}
	return LoanExtraSummary{Projection: with, InterestSaved: saved, MonthsEarlier: earlier, PayoffDate: with.PayoffDate}
}

// LoanFieldLabel names a term field for preview notes.
func LoanFieldLabel(field string) string {
	switch field {
	case "rate":
		return "interest rate"
	case "rate_type":
		return "rate type"
	case "rate_changes_on":
		return "next rate change"
	case "principal_and_interest":
		return "monthly payment"
	case "escrow":
		return "escrow"
	case "matures_on":
		return "maturity date"
	case "interest_only_until":
		return "interest-only end"
	case "opened_on":
		return "loan date"
	case "original_amount":
		return "original amount"
	case "credit_limit":
		return "credit limit"
	case "escrow_balance":
		return "escrow balance"
	}
	return strings.ReplaceAll(field, "_", " ")
}
