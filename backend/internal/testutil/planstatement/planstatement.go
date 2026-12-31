// Package planstatement makes up statements of accounts with holdings: long
// ones of stock plans, which print one event in several places, and one of an
// ordinary brokerage. Every name and figure is invented. Next to the printed
// pages it gives the rows that a careful reader lists for each page, and a model
// server that answers with them.
package planstatement

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// Style is what one administrator calls things.
type Style struct {
	Company string
	// Ticker is printed in the holdings only. Empty prints none anywhere.
	Ticker                                                  string
	Released, Withheld, Sold, Kept, Proceeds, Fees, PaidOut string
	Release, Sale, Purchase, Opening, Closing, ID           string
	ListTitle, DetailTitle, ActivityTitle, WithdrawalTitle  string
}

var (
	Northwind = Style{
		Company: "Northwind Robotics Inc", Ticker: "NWRB",
		Released: "Shares Released", Withheld: "Shares Withheld for Taxes", Sold: "Shares Sold", Kept: "Net Amount of Shares Issued",
		Proceeds: "Gross Proceeds", Fees: "Fees", PaidOut: "Net Proceeds sent by ACH",
		Release: "Release", Sale: "Sale", Purchase: "You bought", Opening: "Opening Value", Closing: "Closing Value", ID: "RB41",
		ListTitle: "Restricted Stock Units - Activity", DetailTitle: "Release Details", ActivityTitle: "Activity", WithdrawalTitle: "Withdrawal",
	}
	Halden = Style{
		Company:  "Halden Marine Holdings plc",
		Released: "Vested quantity", Withheld: "Surrendered to cover tax", Sold: "Traded", Kept: "Delivered to participant",
		Proceeds: "Consideration", Fees: "Commission", PaidOut: "Remitted to bank",
		Release: "Vest", Sale: "Disposal", Purchase: "Plan purchase", Opening: "Balance brought forward", Closing: "Balance carried forward", ID: "AW-7",
		ListTitle: "Award Vesting Summary", DetailTitle: "Vesting Advice", ActivityTitle: "Share Ledger", WithdrawalTitle: "Settlement Note",
	}
)

// Row is one row of an answer, by the names of the row format.
type Row map[string]any

// Bank is shares that a bank reports as one movement: all that was released on
// a day, before tax.
type Bank struct {
	Day    time.Time
	Shares int64
}

type Statement struct {
	Style
	Pages [][]string
	// Rows are what a careful reader finds on each page, by page number.
	Rows    map[int][]Row
	Bank    []Bank
	Start   time.Time
	End     time.Time
	Closing decimal.Decimal
	// Releases, Sales and Purchases count the events, not the rows.
	Releases, Sales, Purchases int
	// Facts and Positions describe the whole statement in an answer.
	Facts     Row
	Positions []Row
	// Cash is the money at both ends.
	Cash [2]string
	// HeldAs is what a bank calls the security, when it says more than Company.
	HeldAs string
	// Repeats are the rows that a reader of one part lists again, by page.
	Repeats map[int][]Repeat
	// Notices are given on a correct reading, about money whose day, amount and
	// description are not on one line, or whose day has the name of its month.
	Notices []string
}

type release struct {
	id                          string
	vest, posted                time.Time
	gross, withheld, sold, kept int64
	cents                       int64
}

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func iso(t time.Time) string   { return t.Format(time.DateOnly) }
func shown(t time.Time) string { return t.Format("02-Jan-2006") }

func money(cents int64) string {
	return decimal.New(cents, -2).StringFixed(2)
}

func (s *Statement) line(page int, format string, args ...any) string {
	for len(s.Pages) < page {
		s.Pages = append(s.Pages, nil)
	}
	text := fmt.Sprintf(format, args...)
	s.Pages[page-1] = append(s.Pages[page-1], text)
	return text
}

// stamp says where a row stands. The line was just printed.
func (s *Statement) stamp(page int, text string, day time.Time, r Row) {
	r["date"], r["page"], r["source_text"], r["confidence"] = iso(day), page, text, 0.98
	r["source_locator"] = fmt.Sprintf("p%d:line %d", page, len(s.Pages[page-1]))
	if r["description"] == nil {
		r["description"] = text
	}
}

func (s *Statement) row(page int, text string, day time.Time, r Row) {
	s.stamp(page, text, day, r)
	s.Rows[page] = append(s.Rows[page], r)
}

