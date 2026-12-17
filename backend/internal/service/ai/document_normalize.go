package ai

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// buildExtraction converts model JSON into the neutral, deterministically
// re-validated extraction. When local PDF facts or structured page metadata
// are present it also runs source checks; failures become blocking issues and
// can never be committed as a partial import.
func buildExtraction(parsed *documentExtraction, source string, doc ingestion.Document, method string) (*ingestion.Extraction, error) {
	ext := &ingestion.Extraction{Source: source, DocTotals: parsed.DocTotals}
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
		ext.Rows = append(ext.Rows, ingestion.WithActivity(row, r.Activity, r.Symbol, r.AssetKind, r.Quantity, r.Amount, r.Description))
	}
	stmtDate, _ := ingestion.ParseStatementDate(parsed.StatementDate)
	for i, p := range parsed.Positions {
		ext.Positions = append(ext.Positions, ingestion.NewPosition(
			i+1, p.Symbol, p.Name, p.AssetKind, p.Quantity, p.Price, p.Value, p.AsOf, stmtDate, p.Confidence))
	}
	if bal, at, ok := ingestion.ParseClosingBalance(parsed.ClosingBalance, parsed.StatementDate); ok {
		ext.ClosingBalance, ext.ClosingBalanceAt = &bal, &at
	}

	track := doc.PDF != nil || method != "" || len(parsed.Pages) > 0 || len(parsed.Balances) > 0 ||
		parsed.Statement.Institution != "" || parsed.Statement.AccountLastFour != "" || parsed.Summary.Closing != ""
	if !track {
		return ext, nil
	}

	pageCount := 0
	if doc.PDF != nil {
		pageCount = len(doc.PDF.Pages)
	} else if parsed.Statement.PageCount > 0 {
		pageCount = parsed.Statement.PageCount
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
			DebitCount: parsed.Summary.DebitCount, CreditCount: parsed.Summary.CreditCount,
		},
		Balances:         parsed.Balances,
		ExtractionMethod: method,
		TargetHost:       doc.TargetHost,
		Model:            doc.Model,
		Effort:           doc.Effort,
	}
	if parsed.CreditCard != nil {
		meta.CreditCard = &ingestion.CreditCardMetadata{
			StatementBalance: parsed.CreditCard.StatementBalance,
			MinimumPayment:   parsed.CreditCard.MinimumPayment,
			DueDate:          parsed.CreditCard.DueDate,
		}
	}
	addIssue := func(code, severity, message string, page int) {
		meta.Issues = append(meta.Issues, ingestion.StatementIssue{Code: code, Message: message, Page: page, Severity: severity})
	}

	// Every physical page must be accounted for exactly once by the model.
	reported := map[int]documentPage{}
	for _, p := range parsed.Pages {
		if p.Page < 1 || p.Page > pageCount {
			addIssue("page_missing", "blocking", fmt.Sprintf("The response names page %d, but the file has %d pages.", p.Page, pageCount), p.Page)
			continue
		}
		if _, dup := reported[p.Page]; dup {
			addIssue("page_missing", "blocking", fmt.Sprintf("Page %d was reported more than once.", p.Page), p.Page)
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
				addIssue("image_only", "warning", fmt.Sprintf("Page %d has no readable text layer; verify its rows against the image.", p.Page), p.Page)
			}
		} else if doc.PDF == nil && method == "photo" {
			// A photo has no independently readable text layer; every figure
			// stays explicitly marked as image-verified.
			sp.TextAvailable = false
			meta.ImageOnlyPages = append(meta.ImageOnlyPages, p.Page)
			addIssue("image_only", "warning", fmt.Sprintf("Page %d is an image; verify its rows against the original photo.", p.Page), p.Page)
		}
		meta.Pages = append(meta.Pages, sp)
	}
	for page := 1; page <= pageCount; page++ {
		p, ok := reported[page]
		if !ok {
			addIssue("page_missing", "blocking", fmt.Sprintf("Page %d is missing from the extraction.", page), page)
			continue
		}
		if !p.Complete {
			addIssue("incomplete", "blocking", fmt.Sprintf("Page %d could not be read completely.", page), page)
		}
	}
	meta.ProcessedPages = len(reported)
	// Keep page cards in physical order regardless of model ordering.
	sortPages(meta.Pages)

	// Every row needs a source page, and rows on pages with readable text must
	// line up with the same source line's date, amount and description.
	for i := range ext.Rows {
		r := &ext.Rows[i]
		if r.Page == 0 && pageCount == 1 {
			r.Page = 1
		}
		if r.Page < 1 || r.Page > pageCount {
			addIssue("missing_source_page", "blocking", fmt.Sprintf("Line %d has no valid source page.", r.Line), r.Page)
			continue
		}
		if doc.PDF == nil || r.Page > len(doc.PDF.Pages) {
			continue
		}
		pg := doc.PDF.Pages[r.Page-1]
		if strings.TrimSpace(pg.Text) == "" {
			continue
		}
		lines := pageSourceLines(pg)
		if len(lines) == 0 {
			addIssue("source_unverified", "warning", fmt.Sprintf("Line %d could not be matched to a readable source line on page %d.", r.Line, r.Page), r.Page)
			continue
		}
		// The same pass below verifies line occupancy for all rows on the page,
		// so rows are matched in a dedicated pass after this loop.
		_ = lines
	}

	// Match rows to distinct source lines page by page. Occupancy prevents one
	// line from being reused for several rows while still allowing genuinely
	// repeated same-day same-amount lines.
	for page := 1; page <= pageCount; page++ {
		if doc.PDF == nil || page > len(doc.PDF.Pages) {
			continue
		}
		pg := doc.PDF.Pages[page-1]
		if strings.TrimSpace(pg.Text) == "" {
			continue
		}
		lines := pageSourceLines(pg)
		occupied := make([]bool, len(lines))
		for i := range ext.Rows {
			r := &ext.Rows[i]
			if r.Page != page || !r.Valid() || r.Report() || r.Symbol != "" {
				continue
			}
			checkRowAgainstLines(r, lines, occupied, meta.AccountType, addIssue)
		}
	}

	// Verify the row count each page declares against what was actually
	// extracted for that page. A page claiming two rows while only one is
	// present is a proven omission, not a complete preview.
	actualRows := map[int]int{}
	for _, r := range ext.Rows {
		actualRows[r.Page]++
	}
	for _, p := range meta.Pages {
		actual := actualRows[p.Page]
		if p.Rows > 0 || actual > 0 || p.Kind == "transactions" {
			if p.Rows != actual {
				addIssue("row_count_mismatch", "blocking",
					fmt.Sprintf("Page %d reports %d rows, but %d were extracted.", p.Page, p.Rows, actual), p.Page)
			}
		}
	}

	// Independent arithmetic checks: any proven mismatch blocks the whole
	// preview rather than inviting a partial commit. These run against every
	// extracted row, including rows already present in the ledger.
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
	liability := isLiabilityAccount(meta.AccountType)
	brokerage := isBrokerageAccount(meta.AccountType) || len(ext.Positions) > 0
	rowNet, rowDebits, rowCredits, debitCount, creditCount, included := statementMovement(ext.Rows)
	var running *decimal.Decimal
	if op, ok := decimalFrom(meta.Summary.Opening); ok {
		copy := op
		running = &copy
	}
	for _, row := range included {
		var expected *decimal.Decimal
		if running != nil {
			v := running.Add(row.Amount)
			expected = &v
		}
		if row.BalanceAfter != "" {
			after, ok := decimalFrom(row.BalanceAfter)
			if !ok {
				addIssue("unbalanced", "blocking", fmt.Sprintf("Line %d has an unreadable running balance.", row.Line), row.Page)
			} else if expected != nil && !expected.Equal(after) {
				addIssue("unbalanced", "blocking", fmt.Sprintf("Line %d breaks the statement's running balance chain.", row.Line), row.Page)
				copy := after
				running = &copy
			} else {
				copy := after
				running = &copy
			}
		} else if expected != nil {
			// A row without a printed running balance still moves the balance
			// forward for the next row that does print one.
			running = expected
		}
	}
	opening, okO := decimalFrom(meta.Summary.Opening)
	closing, okC := decimalFrom(meta.Summary.Closing)
	net, okN := decimalFrom(meta.Summary.Net)
	netGiven := strings.TrimSpace(meta.Summary.Net) != ""
	if netGiven && !okN {
		addIssue("unbalanced", "blocking", "The statement's listed net movement is unreadable.", 0)
	}
	if okN && netGiven && !movementMatchesNet(rowNet, net, liability) {
		addIssue("unbalanced", "blocking", "The statement's listed net movement does not match the extracted rows.", 0)
	}
	if okO && okC && !openingClosingMatches(opening, rowNet, closing, liability) {
		addIssue("unbalanced", "blocking", "The statement's opening balance plus movement does not equal its closing balance.", 0)
	}
	if ext.ClosingBalance != nil && okC && !brokerage {
		matches := ext.ClosingBalance.Equal(closing) || (liability && ext.ClosingBalance.Equal(closing.Neg()))
		if !matches {
			addIssue("unbalanced", "blocking", "The statement's reported closing balance conflicts with the preview balance.", 0)
		}
	}
	if meta.Summary.DebitCount > 0 && meta.Summary.DebitCount != debitCount {
		addIssue("unbalanced", "blocking", "The statement's debit count does not match the extracted outflows.", 0)
	}
	if meta.Summary.CreditCount > 0 && meta.Summary.CreditCount != creditCount {
		addIssue("unbalanced", "blocking", "The statement's credit count does not match the extracted inflows.", 0)
	}
	if d, ok := decimalFrom(meta.Summary.Debits); meta.Summary.Debits != "" {
		if !ok || !d.Abs().Equal(rowDebits) {
			addIssue("unbalanced", "blocking", "The statement's listed debit total does not match the extracted outflows.", 0)
		}
	}
	if c, ok := decimalFrom(meta.Summary.Credits); meta.Summary.Credits != "" {
		if !ok || !c.Abs().Equal(rowCredits) {
			addIssue("unbalanced", "blocking", "The statement's listed credit total does not match the extracted inflows.", 0)
		}
	}
	ext.Statement = meta
	return ext, nil
}

