package planstatement

import (
	"fmt"
	"time"
)

// Repeat is a row that a reader of one part also lists, although another part
// has the same event as Of.
type Repeat struct{ Row, Of Row }

// Scattered makes a stock plan statement that names the company by the first
// word of its name only. Two releases were sold at once, so no running table has
// them: a list near the start and the details far behind it print them. The
// page of one payment goes on with the same payment on the next one. The shares
// of six releases that were sold to cover tax are printed without their money.
// Two releases, and two sales, are alike in everything but number and day.
func Scattered() *Statement {
	s := &Statement{Style: Style{Company: "Tessaly"}, HeldAs: "Tessaly Grid Systems Inc - Ordinary Shares - Class A",
		Rows: map[int][]Row{}, Start: date(2025, 1, 1), End: date(2026, 9, 30), Releases: 14, Sales: 8, Repeats: map[int][]Repeat{}}
	type award struct {
		id                                    string
		vest                                  time.Time
		gross, withheld, covered, sold, cents int64
	}
	var awards []award
	for i, q := range []struct {
		vest                     time.Time
		gross, withheld, covered [2]int64
		sold                     [2]int64
	}{
		{vest: date(2025, 2, 14), gross: [2]int64{52, 33}, withheld: [2]int64{20, 13}},
		{vest: date(2025, 5, 15), gross: [2]int64{47, 29}, covered: [2]int64{18, 11}},
		{vest: date(2025, 8, 15), gross: [2]int64{40, 40}, covered: [2]int64{16, 16}},
		{vest: date(2025, 11, 14), gross: [2]int64{57, 26}, covered: [2]int64{23, 10}},
		{vest: date(2026, 2, 13), gross: [2]int64{48, 31}, withheld: [2]int64{19, 12}, sold: [2]int64{29, 19}},
		{vest: date(2026, 5, 15), gross: [2]int64{61, 35}, withheld: [2]int64{24, 14}},
		{vest: date(2026, 8, 14), gross: [2]int64{44, 27}, withheld: [2]int64{17, 11}},
	} {
		for k := range 2 {
			awards = append(awards, award{fmt.Sprintf("AG-%d", 2101+17*len(awards)), q.vest, q.gross[k], q.withheld[k], q.covered[k], q.sold[k], int64(3712 + 85*i)})
		}
		if i >= 3 {
			s.Bank = append(s.Bank, Bank{q.vest, q.gross[0] + q.gross[1]})
		}
	}

	s.line(1, "Equity Plan Statement")
	s.line(1, "Participant: Example Holder    Account ending 6054")
	s.line(1, "Period: %s to %s    Amounts in USD", shown(s.Start), shown(s.End))
	s.line(2, "About this statement. This page has no entries.")
	s.line(3, "Release overview: Tessaly")
	s.line(3, "Date    Award    Released    Withheld    Sold    Delivered    Market price")

	// listed gives the rows of a release on the line that is its place.
	listed := func(page int, text string, a award) []Row {
		var rows []Row
		for _, part := range []struct {
			name   string
			shares int64
		}{{"Released", a.gross}, {"Withheld for tax", -a.withheld}, {"Sold to cover tax", -a.covered}, {"Sold", -a.sold}} {
			if part.shares == 0 {
				continue
			}
			row := Row{"activity": "transfer", "symbol": s.Company, "quantity": fmt.Sprint(part.shares), "reference": a.id, "description": part.name + " " + a.id}
			switch part.name {
			case "Sold to cover tax":
				row["activity"] = "sell"
			case "Sold":
				row["activity"], row["amount"] = "sell", money(a.sold*a.cents-495)
			}
			if a.sold == 0 {
				row["posted_date"] = iso(a.vest.AddDate(0, 0, 3))
			}
			s.stamp(page, text, a.vest, row)
			rows = append(rows, row)
		}
		return rows
	}
	first := map[string][]Row{}
	for _, a := range awards {
		text := s.line(3, "%s    %s    %d    %d    %d    %d    $%s", shown(a.vest), a.id, a.gross, a.withheld, a.covered+a.sold, a.gross-a.withheld-a.covered-a.sold, money(a.cents))
		if a.sold > 0 {
			first[a.id] = listed(3, text, a)
			s.Rows[3] = append(s.Rows[3], first[a.id]...)
		}
	}

	// The details. Those of the releases that were sold at once come much later.
	details := func(page int, a award) string {
		title := s.line(page, "Release details    Award %s", a.id)
		s.line(page, "Security: Tessaly    Release date: %s", shown(a.vest))
		s.line(page, "Market price per share    $%s", money(a.cents))
		s.line(page, "Taxable amount    $%s", money(a.gross*a.cents))
		s.line(page, "Shares released    %d", a.gross)
		if a.withheld > 0 {
			s.line(page, "Shares withheld for tax    (%d)", a.withheld)
		}
		if a.covered > 0 {
			s.line(page, "Shares sold to cover tax    (%d)", a.covered)
		}
		return title
	}
	on := 0
	for _, a := range awards {
		if a.sold > 0 {
			continue
		}
		page := 4 + on/2
		on++
		details(page, a)
		s.line(page, "Shares delivered to you    %d", a.gross-a.withheld-a.covered)
	}
	for _, a := range awards {
		if a.sold == 0 {
			continue
		}
		title := details(17, a)
		net := a.sold*a.cents - 495
		s.line(17, "Shares sold    (%d)", a.sold)
		s.line(17, "Shares delivered to you    0")
		s.line(17, "Gross proceeds    $%s", money(a.sold*a.cents))
		s.line(17, "Commission    $%s", money(495))
		text := s.line(17, "Net proceeds sent to your bank    $%s", money(net))
		s.row(17, text, a.vest, Row{"activity": "withdrawal", "amount": money(-net), "description": "Net proceeds of " + a.id + " sent to your bank"})
		for i, row := range listed(17, title, a) {
			s.Repeats[17] = append(s.Repeats[17], Repeat{row, first[a.id][i]})
		}
	}

	// The shares, by day: what a release delivered, and each sale.
	held := int64(210)
	opening := held
	s.line(10, "Share account: Tessaly")
	s.line(10, "Date    Entry    Shares    Price    Balance")
	s.line(10, "%s    Opening balance    %d", shown(s.Start), held)
	type sale struct {
		day           time.Time
		shares, cents int64
	}
	sales := []sale{{date(2025, 3, 11), 24, 3745}, {date(2025, 4, 8), 18, 3910}, {date(2025, 6, 10), 18, 3910}, {date(2025, 9, 9), 37, 3988},
		{date(2025, 12, 2), 41, 4021}, {date(2026, 3, 17), 22, 4077}, {date(2026, 6, 9), 33, 4155}, {date(2026, 9, 1), 15, 4230}}
	lines := 0
	post := func(day time.Time, what string, shares, cents int64) (int, string) {
		page := 10 + lines/12
		lines++
		held += shares
		return page, s.line(page, "%s    %s    %d    $%s    %d", shown(day), what, shares, money(cents), held)
	}
	sold := 0
	sell := func(before time.Time) {
		for ; sold < len(sales) && sales[sold].day.Before(before); sold++ {
			x := sales[sold]
			page, text := post(x.day, fmt.Sprintf("Sale %d", 70311+sold), -x.shares, x.cents)
			s.row(page, text, x.day, Row{"activity": "sell", "symbol": s.Company, "quantity": fmt.Sprint(-x.shares), "amount": money(x.shares*x.cents - 615), "description": fmt.Sprintf("Sale %d", 70311+sold), "reference": fmt.Sprint(70311 + sold)})
		}
	}
	for _, a := range awards {
		if a.sold > 0 {
			continue
		}
		sell(a.vest)
		page, text := post(a.vest.AddDate(0, 0, 3), "Release "+a.id, a.gross-a.withheld-a.covered, a.cents)
		s.Rows[page] = append(s.Rows[page], listed(page, text, a)...)
	}
	sell(s.End)
	s.line(11, "%s    Closing balance    %d", shown(s.End), held)

	// What became of the money of each sale. The last one goes on overleaf.
	for i, x := range sales {
		page := 12 + i/2
		if i == len(sales)-1 {
			page = 18
		}
		net := x.shares*x.cents - 615
		s.line(page, "Sale %d    Settled %s", 70311+i, shown(x.day))
		s.line(page, "Tessaly    %d shares sold at $%s", x.shares, money(x.cents))
		s.line(page, "Gross proceeds    $%s", money(x.shares*x.cents))
		s.line(page, "Fees    $%s", money(615))
		text := s.line(page, "Sent to your bank %s    $%s", shown(x.day), money(net))
		paid := Row{"activity": "withdrawal", "amount": money(-net), "description": fmt.Sprintf("Proceeds of sale %d sent to your bank", 70311+i)}
		s.row(page, text, x.day, paid)
		if page == 18 {
			s.line(19, "Sale %d, continued", 70311+i)
			s.line(19, "Payment instructions: bank account ending 0093")
			text = s.line(19, "%s    Payment to your bank    $%s", shown(x.day), money(net))
			again := Row{"activity": "withdrawal", "amount": money(-net), "description": fmt.Sprintf("Payment %d to your bank", 70311+i)}
			s.stamp(19, text, x.day, again)
			s.Repeats[19] = []Repeat{{again, paid}}
		}
	}
	s.line(16, "Market price at the end of each month")
	for m := range 14 {
		s.line(16, "%s    $%s", shown(date(2025, time.Month(8+m), 0)), money(int64(3900+24*m)))
	}
	s.line(20, "Cash - USD")
	s.line(20, "%s    Opening balance    $0.00", shown(s.Start))
	s.line(20, "%s    Closing balance    $0.00", shown(s.End))

	s.line(1, "Tessaly    %d shares    $42.90    $%s", held, money(held*4290))
	s.Cash = [2]string{"0.00", "0.00"}
	s.Facts = Row{"institution": "Example Equity Services", "account_type": "brokerage", "account_last4": "6054", "currency": "USD"}
	s.Positions = []Row{{"symbol": "Tessaly", "name": "Tessaly", "asset_kind": "equity", "quantity": fmt.Sprint(held), "opening": fmt.Sprint(opening)}}
	s.Notices = []string{
		"Lines 14, 16, 19, 21, 24, 26: the statement prints units that were sold and no money for them, so only the units are booked.",
		"Lines 39, 40, 41, 42, 43, 44, 45, 46, 47, 54 need a source check: no dated source line could be matched. Line 39: 2025-03-11, -892.65, page 12; Line 40: 2025-04-08, -697.65, page 12; Line 41: 2025-06-10, -697.65, page 13; Line 42: 2025-09-09, -1469.41, page 13; Line 43: 2025-12-02, -1642.46, page 14; Line 44: 2026-03-17, -890.79, page 14; Line 45: 2026-06-09, -1365.00, page 15; Line 46: 2026-02-13, -1170.13, page 17; Line 47: 2026-02-13, -764.93, page 17; Line 54: 2026-09-01, -628.35, page 18. Compare the date and amount of each line with the same line on the statement.",
		"7 rows repeat an event of another line and are left out: Released AG-2237 on 2026-02-13, 48 Tessaly, page 17 (line 1); " +
			"Withheld for tax AG-2237 on 2026-02-13, -19 Tessaly, page 17 (line 2); Sold AG-2237 on 2026-02-13, -29 Tessaly, page 17 (line 3); " +
			"Released AG-2254 on 2026-02-13, 31 Tessaly, page 17 (line 4); Withheld for tax AG-2254 on 2026-02-13, -12 Tessaly, page 17 (line 5); " +
			"Sold AG-2254 on 2026-02-13, -19 Tessaly, page 17 (line 6); Payment 70318 to your bank on 2026-09-01, -628.35, page 19 (line 54).",
	}
	return s
}
