package ai

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// buildExtraction converts model JSON into the neutral, deterministically
// re-validated extraction. When local PDF facts or structured page metadata
// are present it also runs source checks and lists what they noticed.
func buildExtraction(parsed *documentExtraction, source string, doc ingestion.Document, method string) (*ingestion.Extraction, error) {
	ext := &ingestion.Extraction{Source: source, DocTotals: parsed.DocTotals}
	positionIssues := readPositions(ext, parsed)
	var notes rowNotes
	for i, r := range parsed.Rows {
		row := ingestion.NewRow(i+1, r.Date, r.Amount, r.Description, r.Confidence)
		row.Reference = r.Reference
		row.Currency = r.Currency
		row.Raw = []string{r.Date, r.Description, r.Amount, r.Symbol, r.Quantity, r.Activity, r.Reference, r.Currency, r.AssetKind}
		row.Page = r.Page
		row.SourceText = strings.TrimSpace(r.SourceText)
		row.SourceLocator = strings.TrimSpace(r.SourceLocator)
		row.MemoLines = append([]string{}, r.MemoLines...)
		row.BalanceAfter = strings.TrimSpace(r.BalanceAfter)
		if r.PostedDate != "" {
			if t, err := time.Parse("2006-01-02", strings.TrimSpace(r.PostedDate)); err == nil {
				row.PostedDate = t
			}
		}
		symbol, name := ingestion.PrintedSecurity(r.Symbol, r.AssetKind)
		if name != "" && strings.TrimSpace(r.Quantity) == "" {
			// Money of a security is cash. Its name belongs in the description.
			symbol = ""
			if !strings.Contains(strings.ToLower(r.Description), strings.ToLower(name)) {
				r.Description = strings.TrimSpace(r.Description + " " + name)
				row.Description = r.Description
			}
		}
		if held := heldAs(ext.Positions, symbol, name); held != nil {
			symbol, name = held.Symbol, held.Security
			if strings.TrimSpace(r.AssetKind) == "" {
				r.AssetKind = held.AssetKind
			}
		}
		units, amount := r.Quantity, r.Amount
		kind := ingestion.NormalizeActivityChoice(r.Activity)
		if kind == ingestion.ActivitySplit && strings.TrimSpace(units) == "" {
			if delta, ok := splitUnits(r.SplitBefore, r.SplitAfter); ok {
				units = delta
			}
		}
		if (kind == "buy" || kind == "sell") && strings.TrimSpace(amount) == "" {
			if net, ok := tradeNet(kind, r.TradeAmount, r.TradeFees, r.TradeTaxes); ok {
				amount = net
			}
		}
		row = ingestion.WithActivity(row, r.Activity, symbol, r.AssetKind, units, amount, r.Description)
		if row.Activity == "sell" && row.Cash == nil && row.Amount.IsNegative() && noMoney(r.Amount) {
			// The units left the account, for example to cover tax, and the
			// statement does not say for how much. That is all there is to book.
			if row = ingestion.WithActivity(row, "transfer", symbol, r.AssetKind, r.Quantity, "", r.Description); row.Valid() && !parsed.isLeftOut(i) {
				notes.add(&row, "sold_without_money", "the statement prints units that were sold and no money for them, so only the units are booked")
			}
		}
		if row.Symbol != "" {
			row.Security = name
		}
		ext.Rows = append(ext.Rows, row)
	}
	dropSharedReferences(ext.Rows)
	rows := ext.Rows
	ext.Rows = nil
	for i, row := range rows {
		if stays, gone := parsed.leftOut[i]; gone {
			ext.Repeats = append(ext.Repeats, ingestion.RepeatedRow{ParsedRow: row, Of: rows[stays].Line})
		} else {
			ext.Rows = append(ext.Rows, row)
		}
	}
	if bal, at, ok := ingestion.ParseClosingBalance(parsed.ClosingBalance, parsed.StatementDate); ok {
		ext.ClosingBalance, ext.ClosingBalanceAt = &bal, &at
	}
	var loanNotes []string
	ext.Loan, loanNotes = readLoan(parsed.Loan)

	track := doc.PDF != nil || method != "" || len(parsed.Pages) > 0 || len(parsed.Balances) > 0 ||
		parsed.Statement.Institution != "" || parsed.Statement.AccountLastFour != "" || parsed.Summary.Closing != ""
	if !track {
		return ext, nil
	}

	pageCount := 0
	if doc.PDF != nil {
		pageCount = len(doc.PDF.Pages)
	} else if parsed.Statement.PageCount > 0 {
		pageCount = int(parsed.Statement.PageCount)
	} else if len(doc.PageImages) > 0 {
		pageCount = len(doc.PageImages)
	} else {
		pageCount = 1
	}
	meta := &ingestion.StatementMetadata{
		Institution:        strings.TrimSpace(parsed.Statement.Institution),
		AccountType:        strings.ToLower(strings.TrimSpace(parsed.Statement.AccountType)),
		AccountLastFour:    normalizeLastFour(parsed.Statement.AccountLastFour),
		Currency:           strings.ToUpper(strings.TrimSpace(parsed.Statement.Currency)),
		PeriodStart:        strings.TrimSpace(parsed.Statement.PeriodStart),
		PeriodEnd:          strings.TrimSpace(parsed.Statement.PeriodEnd),
		ClosingDate:        strings.TrimSpace(parsed.Statement.ClosingDate),
		InstitutionAddress: strings.TrimSpace(parsed.Statement.InstitutionAddress),
		HolderNames:        parsed.Statement.HolderNames,
		PageCount:          pageCount,
		Summary: ingestion.StatementSummary{
			Debits: parsed.Summary.Debits, Credits: parsed.Summary.Credits, Net: parsed.Summary.Net,
			Opening: parsed.Summary.Opening, Closing: parsed.Summary.Closing,
			DebitCount: int(parsed.Summary.DebitCount), CreditCount: int(parsed.Summary.CreditCount),
		},
		Balances:         parsed.Balances,
		ExtractionMethod: method,
		TargetHost:       doc.TargetHost,
		Model:            doc.Model,
		Effort:           doc.Effort,
	}
	for _, note := range loanNotes {
		meta.Issues = append(meta.Issues, ingestion.StatementIssue{Code: "loan_unreadable", Message: note})
	}
	meta.Issues = append(meta.Issues, positionIssues...)
	if parsed.CreditCard != nil {
		meta.CreditCard = &ingestion.CreditCardMetadata{
			StatementBalance: parsed.CreditCard.StatementBalance,
			MinimumPayment:   parsed.CreditCard.MinimumPayment,
			DueDate:          parsed.CreditCard.DueDate,
		}
	}
	addIssue := func(code, message string, page int) {
		meta.Issues = append(meta.Issues, ingestion.StatementIssue{Code: code, Message: message, Page: page})
	}

	// Every physical page must be accounted for exactly once by the model.
	reported := map[int]documentPage{}
	for _, p := range parsed.Pages {
		if p.Page < 1 || p.Page > pageCount {
			addIssue("page_missing", fmt.Sprintf("The response names page %d, but the file has %d pages.", p.Page, pageCount), p.Page)
			continue
		}
		if _, dup := reported[p.Page]; dup {
			addIssue("page_missing", fmt.Sprintf("Page %d was reported more than once.", p.Page), p.Page)
			continue
		}
		reported[p.Page] = p
		sp := ingestion.StatementPage{Page: p.Page, Kind: p.Kind, Rows: p.Rows, Complete: p.Complete}
		if doc.PDF != nil && p.Page <= len(doc.PDF.Pages) {
			pg := doc.PDF.Pages[p.Page-1]
			sp.Width, sp.Height = pg.Width, pg.Height
			sp.TextAvailable = strings.TrimSpace(pg.Text) != ""
			if !sp.TextAvailable {
				meta.ImageOnlyPages = append(meta.ImageOnlyPages, p.Page)
				addIssue("image_only", fmt.Sprintf("Page %d has no readable text layer; verify its rows against the image.", p.Page), p.Page)
			}
		} else if doc.PDF == nil && method == "photo" {
			// A photo has no independently readable text layer; every figure
			// stays explicitly marked as image-verified.
			sp.TextAvailable = false
			meta.ImageOnlyPages = append(meta.ImageOnlyPages, p.Page)
			addIssue("image_only", fmt.Sprintf("Page %d is an image; verify its rows against the original photo.", p.Page), p.Page)
		}
		meta.Pages = append(meta.Pages, sp)
	}
	for page := 1; page <= pageCount; page++ {
		p, ok := reported[page]
		if !ok {
			addIssue("page_missing", fmt.Sprintf("Page %d is missing from the extraction.", page), page)
			continue
		}
		if !p.Complete {
			rows, skipped := 0, 0
			for _, r := range ext.Rows {
				if r.Page == page || r.Page == 0 && pageCount == 1 {
					rows++
					if !r.Valid() {
						skipped++
					}
				}
			}
			addIssue("incomplete", fmt.Sprintf("Page %d could not be read completely: %d of its rows were read and %d skipped.", page, rows-skipped, skipped), page)
		}
	}
	meta.ProcessedPages = len(reported)
	// Keep page cards in physical order regardless of model ordering.
	sortPages(meta.Pages)

	// Every row needs a source page.
	for i := range ext.Rows {
		r := &ext.Rows[i]
		if r.Page == 0 && pageCount == 1 {
			r.Page = 1
		}
		if r.Page < 1 || r.Page > pageCount {
			notes.add(r, "missing_source_page", "no valid statement page; check the page number for this line")
		}
	}

	for _, b := range meta.Balances {
		switch strings.ToLower(strings.TrimSpace(b.Kind)) {
		case "opening":
			if meta.Summary.Opening == "" {
				meta.Summary.Opening = b.Amount
			}
		case "closing":
			if meta.Summary.Closing == "" {
				meta.Summary.Closing = b.Amount
			}
		}
	}
	ext.Statement = meta

	// On pages with readable text, match each row's date, amount and
	// description to its own source line. Occupancy prevents one line from being
	// reused for several rows while still allowing genuinely repeated same-day
	// same-amount lines.
	oppositeCode := "source_mismatch"
	if ingestion.RowsMoveDebtBackwards(ext) {
		oppositeCode = "source_direction_mismatch"
	}
	var above []printedDate // a day can go on from one page to the next
	for page := 1; page <= pageCount; page++ {
		if doc.PDF == nil || page > len(doc.PDF.Pages) {
			continue
		}
		pg := doc.PDF.Pages[page-1]
		if strings.TrimSpace(pg.Text) == "" {
			continue
		}
		var lines []sourceLine
		lines, above = analyzeSourceLines(pageSourceLines(pg), above)
		occupied := make([]bool, len(lines))
		for i := range ext.Rows {
			r := &ext.Rows[i]
			if r.Page != page || !r.Valid() || r.Report() || r.Symbol != "" {
				continue
			}
			checkRowAgainstLines(r, printedAmounts(r, ext.Loan), lines, occupied, oppositeCode, &notes)
		}
	}
	meta.Issues = append(meta.Issues, notes.issues()...)
	if note := ingestion.CleanStatementNote(parsed.Notes); note != "" {
		// The model's explanation, such as why a loan payment without a printed
		// principal split has no row, stays visible in the preview's notices.
		// Notes that expose internal JSON field names never reach the owner.
		meta.Issues = append(meta.Issues, ingestion.StatementIssue{Code: "statement_note", Message: note})
	}

	// Verify the row count each page declares against what was actually
	// extracted for that page.
	actualRows := map[int]int{}
	for _, r := range ext.Rows {
		actualRows[r.Page]++
	}
	for _, p := range meta.Pages {
		actual := actualRows[p.Page]
		if p.Rows > 0 || actual > 0 || p.Kind == "transactions" {
			if p.Rows != actual {
				addIssue("row_count_mismatch",
					fmt.Sprintf("Page %d reports %d rows, but %d were extracted.", p.Page, p.Rows, actual), p.Page)
			}
		}
	}

	_, differences := ingestion.CheckTotals(ext)
	meta.Issues = append(meta.Issues, differences...)
	return ext, nil
}