// New makes the thirty pages: 27 releases, 12 sales and 10 purchases from 2023
// to 2026. The shares of the last three release days were all sold at once, so
// the activity table does not show them. The money of the last sale is printed
// with its details, and again in the table of cash, which shows only its payment.
func New(style Style) *Statement {
	symbol := cmp.Or(style.Ticker, style.Company)
	s := &Statement{Style: style, Rows: map[int][]Row{}, Start: date(2023, 1, 1), End: date(2026, 12, 15), Releases: 27, Sales: 12, Purchases: 10}
	var releases []release
	for q := range 16 {
		vest := date(2023+q/4, time.Month(2+3*(q%4)), 15)
		posted := vest.AddDate(0, 0, 1)
		if vest.Before(date(2024, 8, 1)) {
			posted = vest.AddDate(0, 0, 3+q%2)
		}
		grants := 2
		if q >= 7 && q < 12 {
			grants = 1
		}
		var total int64
		for g := range grants {
			gross := int64(64 + 3*q - 20*g)
			if q == 1 {
				gross = 50 // two grants alike in everything but their numbers
			}
			r := release{id: fmt.Sprintf("%s%06d", style.ID, 1000+37*len(releases)), vest: vest, posted: posted, gross: gross, cents: int64(4000 + 125*q)}
			r.withheld = (gross*395 + 500) / 1000
			r.kept = gross - r.withheld
			if q > 12 {
				r.sold, r.kept = r.kept, 0
			}
			total += gross
			releases = append(releases, r)
		}
		if q >= 12 {
			s.Bank = append(s.Bank, Bank{vest, total})
		}
	}

	s.line(1, "%s", "Stock Plan Account Statement")
	s.line(1, "Participant: Example Holder    Account ending 4821")
	s.line(1, "Statement period: %s to %s", shown(s.Start), shown(s.End))
	s.line(1, "Amounts are in USD.")
	s.line(1, "Holdings")

	// The list, one line for each release.
	for i, r := range releases {
		page := 2 + i/14
		if i%14 == 0 {
			s.line(page, "%s: %s", style.ListTitle, style.Company)
			s.line(page, "Date    Number    %s    %s", style.Released, style.Kept)
		}
		text := s.line(page, "%s    %s    %d    %d", shown(r.vest), r.id, r.gross, r.kept)
		if r.kept == 0 {
			s.release(page, text, r) // no other table shows it
		}
	}

	// The details, one or two to a page.
	page, on := 4, 0
	for i, r := range releases {
		if on == 2 || on == 1 && i >= 18 {
			page, on = page+1, 0
		}
		on++
		title := s.line(page, "%s    Number %s", style.DetailTitle, r.id)
		s.line(page, "Security: %s    Date: %s", style.Company, shown(r.vest))
		s.line(page, "Market price    $%s", money(r.cents))
		s.line(page, "%s    %d", style.Released, r.gross)
		s.line(page, "%s    (%d)", style.Withheld, r.withheld)
		s.line(page, "%s    %d", style.Sold, r.sold)
		s.line(page, "%s    %d", style.Kept, r.kept)
		if r.sold > 0 {
			proceeds := r.sold * r.cents
			s.line(page, "Sale Breakdown")
			s.line(page, "%s    $%s", style.Proceeds, money(proceeds))
			s.line(page, "%s    $%s", style.Fees, money(515))
			s.line(page, "%s    $%s", style.PaidOut, money(proceeds-515))
			s.row(page, title, r.vest, Row{"activity": "withdrawal", "amount": money(515 - proceeds), "description": style.PaidOut})
		}
	}
	for ; page < 21; page++ {
		s.line(page+1, "Notes to the release details. This page has no entries.")
	}

	// The activity of the released shares, by posting day.
	type move struct {
		day     time.Time
		name    string
		shares  int64
		cents   int64
		fee     int64
		release *release
	}
	var moves []move
	for i := range releases {
		if r := &releases[i]; r.kept > 0 {
			moves = append(moves, move{r.posted, fmt.Sprintf("%s (%s)", style.Release, r.id), r.kept, r.cents, 0, r})
		}
	}
	var sales []move
	for i := range s.Sales {
		m := move{date(2023, 6, 20).AddDate(0, 0, 110*i), style.Sale, -int64(20 + 3*i), int64(4300 + 90*i), 1025, nil}
		if i == s.Sales-1 {
			m = move{date(2026, 10, 8), style.Sale, -5, 5980, 0, nil}
		}
		sales, moves = append(sales, m), append(moves, m)
	}
	slices.SortStableFunc(moves, func(a, b move) int { return a.day.Compare(b.day) })
	held := int64(120)
	s.line(22, "%s: %s", style.ActivityTitle, style.Company)
	s.line(22, "Date    Activity    Type    Shares    Price    Book Value")
	s.line(22, "%s    %s    %d", shown(s.Start), style.Opening, held)
	opening := held
	for i, m := range moves {
		page := 22 + i/18
		held += m.shares
		text := s.line(page, "%s    %s    Share    %d    $%s    $%s", shown(m.day), m.name, m.shares, money(m.cents), money(max(m.shares, -m.shares)*m.cents))
		if m.release != nil {
			s.release(page, text, *m.release)
		} else {
			s.row(page, text, m.day.AddDate(0, 0, -2), Row{"posted_date": iso(m.day), "activity": "sell", "symbol": symbol, "quantity": fmt.Sprint(m.shares), "amount": money(-m.shares*m.cents - m.fee)})
		}
	}
	s.line(23, "%s    %s    %d", shown(s.End), style.Closing, held)

	// What became of the money of each sale, one or two to a page.
	for i, m := range sales {
		page := 23 + i*7/len(sales)
		day := m.day.AddDate(0, 0, -2)
		proceeds := -m.shares * m.cents
		title := s.line(page, "%s %d    Settled %s", style.WithdrawalTitle, 90210+i, shown(day))
		s.line(page, "%s, %d shares sold at $%s", style.Company, -m.shares, money(m.cents))
		s.line(page, "%s    $%s", style.Proceeds, money(proceeds))
		s.line(page, "%s    $%s", style.Fees, money(m.fee))
		s.line(page, "%s    $%s", style.PaidOut, money(proceeds-m.fee))
		if i == len(sales)-1 {
			page = 30
			s.line(page, "%s: Cash - USD", style.ActivityTitle)
			s.line(page, "%s    %s    $0.00", shown(s.Start), style.Opening)
			title = s.line(page, "%s    %s    $%s", shown(day), style.PaidOut, money(m.fee-proceeds))
		}
		s.row(page, title, day, Row{"activity": "withdrawal", "amount": money(m.fee - proceeds), "reference": fmt.Sprint(90210 + i), "description": style.PaidOut})
	}

	// The money of the account, and the shares of the purchase plan.
	s.line(30, "%s    %s    $0.00", shown(s.End), style.Closing)
	plan := decimal.NewFromInt(35)
	s.line(30, "%s: %s, purchase plan", style.ActivityTitle, style.Company)
	s.line(30, "Date    Activity    Cash    Shares    Price")
	s.line(30, "%s    %s    %s", shown(s.Start), style.Opening, plan)
	start := plan.Add(decimal.NewFromInt(opening))
	for i := range s.Purchases {
		day, shares := date(2023, 3, 31).AddDate(0, 4*i, 0), decimal.New(int64(11500+125*i), -3)
		plan = plan.Add(shares)
		text := s.line(30, "%s    %s    $0.00    %s    $%s", shown(day), style.Purchase, shares, money(int64(3500+60*i)))
		s.row(30, text, day, Row{"activity": "transfer", "symbol": symbol, "quantity": shares.String()})
	}
	s.line(30, "%s    %s    %s", shown(s.End), style.Closing, plan)

	s.Closing = plan.Add(decimal.NewFromInt(held))
	name := style.Company
	if style.Ticker != "" {
		name += " (" + style.Ticker + ")"
	}
	s.line(1, "%s    %s shares    $62.50    $%s", name, s.Closing, s.Closing.Mul(decimal.NewFromFloat(62.5)).StringFixed(2))
	s.Cash = [2]string{"0.00", "0.00"}
	s.Facts = Row{"institution": "Example Plan Services", "account_type": "brokerage", "account_last4": "4821", "currency": "USD"}
	s.Notices = []string{"Lines 19, 20, 21, 22, 23, 24, 79, 80, 81, 82, 83, 84, 85, 86, 87, 88, 89, 90 need a source check: no dated source line could be matched. Line 19: 2026-05-15, -3482.35, page 16; Line 20: 2026-05-15, -2807.35, page 17; Line 21: 2026-08-15, -3674.85, page 18; Line 22: 2026-08-15, -2984.85, page 19; Line 23: 2026-11-15, -3872.35, page 20; Line 24: 2026-11-15, -3167.35, page 21; Line 79: 2023-06-18, -849.75, page 23; Line 80: 2023-10-06, -999.45, page 23; Line 81: 2024-01-24, -1154.55, page 24; Line 82: 2024-05-13, -1315.05, page 24; Line 83: 2024-08-31, -1480.95, page 25; Line 84: 2024-12-19, -1652.25, page 25; Line 85: 2025-04-08, -1828.95, page 26; Line 86: 2025-07-27, -2011.05, page 27; Line 87: 2025-11-14, -2198.55, page 27; Line 88: 2026-03-04, -2391.45, page 28; Line 89: 2026-06-22, -2589.75, page 28; Line 90: 2026-10-06, -299.00, page 30. Compare the date and amount of each line with the same line on the statement."}
	s.Positions = []Row{{"symbol": symbol, "name": style.Company, "asset_kind": "equity", "quantity": s.Closing.String(), "opening": start.String()}}
	return s
}

