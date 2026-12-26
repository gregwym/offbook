// Package planstatement makes up long stock plan statements: a list of
// releases, a page part for each of them, the activity of the shares, the
// withdrawals, and the cash and purchase plan tables. Every name and figure is
// invented. Next to the printed pages it gives the rows that a careful reader
// finds on each page, and a model server that answers with them.
package planstatement

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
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

func (s *Statement) row(page int, text string, day time.Time, r Row) {
	r["date"], r["page"], r["source_text"], r["confidence"] = iso(day), page, text, 0.98
	r["source_locator"] = fmt.Sprintf("p%d:line %d", page, len(s.Pages[page-1]))
	if r["description"] == nil {
		r["description"] = text
	}
	s.Rows[page] = append(s.Rows[page], r)
}

// New makes the thirty pages: 27 releases, 11 sales and 10 purchases from 2023
// to 2026. The shares of the last three release days were all sold at once, so
// the activity table does not show them.
func New(style Style) *Statement {
	s := &Statement{Style: style, Rows: map[int][]Row{}, Start: date(2023, 1, 1), End: date(2026, 12, 15), Releases: 27, Sales: 11, Purchases: 10}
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
		s.row(page, text, r.vest, Row{"table": "list", "activity": "release", "security": style.Company, "reference": r.id,
			"released": fmt.Sprint(r.gross), "kept": fmt.Sprint(r.kept)})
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
		row := Row{"table": "detail", "activity": "release", "security": style.Company, "reference": r.id, "description": style.Release + " " + r.id,
			"released": fmt.Sprint(r.gross), "withheld": fmt.Sprint(r.withheld), "sold": fmt.Sprint(r.sold), "kept": fmt.Sprint(r.kept)}
		if r.sold > 0 {
			proceeds := r.sold * r.cents
			s.line(page, "Sale Breakdown")
			s.line(page, "%s    $%s", style.Proceeds, money(proceeds))
			s.line(page, "%s    $%s", style.Fees, money(515))
			s.line(page, "%s    $%s", style.PaidOut, money(proceeds-515))
			row["proceeds"], row["fees"], row["paid_out"] = money(proceeds), money(515), money(proceeds-515)
		}
		s.row(page, title, r.vest, row)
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
		release string
	}
	var moves []move
	for _, r := range releases {
		if r.kept > 0 {
			moves = append(moves, move{r.posted, fmt.Sprintf("%s (%s)", style.Release, r.id), r.kept, r.cents, r.id})
		}
	}
	var sales []move
	for i := range s.Sales {
		m := move{date(2023, 6, 20).AddDate(0, 0, 110*i), style.Sale, -int64(20 + 3*i), int64(4300 + 90*i), ""}
		sales, moves = append(sales, m), append(moves, m)
	}
	slices.SortStableFunc(moves, func(a, b move) int { return a.day.Compare(b.day) })
	held := int64(120)
	s.line(22, "%s: %s", style.ActivityTitle, style.Company)
	s.line(22, "Date    Activity    Type    Shares    Price    Book Value")
	text := s.line(22, "%s    %s    %d", shown(s.Start), style.Opening, held)
	s.row(22, text, s.Start, Row{"table": "activity", "activity": "opening", "security": style.Company, "quantity": fmt.Sprint(held)})
	for i, m := range moves {
		page := 22 + i/18
		held += m.shares
		kind := "release"
		if m.shares < 0 {
			kind = "sell"
		}
		text := s.line(page, "%s    %s    Share    %d    $%s    $%s", shown(m.day), m.name, m.shares, money(m.cents), money(max(m.shares, -m.shares)*m.cents))
		s.row(page, text, m.day, Row{"table": "activity", "activity": kind, "security": style.Company, "reference": m.release, "quantity": fmt.Sprint(m.shares)})
	}
	text = s.line(23, "%s    %s    %d", shown(s.End), style.Closing, held)
	s.row(23, text, s.End, Row{"table": "activity", "activity": "closing", "security": style.Company, "quantity": fmt.Sprint(held)})

	// What became of the money of each sale, one or two to a page.
	for i, m := range sales {
		page := 23 + i*7/len(sales)
		day := m.day.AddDate(0, 0, -2)
		proceeds := -m.shares * m.cents
		title := s.line(page, "%s %d    Settled %s", style.WithdrawalTitle, 90210+i, shown(day))
		s.line(page, "%s, %d shares sold at $%s", style.Company, -m.shares, money(m.cents))
		s.line(page, "%s    $%s", style.Proceeds, money(proceeds))
		s.line(page, "%s    $%s", style.Fees, money(1025))
		s.line(page, "%s    $%s", style.PaidOut, money(proceeds-1025))
		s.row(page, title, day, Row{"table": "detail", "activity": "sell", "security": style.Company, "reference": fmt.Sprint(90210 + i),
			"quantity": fmt.Sprint(m.shares), "proceeds": money(proceeds), "fees": money(1025), "paid_out": money(proceeds - 1025)})
	}

	// The money of the account, and the shares of the purchase plan.
	s.line(30, "%s: Cash - USD", style.ActivityTitle)
	for _, end := range []struct {
		day        time.Time
		name, kind string
	}{{s.Start, style.Opening, "opening"}, {s.End, style.Closing, "closing"}} {
		text := s.line(30, "%s    %s    $0.00", shown(end.day), end.name)
		s.row(30, text, end.day, Row{"table": "activity", "activity": end.kind, "amount": "0.00"})
	}
	plan := decimal.NewFromInt(35)
	s.line(30, "%s: %s, purchase plan", style.ActivityTitle, style.Company)
	s.line(30, "Date    Activity    Cash    Shares    Price")
	text = s.line(30, "%s    %s    %s", shown(s.Start), style.Opening, plan)
	s.row(30, text, s.Start, Row{"table": "activity", "activity": "opening", "security": style.Company, "quantity": plan.String()})
	for i := range s.Purchases {
		day, shares := date(2023, 3, 31).AddDate(0, 4*i, 0), decimal.New(int64(11500+125*i), -3)
		plan = plan.Add(shares)
		text := s.line(30, "%s    %s    $0.00    %s    $%s", shown(day), style.Purchase, shares, money(int64(3500+60*i)))
		s.row(30, text, day, Row{"table": "activity", "activity": "buy", "amount": "0.00", "security": style.Company, "quantity": shares.String()})
	}
	text = s.line(30, "%s    %s    %s", shown(s.End), style.Closing, plan)
	s.row(30, text, s.End, Row{"table": "activity", "activity": "closing", "security": style.Company, "quantity": plan.String()})

	s.Closing = plan.Add(decimal.NewFromInt(held))
	name := style.Company
	if style.Ticker != "" {
		name += " (" + style.Ticker + ")"
	}
	s.line(1, "%s    %s shares    $62.50    $%s", name, s.Closing, s.Closing.Mul(decimal.NewFromFloat(62.5)).StringFixed(2))
	return s
}