// readLoan parses printed loan terms and payment breakdowns. The model copies
// printed figures; the only arithmetic here adds separately printed parts
// (next principal and interest, escrow and PMI). A value that is absent or
// unreadable stays nil and is mentioned in the preview notes.
func readLoan(raw *documentLoan) (*ingestion.LoanDetails, []string) {
	if raw == nil {
		return nil, nil
	}
	var notes []string
	out := &ingestion.LoanDetails{
		RateType: strings.ToLower(strings.TrimSpace(raw.RateType)),
	}
	if out.RateType != "fixed" && out.RateType != "variable" {
		out.RateType = ""
	}
	date := func(name, printed string) *time.Time {
		text := strings.TrimSpace(printed)
		if text == "" {
			return nil
		}
		for _, layout := range []string{"2006-01-02", "2006-01", "01/02/2006", "1/2/2006", "01/02/06", "1/2/06"} {
			if t, err := time.Parse(layout, text); err == nil {
				return &t
			}
		}
		notes = append(notes, fmt.Sprintf("The loan's %s %q could not be read as a date.", name, text))
		return nil
	}
	amount := func(name, printed string) *decimal.Decimal {
		text := strings.TrimSpace(printed)
		if text == "" {
			return nil
		}
		clean := strings.NewReplacer("$", "", ",", "", " ", "", "%", "", "+", "").Replace(text)
		neg := strings.HasPrefix(clean, "(") && strings.HasSuffix(clean, ")")
		clean = strings.Trim(clean, "()")
		d, err := decimal.NewFromString(clean)
		if err != nil {
			notes = append(notes, fmt.Sprintf("The loan's %s %q could not be read as an amount.", name, text))
			return nil
		}
		if neg {
			d = d.Neg()
		}
		return &d
	}
	sum := func(parts ...*decimal.Decimal) *decimal.Decimal {
		total := decimal.Zero
		seen := false
		for _, part := range parts {
			if part == nil {
				continue
			}
			total = total.Add(*part)
			seen = true
		}
		if !seen {
			return nil
		}
		return &total
	}
	out.EffectiveOn = date("payment due date", raw.EffectiveOn)
	out.Rate = amount("interest rate", raw.Rate)
	out.RateChangesOn = date("rate change date", raw.RateChangesOn)
	printedPI := amount("monthly principal and interest", raw.PrincipalAndInterest)
	nextPrincipal := amount("next payment principal", raw.NextPrincipal)
	nextInterest := amount("next payment interest", raw.NextInterest)
	if strings.TrimSpace(raw.PrincipalAndInterest) != "" {
		// A printed combined figure wins even when the parts are also printed.
		out.PrincipalAndInterest = printedPI
	} else if nextPrincipal != nil && nextInterest != nil {
		out.PrincipalAndInterest = sum(nextPrincipal, nextInterest)
	}
	out.Escrow = sum(amount("escrow", raw.Escrow), amount("mortgage insurance", raw.PMI))
	out.NextPaymentTotal = amount("regular monthly payment total", raw.NextPaymentTotal)
	out.MaturesOn = date("maturity date", raw.MaturesOn)
	out.InterestOnlyUntil = date("interest-only end date", raw.InterestOnlyUntil)
	out.OpenedOn = date("loan date", raw.OpenedOn)
	out.OriginalAmount = amount("original amount", raw.OriginalAmount)
	out.CreditLimit = amount("credit limit", raw.CreditLimit)
	out.EscrowBalance = amount("escrow balance", raw.EscrowBalance)
	for i, p := range raw.Payments {
		day := date(fmt.Sprintf("payment %d date", i+1), p.Date)
		if day == nil {
			continue
		}
		out.Payments = append(out.Payments, ingestion.LoanPayment{
			Date: *day, Total: amount("payment total", p.Total), Principal: amount("payment principal", p.Principal),
			Interest: amount("payment interest", p.Interest),
			Escrow:   sum(amount("payment escrow", p.Escrow), amount("payment mortgage insurance", p.PMI)),
			Fees:     amount("payment fees", p.Fees), Unapplied: amount("payment unapplied", p.Unapplied),
		})
	}
	if p := raw.PaidInPeriod; p != nil {
		period := &ingestion.LoanPeriod{
			Total: amount("period total", p.Total), Principal: amount("period principal", p.Principal),
			Interest: amount("period interest", p.Interest), Escrow: amount("period escrow", p.Escrow),
			Fees: amount("period fees", p.Fees), Unapplied: amount("period unapplied", p.Unapplied),
		}
		if period.Total != nil || period.Principal != nil || period.Interest != nil ||
			period.Escrow != nil || period.Fees != nil || period.Unapplied != nil {
			out.PaidInPeriod = period
		}
	}
	return out, notes
}