// release lists what a release brought, kept back and sold, on one line.
func (s *Statement) release(page int, text string, r release) {
	symbol := cmp.Or(s.Ticker, s.Company)
	for _, part := range []struct {
		name   string
		shares int64
	}{{s.Released, r.gross}, {s.Withheld, -r.withheld}, {s.Sold, -r.sold}} {
		if part.shares == 0 {
			continue
		}
		row := Row{"activity": "transfer", "symbol": symbol, "quantity": fmt.Sprint(part.shares), "reference": r.id, "description": part.name + " " + r.id}
		if part.shares == -r.sold {
			row["activity"], row["amount"] = "sell", money(r.sold*r.cents-515)
		}
		if r.kept > 0 {
			row["posted_date"] = iso(r.posted)
		}
		s.row(page, text, r.vest, row)
	}
}

// Document is the statement as a PDF whose text was read.
func (s *Statement) Document() ingestion.Document {
	doc := ingestion.Document{Filename: "plan.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 invented " + s.Company), PDF: &ingestion.PDFAnalysis{}}
	for i, lines := range s.Pages {
		page := ingestion.PDFPage{Number: i + 1, Width: 612, Height: 792, Text: strings.Join(lines, "\n")}
		for _, l := range lines {
			page.Lines = append(page.Lines, ingestion.PDFLine{Text: l})
		}
		doc.PDF.Pages = append(doc.PDF.Pages, page)
	}
	return doc
}

