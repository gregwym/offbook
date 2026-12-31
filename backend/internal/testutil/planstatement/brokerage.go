package planstatement

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Brokerage makes a quarter of an ordinary brokerage account. Its activity table
// has every event with the running cash. The income, the trades and what is not
// settled yet are printed again on pages of their own, and a dividend that was
// taxed abroad stands in the activity table after tax only.
func Brokerage() *Statement {
	s := &Statement{Style: Style{Company: "Fernhill Securities"}, Rows: map[int][]Row{}, Start: date(2026, 9, 1), End: date(2026, 11, 30)}
	type holding struct {
		symbol, name, kind string
		opening, held      decimal.Decimal
		cents              int64
	}
	n := decimal.RequireFromString
	alder := &holding{"ALDG", "Alder Grid Corp", "equity", n("40"), n("40"), 8125}
	maple := &holding{"MPLX", "Maple Broad Market Fund", "fund", n("112.406"), n("112.406"), 24310}
	cedar := &holding{"CDRW", "Cedar Works Ltd ADR", "equity", n("75"), n("75"), 3140}
	brook := &holding{"BRKN", "Brooken Foods Inc", "equity", n("18"), n("18"), 5260}
	birch := &holding{"BIRC", "Birchline Software Inc", "equity", n("0"), n("0"), 6675}
	all := []*holding{alder, maple, cedar, brook, birch}

	cash := int64(412055)
	s.Cash[0] = money(cash)
	var income, trades []string
	line := 0
	const first, perPage = 4, 17
	post := func(day time.Time, what, detail string, cents int64, rows ...Row) {
		page := first + line/perPage
		if line%perPage == 0 {
			s.line(page, "Account activity")
			s.line(page, "Date    Description    Security    Quantity    Amount    Cash balance")
			if line == 0 {
				s.line(page, "%s    Opening cash balance    %s", shown(s.Start), money(cash))
			}
		}
		line++
		cash += cents
		text := s.line(page, "%s    %s    %s    %s    %s", shown(day), what, detail, money(cents), money(cash))
		rows[len(rows)-1]["balance_after"] = money(cash)
		for _, r := range rows {
			s.row(page, text, day, r)
		}
	}
	trade := func(day time.Time, h *holding, what, shares string, price, fee int64) {
		q := n(shares)
		h.held = h.held.Add(q)
		cents := -q.Mul(decimal.NewFromInt(price)).Round(0).IntPart() - fee
		kind := "buy"
		if q.IsNegative() {
			kind = "sell"
		}
		id := fmt.Sprintf("T-%d", 55100+13*len(trades))
		trades = append(trades, fmt.Sprintf("%s    %s    %s    %s    %s at $%s    Commission $%s    Net $%s    Settles %s",
			id, shown(day), what, h.symbol, shares, money(price), money(fee), money(max(cents, -cents)), shown(day.AddDate(0, 0, 1))))
		post(day, what, h.name+"    "+shares, cents, Row{"activity": kind, "symbol": h.symbol, "asset_kind": h.kind, "quantity": shares, "amount": money(cents), "reference": id, "description": what + " " + h.name})
	}
	dividend := func(day time.Time, h *holding, gross, tax int64) {
		income = append(income, fmt.Sprintf("%s    %s    Gross $%s    Foreign tax withheld $%s    Net $%s", shown(day), h.symbol, money(gross), money(tax), money(gross-tax)))
		rows := []Row{{"activity": "dividend", "amount": money(gross), "description": "Dividend " + h.name}}
		if tax > 0 {
			rows = append(rows, Row{"activity": "withholding", "amount": money(-tax), "description": "Foreign tax withheld " + h.name})
		}
		post(day, "Dividend", h.name, gross-tax, rows...)
	}
	other := func(day time.Time, what, kind string, cents int64) {
		post(day, what, "", cents, Row{"activity": kind, "amount": money(cents), "description": what})
	}
	for m := range 3 {
		at := func(d int) time.Time { return date(2026, time.Month(9+m), d) }
		other(at(2), "Deposit from bank", "deposit", 50000)
		trade(at(3), maple, "Bought", []string{"1.95", "2.011", "1.874"}[m], int64(24100+70*m), 0)
		dividend(at(8), alder, int64(1840), 0)
		if m < 2 {
			dividend(at(9), brook, int64(945+5*m), 0)
		}
		if m != 1 {
			dividend(at(11), cedar, 4125, 619)
		}
		dividend(at(15), maple, int64(6218+31*m), 0)
		trade(at(15), maple, "Reinvestment", []string{"0.257", "0.258", "0.259"}[m], int64(24195+54*m), 0)
		trade(at(17), birch, "Bought", "6", int64(6400+95*m), 495)
		trade(at(17), birch, "Bought", "6", int64(6400+95*m), 495) // two orders alike
		trade(at(21), alder, "Sold", "-5", int64(8010+40*m), 495)
		if m == 1 {
			trade(at(22), brook, "Sold", "-18", 5190, 495)
		}
		if m == 2 {
			post(at(23), "Shares received from another broker", cedar.name+"    10", 0,
				Row{"activity": "transfer", "symbol": cedar.symbol, "asset_kind": "equity", "quantity": "10", "description": "Shares received from another broker"})
			cedar.held = cedar.held.Add(n("10"))
		}
		other(at(24), "Account service fee", "fee", -500)
		other(at(28), "Transfer to bank", "withdrawal", -int64(20000+2500*m))
		other(at(30), "Interest on cash", "interest", int64(212+7*m))
	}
	last := first + (line-1)/perPage
	s.line(last, "%s    Closing cash balance    %s", shown(s.End), money(cash))
	s.Cash[1] = money(cash)

	s.line(1, "Fernhill Securities")
	s.line(1, "Brokerage account statement    Account ending 7730")
	s.line(1, "%s to %s    All amounts in USD", shown(s.Start), shown(s.End))
	value := decimal.New(cash, -2)
	s.line(2, "Holdings")
	s.line(2, "Symbol    Name    Quantity on %s    Quantity on %s    Price    Market value", shown(s.Start), shown(s.End))
	for _, h := range all {
		worth := h.held.Mul(decimal.New(h.cents, -2)).Round(2)
		value = value.Add(worth)
		s.line(2, "%s    %s    %s    %s    $%s    $%s", h.symbol, h.name, h.opening, h.held, money(h.cents), worth.StringFixed(2))
		s.Positions = append(s.Positions, Row{"symbol": h.symbol, "name": h.name, "asset_kind": h.kind, "quantity": h.held.String(), "opening": h.opening.String()})
	}
	s.line(1, "Account value on %s    $%s", shown(s.End), value.StringFixed(2))
	s.line(1, "Cash on %s    $%s", shown(s.Start), s.Cash[0])
	s.line(1, "Cash on %s    $%s", shown(s.End), s.Cash[1])
	s.line(3, "Income this period")
	for _, text := range income {
		s.line(3, "%s", text)
	}
	s.line(last+1, "Trade confirmations")
	for _, text := range trades {
		s.line(last+1, "%s", text)
	}
	s.line(last+2, "Trades that settle after this period")
	s.line(last+2, "T-56001    %s    Buys 4 %s at $%s    Pending", shown(s.End), alder.symbol, money(8130))
	s.line(last+2, "%s", strings.Repeat("This page has terms of the account. ", 6))
	s.Facts = Row{"institution": "Fernhill Securities", "account_type": "brokerage", "account_last4": "7730", "currency": "USD"}
	s.Notices = []string{
		"Lines 1, 3, 4, 7, 12, 13, 14, 15, 17, 18, 19, 25, 26, 27, 28, 30, 33, 39, 40, 41 need a source check: no dated source line could be matched. Line 1: 2026-09-02, 500.00, page 4; Line 3: 2026-09-08, 18.40, page 4; Line 4: 2026-09-09, 9.45, page 4; Line 7: 2026-09-15, 62.18, page 4; Line 12: 2026-09-24, -5.00, page 4; Line 13: 2026-09-28, -200.00, page 4; Line 14: 2026-09-30, 2.12, page 4; Line 15: 2026-10-02, 500.00, page 4; Line 17: 2026-10-08, 18.40, page 4; Line 18: 2026-10-09, 9.50, page 4; Line 19: 2026-10-15, 62.49, page 5; Line 25: 2026-10-24, -5.00, page 5; Line 26: 2026-10-28, -225.00, page 5; Line 27: 2026-10-30, 2.19, page 5; Line 28: 2026-11-02, 500.00, page 5; Line 30: 2026-11-08, 18.40, page 5; Line 33: 2026-11-15, 62.80, page 5; Line 39: 2026-11-24, -5.00, page 6; Line 40: 2026-11-28, -250.00, page 6; Line 41: 2026-11-30, 2.26, page 6. Compare the date and amount of each line with the same line on the statement.",
		"Lines 5, 6, 31, 32 do not match the statement: the amount was not found on a statement line. Line 5: 2026-09-11, 41.25, page 4; Line 6: 2026-09-11, -6.19, page 4; Line 31: 2026-11-11, 41.25, page 5; Line 32: 2026-11-11, -6.19, page 5. Compare the date and amount of each line with the same line on the statement.",
	}
	return s
}