// noMoney reports whether a row has no amount, which a model may write as 0.
func noMoney(amount string) bool {
	d, err := decimal.NewFromString(strings.TrimSpace(amount))
	return strings.TrimSpace(amount) == "" || err == nil && d.IsZero()
}

// readPositions reads the holdings lot by lot, adds up the lots of each symbol
// with exact decimals, and checks any printed total against that sum.
func readPositions(ext *ingestion.Extraction, parsed *documentExtraction) []ingestion.StatementIssue {
	stmtDate, _ := ingestion.ParseStatementDate(parsed.StatementDate)
	units := func(printed string) *decimal.Decimal {
		d, err := decimal.NewFromString(strings.ReplaceAll(strings.TrimSpace(printed), ",", ""))
		if err != nil || d.IsNegative() {
			return nil
		}
		return &d
	}
	type heldGroup struct {
		index    int
		held     ingestion.ParsedPosition
		price    *decimal.Decimal
		value    *decimal.Decimal
		opening  *decimal.Decimal
		unvested *decimal.Decimal
	}
	var groups []*heldGroup
	bySymbol := map[string]*heldGroup{}
	for i, p := range parsed.Positions {
		symbol, name := ingestion.PrintedSecurity(p.Symbol, p.AssetKind)
		if symbol == "" {
			symbol, name = ingestion.SymbolFromName(p.Name), strings.TrimSpace(p.Name)
		}
		held := ingestion.NewPosition(i+1, symbol, cmp.Or(p.Name, name), p.AssetKind, p.Quantity, p.Price, p.Value, p.AsOf, stmtDate, p.Confidence)
		held.Security, held.Opening = name, units(p.Opening)
		if !held.Valid() {
			ext.Positions = append(ext.Positions, held)
			continue
		}
		g := bySymbol[held.Symbol]
		if g == nil {
			g = &heldGroup{index: len(ext.Positions), held: held, price: held.Price, value: held.Value, opening: held.Opening, unvested: units(p.Unvested)}
			bySymbol[held.Symbol] = g
			groups = append(groups, g)
			ext.Positions = append(ext.Positions, held)
			continue
		}
		g.held.Quantity = g.held.Quantity.Add(held.Quantity)
		g.value = addKnownDecimal(g.value, held.Value)
		g.opening = addKnownDecimal(g.opening, held.Opening)
		if !sameDecimal(g.price, held.Price) {
			g.price = nil
		}
		if g.unvested == nil {
			g.unvested = units(p.Unvested)
		}
		if held.Confidence < g.held.Confidence {
			g.held.Confidence = held.Confidence
		}
	}
	for _, g := range groups {
		held := g.held
		held.Price, held.Value, held.Opening = g.price, g.value, g.opening
		ext.Positions[g.index] = held
		if g.unvested != nil && held.Valid() {
			ext.Vesting = append(ext.Vesting, ingestion.ParsedVesting{Symbol: held.Symbol, Name: held.Name, VestedQuantity: held.Quantity, UnvestedQuantity: *g.unvested, AsOf: held.AsOf})
		}
	}
	var issues []ingestion.StatementIssue
	for _, total := range parsed.PositionTotals {
		symbol, _ := ingestion.PrintedSecurity(total.Symbol, "")
		symbol = strings.ToUpper(strings.TrimSpace(symbol))
		printed, ok := printedNumber(total.Quantity)
		if symbol == "" || !ok || printed.IsNegative() {
			continue
		}
		sum := decimal.Zero
		if g := bySymbol[symbol]; g != nil {
			sum = g.held.Quantity
		}
		if !printed.Equal(sum) {
			issues = append(issues, ingestion.StatementIssue{Code: "positions_total",
				Message: fmt.Sprintf("The statement prints a total of %s for %s, but its lots add up to %s: a difference of %s.",
					printed, symbol, sum, printed.Sub(sum).Abs())})
		}
	}
	return issues
}