func isLiabilityAccount(accountType string) bool {
	switch strings.ToLower(strings.TrimSpace(accountType)) {
	case "credit_card", "loan":
		return true
	default:
		return false
	}
}

func isBrokerageAccount(accountType string) bool {
	switch strings.ToLower(strings.TrimSpace(accountType)) {
	case "brokerage", "investment", "crypto":
		return true
	default:
		return false
	}
}

// statementMovement sums the signed transaction rows that affect cash. Symbol
// rows are securities movements and are intentionally excluded from cash
// balances; credit-card and brokerage cash therefore keep their own meaning.
func statementMovement(rows []ingestion.ParsedRow) (net, debits, credits decimal.Decimal, debitCount, creditCount int, included []ingestion.ParsedRow) {
	for _, row := range rows {
		if !row.Valid() || row.Report() || row.Symbol != "" {
			continue
		}
		included = append(included, row)
		net = net.Add(row.Amount)
		if row.Amount.IsNegative() {
			debits = debits.Add(row.Amount.Abs())
			debitCount++
		} else if row.Amount.IsPositive() {
			credits = credits.Add(row.Amount)
			creditCount++
		}
	}
	return
}

func movementMatchesNet(rowNet, listed decimal.Decimal, liability bool) bool {
	if rowNet.Equal(listed) {
		return true
	}
	// A card statement may print purchases as positive amounts and payments
	// as negative while the ledger convention is negative = money out.
	return liability && rowNet.Neg().Equal(listed)
}