// Document is the statement as a PDF whose text was read.
func (s *Statement) Document() ingestion.Document {
	doc := ingestion.Document{Filename: "plan.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 invented " + s.Company), Method: "native_pdf", PDF: &ingestion.PDFAnalysis{}}
	for i, lines := range s.Pages {
		page := ingestion.PDFPage{Number: i + 1, Width: 612, Height: 792, Text: strings.Join(lines, "\n")}
		for _, l := range lines {
			page.Lines = append(page.Lines, ingestion.PDFLine{Text: l})
		}
		doc.PDF.Pages = append(doc.PDF.Pages, page)
	}
	return doc
}

// Answer is what a careful reader says about some of the pages. The first page
// comes with the facts about the whole statement.
func (s *Statement) Answer(first, last int) string {
	pages, rows := []Row{}, []Row{}
	for p := first; p <= last; p++ {
		kind := "transactions"
		if len(s.Rows[p]) == 0 {
			kind = "summary"
		}
		pages = append(pages, Row{"page": p, "kind": kind, "rows_count": len(s.Rows[p]), "complete": true})
		rows = append(rows, s.Rows[p]...)
	}
	out := Row{"pages": pages, "rows": rows}
	if first == 1 {
		out["statement"] = Row{"institution": "Example Plan Services", "account_type": "brokerage", "account_last4": "4821", "currency": "USD",
			"period_start": iso(s.Start), "period_end": iso(s.End), "page_count": len(s.Pages)}
		out["statement_date"] = iso(s.End)
		out["positions"] = []Row{{"symbol": s.Ticker, "name": s.Company, "asset_kind": "equity", "quantity": s.Closing.String(), "as_of": iso(s.End), "confidence": 0.98}}
	}
	text, _ := json.Marshal(out)
	return string(text)
}

var asked = regexp.MustCompile(`cover only pages? (\d+)(?: to (\d+))?`)

// Model is a server that speaks like a model of OpenAI and reads each part of
// the statement with answer, which is Answer when nil.
type Model struct {
	Statement *Statement
	Reader    func(first, last int) string
	mu        sync.Mutex
	// Parts counts the requests.
	Parts int
}

func (m *Model) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	first, last := 1, len(m.Statement.Pages)
	if found := asked.FindSubmatch(raw); found != nil {
		first, _ = strconv.Atoi(string(found[1]))
		last = first
		if len(found[2]) > 0 {
			last, _ = strconv.Atoi(string(found[2]))
		}
	}
	m.mu.Lock()
	m.Parts++
	m.mu.Unlock()
	read := m.Reader
	if read == nil {
		read = m.Statement.Answer
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
		"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": read(first, last)},
	}}})
}