func addKnownDecimal(a, b *decimal.Decimal) *decimal.Decimal {
	if a == nil || b == nil {
		return nil
	}
	sum := a.Add(*b)
	return &sum
}

func sameDecimal(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// printedNumber reads a decimal figure as printed, without currency symbols,
// spaces, thousands separators or accounting parentheses.
func printedNumber(text string) (decimal.Decimal, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return decimal.Zero, false
	}
	clean := strings.NewReplacer("$", "", ",", "", " ", "").Replace(text)
	negative := strings.HasPrefix(clean, "(") && strings.HasSuffix(clean, ")")
	clean = strings.Trim(clean, "()")
	d, err := decimal.NewFromString(clean)
	if err != nil {
		return decimal.Zero, false
	}
	if negative {
		d = d.Neg()
	}
	return d, true
}

// splitUnits subtracts the printed units before and after a split.
func splitUnits(beforeText, afterText string) (string, bool) {
	before, okBefore := printedNumber(beforeText)
	after, okAfter := printedNumber(afterText)
	if !okBefore || !okAfter || before.IsNegative() || after.IsNegative() {
		return "", false
	}
	return after.Sub(before).String(), true
}

// tradeNet works out the signed cash of a buy or sell from the printed gross
// amount and any printed fees and taxes. Sell proceeds are positive; a buy
// costs money and is negative.
func tradeNet(kind, grossText string, feesText, taxesText []string) (string, bool) {
	gross, ok := printedNumber(grossText)
	if !ok {
		return "", false
	}
	gross = gross.Abs()
	sumItems := func(items []string) (decimal.Decimal, bool) {
		sum := decimal.Zero
		for _, item := range items {
			if strings.TrimSpace(item) == "" {
				continue
			}
			d, ok := printedNumber(item)
			if !ok {
				return decimal.Zero, false
			}
			sum = sum.Add(d.Abs())
		}
		return sum, true
	}
	fees, okFees := sumItems(feesText)
	taxes, okTaxes := sumItems(taxesText)
	if !okFees || !okTaxes {
		return "", false
	}
	if kind == "sell" {
		return gross.Sub(fees).Sub(taxes).String(), true
	}
	return gross.Add(fees).Add(taxes).Neg().String(), true
}