func openingClosingMatches(opening, rowNet, closing decimal.Decimal, liability bool) bool {
	if opening.Add(rowNet).Equal(closing) {
		return true
	}
	// Card statements that print amount owed as a positive number move the
	// other way: a purchase (negative row) increases the positive balance owed.
	return liability && opening.Sub(rowNet).Equal(closing)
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
		out = append(out, lineAmount{value: value, sign: sign, explicit: explicit})
	}
	return out
}

func lineContainsRowDate(line string, rowDate time.Time) (hasDate bool, matches bool) {
	for _, m := range dateTokenRE.FindAllStringSubmatch(line, -1) {
		hasDate = true
		var year, month, day int
		var err error
		if m[1] != "" {
			year, err = strconv.Atoi(m[1])
			if err != nil {
				continue
			}
			month, _ = strconv.Atoi(m[2])
			day, _ = strconv.Atoi(m[3])
		} else {
			month, _ = strconv.Atoi(m[4])
			day, _ = strconv.Atoi(m[5])
			if m[6] != "" {
				year, _ = strconv.Atoi(m[6])
				if year < 100 {
					year += 2000
				}
			}
		}
		if int(rowDate.Month()) == month && rowDate.Day() == day && (year == 0 || rowDate.Year() == year) {
			matches = true
		}
	}
	return hasDate, matches
}