// Answer is what a reader of some of the pages says about them: the rows, and
// the Repeats, which it cannot know. The first page comes with the facts about
// the whole statement.
func (s *Statement) Answer(first, last int) string {
	pages, rows := []Row{}, []Row{}
	for p := first; p <= last; p++ {
		listed := slices.Clone(s.Rows[p])
		for _, r := range s.Repeats[p] {
			listed = append(listed, r.Row)
		}
		kind := "transactions"
		if len(listed) == 0 {
			kind = "summary"
		}
		pages = append(pages, Row{"page": p, "kind": kind, "rows_count": len(listed), "complete": true})
		rows = append(rows, listed...)
	}
	out := Row{"pages": pages, "rows": rows}
	if first == 1 {
		s.Facts["period_start"], s.Facts["period_end"], s.Facts["page_count"] = iso(s.Start), iso(s.End), len(s.Pages)
		for _, p := range s.Positions {
			p["as_of"], p["confidence"] = iso(s.End), 0.98
		}
		out["statement"], out["statement_date"], out["positions"] = s.Facts, iso(s.End), s.Positions
		out["summary"] = Row{"opening": s.Cash[0], "closing": s.Cash[1]}
	}
	text, _ := json.Marshal(out)
	return string(text)
}

// Compare is what a careful reader says about the rows that all parts listed:
// which of them are Repeats, and of which row.
func (s *Statement) Compare(request string) string {
	type listed struct {
		Row, Page   int
		Description string
	}
	var rows []listed
	for _, line := range strings.Split(request, "\n") {
		var r listed
		if json.Unmarshal([]byte(line), &r) == nil && r.Row > 0 {
			rows = append(rows, r)
		}
	}
	number := func(r Row) int {
		for _, l := range rows {
			if l.Page == r["page"] && l.Description == r["description"] {
				return l.Row
			}
		}
		return 0
	}
	repeats := []Row{}
	for page := range len(s.Pages) + 1 {
		for _, r := range s.Repeats[page] {
			repeats = append(repeats, Row{"row": number(r.Row), "same_as": number(r.Of)})
		}
	}
	text, _ := json.Marshal(Row{"repeats": repeats})
	return string(text)
}

var asked = regexp.MustCompile(`cover only pages? (\d+)(?: to (\d+))?`)

// Model is a server that speaks like a model of OpenAI. It reads each part of
// the statement with Reader, which is Answer when nil, and then compares the
// rows of all parts with Comparer, which is Compare when nil.
type Model struct {
	Statement *Statement
	Reader    func(first, last int) string
	Comparer  func(request string) string
}

func (m *Model) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []struct{ Content json.RawMessage }
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	var parts []struct{ Text string }
	_ = json.Unmarshal(body.Messages[len(body.Messages)-1].Content, &parts)
	request := parts[len(parts)-1].Text

	read, compare := m.Reader, m.Comparer
	if read == nil {
		read = m.Statement.Answer
	}
	if compare == nil {
		compare = m.Statement.Compare
	}
	first, last := 1, len(m.Statement.Pages)
	if found := asked.FindStringSubmatch(request); found != nil {
		first, _ = strconv.Atoi(found[1])
		last = first
		if found[2] != "" {
			last, _ = strconv.Atoi(found[2])
		}
	}
	var answer string
	if strings.Contains(request, `"repeats"`) {
		answer = compare(request)
	} else {
		answer = read(first, last)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
		"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": answer},
	}}})
}