// heldAs finds the holding of the same statement that a row is about: by its
// ticker, or by the name that the row prints without one.
func heldAs(positions []ingestion.ParsedPosition, symbol, name string) *ingestion.ParsedPosition {
	var found *ingestion.ParsedPosition
	for i := range positions {
		p := &positions[i]
		same := symbol != "" && strings.EqualFold(p.Symbol, symbol)
		if name != "" && symbol != "" {
			same = same || ingestion.AssetNameKey(p.Name) == ingestion.AssetNameKey(name)
		}
		if !same {
			continue
		}
		if found != nil && found.Symbol != p.Symbol {
			return nil
		}
		found = p
	}
	return found
}

// dropSharedReferences leaves a reference only where it can identify an entry.
// A grant number, or the number of an event with several rows, does not.
func dropSharedReferences(rows []ingestion.ParsedRow) {
	content := func(r ingestion.ParsedRow) string {
		return fmt.Sprint(r.Date, r.Symbol, r.Amount, r.Cash)
	}
	first, shared := map[string]string{}, map[string]bool{}
	for _, r := range rows {
		if printed, seen := first[r.Reference]; !seen {
			first[r.Reference] = content(r)
		} else if printed != content(r) {
			shared[r.Reference] = true
		}
	}
	for i := range rows {
		if shared[rows[i].Reference] {
			rows[i].Reference = ""
		}
	}
}

func pageSourceLines(pg ingestion.PDFPage) []string {
	if len(pg.Lines) > 0 {
		out := make([]string, 0, len(pg.Lines))
		for _, l := range pg.Lines {
			out = append(out, strings.TrimSpace(l.Text))
		}
		return out
	}
	if strings.TrimSpace(pg.Text) == "" {
		return nil
	}
	raw := strings.Split(pg.Text, "\n")
	out := make([]string, 0, len(raw))
	for _, l := range raw {
		out = append(out, strings.TrimSpace(l))
	}
	return out
}

var (
	dateTokenRE   = regexp.MustCompile(`\b(?:(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})|(\d{1,2})/(\d{1,2})(?:/(\d{2,4}))?)\b`)
	amountTokenRE = regexp.MustCompile(`\(?[+-]?[$€£]?\d[\d,]*(?:\.\d+)?\)?`)
)

type lineAmount struct {
	value    decimal.Decimal
	sign     int // -1 negative, +1 positive, 0 unsigned
	explicit bool
	// money marks a token printed as an amount: it has a decimal part, a
	// currency symbol, a thousands separator, a sign or parentheses. Plain
	// integers are usually reference or page numbers.
	money bool
}

func maskDates(line string) string {
	b := []byte(line)
	for _, loc := range dateTokenRE.FindAllStringIndex(line, -1) {
		for i := loc[0]; i < loc[1] && i < len(b); i++ {
			b[i] = ' '
		}
	}
	return string(b)
}