func lineLooksTransactional(line string) bool {
	if _, ok := lineContainsRowDate(line, time.Time{}); ok {
		return false
	}
	masked := maskDates(line)
	if strings.TrimSpace(masked) == strings.TrimSpace(line) {
		return false
	}
	return len(extractLineAmounts(masked)) > 0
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

func amountAgainstRow(token lineAmount, rowAmount decimal.Decimal) (strong, weak, opposite bool) {
	if !token.value.Equal(rowAmount.Abs()) {
		return false, false, false
	}
	if !token.explicit {
		return false, true, false
	}
	if token.sign == rowAmount.Sign() {
		return true, false, false
	}
	return false, false, true
}

func checkRowAgainstLines(r *ingestion.ParsedRow, lines []string, occupied []bool, accountType string, addIssue func(code, severity, message string, page int)) {
	type candidate struct {
		index   int
		end     int
		score   int
		weak    bool
		context string
	}
	rowAmount := r.Amount
	desc := descriptionTokens(r.Description, r.MemoLines)
	pageHasAnyDate := false
	anyAmountFound := false
	anyOpposite := false
	var candidates []candidate
	for i, line := range lines {
		if occupied[i] || strings.TrimSpace(line) == "" {
			continue
		}
		hasDate, dateMatches := lineContainsRowDate(line, r.Date)
		if hasDate {
			pageHasAnyDate = true
		}
		masked := maskDates(line)
		tokens := extractLineAmounts(masked)
		strong, weak, opposite := false, false, false
		for _, tok := range tokens {
			s, w, o := amountAgainstRow(tok, rowAmount)
			strong = strong || s
			weak = weak || w
			opposite = opposite || o
		}
		if strings.TrimSpace(masked) != "" && (strong || weak || opposite) {
			anyAmountFound = true
		}
		if opposite {
			anyOpposite = true
		}
		if !dateMatches || (!strong && !weak) {
			continue
		}
		// Description may continue on following non-transactional lines until
		// the next date+amount line.
		ctxParts := []string{line}
		end := i
		for j := i + 1; j < len(lines); j++ {
			if occupied[j] || strings.TrimSpace(lines[j]) == "" {
				break
			}
			if lineLooksTransactional(lines[j]) {
				break
			}
			ctxParts = append(ctxParts, lines[j])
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
		candidates = append(candidates, candidate{index: i, end: end, score: score, weak: weak && !strong, context: ctx})
	}
	if len(candidates) == 0 {
		// No single line holds both the row's date and amount. If the page has
		// no parseable numeric dates at all, fall back to amount+description
		// matching and keep the row explicitly unverified.
		if !pageHasAnyDate {
			for i, line := range lines {
				if occupied[i] || strings.TrimSpace(line) == "" {
					continue
				}
				masked := maskDates(line)
				strong, weak, opposite := false, false, false
				for _, tok := range extractLineAmounts(masked) {
					s, w, o := amountAgainstRow(tok, rowAmount)
					strong = strong || s
					weak = weak || w
					opposite = opposite || o
				}
				if !strong && !weak {
					continue
				}
				ctx := strings.ToLower(line)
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
				addIssue("source_unverified", "warning",
					fmt.Sprintf("Line %d could not be verified against a dated source line on page %d.", r.Line, r.Page), r.Page)
				return
			}
		}
		if anyOpposite {
			addIssue("source_mismatch", "blocking",
				fmt.Sprintf("Line %d amount direction does not match the source line on page %d.", r.Line, r.Page), r.Page)
			return
		}
		if anyAmountFound {
			addIssue("source_mismatch", "blocking",
				fmt.Sprintf("Line %d date, amount and description are not on the same source line on page %d.", r.Line, r.Page), r.Page)
			return
		}
		addIssue("source_mismatch", "blocking",
			fmt.Sprintf("Line %d amount was not found on a source line on page %d.", r.Line, r.Page), r.Page)
		return
	}
	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.score > best.score || (c.score == best.score && best.weak && !c.weak) {
			best = c
		}
	}
	if best.score == 0 {
		addIssue("source_mismatch", "blocking",
			fmt.Sprintf("Line %d description does not match its source line on page %d.", r.Line, r.Page), r.Page)
		return
	}
	occupied[best.index] = true
	for j := best.index + 1; j <= best.end && j < len(occupied); j++ {
		occupied[j] = true
	}
	if best.weak || best.score == 1 {
		addIssue("source_unverified", "warning",
			fmt.Sprintf("Line %d needs a source check on page %d.", r.Line, r.Page), r.Page)
	}
}

func sortPages(pages []ingestion.StatementPage) {
	for i := 1; i < len(pages); i++ {
		for j := i; j > 0 && pages[j].Page < pages[j-1].Page; j-- {
			pages[j], pages[j-1] = pages[j-1], pages[j]
		}
	}
}

func decimalFrom(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return decimal.Zero, false
	}
	d, err := decimal.NewFromString(strings.ReplaceAll(s, ",", ""))
	return d, err == nil
}

func normalizeLastFour(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	digits := b.String()
	if len(digits) > 4 {
		digits = digits[len(digits)-4:]
	}
	return digits
}