func extractLineAmounts(masked string) []lineAmount {
	var out []lineAmount
	for _, loc := range amountTokenRE.FindAllStringIndex(masked, -1) {
		a, b := loc[0], loc[1]
		if a > 0 {
			prev := rune(masked[a-1])
			if unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '.' || prev == '/' {
				continue
			}
		}
		if b < len(masked) {
			next := rune(masked[b])
			if unicode.IsLetter(next) || next == '/' {
				continue
			}
		}
		raw := strings.TrimSpace(masked[a:b])
		if raw == "" {
			continue
		}
		neg := strings.Contains(raw, "-")
		pos := strings.Contains(raw, "+")
		if strings.HasPrefix(raw, "(") && strings.HasSuffix(raw, ")") {
			neg = true
		}
		explicit := neg || pos
		clean := strings.NewReplacer("$", "", "€", "", "£", "", ",", "", "(", "", ")", "", "+", "", "-", "", " ", "").Replace(raw)
		if clean == "" {
			continue
		}
		value, err := decimal.NewFromString(clean)
		if err != nil {
			continue
		}
		sign := 0
		if neg {
			sign = -1
		} else if pos {
			sign = 1
		}
		money := strings.ContainsAny(raw, ".$€£,()") || strings.HasPrefix(raw, "+") || strings.HasPrefix(raw, "-")
		out = append(out, lineAmount{value: value, sign: sign, explicit: explicit, money: money})
	}
	return out
}

type printedDate struct {
	year, month, day int
}

func (d printedDate) matches(t time.Time) bool {
	return int(t.Month()) == d.month && t.Day() == d.day && (d.year == 0 || t.Year() == d.year)
}

func parsePrintedDate(line string, loc []int) (printedDate, bool) {
	group := func(n int) string {
		if loc[2*n] < 0 {
			return ""
		}
		return line[loc[2*n]:loc[2*n+1]]
	}
	var d printedDate
	if group(1) != "" {
		year, err := strconv.Atoi(group(1))
		if err != nil {
			return d, false
		}
		d.year = year
		d.month, _ = strconv.Atoi(group(2))
		d.day, _ = strconv.Atoi(group(3))
		return d, true
	}
	d.month, _ = strconv.Atoi(group(4))
	d.day, _ = strconv.Atoi(group(5))
	if group(6) != "" {
		d.year, _ = strconv.Atoi(group(6))
		if d.year < 100 {
			d.year += 2000
		}
	}
	return d, true
}

// lineDates reads the dates printed on a line, and how many of them stand in
// the date column at its start.
func lineDates(line string) (printed []printedDate, leading int) {
	end := 0
	for i, loc := range dateTokenRE.FindAllStringSubmatchIndex(line, -1) {
		d, ok := parsePrintedDate(line, loc)
		if !ok {
			continue
		}
		if leading == i && strings.TrimSpace(line[end:loc[0]]) == "" {
			leading++
			end = loc[1]
		}
		printed = append(printed, d)
	}
	return printed, leading
}

// sourceLine is one printed line and what it says on its own. A line that
// prints its own amount is a transaction; a line with no amount only continues
// the description above.
type sourceLine struct {
	text      string
	masked    string
	amounts   []lineAmount
	ownAmount bool
	ownDate   bool          // prints a date itself
	dates     []printedDate // every day the line may be about
	// dateKnown means that dates holds the line's own date column, or the one
	// above it with no other date printed in between. Only such a line can say
	// that a row's date is wrong.
	dateKnown bool
}

// analyzeSourceLines reads the lines of one page. above holds the dates that
// the page before may carry over, and the dates for the next page come back.
func analyzeSourceLines(lines []string, above []printedDate) ([]sourceLine, []printedDate) {
	out := make([]sourceLine, len(lines))
	aboveKnown := false
	for i, raw := range lines {
		text := strings.TrimSpace(raw)
		masked := maskDates(text)
		line := sourceLine{text: text, masked: masked, amounts: extractLineAmounts(masked)}
		printed, leading := lineDates(text)
		money := slices.ContainsFunc(line.amounts, func(a lineAmount) bool { return a.money })
		line.ownAmount = money || leading > 0 && len(line.amounts) > 0
		line.ownDate = len(printed) > 0
		switch {
		case !line.ownAmount:
		case leading > 0:
			line.dates, line.dateKnown = printed, true
		default:
			line.dates = slices.Concat(above, printed)
			line.dateKnown = aboveKnown && len(printed) == 0
		}
		out[i] = line
		switch {
		case leading > 0 && money:
			above, aboveKnown = printed[:leading], true
		case len(printed) > 0:
			// A date on a line of its own, in a wrapped description or after a
			// check number: it may or may not be the day of the lines below.
			above, aboveKnown = slices.Concat(above, printed), false
		}
	}
	return out, above
}

func descriptionTokens(description string, memo []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		for _, field := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}) {
			if len([]rune(field)) >= 3 && !seen[field] {
				seen[field] = true
				out = append(out, field)
			}
		}
	}
	add(description)
	for _, m := range memo {
		add(m)
	}
	if len(out) == 0 && strings.TrimSpace(description) != "" {
		for _, field := range strings.Fields(strings.ToLower(description)) {
			if field != "" {
				out = append(out, field)
			}
		}
	}
	return out
}

// printedAmounts are the amounts the row's own line can print. A loan statement
// lists a payment with its whole total and prints the principal in a table of
// its own, so the line of a principal row can show that payment's total.
func printedAmounts(r *ingestion.ParsedRow, loan *ingestion.LoanDetails) []decimal.Decimal {
	out := []decimal.Decimal{r.Amount}
	if loan == nil {
		return out
	}
	for _, p := range loan.Payments {
		if p.Total != nil && p.Principal != nil && p.Principal.Equal(r.Amount) &&
			p.Date.Format(time.DateOnly) == r.Date.Format(time.DateOnly) {
			out = append(out, *p.Total)
		}
	}
	return out
}

func amountAgainstRow(token lineAmount, amounts []decimal.Decimal) (strong, weak, opposite bool) {
	for _, amount := range amounts {
		switch {
		case !token.value.Equal(amount.Abs()):
		case !token.explicit:
			weak = true
		case token.sign == amount.Sign():
			strong = true
		default:
			opposite = true
		}
	}
	return strong, weak, opposite
}

type candidate struct {
	index int
	end   int
	score int
	weak  bool
}

func checkRowAgainstLines(r *ingestion.ParsedRow, amounts []decimal.Decimal, infoLines []sourceLine, occupied []bool, oppositeCode string, notes *rowNotes) {
	pageHasAnyDate := slices.ContainsFunc(infoLines, func(l sourceLine) bool { return l.ownAmount && l.ownDate })
	rowDays := []time.Time{r.Date}
	if !r.PostedDate.IsZero() {
		rowDays = append(rowDays, r.PostedDate)
	}
	desc := descriptionTokens(r.Description, r.MemoLines)
	amountMatch := func(info sourceLine) (strong, weak, opposite, found bool) {
		for _, tok := range info.amounts {
			s, w, o := amountAgainstRow(tok, amounts)
			strong = strong || s
			weak = weak || w
			opposite = opposite || o
		}
		found = strings.TrimSpace(info.masked) != "" && (strong || weak || opposite)
		return
	}
	candidateAt := func(index int, weak bool) candidate {
		// Description may continue on following non-transactional lines until
		// the next line that carries its own amount.
		ctxParts := []string{infoLines[index].text}
		end := index
		for j := index + 1; j < len(infoLines); j++ {
			info := infoLines[j]
			if occupied[j] || strings.TrimSpace(info.text) == "" {
				break
			}
			if info.ownAmount {
				break
			}
			ctxParts = append(ctxParts, info.text)
			end = j
		}
		ctx := strings.ToLower(strings.Join(ctxParts, " "))
		score := 0
		if len(desc) > 0 {
			matched := 0
			for _, tok := range desc {
				if strings.Contains(ctx, tok) {
					matched++
				}
			}
			switch {
			case matched == len(desc):
				score = 2
			case matched > 0:
				score = 1
			}
		} else {
			score = 1
		}
		return candidate{index: index, end: end, score: score, weak: weak}
	}
	anyAmountFound := false
	anyOpposite := false
	var candidates []candidate
	var otherLines []int
	for i, info := range infoLines {
		if occupied[i] || strings.TrimSpace(info.text) == "" {
			continue
		}
		strong, weak, opposite, found := amountMatch(info)
		if found {
			anyAmountFound = true
		}
		if opposite {
			anyOpposite = true
		}
		if !strong && !weak {
			continue
		}
		dateMatches := false
		for _, d := range info.dates {
			for _, day := range rowDays {
				if d.matches(day) {
					dateMatches = true
				}
			}
		}
		if dateMatches {
			candidates = append(candidates, candidateAt(i, weak && !strong))
		} else if info.ownAmount {
			otherLines = append(otherLines, i)
		}
	}
	if len(candidates) == 0 && pageHasAnyDate && len(otherLines) > 0 {
		// The row's amount may sit on a line whose date is another day. When
		// the amount and description single out that line, say that its date
		// needs a look; when they do not, do not guess.
		var found []candidate
		for _, i := range otherLines {
			strong, weak, _, _ := amountMatch(infoLines[i])
			c := candidateAt(i, weak && !strong)
			if c.score > 0 {
				found = append(found, c)
			}
		}
		bestIndex, bestScore, tied := -1, 0, false
		for i, c := range found {
			switch {
			case c.score > bestScore:
				bestIndex, bestScore, tied = i, c.score, false
			case c.score == bestScore:
				tied = true
			}
		}
		if bestIndex >= 0 && !tied && infoLines[found[bestIndex].index].dateKnown {
			best := found[bestIndex]
			occupied[best.index] = true
			for j := best.index + 1; j <= best.end && j < len(occupied); j++ {
				occupied[j] = true
			}
			notes.add(r, "source_date_mismatch", "the printed date is neither the transaction date nor the posting date")
			return
		}
	}
	if len(candidates) == 0 {
		// No single line holds both the row's date and amount. If the page has
		// no parseable numeric dates at all, fall back to amount+description
		// matching and keep the row explicitly unverified.
		if !pageHasAnyDate {
			for i, info := range infoLines {
				if occupied[i] || strings.TrimSpace(info.text) == "" {
					continue
				}
				strong, weak, _, _ := amountMatch(info)
				if !strong && !weak {
					continue
				}
				ctx := strings.ToLower(info.text)
				score := 0
				if len(desc) == 0 {
					score = 1
				} else {
					matched := 0
					for _, tok := range desc {
						if strings.Contains(ctx, tok) {
							matched++
						}
					}
					if matched == len(desc) {
						score = 2
					} else if matched > 0 {
						score = 1
					}
				}
				if score == 0 {
					continue
				}
				occupied[i] = true
				notes.add(r, "source_unverified", "no dated source line could be matched")
				return
			}
		}
		if anyOpposite {
			// A card prints a payment as negative, so an opposite sign alone does
			// not mean that the row was read the wrong way round.
			notes.add(r, oppositeCode, "the amount direction does not match the statement line")
			return
		}
		if anyAmountFound {
			notes.add(r, "source_mismatch", "the date, amount and description are not on the same statement line")
			return
		}
		notes.add(r, "source_mismatch", "the amount was not found on a statement line")
		return
	}
	best := candidates[0]
	for _, c := range candidates[1:] {
		known, bestKnown := infoLines[c.index].dateKnown, infoLines[best.index].dateKnown
		if c.score > best.score || c.score == best.score && (best.weak && !c.weak || best.weak == c.weak && known && !bestKnown) {
			best = c
		}
	}
	if best.score == 0 {
		notes.add(r, "source_mismatch", "the description does not match the statement line")
		return
	}
	occupied[best.index] = true
	for j := best.index + 1; j <= best.end && j < len(occupied); j++ {
		occupied[j] = true
	}
	if best.weak || best.score == 1 {
		notes.add(r, "source_unverified", "the match to the statement line is uncertain")
	}
}

// rowNotes collects what was noticed about rows, one notice for each reason.
type rowNotes []rowNote

type rowNote struct {
	code, reason string
	rows         []rowNoteRow
}

type rowNoteRow struct {
	line, page int
	day        string
	amount     string
}

func (n *rowNotes) add(r *ingestion.ParsedRow, code, reason string) {
	i := slices.IndexFunc(*n, func(o rowNote) bool { return o.code == code && o.reason == reason })
	if i < 0 {
		i = len(*n)
		*n = append(*n, rowNote{code: code, reason: reason})
	}
	note := &(*n)[i]
	row := rowNoteRow{line: r.Line, page: r.Page, amount: r.Amount.StringFixed(2)}
	if !r.Date.IsZero() {
		row.day = r.Date.Format(time.DateOnly)
	}
	if !r.Amount.Sub(r.Amount.Round(2)).IsZero() {
		row.amount = r.Amount.String()
	}
	note.rows = append(note.rows, row)
}

func (n rowNotes) issues() []ingestion.StatementIssue {
	var out []ingestion.StatementIssue
	for _, note := range n {
		slices.SortFunc(note.rows, func(a, b rowNoteRow) int { return cmp.Compare(a.line, b.line) })
		lines := make([]int, len(note.rows))
		for i, r := range note.rows {
			lines[i] = r.line
		}
		label, page := "Line", note.rows[0].page
		if len(note.rows) > 1 {
			label = "Lines"
		}
		if slices.ContainsFunc(note.rows, func(r rowNoteRow) bool { return r.page != page }) {
			page = 0
		}
		lineList := strings.Trim(strings.ReplaceAll(fmt.Sprint(lines), " ", ", "), "[]")
		message := label + " " + lineList
		switch note.code {
		case "source_unverified", "source_mismatch":
			verb := "need"
			if len(note.rows) == 1 {
				verb = "needs"
			}
			if note.code == "source_unverified" {
				message += " " + verb + " a source check: " + note.reason + "."
			} else {
				if len(note.rows) == 1 {
					verb = "does"
				} else {
					verb = "do"
				}
				message += " " + verb + " not match the statement: " + note.reason + "."
			}
			details := make([]string, len(note.rows))
			for i, r := range note.rows {
				parts := []string{}
				if r.day != "" {
					parts = append(parts, r.day)
				}
				parts = append(parts, r.amount)
				if r.page > 0 {
					parts = append(parts, fmt.Sprintf("page %d", r.page))
				}
				details[i] = fmt.Sprintf("Line %d: %s", r.line, strings.Join(parts, ", "))
			}
			message += " " + strings.Join(details, "; ") + ". Compare the date and amount of each line with the same line on the statement."
		default:
			message += ": " + note.reason + "."
		}
		out = append(out, ingestion.StatementIssue{Code: note.code, Message: message, Page: page})
	}
	return out
}

func sortPages(pages []ingestion.StatementPage) {
	for i := 1; i < len(pages); i++ {
		for j := i; j > 0 && pages[j].Page < pages[j-1].Page; j-- {
			pages[j], pages[j-1] = pages[j-1], pages[j]
		}
	}
}

func normalizeLastFour(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	digits := b.String()
	if len(digits) < 4 {
		return ""
	}
	return digits[len(digits)-4:]
}
